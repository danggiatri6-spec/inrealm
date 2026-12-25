package world

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestRuntimeEventDispatcherRejectsDuplicateNodeID(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	nodeID := "dispatcher-lock-test-" + strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "-")
	lockConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire lock connection: %v", err)
	}
	defer lockConn.Close()

	var locked bool
	if err := lockConn.QueryRowContext(ctx,
		"SELECT pg_try_advisory_lock(hashtextextended($1, 0))", nodeID,
	).Scan(&locked); err != nil {
		t.Fatalf("hold dispatcher node lock: %v", err)
	}
	if !locked {
		t.Fatal("test node ID unexpectedly already locked")
	}
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer unlockCancel()
		var unlocked bool
		if err := lockConn.QueryRowContext(unlockCtx,
			"SELECT pg_advisory_unlock(hashtextextended($1, 0))", nodeID,
		).Scan(&unlocked); err != nil {
			t.Errorf("release test dispatcher lock: %v", err)
		} else if !unlocked {
			t.Error("test dispatcher lock was not held during cleanup")
		}
	}()

	dispatcher := RuntimeEventDispatcher{
		DB: db, Hub: NewPresenceHub(), NodeID: nodeID,
		PollInterval: 10 * time.Millisecond,
	}
	err = dispatcher.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "already active") {
		t.Fatalf("Run() error = %v, want duplicate node ID rejection", err)
	}
}
