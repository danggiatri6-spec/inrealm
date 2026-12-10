package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RuntimeEventDispatcher fans the durable world_instance_events log out to
// sockets connected to this process. Every node has its own cursor; a cursor
// must never be shared between nodes because each node owns different sockets.
type RuntimeEventDispatcher struct {
	DB           *sql.DB
	Hub          *PresenceHub
	NodeID       string
	PollInterval time.Duration
	BatchSize    int
	Ready        chan<- struct{}
}

type durableRuntimeEvent struct {
	InstanceID string
	Sequence   int64
	Type       string
	ActorID    string
	EntityID   string
	Payload    []byte
	CreatedAt  time.Time
}

func (d RuntimeEventDispatcher) Run(ctx context.Context) error {
	if d.DB == nil {
		return errors.New("runtime event dispatcher database is not configured")
	}
	if d.Hub == nil {
		return errors.New("runtime event dispatcher presence hub is not configured")
	}
	d.NodeID = strings.TrimSpace(d.NodeID)
	if d.NodeID == "" || len(d.NodeID) > 128 {
		return errors.New("runtime event dispatcher node ID must be 1 to 128 characters")
	}
	if d.PollInterval <= 0 {
		d.PollInterval = 100 * time.Millisecond
	}
	if d.BatchSize <= 0 || d.BatchSize > 4096 {
		d.BatchSize = 256
	}

	conn, err := d.DB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire runtime event dispatcher connection: %w", err)
	}
	defer conn.Close()

	// Prevent two processes accidentally configured with the same node ID from
	// racing one cursor. Distinct nodes still consume independently.
	var locked bool
	if err := conn.QueryRowContext(ctx,
		"SELECT pg_try_advisory_lock(hashtextextended($1, 0))", d.NodeID,
	).Scan(&locked); err != nil {
		return fmt.Errorf("acquire runtime event dispatcher node lock: %w", err)
	}
	if !locked {
		return fmt.Errorf("runtime event dispatcher node ID %q is already active", d.NodeID)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(unlockCtx,
			"SELECT pg_advisory_unlock(hashtextextended($1, 0))", d.NodeID)
	}()

	// Remove cursor rows left by stopped process instances. A stale timestamp
	// alone is not enough to prove a node is dead: quiet nodes may not advance
	// their event cursors. Probe the same session advisory lock used by Run;
	// only delete a node's rows when its dispatcher lock is no longer held.
	if err := cleanupStaleRuntimeDispatchCursors(ctx, conn, d.NodeID); err != nil {
		return fmt.Errorf("cleanup stale runtime dispatcher cursors: %w", err)
	}

	// On process start, seed existing instances at their current high-water mark.
	// Their old sockets died with the previous process and reconnecting clients
	// hydrate authoritative state. Instances created after this point start at 0
	// and are consumed from their first durable event.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO world_runtime_dispatch_cursors(node_id, instance_id, last_sequence)
		SELECT $1, id, last_event_sequence FROM world_instances
		ON CONFLICT (node_id, instance_id) DO NOTHING
	`, d.NodeID); err != nil {
		return fmt.Errorf("seed runtime event dispatcher cursors: %w", err)
	}
	if d.Ready != nil {
		close(d.Ready)
	}

	ticker := time.NewTicker(d.PollInterval)
	defer ticker.Stop()
	// A crashed node can leave cursor rows behind indefinitely if cleanup runs
	// only during another node's startup. Recheck periodically so abandoned
	// cursors stop pinning event retention without requiring a fleet restart.
	nextCursorCleanup := time.Now().Add(10 * time.Minute)
	for {
		if err := d.dispatchBatch(ctx, conn); err != nil {
			return err
		}
		if !time.Now().Before(nextCursorCleanup) {
			if err := cleanupStaleRuntimeDispatchCursors(ctx, conn, d.NodeID); err != nil {
				return fmt.Errorf("periodic cleanup stale runtime dispatcher cursors: %w", err)
			}
			nextCursorCleanup = time.Now().Add(10 * time.Minute)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (d RuntimeEventDispatcher) dispatchBatch(ctx context.Context, conn *sql.Conn) error {
	// An instance first observed while running may have accumulated durable events
	// before this node discovered it (including while it was sleeping). Start at
	// its current high-water mark so stale events are not rebroadcast to new sockets.
	// Clients recover any missed state through their session ACK/replay path.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO world_runtime_dispatch_cursors(node_id, instance_id, last_sequence)
		SELECT $1, id, last_event_sequence FROM world_instances WHERE status = 'running'
		ON CONFLICT (node_id, instance_id) DO NOTHING
	`, d.NodeID); err != nil {
		return fmt.Errorf("discover runtime event instances: %w", err)
	}

	// Bound the number of events selected from any one instance in a poll.
	// Ordering by the least recently advanced cursor gives quieter instances a
	// turn before a hot instance can consume the entire global batch. The
	// per-instance cap also prevents a continuously busy world from starving
	// other worlds when its UUID sorts first.
	rows, err := conn.QueryContext(ctx, `
		SELECT c.instance_id::text, e.sequence, e.event_type,
			COALESCE(e.actor_user_id::text, ''), COALESCE(e.entity_id::text, ''),
			e.payload, e.created_at
		FROM world_runtime_dispatch_cursors c
		JOIN LATERAL (
			SELECT event.sequence, event.event_type, event.actor_user_id,
				event.entity_id, event.payload, event.created_at
			FROM world_instance_events event
			WHERE event.instance_id = c.instance_id AND event.sequence > c.last_sequence
			ORDER BY event.sequence
			LIMIT LEAST(16, $2)
		) e ON TRUE
		JOIN world_instances i ON i.id = c.instance_id AND i.status = 'running'
		WHERE c.node_id = $1
		ORDER BY c.updated_at, c.instance_id, e.sequence
		LIMIT $2
	`, d.NodeID, d.BatchSize)
	if err != nil {
		return fmt.Errorf("read durable runtime events: %w", err)
	}
	events := make([]durableRuntimeEvent, 0, d.BatchSize)
	for rows.Next() {
		var event durableRuntimeEvent
		if err := rows.Scan(&event.InstanceID, &event.Sequence, &event.Type,
			&event.ActorID, &event.EntityID, &event.Payload, &event.CreatedAt); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan durable runtime event: %w", err)
		}
		event.Payload = append([]byte(nil), event.Payload...)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate durable runtime events: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close durable runtime event rows: %w", err)
	}

	for _, stored := range events {
		event := PresenceEvent{
			ProtocolVersion: runtimeProtocolVersion,
			Type: stored.Type,
			WorldInstanceID: stored.InstanceID,
			UserID: stored.ActorID,
			Sequence: stored.Sequence,
			EntityID: stored.EntityID,
			Payload: json.RawMessage(stored.Payload),
			At: stored.CreatedAt,
		}
		revision, err := runtimeEventRevision(stored.Payload)
		if err != nil {
			return fmt.Errorf("decode durable runtime event %s/%d: %w", stored.InstanceID, stored.Sequence, err)
		}
		event.Revision = revision

		// Publish before advancing the cursor. A crash in between can cause a
		// duplicate on retry, so consumers must deduplicate by instance+sequence.
		// That is safer than permanently losing an event after a failed publish.
		d.Hub.publishFromDispatcher(event)
		result, err := conn.ExecContext(ctx, `
			UPDATE world_runtime_dispatch_cursors
			SET last_sequence = $3, updated_at = now()
			WHERE node_id = $1 AND instance_id = $2 AND last_sequence < $3
		`, d.NodeID, stored.InstanceID, stored.Sequence)
		if err != nil {
			return fmt.Errorf("advance runtime event cursor for %s/%d: %w", stored.InstanceID, stored.Sequence, err)
		}
		if count, err := result.RowsAffected(); err != nil {
			return fmt.Errorf("check runtime event cursor update: %w", err)
		} else if count != 1 {
			return fmt.Errorf("runtime event cursor did not advance for %s/%d", stored.InstanceID, stored.Sequence)
		}
	}
	return nil
}

// cleanupStaleRuntimeDispatchCursors removes abandoned per-process cursor rows.
// Active nodes retain their session advisory lock even when no events arrive,
// so idle-but-live dispatchers are never mistaken for stale nodes.
func cleanupStaleRuntimeDispatchCursors(ctx context.Context, conn *sql.Conn, currentNodeID string) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT node_id
		FROM world_runtime_dispatch_cursors
		WHERE updated_at < now() - interval '24 hours'
		GROUP BY node_id
		ORDER BY node_id
	`)
	if err != nil {
		return fmt.Errorf("list stale dispatcher nodes: %w", err)
	}
	nodeIDs := make([]string, 0)
	for rows.Next() {
		var nodeID string
		if err := rows.Scan(&nodeID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan stale dispatcher node: %w", err)
		}
		if nodeID != currentNodeID {
			nodeIDs = append(nodeIDs, nodeID)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate stale dispatcher nodes: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close stale dispatcher node rows: %w", err)
	}

	for _, nodeID := range nodeIDs {
		var locked bool
		if err := conn.QueryRowContext(ctx,
			"SELECT pg_try_advisory_lock(hashtextextended($1, 0))", nodeID,
		).Scan(&locked); err != nil {
			return fmt.Errorf("probe stale dispatcher lock for %q: %w", nodeID, err)
		}
		if !locked {
			continue
		}
		_, deleteErr := conn.ExecContext(ctx,
			"DELETE FROM world_runtime_dispatch_cursors WHERE node_id = $1", nodeID)
		var unlocked bool
		unlockErr := conn.QueryRowContext(ctx,
			"SELECT pg_advisory_unlock(hashtextextended($1, 0))", nodeID,
		).Scan(&unlocked)
		if deleteErr != nil {
			return fmt.Errorf("delete stale dispatcher cursors for %q: %w", nodeID, deleteErr)
		}
		if unlockErr != nil {
			return fmt.Errorf("release stale dispatcher lock for %q: %w", nodeID, unlockErr)
		}
		if !unlocked {
			return fmt.Errorf("stale dispatcher lock for %q was not held during cleanup", nodeID)
		}
	}
	return nil
}

 
// runtimeEventRevision normalizes the version fields used by durable event
// payloads. Layer-aware terrain events use resource_version; legacy terrain
// events use terrain_version and other runtime events may use revision.
func runtimeEventRevision(payload []byte) (int64, error) {
	if len(payload) == 0 {
		return 0, nil
	}
	var metadata struct {
		Revision        int64  `json:"revision"`
		TerrainVersion  uint64 `json:"terrain_version"`
		ResourceVersion uint64 `json:"resource_version"`
	}
	if err := json.Unmarshal(payload, &metadata); err != nil {
		return 0, err
	}
	if metadata.Revision != 0 {
		return metadata.Revision, nil
	}
	if metadata.ResourceVersion > 0 {
		if metadata.ResourceVersion > uint64(^uint64(0)>>1) {
			return 0, fmt.Errorf("resource_version exceeds signed 64-bit range")
		}
		return int64(metadata.ResourceVersion), nil
	}
	if metadata.TerrainVersion > 0 {
		if metadata.TerrainVersion > uint64(^uint64(0)>>1) {
			return 0, fmt.Errorf("terrain_version exceeds signed 64-bit range")
		}
		return int64(metadata.TerrainVersion), nil
	}
	return 0, nil
}
