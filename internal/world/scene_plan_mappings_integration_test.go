package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStorePlanMappingGrantsAndRevokesSubscriptionPackages(t *testing.T) {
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
			"INSERT INTO users(email, display_name) VALUES ($1, 'plan mapping test') RETURNING id::text",
			fmt.Sprintf("plan-mapping-%s-%s@example.test", label, suffix)).Scan(&id); err != nil {
			t.Fatalf("create user: %v", err)
		}
		return id
	}
	ownerID, userID := createUser("owner"), createUser("subscriber")
	store := SQLStore{DB: db}
	w, err := store.Create(ctx, ownerID, CreateInput{
		Slug: "plan-mapping-" + suffix, Name: "Plan Mapping",
		Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, ownerID, w.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID: "plan_garden", Version: "1.0.0", Name: "Plan Garden",
		AccessPolicy: "entitlement",
		ManifestURL: "https://assets.example.test/plan/manifest.json",
		ManifestSHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if err != nil { t.Fatalf("publish package: %v", err) }

	if err := store.SetWorldPlanScenePackages(ctx, ownerID, w.ID, "resident_plus", []string{pkg.ID}); err != nil {
		t.Fatalf("configure plan mapping: %v", err)
	}
	start, end := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(24*time.Hour)
	sub, err := store.UpsertWorldSubscription(ctx, WorldSubscriptionInput{
		UserID: userID, WorldID: w.ID, Provider: "test-provider",
		ProviderSubscriptionID: "mapped-" + suffix, PlanCode: "resident_plus",
		Status: "active", CurrentPeriodStart: start, CurrentPeriodEnd: end,
	})
	if err != nil { t.Fatalf("upsert subscription: %v", err) }
	if err := store.GrantMappedSubscriptionScenePackages(ctx, sub.ID); err != nil {
		t.Fatalf("grant mapped packages: %v", err)
	}
	access, err := store.GetScenePackageAccess(ctx, userID, w.ID, pkg.ID)
	if err != nil || !access.Allowed || access.Reason != "entitled" {
		t.Fatalf("mapped package should be accessible: %#v, %v", access, err)
	}

	if err := store.SetWorldPlanScenePackages(ctx, ownerID, w.ID, "resident_plus", nil); err != nil {
		t.Fatalf("remove plan mapping: %v", err)
	}
	access, err = store.GetScenePackageAccess(ctx, userID, w.ID, pkg.ID)
	if err != nil || access.Allowed {
		t.Fatalf("removed mapping must revoke existing subscription grant: %#v, %v", access, err)
	}
}

func TestSetWorldPlanScenePackagesRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct{name, plan string; ids []string}{
		{"invalid plan", "Resident Plus", nil},
		{"invalid package ID", "resident_plus", []string{"not-a-uuid"}},
		{"duplicate package", "resident_plus", []string{
			"323e4567-e89b-42d3-a456-426614174000",
			"323e4567-e89b-42d3-a456-426614174000",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Validation runs before any database access.
			store := SQLStore{}
			err := store.SetWorldPlanScenePackages(context.Background(),
				"123e4567-e89b-42d3-a456-426614174000",
				"223e4567-e89b-42d3-a456-426614174000", tc.plan, tc.ids)
			if err == nil { t.Fatal("expected invalid mapping input") }
		})
	}
}


func TestSceneEntitlementWorldLockSerializesTransactions(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)

	worldID := "lock-test-world-" + time.Now().UTC().Format("20060102150405.000000000")
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin lock holder: %v", err)
	}
	defer holder.Rollback()
	if err := lockSceneEntitlementWorld(ctx, holder, worldID); err != nil {
		t.Fatalf("holder acquire world lock: %v", err)
	}

	started := make(chan struct{})
	acquired := make(chan error, 1)
	go func() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			acquired <- fmt.Errorf("begin waiter transaction: %w", err)
			return
		}
		defer tx.Rollback()
		close(started)
		if err := lockSceneEntitlementWorld(ctx, tx, worldID); err != nil {
			acquired <- err
			return
		}
		acquired <- tx.Commit()
	}()

	<-started
	select {
	case err := <-acquired:
		t.Fatalf("second transaction acquired the same world lock before holder committed: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := holder.Commit(); err != nil {
		t.Fatalf("commit lock holder: %v", err)
	}
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("waiting transaction should acquire after holder commits: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("waiting transaction did not acquire lock after holder committed")
	}
}
