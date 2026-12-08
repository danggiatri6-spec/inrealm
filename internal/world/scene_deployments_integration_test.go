package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func stringPointer(value string) *string { return &value }

func TestSQLCustomerSceneDeploymentUsesBuyerWorldAndSourcePackageLicense(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("scene-deploy-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	sellerID, buyerID, strangerID := createUser("seller"), createUser("buyer"), createUser("stranger")
	worlds := SQLStore{DB: db}
	sourceWorld, err := worlds.Create(ctx, sellerID, CreateInput{
		Slug: "scene-source-" + time.Now().UTC().Format("20060102150405"), Name: "Creator Source",
		Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create source world: %v", err) }
	targetWorld, err := worlds.Create(ctx, buyerID, CreateInput{
		Slug: "scene-target-" + time.Now().UTC().Format("20060102150405"), Name: "Buyer's Space",
		Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create target world: %v", err) }
	active := StateActive
	if _, err := worlds.Update(ctx, sellerID, sourceWorld.ID, UpdateInput{State: &active}); err != nil { t.Fatalf("activate source world: %v", err) }
	if _, err := worlds.Update(ctx, buyerID, targetWorld.ID, UpdateInput{State: &active}); err != nil { t.Fatalf("activate target world: %v", err) }
	pkg, err := worlds.PublishScenePackage(ctx, sellerID, sourceWorld.ID, PublishScenePackageInput{
		SceneID: "purchased-forest", Version: "1", Name: "Purchased Forest",
		AccessPolicy: "entitlement",
		ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	if err != nil { t.Fatalf("publish source package: %v", err) }
	if _, err := worlds.GrantScenePackageAccess(ctx, sellerID, sourceWorld.ID, pkg.ID, buyerID, nil); err != nil {
		t.Fatalf("grant buyer's purchase entitlement: %v", err)
	}

	store := SQLSceneDeploymentStore{DB: db}
	input := CreateSceneDeploymentInput{
		TargetWorldID: targetWorld.ID, SourcePackageID: pkg.ID, Name: "My Forest",
		SkyboxID: "123e4567-e89b-42d3-a456-426614174111",
		GridID: "agni", RegionID: "123e4567-e89b-42d3-a456-426614174112",
		RegionHandle: 1099511627776, MinX: 40, MinY: 50, MinZ: 100,
		MaxX: 56, MaxY: 66, MaxZ: 140,
	}
	deployment, err := store.CreateSceneDeployment(ctx, buyerID, input)
	if err != nil { t.Fatalf("create customer deployment: %v", err) }
	if deployment.TargetWorldID != targetWorld.ID || deployment.SourceWorldID != sourceWorld.ID ||
		deployment.SourcePackageID != pkg.ID || deployment.OwnerUserID != buyerID {
		t.Fatalf("deployment must keep buyer tenancy separate from creator package: %+v", deployment)
	}
	if deployment.RoomKey == "" || deployment.RoomKey == "main" {
		t.Fatalf("deployment must receive an isolated runtime room key: %q", deployment.RoomKey)
	}
	items, err := store.ListMySceneDeployments(ctx, buyerID)
	if err != nil || len(items) != 1 || items[0].ID != deployment.ID {
		t.Fatalf("buyer deployment list mismatch: items=%+v err=%v", items, err)
	}
	position := SceneDeploymentPosition{
		GridID: input.GridID, RegionID: input.RegionID, RegionHandle: input.RegionHandle,
		X: 48, Y: 58, Z: 120,
	}
	resolved, err := store.ResolveSceneDeployment(ctx, buyerID, position)
	if err != nil || resolved.ID != deployment.ID || resolved.TargetWorldID != targetWorld.ID {
		t.Fatalf("buyer should resolve their own deployment: result=%+v err=%v", resolved, err)
	}
	if _, err := store.ResolveSceneDeployment(ctx, strangerID, position); !errors.Is(err, ErrSceneDeploymentNotFound) {
		t.Fatalf("private target world must not be visible to stranger: %v", err)
	}
	if _, err := store.CreateSceneDeployment(ctx, buyerID, input); !errors.Is(err, ErrSceneDeploymentConflict) {
		t.Fatalf("same SL skybox must not be registered twice: %v", err)
	}

	minX, maxX := 60.0, 76.0
	updated, err := store.UpdateSceneDeployment(ctx, buyerID, deployment.ID, UpdateSceneDeploymentInput{
		ExpectedRevision: deployment.Revision, MinX: &minX, MaxX: &maxX,
	})
	if err != nil || updated.Revision != deployment.Revision+1 || updated.MinX != minX {
		t.Fatalf("buyer should update deployment location with revision control: result=%+v err=%v", updated, err)
	}
	if _, err := store.UpdateSceneDeployment(ctx, buyerID, deployment.ID, UpdateSceneDeploymentInput{
		ExpectedRevision: deployment.Revision, Name: stringPointer("stale update"),
	}); !errors.Is(err, ErrSceneDeploymentStale) {
		t.Fatalf("stale deployment update must fail: %v", err)
	}
	if _, err := store.ResolveSceneDeployment(ctx, buyerID, position); !errors.Is(err, ErrSceneDeploymentNotFound) {
		t.Fatalf("old SL position must stop resolving after move: %v", err)
	}
	position.X = 68
	if resolved, err := store.ResolveSceneDeployment(ctx, buyerID, position); err != nil || resolved.ID != deployment.ID {
		t.Fatalf("updated SL position must resolve: result=%+v err=%v", resolved, err)
	}
	if err := store.DeleteSceneDeployment(ctx, strangerID, deployment.ID); !errors.Is(err, ErrSceneDeploymentNotFound) {
		t.Fatalf("stranger must not delete buyer deployment: %v", err)
	}
	if err := store.DeleteSceneDeployment(ctx, buyerID, deployment.ID); err != nil {
		t.Fatalf("buyer should delete own deployment: %v", err)
	}
	if _, err := store.ResolveSceneDeployment(ctx, buyerID, position); !errors.Is(err, ErrSceneDeploymentNotFound) {
		t.Fatalf("deleted deployment must no longer resolve: %v", err)
	}
}
