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

func TestSQLParcelPanoramaBindingRequiresWorldAndPackageAccess(t *testing.T) {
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
            fmt.Sprintf("parcel-panorama-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
            t.Fatalf("create %s: %v", label, err)
        }
        return id
    }
    ownerID, memberID, strangerID := createUser("owner"), createUser("member"), createUser("stranger")
    worlds := SQLStore{DB:db}
    w, err := worlds.Create(ctx, ownerID, CreateInput{
        Slug:"parcel-panorama-"+suffix, Name:"Parcel Panorama Test",
        Type:TypeResident, Visibility:VisibilityPrivate,
    })
    if err != nil { t.Fatalf("create world: %v", err) }
    if _, err := worlds.AddMember(ctx, ownerID, w.ID, memberID, "resident"); err != nil { t.Fatalf("add member: %v", err) }
    active := StateActive
    if _, err := worlds.Update(ctx, ownerID, w.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
    pkg, err := worlds.PublishScenePackage(ctx, ownerID, w.ID, PublishScenePackageInput{
        SceneID:"parcel-panorama-test", Version:"1", Name:"Parcel Panorama",
        ManifestURL:"https://assets.example.test/parcel-panorama/manifest.json",
        ManifestSHA256:"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
    })
    if err != nil { t.Fatalf("publish package: %v", err) }

    store := SQLParcelPanoramaStore{DB:db}
    parcelID := "123e4567-e89b-42d3-a456-426614174101"
    regionID := "123e4567-e89b-42d3-a456-426614174102"
    input := PutParcelPanoramaBindingInput{
        ScenePackageID:pkg.ID, RoomKey:"parcel-home", GridID:"agni",
        RegionID:regionID, RegionHandle:1099511627776,
    }
    binding, err := store.PutParcelPanoramaBinding(ctx, ownerID, w.ID, parcelID, input)
    if err != nil { t.Fatalf("register parcel: %v", err) }
    identity := ParcelPanoramaIdentity{GridID:"agni", RegionID:regionID, RegionHandle:1099511627776, ParcelID:parcelID}
    resolved, err := store.ResolveParcelPanoramaBinding(ctx, memberID, identity)
    if err != nil { t.Fatalf("authorized member should resolve parcel: %v", err) }
    if resolved.ID != binding.ID || resolved.Revision != 1 || resolved.ScenePackageID != pkg.ID {
        t.Fatalf("resolved wrong binding: %+v", resolved)
    }
    if _, err := store.ResolveParcelPanoramaBinding(ctx, strangerID, identity); !errors.Is(err, ErrParcelPanoramaNotFound) {
        t.Fatalf("unrelated user must not resolve private parcel: %v", err)
    }
    wrongParcel := identity
    wrongParcel.ParcelID = "123e4567-e89b-42d3-a456-426614174103"
    if _, err := store.ResolveParcelPanoramaBinding(ctx, memberID, wrongParcel); !errors.Is(err, ErrParcelPanoramaNotFound) {
        t.Fatalf("wrong parcel identity must not resolve: %v", err)
    }
    duplicate, err := store.PutParcelPanoramaBinding(ctx, ownerID, w.ID, parcelID, input)
    if !errors.Is(err, ErrParcelPanoramaConflict) || duplicate.ID != "" {
        t.Fatalf("duplicate parcel binding must conflict, got %+v / %v", duplicate, err)
    }
}
