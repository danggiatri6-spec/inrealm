package world

import (
    "context"
    "crypto/sha256"
    "database/sql"
    "errors"
    "fmt"
    "regexp"
    "strings"
    "time"
)

var (
    ErrBillingEventConflict = errors.New("billing provider event ID was reused with a different payload")
    ErrBillingEventInvalid = errors.New("invalid verified billing event")
)

var billingEventIDPattern = regexp.MustCompile(`^[A-Za-z0-9_:.\-]{1,200}$`)

// VerifiedSubscriptionEvent is an internal trusted-boundary input. Callers must
// verify the provider signature, timestamp/replay window and provider account
// binding before constructing this value. Never populate it from client input.
type VerifiedSubscriptionEvent struct {
    Provider string
    EventID string
    EventType string
    PayloadSHA256 string
    EventCreatedAt time.Time
    Subscription WorldSubscriptionInput
}

type BillingEventResult struct {
    Subscription WorldSubscription
    Duplicate bool
    Stale bool
}

// ApplyVerifiedSubscriptionEvent records an already provider-verified event,
// applies subscription state and reconciles all mapped grants in one transaction.
// Event IDs are idempotent; a reused ID with another payload is rejected.
// Provider event timestamps prevent older deliveries from overwriting newer state.
func (s SQLStore) ApplyVerifiedSubscriptionEvent(ctx context.Context, in VerifiedSubscriptionEvent) (BillingEventResult, error) {
    in.Provider = strings.TrimSpace(in.Provider)
    in.EventID = strings.TrimSpace(in.EventID)
    in.EventType = strings.TrimSpace(in.EventType)
    in.PayloadSHA256 = strings.TrimSpace(strings.ToLower(in.PayloadSHA256))
    // PostgreSQL TIMESTAMPTZ stores microsecond precision. Normalize before both
    // persistence and in-memory stale-event comparisons so an equal event time
    // cannot appear older after a database round trip.
    if !in.EventCreatedAt.IsZero() {
        in.EventCreatedAt = in.EventCreatedAt.UTC().Truncate(time.Microsecond)
    }
    in.Subscription.Provider = in.Provider
    in.Subscription.ProviderSubscriptionID = strings.TrimSpace(in.Subscription.ProviderSubscriptionID)
    in.Subscription.PlanCode = strings.TrimSpace(in.Subscription.PlanCode)

    if in.Provider == "" || len(in.Provider) > 40 ||
        !billingEventIDPattern.MatchString(in.EventID) ||
        in.EventType == "" || len(in.EventType) > 120 ||
        !sha256Pattern.MatchString(in.PayloadSHA256) ||
        in.EventCreatedAt.IsZero() {
        return BillingEventResult{}, fmt.Errorf("%w: provider, event identity, type, SHA-256 and event timestamp are required", ErrBillingEventInvalid)
    }
    sub := in.Subscription
    if sub.UserID == "" || sub.WorldID == "" || sub.ProviderSubscriptionID == "" ||
        len(sub.ProviderSubscriptionID) > 200 ||
        !sceneIDPattern.MatchString(sub.PlanCode) || len(sub.PlanCode) > 64 ||
        !validBillingSubscriptionStatus(sub.Status) ||
        !sub.CurrentPeriodEnd.After(sub.CurrentPeriodStart) {
        return BillingEventResult{}, fmt.Errorf("%w: invalid subscription identity, plan, status or billing period", ErrBillingEventInvalid)
    }

    tx, err := s.DB.BeginTx(ctx, nil)
    if err != nil { return BillingEventResult{}, fmt.Errorf("begin billing event transaction: %w", err) }
    defer tx.Rollback()

    // Serialize billing-driven grants with owner mapping changes for this world.
    if err := lockSceneEntitlementWorld(ctx, tx, sub.WorldID); err != nil {
        return BillingEventResult{}, err
    }

    var eventRowID string
    err = tx.QueryRowContext(ctx, `
        INSERT INTO world_billing_events(provider, provider_event_id, event_type, payload_sha256, provider_created_at)
        VALUES ($1,$2,$3,$4,$5)
        ON CONFLICT (provider, provider_event_id) DO NOTHING
        RETURNING id::text
    `, in.Provider, in.EventID, in.EventType, in.PayloadSHA256, in.EventCreatedAt).Scan(&eventRowID)
    if errors.Is(err, sql.ErrNoRows) {
        var priorHash string
        if readErr := tx.QueryRowContext(ctx,
            "SELECT payload_sha256 FROM world_billing_events WHERE provider=$1 AND provider_event_id=$2",
            in.Provider, in.EventID).Scan(&priorHash); readErr != nil {
            return BillingEventResult{}, fmt.Errorf("read duplicate billing event: %w", readErr)
        }
        if priorHash != in.PayloadSHA256 { return BillingEventResult{}, ErrBillingEventConflict }
        return BillingEventResult{Duplicate:true}, nil
    }
    if err != nil { return BillingEventResult{}, fmt.Errorf("record billing event: %w", err) }

    var item WorldSubscription
    err = tx.QueryRowContext(ctx, `
        INSERT INTO world_subscriptions
            (user_id, world_id, provider, provider_subscription_id, plan_code, status,
             current_period_start, current_period_end, cancel_at_period_end, last_provider_event_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
        ON CONFLICT (provider, provider_subscription_id) DO UPDATE SET
            plan_code=EXCLUDED.plan_code, status=EXCLUDED.status,
            current_period_start=EXCLUDED.current_period_start,
            current_period_end=EXCLUDED.current_period_end,
            cancel_at_period_end=EXCLUDED.cancel_at_period_end,
            last_provider_event_at=EXCLUDED.last_provider_event_at, updated_at=now()
        WHERE world_subscriptions.user_id=EXCLUDED.user_id
          AND world_subscriptions.world_id=EXCLUDED.world_id
          AND (world_subscriptions.last_provider_event_at IS NULL
               OR world_subscriptions.last_provider_event_at < EXCLUDED.last_provider_event_at)
        RETURNING id::text, user_id::text, world_id::text, provider,
                  provider_subscription_id, plan_code, status, current_period_start,
                  current_period_end, cancel_at_period_end
    `, sub.UserID, sub.WorldID, in.Provider, sub.ProviderSubscriptionID, sub.PlanCode,
        sub.Status, sub.CurrentPeriodStart, sub.CurrentPeriodEnd, sub.CancelAtPeriodEnd,
        in.EventCreatedAt).Scan(
        &item.ID, &item.UserID, &item.WorldID, &item.Provider, &item.ProviderSubscriptionID,
        &item.PlanCode, &item.Status, &item.CurrentPeriodStart, &item.CurrentPeriodEnd, &item.CancelAtPeriodEnd)

    if errors.Is(err, sql.ErrNoRows) {
        var existingUser, existingWorld string
        var lastEvent sql.NullTime
        readErr := tx.QueryRowContext(ctx, `
            SELECT id::text, user_id::text, world_id::text, last_provider_event_at,
                   plan_code, status, current_period_start, current_period_end,
                   cancel_at_period_end
            FROM world_subscriptions WHERE provider=$1 AND provider_subscription_id=$2
        `, in.Provider, sub.ProviderSubscriptionID).Scan(
            &item.ID, &existingUser, &existingWorld, &lastEvent, &item.PlanCode,
            &item.Status, &item.CurrentPeriodStart, &item.CurrentPeriodEnd, &item.CancelAtPeriodEnd)
        if errors.Is(readErr, sql.ErrNoRows) {
            return BillingEventResult{}, fmt.Errorf("%w: subscription upsert returned no row", ErrSubscriptionIdentityConflict)
        }
        if readErr != nil { return BillingEventResult{}, fmt.Errorf("inspect subscription event ordering: %w", readErr) }
        if existingUser != sub.UserID || existingWorld != sub.WorldID {
            return BillingEventResult{}, ErrSubscriptionIdentityConflict
        }
        if lastEvent.Valid && !lastEvent.Time.Before(in.EventCreatedAt) {
            if err := tx.Commit(); err != nil { return BillingEventResult{}, fmt.Errorf("commit stale billing event: %w", err) }
            item.UserID, item.WorldID, item.Provider = existingUser, existingWorld, in.Provider
            item.ProviderSubscriptionID = sub.ProviderSubscriptionID
            return BillingEventResult{Subscription:item, Stale:true}, nil
        }
        return BillingEventResult{}, fmt.Errorf("subscription update returned no row without a newer event")
    }
    if err != nil { return BillingEventResult{}, fmt.Errorf("upsert subscription from verified event: %w", err) }

    if sub.Status == "active" || sub.Status == "trialing" {
        if _, err := tx.ExecContext(ctx, `
            INSERT INTO world_scene_entitlements
                (user_id, scene_package_id, source_type, source_reference, subscription_id, starts_at, expires_at)
            SELECT sub.user_id, m.scene_package_id, 'subscription', sub.id::text, sub.id,
                   sub.current_period_start, NULL
            FROM world_subscriptions sub
            JOIN world_plan_scene_packages m ON m.world_id=sub.world_id AND m.plan_code=sub.plan_code
            JOIN world_scene_packages p ON p.id=m.scene_package_id AND p.status='published'
            JOIN worlds w ON w.id=sub.world_id AND w.lifecycle_state='active'
            WHERE sub.id=$1 AND sub.current_period_start <= now() AND sub.current_period_end > now()
            ON CONFLICT (user_id, scene_package_id, source_type, source_reference)
            DO UPDATE SET subscription_id=EXCLUDED.subscription_id,
                          starts_at=EXCLUDED.starts_at, expires_at=NULL, revoked_at=NULL
        `, item.ID); err != nil {
            return BillingEventResult{}, fmt.Errorf("grant subscription mapped packages: %w", err)
        }
        if _, err := tx.ExecContext(ctx, `
            UPDATE world_scene_entitlements e SET revoked_at=now()
            WHERE e.subscription_id=$1 AND e.source_type='subscription' AND e.revoked_at IS NULL
              AND NOT EXISTS (
                  SELECT 1 FROM world_plan_scene_packages m
                  WHERE m.world_id=$2 AND m.plan_code=$3 AND m.scene_package_id=e.scene_package_id
              )
        `, item.ID, sub.WorldID, sub.PlanCode); err != nil {
            return BillingEventResult{}, fmt.Errorf("revoke stale subscription package grants: %w", err)
        }
    } else {
        if _, err := tx.ExecContext(ctx, `
            UPDATE world_scene_entitlements SET revoked_at=now()
            WHERE subscription_id=$1 AND source_type='subscription' AND revoked_at IS NULL
        `, item.ID); err != nil {
            return BillingEventResult{}, fmt.Errorf("revoke inactive subscription grants: %w", err)
        }
    }

    if err := tx.Commit(); err != nil { return BillingEventResult{}, fmt.Errorf("commit verified billing event: %w", err) }
    return BillingEventResult{Subscription:item}, nil
}

func validBillingSubscriptionStatus(status string) bool {
    switch status {
    case "trialing", "active", "past_due", "canceled", "expired":
        return true
    default:
        return false
    }
}

// PayloadDigest returns the lowercase SHA-256 digest of the exact raw webhook
// body. Provider adapters should hash the bytes they verified, not reserialized JSON.
func PayloadDigest(raw []byte) string {
    sum := sha256.Sum256(raw)
    return fmt.Sprintf("%x", sum[:])
}
