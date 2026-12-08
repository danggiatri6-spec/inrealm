package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreSceneEntitlementsAndSubscriptionStatus(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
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
		err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
			fmt.Sprintf("scene-entitlement-%s-%s@example.test", label, suffix), label).Scan(&id)
		if err != nil { t.Fatalf("create %s: %v", label, err) }
		return id
	}
	ownerID, residentID := createUser("owner"), createUser("resident")
	store := SQLStore{DB:db}
	world, err := store.Create(ctx, ownerID, CreateInput{
		Slug:"scene-entitlement-" + suffix, Name:"Entitlement Test",
		Type:TypeResident, Visibility:VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, ownerID, world.ID, UpdateInput{State:&active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, ownerID, world.ID, PublishScenePackageInput{
		SceneID:"paid_garden", Version:"1.0.0", Name:"Paid Garden", AccessPolicy:"entitlement",
		ManifestURL:"https://assets.example.test/paid/manifest.json",
		ManifestSHA256:"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }

	freePackage, err := store.PublishScenePackage(ctx, ownerID, world.ID, PublishScenePackageInput{
		SceneID:"starter_meadow", Version:"1.0.0", Name:"Starter Meadow",
		AccessPolicy:"world_access",
		ManifestURL:"https://assets.example.test/free/manifest.json",
		ManifestSHA256:"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	})
	if err != nil { t.Fatalf("publish world-access package: %v", err) }
	freeAccess, err := store.GetScenePackageAccess(ctx, residentID, world.ID, freePackage.ID)
	if err != nil || !freeAccess.Allowed || freeAccess.Reason != "world_access" {
		t.Fatalf("world-access package should not require a separate grant: %#v, %v", freeAccess, err)
	}

	ownerAccess, err := store.GetScenePackageAccess(ctx, ownerID, world.ID, pkg.ID)
	if err != nil || !ownerAccess.Allowed || ownerAccess.Reason != "world_owner" {
		t.Fatalf("owner should bypass entitlement: %#v, %v", ownerAccess, err)
	}
	residentAccess, err := store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || residentAccess.Allowed || residentAccess.Reason != "entitlement_required" {
		t.Fatalf("resident should initially require entitlement: %#v, %v", residentAccess, err)
	}

	expiry := time.Now().UTC().Add(24*time.Hour)
	grant, err := store.GrantScenePackageAccess(ctx, ownerID, world.ID, pkg.ID, residentID, &expiry)
	if err != nil { t.Fatalf("grant owner entitlement: %v", err) }
	grantNow := time.Now().UTC().Truncate(time.Second)
	grantClaims := SceneDownloadGrantClaims{
		Issuer:sceneGrantIssuer, Audience:sceneGrantAudience, Subject:residentID,
		WorldID:world.ID, PackageID:pkg.ID, SceneID:"paid_garden", Version:"1.0.0",
		ManifestSHA256:"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Scope:sceneGrantScope, TokenID:"integration-grant-token-0001",
		IssuedAt:grantNow.Unix(), ExpiresAt:grantNow.Add(10*time.Minute).Unix(),
	}
	if err := store.RecordSceneDownloadGrant(ctx, grantClaims); err != nil {
		t.Fatalf("record active scene download grant: %v", err)
	}
	grantActive, err := store.IsSceneDownloadGrantActive(ctx, grantClaims, grantNow.Add(time.Second))
	if err != nil || !grantActive {
		t.Fatalf("newly recorded grant should be active: active=%v err=%v", grantActive, err)
	}
	residentAccess, err = store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || !residentAccess.Allowed || residentAccess.Reason != "entitled" {
		t.Fatalf("owner grant should allow access: %#v, %v", residentAccess, err)
	}
	if err := store.RevokeScenePackageAccess(ctx, ownerID, world.ID, pkg.ID, residentID); err != nil {
		t.Fatalf("revoke owner entitlement: %v", err)
	}
	grantActive, err = store.IsSceneDownloadGrantActive(ctx, grantClaims, grantNow.Add(2*time.Second))
	if err != nil || grantActive {
		t.Fatalf("revoked entitlement must invalidate previously issued download grant: active=%v err=%v", grantActive, err)
	}
	residentAccess, err = store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || residentAccess.Allowed {
		t.Fatalf("revoked grant must not allow access: %#v, %v", residentAccess, err)
	}

	if err := store.SetWorldPlanScenePackages(ctx, ownerID, world.ID, "resident_plus", []string{pkg.ID}); err != nil {
		t.Fatalf("configure subscription plan mapping: %v", err)
	}

	periodStart, periodEnd := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(48*time.Hour)
	subscriptionInput := WorldSubscriptionInput{
		UserID: residentID, WorldID: world.ID, Provider: "test-provider",
		ProviderSubscriptionID: "sub-" + suffix, PlanCode: "resident_plus",
		Status: "active", CurrentPeriodStart: periodStart, CurrentPeriodEnd: periodEnd,
	}
	subscription, err := store.UpsertWorldSubscription(ctx, subscriptionInput)
	if err != nil { t.Fatalf("upsert active subscription: %v", err) }
	if err := store.GrantSubscriptionScenePackage(ctx, subscription.ID, pkg.ID); err != nil {
		t.Fatalf("grant subscription entitlement: %v", err)
	}
	residentAccess, err = store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || !residentAccess.Allowed || residentAccess.ExpiresAt == nil {
		t.Fatalf("active subscription should grant access until period end: %#v, %v", residentAccess, err)
	}

	// Simulate a stale grant surviving a concurrent mapping change. Access
	// evaluation must independently enforce the current server-side mapping.
	if err := store.SetWorldPlanScenePackages(ctx, ownerID, world.ID, "resident_plus", []string{}); err != nil {
		t.Fatalf("remove package from plan mapping: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE world_scene_entitlements
		SET revoked_at = NULL
		WHERE subscription_id = $1 AND scene_package_id = $2 AND source_type = 'subscription'
	`, subscription.ID, pkg.ID); err != nil {
		t.Fatalf("simulate stale subscription grant: %v", err)
	}
	residentAccess, err = store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || residentAccess.Allowed {
		t.Fatalf("subscription grant outside current plan mapping must be denied: %#v, %v", residentAccess, err)
	}
	if err := store.SetWorldPlanScenePackages(ctx, ownerID, world.ID, "resident_plus", []string{pkg.ID}); err != nil {
		t.Fatalf("restore package to plan mapping: %v", err)
	}

	subscriptionInput.Status = "canceled"
	if _, err := store.UpsertWorldSubscription(ctx, subscriptionInput); err != nil {
		t.Fatalf("cancel subscription through trusted store: %v", err)
	}
	residentAccess, err = store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID)
	if err != nil || residentAccess.Allowed {
		t.Fatalf("canceled subscription must revoke access: %#v, %v", residentAccess, err)
	}
	conflictingInput := subscriptionInput
	conflictingInput.UserID = ownerID
	if _, err := store.UpsertWorldSubscription(ctx, conflictingInput); err != ErrSubscriptionIdentityConflict {
		t.Fatalf("provider subscription reassignment must be rejected, got %v", err)
	}
	if err := store.SetScenePackageStatus(ctx, ownerID, world.ID, pkg.ID, "disabled"); err != nil {
		t.Fatalf("disable package: %v", err)
	}
	if _, err := store.GetScenePackageAccess(ctx, residentID, world.ID, pkg.ID); err != ErrNotFound {
		t.Fatalf("disabled package must be unavailable, got %v (grant id %s)", err, grant.ID)
	}
}
