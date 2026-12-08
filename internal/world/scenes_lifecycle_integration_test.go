package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreScenePackageLifecycle(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
			fmt.Sprintf("scene-lifecycle-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, strangerID := createUser("owner"), createUser("stranger")
	store := SQLStore{DB: db}
	world, err := store.Create(ctx, ownerID, CreateInput{
		Slug: "scene-lifecycle-" + suffix, Name: "Scene Lifecycle",
		Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	active := StateActive
	if _, err := store.Update(ctx, ownerID, world.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, ownerID, world.ID, PublishScenePackageInput{
		SceneID: "starter_garden", Version: "1.0.0", Name: "Starter Garden",
		ManifestURL: "https://assets.example.test/starter/manifest.json",
		ManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if err != nil {
		t.Fatalf("publish scene package: %v", err)
	}

	if err := store.SetScenePackageStatus(ctx, strangerID, world.ID, pkg.ID, "disabled"); err != ErrScenePackageForbidden {
		t.Fatalf("non-owner status change should be forbidden, got %v", err)
	}
	if err := store.SetScenePackageStatus(ctx, ownerID, world.ID, pkg.ID, "disabled"); err != nil {
		t.Fatalf("disable scene package: %v", err)
	}
	items, err := store.ListScenePackages(ctx, world.ID)
	if err != nil {
		t.Fatalf("list disabled package: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("disabled package leaked into catalog: got %d items", len(items))
	}

	if err := store.SetScenePackageStatus(ctx, ownerID, world.ID, pkg.ID, "published"); err != nil {
		t.Fatalf("republish scene package: %v", err)
	}
	items, err = store.ListScenePackages(ctx, world.ID)
	if err != nil {
		t.Fatalf("list republished package: %v", err)
	}
	if len(items) != 1 || items[0].ID != pkg.ID {
		t.Fatalf("republished package missing: %#v", items)
	}
	if err := store.SetScenePackageStatus(ctx, ownerID, world.ID, "323e4567-e89b-42d3-a456-426614174000", "disabled"); err != ErrNotFound {
		t.Fatalf("unknown package should return ErrNotFound, got %v", err)
	}
}


func TestSQLStorePublishesPreStagedPrivateOriginPackage(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var ownerID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
		"private-origin-"+suffix+"@example.test", "Private Origin Owner").Scan(&ownerID); err != nil { t.Fatalf("create owner: %v", err) }
	store := SQLStore{DB:db}
	world, err := store.Create(ctx, ownerID, CreateInput{Slug:"private-origin-"+suffix, Name:"Private Origin", Type:TypeResident, Visibility:VisibilityPublic})
	if err != nil { t.Fatalf("create world: %v", err) }
	var packageID string
	if err := db.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&packageID); err != nil { t.Fatalf("generate package ID: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, ownerID, world.ID, PublishScenePackageInput{
		PackageID:packageID, SceneID:"private_forest", Version:"1.0.0", Name:"Private Forest",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if err != nil { t.Fatalf("publish private-origin package: %v", err) }
	if pkg.ID != packageID || pkg.ManifestURL != "" { t.Fatalf("private-origin package metadata mismatch: %#v", pkg) }
}
