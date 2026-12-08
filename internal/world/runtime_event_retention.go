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
	rows, err := s.DB.QueryContext(ctx, `
		WITH latest_snapshots AS (
			SELECT instance_id, MAX(through_sequence) AS sequence
			FROM world_instance_snapshots
			GROUP BY instance_id
		),
		active_session_acks AS (
			SELECT instance_id, MIN(last_ack_server_sequence) AS sequence
			FROM world_sessions
			WHERE status IN ('active','suspended') AND lease_expires_at > now()
			GROUP BY instance_id
		),
		dispatcher_cursors AS (
			SELECT instance_id, MIN(last_sequence) AS sequence
			FROM world_runtime_dispatch_cursors
			GROUP BY instance_id
		)
		SELECT i.id::text, i.last_event_sequence,
		       COALESCE(s.sequence,0),
		       COALESCE(a.sequence,i.last_event_sequence),
		       COALESCE(d.sequence,0),
		       LEAST(i.last_event_sequence, COALESCE(s.sequence,0),
		             COALESCE(a.sequence,i.last_event_sequence), COALESCE(d.sequence,0))
		FROM world_instances i
		LEFT JOIN latest_snapshots s ON s.instance_id=i.id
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
			&item.LatestSnapshotSequence, &item.ActiveSessionAck,
			&item.DispatcherCursor, &item.SafeThroughSequence); err != nil {
			return nil, fmt.Errorf("scan runtime event retention watermark: %w", err)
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
		SELECT through_sequence, snapshot_payload::text, payload_sha256
		FROM world_instance_snapshots
		WHERE instance_id=$1
		ORDER BY through_sequence DESC
	`, instanceID)
	if err != nil { return 0, 0, fmt.Errorf("read runtime snapshots for retention: %w", err) }
	for snapshotRows.Next() {
		var sequence int64
		var payload, checksum string
		if err := snapshotRows.Scan(&sequence, &payload, &checksum); err != nil {
			_ = snapshotRows.Close()
			return 0, 0, fmt.Errorf("scan runtime snapshot for retention: %w", err)
		}
		sum := sha256.Sum256([]byte(payload))
		if hex.EncodeToString(sum[:]) == checksum {
			snapshotSequence = sequence
			break
		}
	}
	if err := snapshotRows.Err(); err != nil { _ = snapshotRows.Close(); return 0, 0, fmt.Errorf("iterate runtime snapshots for retention: %w", err) }
	if err := snapshotRows.Close(); err != nil { return 0, 0, fmt.Errorf("close runtime snapshots for retention: %w", err) }

	var activeAck, dispatcherCursor int64
	err = tx.QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT MIN(last_ack_server_sequence) FROM world_sessions
				WHERE instance_id=$1 AND status IN ('active','suspended') AND lease_expires_at>now()),$2),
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
