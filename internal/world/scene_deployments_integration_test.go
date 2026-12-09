package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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
	slugSuffix := time.Now().UTC().Format("20060102150405")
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


func TestSQLSceneDeploymentRuntimeSeparatesVisitorAccessFromPurchaseEntitlement(t *testing.T) {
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
			fmt.Sprintf("deployment-runtime-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	sellerID, buyerID, visitorID := createUser("seller"), createUser("buyer"), createUser("visitor")
	store := SQLStore{DB: db}
	source, err := store.Create(ctx, sellerID, CreateInput{
		Slug: "deploy-source-" + slugSuffix, Name: "Creator Source", Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create source world: %v", err) }
	target, err := store.Create(ctx, buyerID, CreateInput{
		Slug: "deploy-target-" + slugSuffix, Name: "Public Customer World", Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil { t.Fatalf("create target world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, sellerID, source.ID, UpdateInput{State: &active}); err != nil { t.Fatal(err) }
	if _, err := store.Update(ctx, buyerID, target.ID, UpdateInput{State: &active}); err != nil { t.Fatal(err) }
	pkg, err := store.PublishScenePackage(ctx, sellerID, source.ID, PublishScenePackageInput{
		SceneID: "deployment-runtime", Version: "1.0", Name: "Deployment Runtime",
		AccessPolicy: "entitlement", ManifestSHA256: strings.Repeat("d", 64),
	})
	if err != nil { t.Fatalf("publish package: %v", err) }
	if _, err := store.GrantScenePackageAccess(ctx, sellerID, source.ID, pkg.ID, buyerID, nil); err != nil {
		t.Fatalf("grant buyer license: %v", err)
	}
	deployment, err := (SQLSceneDeploymentStore{DB: db}).CreateSceneDeployment(ctx, buyerID, CreateSceneDeploymentInput{
		TargetWorldID: target.ID, SourcePackageID: pkg.ID, Name: "Public Deployment",
		SkyboxID: "623e4567-e89b-42d3-a456-426614174111", GridID: "agni",
		RegionID: "623e4567-e89b-42d3-a456-426614174112", RegionHandle: 1234,
		MinX: 10, MinY: 10, MinZ: 0, MaxX: 30, MaxY: 30, MaxZ: 200,
	})
	if err != nil { t.Fatalf("create deployment: %v", err) }

	if access, err := store.GetScenePackageAccess(ctx, visitorID, source.ID, pkg.ID); err != nil || access.Allowed {
		t.Fatalf("visitor must not receive a purchase entitlement: access=%+v err=%v", access, err)
	}
	runtime, entered, err := store.EnterSceneDeployment(ctx, visitorID, deployment.ID, SceneDeploymentEnterInput{ClientBuild: "test", ProtocolVersion: 1})
	if err != nil { t.Fatalf("visitor should enter public target deployment: %v", err) }
	if entered.TargetWorldID != target.ID || entered.SourceWorldID != source.ID || runtime.WorldInstanceID == "" {
		t.Fatalf("runtime must separate target tenancy from source content: deployment=%+v runtime=%+v", entered, runtime)
	}
	var instanceWorldID, instancePackageID, instanceDeploymentID string
	if err := db.QueryRowContext(ctx, "SELECT world_id::text, scene_package_id::text, deployment_id::text FROM world_instances WHERE id=$1", runtime.WorldInstanceID).
		Scan(&instanceWorldID, &instancePackageID, &instanceDeploymentID); err != nil {
		t.Fatalf("load deployment runtime instance: %v", err)
	}
	if instanceWorldID != target.ID || instancePackageID != pkg.ID || instanceDeploymentID != deployment.ID {
		t.Fatalf("runtime instance binding mismatch: world=%s package=%s deployment=%s", instanceWorldID, instancePackageID, instanceDeploymentID)
	}

	now := time.Now().UTC().Truncate(time.Second)
	claims, info, err := store.sceneDeploymentGrantClaims(ctx, visitorID, deployment.ID, now, now.Add(sceneGrantTTL), "deployment-test-token-123456")
	if err != nil { t.Fatalf("visitor should receive deployment-scoped grant without purchase entitlement: %v", err) }
	if claims.TargetWorldID != target.ID || claims.WorldID != source.ID || claims.PackageID != pkg.ID || info.ID != pkg.ID {
		t.Fatalf("visitor grant scope mismatch: claims=%+v info=%+v", claims, info)
	}
	if err := store.RecordSceneDownloadGrant(ctx, claims); err != nil { t.Fatalf("record visitor grant: %v", err) }
	activeGrant, err := store.IsSceneDownloadGrantActive(ctx, claims, now.Add(time.Second))
	if err != nil || !activeGrant { t.Fatalf("visitor grant should be active: active=%v err=%v", activeGrant, err) }

	if err := store.RevokeScenePackageAccess(ctx, sellerID, source.ID, pkg.ID, buyerID); err != nil {
		t.Fatalf("revoke deployment owner's package license: %v", err)
	}
	activeGrant, err = store.IsSceneDownloadGrantActive(ctx, claims, now.Add(2*time.Second))
	if err != nil { t.Fatalf("recheck revoked deployment grant: %v", err) }
	if activeGrant { t.Fatal("deployment visitor grant must stop working when the deployment owner's package license is revoked") }
}
