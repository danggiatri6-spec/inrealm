package world

import (
	"context"
	"database/sql"
	"fmt"
)

// RuntimeEventRetentionWatermark is a conservative per-instance upper bound
// for future event deletion. It is diagnostic only: this release never prunes
// world_instance_events.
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

// Compile-time assertion keeps the diagnostic tied to the production SQL store.
var _ interface {
	RuntimeEventRetentionWatermarks(context.Context) ([]RuntimeEventRetentionWatermark, error)
} = SQLStore{DB: (*sql.DB)(nil)}
