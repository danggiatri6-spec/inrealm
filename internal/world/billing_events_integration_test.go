package world

import (
    "context"
    "fmt"
    "os"
    "testing"
    "time"

    "github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestApplyVerifiedBillingEventsIsIdempotentOrderedAndAtomic(t *testing.T) {
    dsn := os.Getenv("DATABASE_URL")
    if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()
    db, err := platform.OpenDatabase(ctx, dsn)
    if err != nil { t.Fatalf("open test database: %v", err) }
    defer db.Close()
    if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

    suffix := time.Now().UTC().Format("20060102150405.000000000")
    createUser := func(label string) string {
        t.Helper()
        var id string
        if err := db.QueryRowContext(ctx,
            "INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
            fmt.Sprintf("billing-event-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
            t.Fatalf("create %s: %v", label, err)
        }
        return id
    }
    ownerID, subscriberID := createUser("owner"), createUser("subscriber")
    store := SQLStore{DB: db}
    w, err := store.Create(ctx, ownerID, CreateInput{
        Slug: "billing-event-" + suffix, Name: "Billing Event Test",
        Type: TypeResident, Visibility: VisibilityPublic,
    })
    if err != nil { t.Fatalf("create world: %v", err) }
    active := StateActive
    if _, err := store.Update(ctx, ownerID, w.ID, UpdateInput{State: &active}); err != nil {
        t.Fatalf("activate world: %v", err)
    }
    pkg, err := store.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
        SceneID: "billing_garden", Version: "1.0.0", Name: "Billing Garden",
        AccessPolicy: "entitlement",
        ManifestURL: "https://assets.example.test/billing/manifest.json",
        ManifestSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
    })
    if err != nil { t.Fatalf("publish package: %v", err) }
    if err := store.SetWorldPlanScenePackages(ctx, ownerID, w.ID, "resident_plus", []string{pkg.ID}); err != nil {
        t.Fatalf("configure plan mapping: %v", err)
    }

    now := time.Now().UTC()
    subscription := WorldSubscriptionInput{
        UserID: subscriberID, WorldID: w.ID, ProviderSubscriptionID: "billing-sub-" + suffix,
        PlanCode: "resident_plus", Status: "active",
        CurrentPeriodStart: now.Add(-time.Hour), CurrentPeriodEnd: now.Add(30*24*time.Hour),
    }
    rawActive := []byte(`{"id":"evt_active","type":"subscription.updated","status":"active"}`)
    activeEvent := VerifiedSubscriptionEvent{
        Provider: "test-provider", EventID: "evt_active_" + suffix,
        EventType: "subscription.updated", PayloadSHA256: PayloadDigest(rawActive),
        EventCreatedAt: now, Subscription: subscription,
    }
    applied, err := store.ApplyVerifiedSubscriptionEvent(ctx, activeEvent)
    if err != nil || applied.Subscription.ID == "" || applied.Duplicate || applied.Stale {
        t.Fatalf("active event should apply once: %#v, %v", applied, err)
    }
    access, err := store.GetScenePackageAccess(ctx, subscriberID, w.ID, pkg.ID)
    if err != nil || !access.Allowed { t.Fatalf("active event should grant access: %#v, %v", access, err) }

    duplicate, err := store.ApplyVerifiedSubscriptionEvent(ctx, activeEvent)
    if err != nil || !duplicate.Duplicate { t.Fatalf("same event should be idempotent: %#v, %v", duplicate, err) }
    reused := activeEvent
    reused.PayloadSHA256 = PayloadDigest([]byte("different payload"))
    if _, err := store.ApplyVerifiedSubscriptionEvent(ctx, reused); err != ErrBillingEventConflict {
        t.Fatalf("same event ID with a different payload must conflict, got %v", err)
    }

    canceled := subscription
    canceled.Status = "canceled"
    canceledEvent := VerifiedSubscriptionEvent{
        Provider: "test-provider", EventID: "evt_canceled_" + suffix,
        EventType: "subscription.canceled",
        PayloadSHA256: PayloadDigest([]byte("canceled event")),
        EventCreatedAt: now.Add(2*time.Minute), Subscription: canceled,
    }
    if _, err := store.ApplyVerifiedSubscriptionEvent(ctx, canceledEvent); err != nil {
        t.Fatalf("apply cancellation: %v", err)
    }
    access, err = store.GetScenePackageAccess(ctx, subscriberID, w.ID, pkg.ID)
    if err != nil || access.Allowed { t.Fatalf("cancellation must revoke access: %#v, %v", access, err) }

    // Providers may timestamp distinct events at the same second. Treat an
    // equal timestamp as ambiguous and fail closed rather than allowing a
    // later-delivered active event to undo cancellation.
    sameTimeActive := activeEvent
    sameTimeActive.EventID = "evt_same_time_active_" + suffix
    sameTimeActive.PayloadSHA256 = PayloadDigest([]byte("same-time active event"))
    sameTimeActive.EventCreatedAt = canceledEvent.EventCreatedAt
    sameTimeResult, err := store.ApplyVerifiedSubscriptionEvent(ctx, sameTimeActive)
    if err != nil || !sameTimeResult.Stale {
        t.Fatalf("same-time event must not override cancellation: %#v, %v", sameTimeResult, err)
    }
    access, err = store.GetScenePackageAccess(ctx, subscriberID, w.ID, pkg.ID)
    if err != nil || access.Allowed {
        t.Fatalf("same-time active event must not restore canceled access: %#v, %v", access, err)
    }

    stale := activeEvent
    stale.EventID = "evt_old_active_" + suffix
    stale.EventType = "subscription.updated"
    stale.PayloadSHA256 = PayloadDigest([]byte("older active event"))
    stale.EventCreatedAt = now.Add(time.Minute)
    result, err := store.ApplyVerifiedSubscriptionEvent(ctx, stale)
    if err != nil || !result.Stale {
        t.Fatalf("older event must be recorded but ignored: %#v, %v", result, err)
    }
    access, err = store.GetScenePackageAccess(ctx, subscriberID, w.ID, pkg.ID)
    if err != nil || access.Allowed {
        t.Fatalf("stale active event must not restore canceled access: %#v, %v", access, err)
    }
}

func TestVerifiedBillingEventRejectsInvalidInputBeforeDatabaseAccess(t *testing.T) {
    store := SQLStore{}
    _, err := store.ApplyVerifiedSubscriptionEvent(context.Background(), VerifiedSubscriptionEvent{})
    if err == nil { t.Fatal("expected invalid event to be rejected before database access") }
}
