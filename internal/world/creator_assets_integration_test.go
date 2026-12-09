package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLCreatorAssetVersionsAreOwnerScopedAndMonotonic(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("creator-asset-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, strangerID := createUser("owner"), createUser("stranger")
	store := SQLCreatorAssetStore{DB: db}
	asset, err := store.CreateCreatorAsset(ctx, ownerID, CreateCreatorAssetInput{DisplayName:"Oak Tree", Kind:"model"})
	if err != nil { t.Fatalf("create asset: %v", err) }
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := store.CommitCreatorAssetVersion(ctx, strangerID, asset.ID, "model/gltf-binary", digest, 128, "assets/test/stranger.glb"); !errors.Is(err, ErrCreatorAssetNotFound) {
		t.Fatalf("cross-owner upload should be hidden as not found, got %v", err)
	}
	first, err := store.CommitCreatorAssetVersion(ctx, ownerID, asset.ID, "model/gltf-binary", digest, 128, "assets/test/v1.glb")
	if err != nil { t.Fatalf("create first version: %v", err) }
	second, err := store.CommitCreatorAssetVersion(ctx, ownerID, asset.ID, "model/gltf-binary", digest, 128, "assets/test/v2.glb")
	if err != nil { t.Fatalf("create second version: %v", err) }
	if first.Version != 1 || second.Version != 2 { t.Fatalf("versions are not monotonic: %d, %d", first.Version, second.Version) }
	listed, err := store.ListCreatorAssetVersions(ctx, ownerID, asset.ID)
	if err != nil || len(listed) != 2 || listed[0].Version != 2 || listed[1].Version != 1 {
		t.Fatalf("list owned asset versions: items=%#v err=%v", listed, err)
	}
	if _, err := store.ListCreatorAssetVersions(ctx, strangerID, asset.ID); !errors.Is(err, ErrCreatorAssetNotFound) {
		t.Fatalf("cross-owner version listing should be hidden as not found, got %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE creator_asset_versions SET storage_key='rewritten' WHERE asset_id=$1 AND version=1", asset.ID); err == nil {
		t.Fatal("immutable Creator asset version was modified")
	}
}

func TestSQLCreatorAssetConcurrentVersionAllocation(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	var ownerID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("creator-asset-concurrent-%s@example.test", suffix), "Concurrent Asset Owner").Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	store := SQLCreatorAssetStore{DB: db}
	asset, err := store.CreateCreatorAsset(ctx, ownerID, CreateCreatorAssetInput{DisplayName:"Concurrent", Kind:"model"})
	if err != nil { t.Fatalf("create asset: %v", err) }

	const count = 8
	const digest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	versions := make(chan int64, count)
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			item, uploadErr := store.CommitCreatorAssetVersion(ctx, ownerID, asset.ID, "model/gltf-binary", digest, 128,
				fmt.Sprintf("assets/concurrent/%d.glb", index))
			if uploadErr != nil { errs <- uploadErr; return }
			versions <- item.Version
		}(i)
	}
	wg.Wait()
	close(versions)
	close(errs)
	for uploadErr := range errs { t.Fatalf("concurrent version creation failed: %v", uploadErr) }
	seen := make(map[int64]bool)
	for version := range versions {
		if version < 1 || version > count || seen[version] { t.Fatalf("invalid or duplicate version allocated: %d", version) }
		seen[version] = true
	}
	if len(seen) != count { t.Fatalf("allocated %d versions, want %d", len(seen), count) }
}
