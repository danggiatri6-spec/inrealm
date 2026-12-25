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

func TestSQLSkyboxBindingResolveRequiresWorldAndSceneAccess(t *testing.T) {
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
			fmt.Sprintf("skybox-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, memberID, strangerID := createUser("owner"), createUser("member"), createUser("stranger")
	worlds := SQLStore{DB:db}
	w, err := worlds.Create(ctx, ownerID, CreateInput{
		Slug:"skybox-"+time.Now().UTC().Format("20060102150405"), Name:"Skybox Test",
		Type:TypeResident, Visibility:VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	if _, err := worlds.AddMember(ctx, ownerID, w.ID, memberID, "resident"); err != nil { t.Fatalf("add world member: %v", err) }
	active := StateActive
	if _, err := worlds.Update(ctx, ownerID, w.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := worlds.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
		SceneID:"skybox-test", Version:"1", Name:"Skybox Test Scene",
		ManifestURL:"https://assets.example.test/skybox/manifest.json",
		ManifestSHA256:"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }

	store := SQLSkyboxStore{DB:db}
	position := SkyboxPosition{
		GridID:"agni", RegionID:"123e4567-e89b-42d3-a456-426614174001",
		RegionHandle:1099511627776, X:128, Y:128, Z:300,
	}
	input := PutSkyboxBindingInput{
		SkyboxID:"123e4567-e89b-42d3-a456-426614174002",
		ScenePackageID:pkg.ID, RoomKey:"tenant-home", GridID:position.GridID,
		RegionID:position.RegionID, RegionHandle:position.RegionHandle,
		MinX:120, MinY:120, MinZ:280, MaxX:136, MaxY:136, MaxZ:320,
	}
	if _, err := store.PutSkyboxBinding(ctx, ownerID, w.ID, input); err != nil { t.Fatalf("register skybox: %v", err) }
	resolved, err := store.ResolveSkyboxBinding(ctx, memberID, position)
	if err != nil { t.Fatalf("authorized family member should resolve skybox: %v", err) }
	if resolved.WorldID != w.ID || resolved.ScenePackageID != pkg.ID || resolved.RoomKey != "tenant-home" {
		t.Fatalf("resolved wrong target: %+v", resolved)
	}
	if _, err := store.ResolveSkyboxBinding(ctx, strangerID, position); !errors.Is(err, ErrSkyboxNotFound) {
		t.Fatalf("unrelated user must not discover private skybox: %v", err)
	}
	outside := position
	outside.Z = 500
	if _, err := store.ResolveSkyboxBinding(ctx, memberID, outside); !errors.Is(err, ErrSkyboxNotFound) {
		t.Fatalf("position outside registered 3D volume must not resolve: %v", err)
	}

	overlap := input
	overlap.SkyboxID = "123e4567-e89b-42d3-a456-426614174003"
	if _, err := store.PutSkyboxBinding(ctx, ownerID, w.ID, overlap); err != nil { t.Fatalf("register overlapping binding: %v", err) }
	if _, err := store.ResolveSkyboxBinding(ctx, memberID, position); !errors.Is(err, ErrSkyboxAmbiguous) {
		t.Fatalf("overlapping bindings must fail closed: %v", err)
	}
}
