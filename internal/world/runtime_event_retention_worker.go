package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

const runtimeEventRetentionLockKey = "inrealm-runtime-event-retention-v1"

type RuntimeEventPruner interface {
	PruneRuntimeEvents(context.Context, string) (int64, int64, error)
}

// RuntimeEventRetentionWorker is optional and disabled by default at process
// startup. It elects one API replica, discovers only instances with a non-empty
// safe prefix, then revalidates the barriers under the instance row lock before
// deleting. The worker never deletes snapshots or session/dispatcher cursors.
type RuntimeEventRetentionWorker struct {
	DB        *sql.DB
	Store     RuntimeEventPruner
	Interval  time.Duration
	BatchSize int
}

func (w RuntimeEventRetentionWorker) Run(ctx context.Context) error {
	if w.DB == nil { return errors.New("runtime event retention database is not configured") }
	if w.Store == nil { return errors.New("runtime event retention store is not configured") }
	if w.Interval <= 0 { w.Interval = 10 * time.Minute }
	if w.BatchSize <= 0 || w.BatchSize > 100 { w.BatchSize = 25 }

	for {
		conn, err := w.DB.Conn(ctx)
		if err != nil {
			if ctx.Err() != nil { return nil }
			return fmt.Errorf("acquire runtime event retention connection: %w", err)
		}
		var leader bool
		err = conn.QueryRowContext(ctx,
			"SELECT pg_try_advisory_lock(hashtextextended($1, 0))",
			runtimeEventRetentionLockKey,
		).Scan(&leader)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil { return nil }
			return fmt.Errorf("acquire runtime event retention lock: %w", err)
		}
		if !leader {
			_ = conn.Close()
			if !waitRuntimeSnapshotScheduler(ctx, w.Interval) { return nil }
			continue
		}

		log.Printf("runtime event retention worker elected as leader")
		err = w.pruneEligibleInstances(ctx, conn)
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx,
			"SELECT pg_advisory_unlock(hashtextextended($1, 0))",
			runtimeEventRetentionLockKey,
		).Scan(&unlocked)
		cancel()
		closeErr := conn.Close()
		if ctx.Err() != nil { return nil }
		if err != nil { return err }
		if unlockErr != nil { return fmt.Errorf("release runtime event retention lock: %w", unlockErr) }
		if !unlocked { return errors.New("runtime event retention advisory lock was not held") }
		if closeErr != nil { return fmt.Errorf("close runtime event retention connection: %w", closeErr) }
		if !waitRuntimeSnapshotScheduler(ctx, w.Interval) { return nil }
	}
}

func (w RuntimeEventRetentionWorker) pruneEligibleInstances(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT i.id::text
		FROM world_instances i
		WHERE EXISTS (
			SELECT 1 FROM world_instance_events e
			WHERE e.instance_id=i.id
			  AND e.sequence <= LEAST(
				i.last_event_sequence,
				COALESCE((SELECT MAX(through_sequence) FROM world_instance_snapshots s WHERE s.instance_id=i.id),0),
				COALESCE((SELECT MIN(last_ack_server_sequence) FROM world_sessions ws
					WHERE ws.instance_id=i.id AND ws.status IN ('active','suspended')
					  AND ws.lease_expires_at>now()),i.last_event_sequence),
				COALESCE((SELECT MIN(last_sequence) FROM world_runtime_dispatch_cursors c WHERE c.instance_id=i.id),0)
			  )
		)
		ORDER BY i.last_activity_at DESC,i.id
		LIMIT $1
	`, w.BatchSize)
	if err != nil { return fmt.Errorf("list runtime instances eligible for event retention: %w", err) }
	instanceIDs := make([]string, 0, w.BatchSize)
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil { _ = rows.Close(); return fmt.Errorf("scan runtime retention instance: %w", err) }
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil { _ = rows.Close(); return fmt.Errorf("iterate runtime retention instances: %w", err) }
	if err := rows.Close(); err != nil { return fmt.Errorf("close runtime retention candidates: %w", err) }

	for _, instanceID := range instanceIDs {
		deleted, safeThrough, err := w.Store.PruneRuntimeEvents(ctx, instanceID)
		if err != nil { return fmt.Errorf("prune runtime events for instance %s: %w", instanceID, err) }
		if deleted > 0 {
			log.Printf("pruned %d runtime events through sequence %d for instance %s", deleted, safeThrough, instanceID)
		}
	}
	return nil
}
