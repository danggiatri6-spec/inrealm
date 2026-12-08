package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RuntimeIdleCandidate identifies an instance whose authenticated InRealm
// sessions have all expired/left and whose post-presence grace has elapsed.
// The lease is the fencing token the worker must present when completing sleep.
type RuntimeIdleCandidate struct {
	Lease       RuntimeLease
	LastPresent time.Time
}

// RuntimeIdleStore is deliberately small so the lifecycle loop can be tested
// without a database. SQLStore implements it using PostgreSQL as source of truth.
type RuntimeIdleStore interface {
	ListRuntimeIdleCandidates(context.Context, time.Duration, int) ([]RuntimeIdleCandidate, error)
	CompleteRuntimeSleep(context.Context, RuntimeLease, time.Duration) error
}

var ErrRuntimeInstanceActive = errors.New("runtime instance became active before sleep completed")

const (
	minRuntimeSleepGrace = 15 * time.Second
	maxRuntimeSleepGrace = 24 * time.Hour
	maxRuntimeSleepBatch = 500
)

func validateRuntimeSleepOptions(grace time.Duration, batchSize int) error {
	if grace < minRuntimeSleepGrace || grace > maxRuntimeSleepGrace {
		return fmt.Errorf("runtime sleep grace must be between %s and %s", minRuntimeSleepGrace, maxRuntimeSleepGrace)
	}
	if batchSize < 1 || batchSize > maxRuntimeSleepBatch {
		return fmt.Errorf("runtime sleep batch size must be between 1 and %d", maxRuntimeSleepBatch)
	}
	return nil
}

// ListRuntimeIdleCandidates uses persisted world_sessions rather than
// process-local PresenceHub counts. A disconnected session remains present
// until its 90-second lease expires; the additional grace begins at lease
// expiry. An orderly leave begins grace at last_seen_at.
func (s SQLStore) ListRuntimeIdleCandidates(ctx context.Context, grace time.Duration, limit int) ([]RuntimeIdleCandidate, error) {
	if err := validateRuntimeSleepOptions(grace, limit); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT i.id::text, i.runtime_owner_id, i.runtime_epoch,
		       i.runtime_lease_expires_at,
		       COALESCE(
		         (SELECT MAX(CASE
		           WHEN ws.status IN ('active', 'suspended') THEN ws.lease_expires_at
		           ELSE ws.last_seen_at
		         END)
		          FROM world_sessions ws WHERE ws.instance_id = i.id),
		         i.last_activity_at
		       ) AS last_present_at
		FROM world_instances i
		WHERE i.status = 'running'
		  AND i.runtime_owner_id IS NOT NULL
		  AND i.runtime_lease_expires_at > now()
		  AND NOT EXISTS (
		    SELECT 1 FROM world_sessions ws
		    WHERE ws.instance_id = i.id
		      AND ws.status IN ('active', 'suspended')
		      AND ws.lease_expires_at > now()
		  )
		  AND COALESCE(
		    (SELECT MAX(CASE
		      WHEN ws.status IN ('active', 'suspended') THEN ws.lease_expires_at
		      ELSE ws.last_seen_at
		    END)
		     FROM world_sessions ws WHERE ws.instance_id = i.id),
		    i.last_activity_at
		  ) <= now() - ($1 * interval '1 millisecond')
		ORDER BY last_present_at, i.id
		LIMIT $2
	`, grace.Milliseconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("list idle runtime instances: %w", err)
	}
	defer rows.Close()

	candidates := make([]RuntimeIdleCandidate, 0, limit)
	for rows.Next() {
		var candidate RuntimeIdleCandidate
		if err := rows.Scan(
			&candidate.Lease.InstanceID,
			&candidate.Lease.OwnerID,
			&candidate.Lease.Epoch,
			&candidate.Lease.ExpiresAt,
			&candidate.LastPresent,
		); err != nil {
			return nil, fmt.Errorf("scan idle runtime instance: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate idle runtime instances: %w", err)
	}
	return candidates, nil
}

// CompleteRuntimeSleep is the final fenced transition after the worker has
// drained and durably checkpointed its state. It serializes against EnterWorld
// by locking the world_instances row, then rechecks session leases and grace.
// A concurrent enter either wins first (sleep is rejected) or runs after this
// commit and observes sleeping, which it can reactivate.
func (s SQLStore) CompleteRuntimeSleep(ctx context.Context, lease RuntimeLease, grace time.Duration) error {
	if err := validateRuntimeSleepOptions(grace, 1); err != nil {
		return err
	}
	if !uuidPattern.MatchString(lease.InstanceID) || strings.TrimSpace(lease.OwnerID) == "" || lease.Epoch < 1 {
		return errors.New("invalid runtime lease for sleep")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin runtime sleep: %w", err)
	}
	defer tx.Rollback()

	var owner string
	var epoch int64
	var status string
	var leaseExpires time.Time
	var leaseValid bool
	err = tx.QueryRowContext(ctx, `
		SELECT runtime_owner_id, runtime_epoch, status, runtime_lease_expires_at,
		       runtime_lease_expires_at > now()
		FROM world_instances
		WHERE id = $1
		FOR UPDATE
	`, lease.InstanceID).Scan(&owner, &epoch, &status, &leaseExpires, &leaseValid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRuntimeInstanceUnavailable
	}
	if err != nil {
		return fmt.Errorf("lock runtime instance for sleep: %w", err)
	}
	if owner != lease.OwnerID || epoch != lease.Epoch || status != "running" || !leaseValid {
		return ErrRuntimeLeaseLost
	}

	var active bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM world_sessions
		  WHERE instance_id = $1
		    AND status IN ('active', 'suspended')
		    AND lease_expires_at > now()
		)
	`, lease.InstanceID).Scan(&active); err != nil {
		return fmt.Errorf("check active sessions before sleep: %w", err)
	}
	if active {
		return ErrRuntimeInstanceActive
	}

	var lastPresent time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(
		  (SELECT MAX(CASE
		    WHEN status IN ('active', 'suspended') THEN lease_expires_at
		    ELSE last_seen_at
		  END) FROM world_sessions WHERE instance_id = $1),
		  (SELECT last_activity_at FROM world_instances WHERE id = $1)
		)
	`, lease.InstanceID).Scan(&lastPresent)
	if err != nil {
		return fmt.Errorf("read last runtime presence: %w", err)
	}
	var graceElapsed bool
	if err := tx.QueryRowContext(ctx,
		"SELECT $1::timestamptz <= now() - ($2 * interval '1 millisecond')",
		lastPresent, grace.Milliseconds()).Scan(&graceElapsed); err != nil {
		return fmt.Errorf("check runtime sleep grace: %w", err)
	}
	if !graceElapsed {
		return ErrRuntimeInstanceActive
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE world_instances
		SET status = 'sleeping',
		    runtime_epoch = runtime_epoch + 1,
		    runtime_owner_id = NULL,
		    runtime_lease_expires_at = NULL,
		    updated_at = now()
		WHERE id = $1 AND runtime_owner_id = $2 AND runtime_epoch = $3
		  AND status = 'running' AND runtime_lease_expires_at > now()
	`, lease.InstanceID, lease.OwnerID, lease.Epoch)
	if err != nil {
		return fmt.Errorf("mark runtime instance sleeping: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read runtime sleep result: %w", err)
	}
	if affected != 1 {
		return ErrRuntimeLeaseLost
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit runtime sleep: %w", err)
	}
	return nil
}

// RuntimeDrainDriver is implemented by the Runtime Worker integration. The
// callback must stop accepting new simulation work and persist a final
// checkpoint before returning. It must keep renewing the lease while draining.
type RuntimeDrainDriver interface {
	DrainAndCheckpoint(context.Context, RuntimeLease) error
	Resume(context.Context, string) error
}

// RuntimeLifecycleManager runs one bounded sweep. It is safe for multiple
// replicas: candidates are advisory, while CompleteRuntimeSleep performs the
// authoritative row-lock/session/epoch recheck. No database notification is
// required; a periodic caller can recover after process restarts.
type RuntimeLifecycleManager struct {
	Store     RuntimeIdleStore
	Driver    RuntimeDrainDriver
	Grace     time.Duration
	BatchSize int
}

func (m RuntimeLifecycleManager) SweepOnce(ctx context.Context) error {
	if m.Store == nil || m.Driver == nil {
		return errors.New("runtime lifecycle store and drain driver are required")
	}
	if err := validateRuntimeSleepOptions(m.Grace, m.BatchSize); err != nil {
		return err
	}
	candidates, err := m.Store.ListRuntimeIdleCandidates(ctx, m.Grace, m.BatchSize)
	if err != nil {
		return err
	}
	var failures []error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.Driver.DrainAndCheckpoint(ctx, candidate.Lease); err != nil {
			failures = append(failures, fmt.Errorf("drain instance %s: %w", candidate.Lease.InstanceID, err))
			continue
		}
		if err := m.Store.CompleteRuntimeSleep(ctx, candidate.Lease, m.Grace); err != nil {
			if errors.Is(err, ErrRuntimeInstanceActive) {
				if resumeErr := m.Driver.Resume(ctx, candidate.Lease.InstanceID); resumeErr != nil {
					failures = append(failures, fmt.Errorf("resume reactivated instance %s: %w", candidate.Lease.InstanceID, resumeErr))
				}
				continue
			}
			if !errors.Is(err, ErrRuntimeLeaseLost) {
				if resumeErr := m.Driver.Resume(ctx, candidate.Lease.InstanceID); resumeErr != nil {
					failures = append(failures, fmt.Errorf("resume instance %s after sleep failure: %w", candidate.Lease.InstanceID, resumeErr))
				}
			}
			failures = append(failures, fmt.Errorf("complete sleep for instance %s: %w", candidate.Lease.InstanceID, err))
		}
	}
	return errors.Join(failures...)
}
