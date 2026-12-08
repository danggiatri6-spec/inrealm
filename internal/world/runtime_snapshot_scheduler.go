package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

const runtimeSnapshotSchedulerLockKey = "inrealm-runtime-snapshot-scheduler-v1"

type ScheduledRuntimeSnapshotStore interface {
	CreateScheduledRuntimeSnapshot(context.Context, string, int64) (RuntimeSnapshot, bool, error)
}

// RuntimeSnapshotScheduler elects one process at a time with a PostgreSQL
// session advisory lock. It never deletes event history; it only adds bounded
// checkpoints. A process that is not leader retries so it can take over if the
// current leader exits.
type RuntimeSnapshotScheduler struct {
	DB             *sql.DB
	Store          ScheduledRuntimeSnapshotStore
	Interval       time.Duration
	MinimumEvents  int64
	BatchSize      int
}

func (s RuntimeSnapshotScheduler) Run(ctx context.Context) error {
	if s.DB == nil {
		return errors.New("runtime snapshot scheduler database is not configured")
	}
	if s.Store == nil {
		return errors.New("runtime snapshot scheduler store is not configured")
	}
	if s.Interval <= 0 {
		s.Interval = 5 * time.Minute
	}
	if s.MinimumEvents <= 0 {
		s.MinimumEvents = 250
	}
	if s.BatchSize <= 0 || s.BatchSize > 100 {
		s.BatchSize = 25
	}

	for {
		conn, err := s.DB.Conn(ctx)
		if err != nil {
			if ctx.Err() != nil { return nil }
			return fmt.Errorf("acquire runtime snapshot scheduler connection: %w", err)
		}
		var leader bool
		err = conn.QueryRowContext(ctx,
			"SELECT pg_try_advisory_lock(hashtextextended($1, 0))",
			runtimeSnapshotSchedulerLockKey,
		).Scan(&leader)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil { return nil }
			return fmt.Errorf("acquire runtime snapshot scheduler lock: %w", err)
		}
		if !leader {
			_ = conn.Close()
			if !waitRuntimeSnapshotScheduler(ctx, s.Interval) { return nil }
			continue
		}

		log.Printf("runtime snapshot scheduler elected as leader")
		err = s.runLeader(ctx, conn)
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx,
			"SELECT pg_advisory_unlock(hashtextextended($1, 0))",
			runtimeSnapshotSchedulerLockKey,
		).Scan(&unlocked)
		cancel()
		closeErr := conn.Close()
		if ctx.Err() != nil { return nil }
		if err != nil { return err }
		if unlockErr != nil { return fmt.Errorf("release runtime snapshot scheduler lock: %w", unlockErr) }
		if !unlocked { return errors.New("runtime snapshot scheduler advisory lock was not held") }
		if closeErr != nil { return fmt.Errorf("close runtime snapshot scheduler connection: %w", closeErr) }
	}
}

func (s RuntimeSnapshotScheduler) runLeader(ctx context.Context, conn *sql.Conn) error {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for {
		if err := s.snapshotDueInstances(ctx, conn); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s RuntimeSnapshotScheduler) snapshotDueInstances(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT i.id::text
		FROM world_instances i
		LEFT JOIN LATERAL (
			SELECT MAX(through_sequence) AS through_sequence
			FROM world_instance_snapshots
			WHERE instance_id=i.id
		) snap ON true
		WHERE i.status='running'
		  AND i.last_event_sequence-COALESCE(snap.through_sequence,0)>=$1
		ORDER BY i.last_activity_at DESC,i.id
		LIMIT $2
	`, s.MinimumEvents, s.BatchSize)
	if err != nil {
		return fmt.Errorf("list runtime instances due for snapshots: %w", err)
	}
	instanceIDs := make([]string, 0, s.BatchSize)
	for rows.Next() {
		var instanceID string
		if err := rows.Scan(&instanceID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan runtime instance due for snapshot: %w", err)
		}
		instanceIDs = append(instanceIDs, instanceID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate runtime instances due for snapshots: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close runtime snapshot candidates: %w", err)
	}

	for _, instanceID := range instanceIDs {
		_, created, err := s.Store.CreateScheduledRuntimeSnapshot(ctx, instanceID, s.MinimumEvents)
		if errors.Is(err, ErrRuntimeSnapshotTooLarge) {
			log.Printf("runtime snapshot skipped for instance %s: state exceeds the 8 MiB snapshot limit", instanceID)
			continue
		}
		if err != nil {
			return fmt.Errorf("create scheduled runtime snapshot for instance %s: %w", instanceID, err)
		}
		if created {
			log.Printf("created scheduled runtime snapshot for instance %s", instanceID)
		}
	}
	return nil
}

func waitRuntimeSnapshotScheduler(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
