package world

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrRuntimeLeaseUnavailable = errors.New("runtime instance lease is held by another owner")
	ErrRuntimeLeaseLost        = errors.New("runtime instance lease was lost or fenced")
)

const (
	minRuntimeLeaseTTL = 5 * time.Second
	maxRuntimeLeaseTTL = 5 * time.Minute
)

// RuntimeLease is a fencing token. Every runtime write must carry both OwnerID
// and Epoch; an owner name alone is never sufficient after a takeover.
type RuntimeLease struct {
	InstanceID string    `json:"instance_id"`
	OwnerID    string    `json:"owner_id"`
	Epoch      int64     `json:"epoch"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func validateRuntimeLeaseRequest(instanceID, ownerID string, ttl time.Duration) error {
	if !uuidPattern.MatchString(instanceID) {
		return errors.New("runtime instance ID must be a UUID")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || len(ownerID) > 128 {
		return errors.New("runtime owner ID must be 1 to 128 characters")
	}
	if ttl < minRuntimeLeaseTTL || ttl > maxRuntimeLeaseTTL {
		return fmt.Errorf("runtime lease TTL must be between %s and %s", minRuntimeLeaseTTL, maxRuntimeLeaseTTL)
	}
	return nil
}

// AcquireRuntimeLease atomically claims an unowned/expired instance or renews
// the caller's still-live lease. Expired ownership increments the epoch,
// including when a restarted process reuses the same owner ID.
func (s SQLStore) AcquireRuntimeLease(ctx context.Context, instanceID, ownerID string, ttl time.Duration) (RuntimeLease, error) {
	ownerID = strings.TrimSpace(ownerID)
	if err := validateRuntimeLeaseRequest(instanceID, ownerID, ttl); err != nil {
		return RuntimeLease{}, err
	}
	var lease RuntimeLease
	err := s.DB.QueryRowContext(ctx, `
		UPDATE world_instances
		SET runtime_epoch = CASE
				WHEN runtime_owner_id IS NULL THEN runtime_epoch
				WHEN runtime_lease_expires_at <= now() THEN runtime_epoch + 1
				ELSE runtime_epoch
			END,
			runtime_owner_id = $2,
			runtime_lease_expires_at = now() + ($3 * interval '1 millisecond'),
			status = 'running',
			started_at = COALESCE(started_at, now()),
			last_activity_at = now(),
			updated_at = now()
		WHERE id = $1
		  AND status IN ('starting', 'running', 'sleeping')
		  AND (
			runtime_owner_id IS NULL
			OR runtime_owner_id = $2
			OR runtime_lease_expires_at <= now()
		  )
		RETURNING id::text, runtime_owner_id, runtime_epoch, runtime_lease_expires_at
	`, instanceID, ownerID, ttl.Milliseconds()).Scan(
		&lease.InstanceID, &lease.OwnerID, &lease.Epoch, &lease.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if checkErr := s.DB.QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM world_instances WHERE id=$1)", instanceID).Scan(&exists); checkErr != nil {
			return RuntimeLease{}, fmt.Errorf("check runtime lease instance: %w", checkErr)
		}
		if !exists {
			return RuntimeLease{}, ErrRuntimeInstanceUnavailable
		}
		return RuntimeLease{}, ErrRuntimeLeaseUnavailable
	}
	if err != nil {
		return RuntimeLease{}, fmt.Errorf("acquire runtime instance lease: %w", err)
	}
	return lease, nil
}

// RenewRuntimeLease succeeds only while the exact owner+epoch still holds an
// unexpired lease. A stale process cannot resurrect an expired lease.
func (s SQLStore) RenewRuntimeLease(ctx context.Context, lease RuntimeLease, ttl time.Duration) (RuntimeLease, error) {
	if err := validateRuntimeLeaseRequest(lease.InstanceID, lease.OwnerID, ttl); err != nil {
		return RuntimeLease{}, err
	}
	if lease.Epoch < 1 {
		return RuntimeLease{}, errors.New("runtime lease epoch must be positive")
	}
	var renewed RuntimeLease
	err := s.DB.QueryRowContext(ctx, `
		UPDATE world_instances
		SET runtime_lease_expires_at = now() + ($4 * interval '1 millisecond'),
			last_activity_at = now(), updated_at = now()
		WHERE id = $1 AND runtime_owner_id = $2 AND runtime_epoch = $3
		  AND runtime_lease_expires_at > now() AND status = 'running'
		RETURNING id::text, runtime_owner_id, runtime_epoch, runtime_lease_expires_at
	`, lease.InstanceID, strings.TrimSpace(lease.OwnerID), lease.Epoch, ttl.Milliseconds()).Scan(
		&renewed.InstanceID, &renewed.OwnerID, &renewed.Epoch, &renewed.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RuntimeLease{}, ErrRuntimeLeaseLost
	}
	if err != nil {
		return RuntimeLease{}, fmt.Errorf("renew runtime instance lease: %w", err)
	}
	return renewed, nil
}

// ReleaseRuntimeLease immediately fences the current owner by advancing the
// epoch before clearing the lease. A later owner therefore cannot share the
// previous owner's fencing token.
func (s SQLStore) ReleaseRuntimeLease(ctx context.Context, lease RuntimeLease) error {
	if !uuidPattern.MatchString(lease.InstanceID) || strings.TrimSpace(lease.OwnerID) == "" || lease.Epoch < 1 {
		return errors.New("invalid runtime lease")
	}
	result, err := s.DB.ExecContext(ctx, `
		UPDATE world_instances
		SET runtime_epoch = runtime_epoch + 1,
			runtime_owner_id = NULL,
			runtime_lease_expires_at = NULL,
			updated_at = now()
		WHERE id = $1 AND runtime_owner_id = $2 AND runtime_epoch = $3
	`, lease.InstanceID, strings.TrimSpace(lease.OwnerID), lease.Epoch)
	if err != nil {
		return fmt.Errorf("release runtime instance lease: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check released runtime instance lease: %w", err)
	}
	if count != 1 {
		return ErrRuntimeLeaseLost
	}
	return nil
}

// checkRuntimeLease locks the instance row and validates the fencing token.
// Call it inside the same transaction as every authoritative Runtime Worker
// write. The row lock serializes that write against lease takeover/release;
// checking in a separate transaction would leave a time-of-check/time-of-use
// race. User-authorized API mutations must not use this guard.
func checkRuntimeLease(ctx context.Context, tx *sql.Tx, lease RuntimeLease) error {
	if tx == nil || !uuidPattern.MatchString(lease.InstanceID) ||
		strings.TrimSpace(lease.OwnerID) == "" || lease.Epoch < 1 {
		return errors.New("invalid runtime lease")
	}
	var valid bool
	err := tx.QueryRowContext(ctx, `
		SELECT true
		FROM world_instances
		WHERE id = $1 AND runtime_owner_id = $2 AND runtime_epoch = $3
		  AND runtime_lease_expires_at > now() AND status = 'running'
		FOR UPDATE
	`, lease.InstanceID, strings.TrimSpace(lease.OwnerID), lease.Epoch).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRuntimeLeaseLost
	}
	if err != nil {
		return fmt.Errorf("validate and lock runtime ownership lease: %w", err)
	}
	if !valid {
		return ErrRuntimeLeaseLost
	}
	return nil
}
