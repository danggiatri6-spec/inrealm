package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestCleanupStaleRuntimeDispatchCursorsRespectsLiveNodeLock(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("dispatcher-cleanup-%s@example.test", suffix), "Dispatcher Cleanup",
	).Scan(&userID); err != nil { t.Fatalf("create user: %v", err) }
	store := SQLStore{DB: db}
	world, err := store.Create(ctx, userID, CreateInput{
		Slug: "dispatcher-cleanup-" + suffix, Name: "Dispatcher Cleanup",
		Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, world.ID, UpdateInput{State: &active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, userID, world.ID, PublishScenePackageInput{
		SceneID: "dispatcher-cleanup", Version: "1", Name: "Dispatcher Cleanup",
		ManifestURL: "https://assets.example.test/dispatcher-cleanup/manifest.json",
		ManifestSHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }
	entry, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("enter world: %v", err) }

	staleNode := "dispatcher-stale-" + suffix
	liveNode := "dispatcher-live-" + suffix
	defer func() {
		_, _ = db.ExecContext(context.Background(),
			"DELETE FROM world_runtime_dispatch_cursors WHERE node_id IN ($1,$2)", staleNode, liveNode)
	}()
	_, err = db.ExecContext(ctx,
		"INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence,updated_at) VALUES($1,$3,0,now()-interval '25 hours'),($2,$3,0,now()-interval '25 hours')",
		staleNode, liveNode, entry.WorldInstanceID)
	if err != nil { t.Fatalf("insert stale dispatcher cursors: %v", err) }

	lockConn, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire live node lock connection: %v", err) }
	defer lockConn.Close()
	var locked bool
	if err := lockConn.QueryRowContext(ctx,
		"SELECT pg_try_advisory_lock(hashtextextended($1,0))", liveNode,
	).Scan(&locked); err != nil || !locked { t.Fatalf("hold live node advisory lock: locked=%v err=%v", locked, err) }
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer unlockCancel()
		var unlocked bool
		if err := lockConn.QueryRowContext(unlockCtx,
			"SELECT pg_advisory_unlock(hashtextextended($1,0))", liveNode,
		).Scan(&unlocked); err != nil { t.Errorf("release live node lock: %v", err) } else if !unlocked {
			t.Error("live node lock was not held during cleanup")
		}
	}()

	cleanupConn, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire cleanup connection: %v", err) }
	defer cleanupConn.Close()
	if err := cleanupStaleRuntimeDispatchCursors(ctx, cleanupConn, "cleanup-test-current-node"); err != nil {
		t.Fatalf("cleanup stale cursors: %v", err)
	}
	var staleCount, liveCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM world_runtime_dispatch_cursors WHERE node_id=$1", staleNode).Scan(&staleCount); err != nil {
		t.Fatalf("count stale node cursors: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM world_runtime_dispatch_cursors WHERE node_id=$1", liveNode).Scan(&liveCount); err != nil {
		t.Fatalf("count live node cursors: %v", err)
	}
	if staleCount != 0 || liveCount != 1 {
		t.Fatalf("cleanup must remove only abandoned nodes: stale=%d live=%d", staleCount, liveCount)
	}
}
