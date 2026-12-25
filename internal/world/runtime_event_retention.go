package world

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// RuntimeEventRetentionWatermark is a conservative per-instance upper bound
// for future event deletion. The optional retention worker uses the same
// barriers again under an instance row lock before deleting an event prefix.
type RuntimeEventRetentionWatermark struct {
	WorldInstanceID       string `json:"world_instance_id"`
	LatestSequence        int64  `json:"latest_sequence"`
	LatestSnapshotSequence int64 `json:"latest_snapshot_sequence"`
	ActiveSessionAck      int64  `json:"active_session_ack"`
	DispatcherCursor      int64  `json:"dispatcher_cursor"`
	SafeThroughSequence   int64  `json:"safe_through_sequence"`
}

// RuntimeEventRetentionWatermarks calculates a safe candidate sequence for
// every instance. A sequence is eligible only when it is covered by a stored
// snapshot, every unexpired active/suspended Viewer session has ACKed it, and
// every registered process dispatcher has advanced through it.
//
// Missing snapshots or dispatcher cursors deliberately yield zero. Stale
// dispatcher rows also remain part of the minimum until startup cleanup proves
// their process lock is no longer held; this may delay cleanup but cannot make
// deletion unsafe. Expired sessions are excluded because they must recover from
// a stored snapshot or authoritative-state hydration on their next World Enter.
func (s SQLStore) RuntimeEventRetentionWatermarks(ctx context.Context) ([]RuntimeEventRetentionWatermark, error) {
	// The diagnostic watermark must use the same integrity rule as the
	// destructive prune path. A newest-but-corrupt snapshot is not a recovery
	// barrier; fall back to the newest checksum-valid retained checkpoint.
	snapshotRows, err := s.DB.QueryContext(ctx, `
		SELECT instance_id::text, through_sequence, snapshot_format_version, snapshot_payload::text, payload_sha256
		FROM world_instance_snapshots
		ORDER BY instance_id, through_sequence DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("query runtime snapshots for retention watermarks: %w", err)
	}
	validSnapshots := make(map[string]int64)
	for snapshotRows.Next() {
		var instanceID, payload, checksum string
		var sequence int64
		var formatVersion int
		if err := snapshotRows.Scan(&instanceID, &sequence, &formatVersion, &payload, &checksum); err != nil {
			_ = snapshotRows.Close()
			return nil, fmt.Errorf("scan runtime snapshot for retention watermark: %w", err)
		}
		if _, alreadyFound := validSnapshots[instanceID]; alreadyFound {
			continue
		}
		sum := sha256.Sum256([]byte(payload))
		if hex.EncodeToString(sum[:]) == checksum &&
			runtimeSnapshotIntegrity([]byte(payload), formatVersion, instanceID, sequence) {
			validSnapshots[instanceID] = sequence
		}
	}
	if err := snapshotRows.Err(); err != nil {
		_ = snapshotRows.Close()
		return nil, fmt.Errorf("iterate runtime snapshots for retention watermarks: %w", err)
	}
	if err := snapshotRows.Close(); err != nil {
		return nil, fmt.Errorf("close runtime snapshot watermark rows: %w", err)
	}

	rows, err := s.DB.QueryContext(ctx, `
		WITH active_session_acks AS (
			SELECT s.instance_id, MIN(s.last_ack_server_sequence) AS sequence
			FROM world_sessions s
			JOIN world_instances i ON i.id=s.instance_id AND i.runtime_epoch=s.runtime_epoch
			WHERE s.status IN ('active','suspended') AND s.lease_expires_at > now()
			GROUP BY instance_id
		),
		dispatcher_cursors AS (
			SELECT instance_id, MIN(last_sequence) AS sequence
			FROM world_runtime_dispatch_cursors
			GROUP BY instance_id
		)
		SELECT i.id::text, i.last_event_sequence,
		       COALESCE(a.sequence,i.last_event_sequence),
		       COALESCE(d.sequence,0)
		FROM world_instances i
		LEFT JOIN active_session_acks a ON a.instance_id=i.id
		LEFT JOIN dispatcher_cursors d ON d.instance_id=i.id
		ORDER BY i.id
	`)
	if err != nil {
		return nil, fmt.Errorf("query runtime event retention watermarks: %w", err)
	}
	defer rows.Close()

	result := make([]RuntimeEventRetentionWatermark, 0)
	for rows.Next() {
		var item RuntimeEventRetentionWatermark
		if err := rows.Scan(&item.WorldInstanceID, &item.LatestSequence,
			&item.ActiveSessionAck, &item.DispatcherCursor); err != nil {
			return nil, fmt.Errorf("scan runtime event retention watermark: %w", err)
		}
		item.LatestSnapshotSequence = validSnapshots[item.WorldInstanceID]
		item.SafeThroughSequence = item.LatestSequence
		if item.LatestSnapshotSequence < item.SafeThroughSequence {
			item.SafeThroughSequence = item.LatestSnapshotSequence
		}
		if item.ActiveSessionAck < item.SafeThroughSequence {
			item.SafeThroughSequence = item.ActiveSessionAck
		}
		if item.DispatcherCursor < item.SafeThroughSequence {
			item.SafeThroughSequence = item.DispatcherCursor
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runtime event retention watermarks: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close runtime event retention watermarks: %w", err)
	}
	return result, nil
}


// PruneRuntimeEvents deletes only the prefix covered by a persisted snapshot,
// all unexpired active/suspended Viewer ACKs and every registered dispatcher
// cursor. The instance row lock serializes this decision with state mutations
// and snapshot creation, both of which also lock the instance while allocating
// their durable sequence.
func (s SQLStore) PruneRuntimeEvents(ctx context.Context, instanceID string) (int64, int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil { return 0, 0, fmt.Errorf("begin runtime event retention: %w", err) }
	defer tx.Rollback()

	var latest int64
	err = tx.QueryRowContext(ctx, `
		SELECT last_event_sequence FROM world_instances
		WHERE id=$1 FOR UPDATE
	`, instanceID).Scan(&latest)
	if errors.Is(err, sql.ErrNoRows) { return 0, 0, nil }
	if err != nil { return 0, 0, fmt.Errorf("lock runtime instance for event retention: %w", err) }

	// Only a checksum-valid snapshot may authorize deletion. Try the newest
	// retained checkpoints in order so one damaged latest snapshot does not
	// invalidate an older intact recovery point.
	var snapshotSequence int64
	snapshotRows, err := tx.QueryContext(ctx, `
		SELECT through_sequence, snapshot_format_version, snapshot_payload::text, payload_sha256
		FROM world_instance_snapshots
		WHERE instance_id=$1
		ORDER BY through_sequence DESC
	`, instanceID)
	if err != nil { return 0, 0, fmt.Errorf("read runtime snapshots for retention: %w", err) }
	for snapshotRows.Next() {
		var sequence int64
		var formatVersion int
		var payload, checksum string
		if err := snapshotRows.Scan(&sequence, &formatVersion, &payload, &checksum); err != nil {
			_ = snapshotRows.Close()
			return 0, 0, fmt.Errorf("scan runtime snapshot for retention: %w", err)
		}
		sum := sha256.Sum256([]byte(payload))
		if hex.EncodeToString(sum[:]) == checksum &&
			runtimeSnapshotIntegrity([]byte(payload), formatVersion, instanceID, sequence) {
			snapshotSequence = sequence
			break
		}
	}
	if err := snapshotRows.Err(); err != nil { _ = snapshotRows.Close(); return 0, 0, fmt.Errorf("iterate runtime snapshots for retention: %w", err) }
	if err := snapshotRows.Close(); err != nil { return 0, 0, fmt.Errorf("close runtime snapshots for retention: %w", err) }

	var activeAck, dispatcherCursor int64
	err = tx.QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT MIN(s.last_ack_server_sequence) FROM world_sessions s
				JOIN world_instances i ON i.id=s.instance_id AND i.runtime_epoch=s.runtime_epoch
				WHERE s.instance_id=$1 AND s.status IN ('active','suspended') AND s.lease_expires_at>now()),$2),
			COALESCE((SELECT MIN(last_sequence) FROM world_runtime_dispatch_cursors WHERE instance_id=$1),0)
	`, instanceID, latest).Scan(&activeAck, &dispatcherCursor)
	if err != nil { return 0, 0, fmt.Errorf("calculate locked runtime event retention barriers: %w", err) }

	safeThrough := latest
	if snapshotSequence < safeThrough { safeThrough = snapshotSequence }
	if activeAck < safeThrough { safeThrough = activeAck }
	if dispatcherCursor < safeThrough { safeThrough = dispatcherCursor }
	if safeThrough <= 0 {
		if err := tx.Commit(); err != nil { return 0, 0, fmt.Errorf("commit empty runtime event retention: %w", err) }
		return 0, safeThrough, nil
	}

	result, err := tx.ExecContext(ctx, `
		DELETE FROM world_instance_events
		WHERE instance_id=$1 AND sequence <= $2
	`, instanceID, safeThrough)
	if err != nil { return 0, 0, fmt.Errorf("delete safe runtime event prefix: %w", err) }
	deleted, err := result.RowsAffected()
	if err != nil { return 0, 0, fmt.Errorf("read deleted runtime event count: %w", err) }
	if err := tx.Commit(); err != nil { return 0, 0, fmt.Errorf("commit runtime event retention: %w", err) }
	return deleted, safeThrough, nil
}
