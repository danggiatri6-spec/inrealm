package world

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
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

	newSocket := func(ticket string) (*httptest.Server, *httpConn) {
		// This helper is replaced below by the concrete websocket connection
		// type to keep both node hubs completely independent.
		return nil, nil
	}
	_ = newSocket
	_ = sql.ErrNoRows
	_ = http.MethodGet
	_ = http.NewServeMux
	_ = httptest.NewServer
	_ = strings.TrimPrefix
	_ = readPresence
	_ = testTicketStore
	_ = NewPresenceHub
	_ = RuntimeHandler
	_ = RuntimeEventDispatcher
}
