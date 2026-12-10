package world

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestRuntimeEventDispatcherNodesConsumeIndependently(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("dispatcher-multinode-%s@example.test", suffix), "Dispatcher Multi Node",
	).Scan(&userID); err != nil { t.Fatalf("create user: %v", err) }

	store := SQLStore{DB: db}
	created, err := store.Create(ctx, userID, CreateInput{
		Slug: "dispatcher-multinode-" + strings.ReplaceAll(suffix, ".", "-"),
		Name: "Dispatcher Multi Node", Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, created.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, userID, created.ID, PublishScenePackageInput{
		SceneID: "dispatcher-multinode", Version: "1", Name: "Dispatcher Multi Node",
		ManifestURL: "https://assets.example.test/dispatcher-multinode/manifest.json",
		ManifestSHA256: strings.Repeat("a", 64),
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }
	entry, err := store.EnterWorld(ctx, userID, created.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("enter world: %v", err) }

	nodeA := "dispatcher-a-" + suffix
	nodeB := "dispatcher-b-" + suffix
	defer func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM world_runtime_dispatch_cursors WHERE node_id IN ($1,$2)", nodeA, nodeB)
	}()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence)
		VALUES($1,$3,0),($2,$3,0)
	`, nodeA, nodeB, entry.WorldInstanceID); err != nil {
		t.Fatalf("seed independent node cursors: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil { t.Fatalf("begin durable event transaction: %v", err) }
	sequence, err := nextEntitySequence(ctx, tx, entry.WorldInstanceID)
	if err != nil { _ = tx.Rollback(); t.Fatalf("allocate event sequence: %v", err) }
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO world_instance_events(instance_id,sequence,event_type,actor_user_id,payload)
		VALUES($1,$2,'entity.updated',$3,'{"revision":7}'::jsonb)
	`, entry.WorldInstanceID, sequence, userID); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert durable event: %v", err)
	}
	if err := tx.Commit(); err != nil { t.Fatalf("commit durable event: %v", err) }

	connA, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire node A dispatcher connection: %v", err) }
	defer connA.Close()
	connB, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire node B dispatcher connection: %v", err) }
	defer connB.Close()

	dispatcherA := RuntimeEventDispatcher{DB: db, Hub: NewPresenceHub(), NodeID: nodeA, BatchSize: 4096}
	dispatcherB := RuntimeEventDispatcher{DB: db, Hub: NewPresenceHub(), NodeID: nodeB, BatchSize: 4096}
	if err := dispatcherA.dispatchBatch(ctx, connA); err != nil {
		t.Fatalf("dispatch node A batch: %v", err)
	}
	var cursorA, cursorB int64
	if err := db.QueryRowContext(ctx, `SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2`, nodeA, entry.WorldInstanceID).Scan(&cursorA); err != nil {
		t.Fatalf("read node A cursor after first dispatch: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2`, nodeB, entry.WorldInstanceID).Scan(&cursorB); err != nil {
		t.Fatalf("read node B cursor before its dispatch: %v", err)
	}
	if cursorA != sequence || cursorB != 0 {
		t.Fatalf("node A advanced a shared cursor: nodeA=%d nodeB=%d want %d and 0", cursorA, cursorB, sequence)
	}

	if err := dispatcherB.dispatchBatch(ctx, connB); err != nil {
		t.Fatalf("dispatch node B batch: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2`, nodeA, entry.WorldInstanceID).Scan(&cursorA); err != nil {
		t.Fatalf("read node A cursor after node B dispatch: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2`, nodeB, entry.WorldInstanceID).Scan(&cursorB); err != nil {
		t.Fatalf("read node B cursor after dispatch: %v", err)
	}
	if cursorA != sequence || cursorB != sequence {
		t.Fatalf("both nodes did not independently consume the durable event: nodeA=%d nodeB=%d want %d", cursorA, cursorB, sequence)
	}
	var eventCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM world_instance_events WHERE instance_id=$1 AND sequence=$2`, entry.WorldInstanceID, sequence).Scan(&eventCount); err != nil {
		t.Fatalf("verify durable event remains available: %v", err)
	}
	if eventCount != 1 { t.Fatalf("durable event count=%d, want 1", eventCount) }
}
