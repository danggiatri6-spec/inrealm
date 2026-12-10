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

func TestRuntimeDispatcherDoesNotReplayEventsAccumulatedWhileSleeping(t *testing.T) {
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

	suffix := time.Now().UTC().Format("20060102150405000000000")
	var userID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("dispatcher-wake-%s@example.test", suffix), "Dispatcher Wake",
	).Scan(&userID); err != nil { t.Fatalf("create user: %v", err) }
	store := SQLStore{DB: db}
	world, err := store.Create(ctx, userID, CreateInput{
		Slug: "dispatcher-wake-" + suffix, Name: "Dispatcher Wake",
		Type: TypeResident, Visibility: VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, world.ID, UpdateInput{State: &active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, userID, world.ID, PublishScenePackageInput{
		SceneID: "dispatcher-wake", Version: "1", Name: "Dispatcher Wake",
		ManifestURL: "https://assets.example.test/dispatcher-wake/manifest.json",
		ManifestSHA256: strings.Repeat("c", 64),
	})
	if err != nil { t.Fatalf("publish scene package: %v", err) }
	entry, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("enter world: %v", err) }
	if entry.RuntimeEpoch < 1 { t.Fatalf("new instance runtime epoch must be positive: %d", entry.RuntimeEpoch) }
	// A second enter into an already-running instance joins the same runtime
	// generation; only a sleeping -> running transition fences the old epoch.
	joined, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("join running instance: %v", err) }
	if joined.RuntimeEpoch != entry.RuntimeEpoch {
		t.Fatalf("joining a running instance must not change its epoch: got %d want %d", joined.RuntimeEpoch, entry.RuntimeEpoch)
	}
	connectedPrincipal, err := store.ConsumeWorldSessionTicket(ctx, joined.WSTicket, joined.WorldInstanceID)
	if err != nil { t.Fatalf("consume pre-sleep websocket ticket: %v", err) }
	if connectedPrincipal.RuntimeEpoch != entry.RuntimeEpoch {
		t.Fatalf("websocket principal epoch=%d want=%d", connectedPrincipal.RuntimeEpoch, entry.RuntimeEpoch)
	}

	// Accumulate an event, then sleep the instance before this node discovers it.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { t.Fatalf("begin pre-sleep event: %v", err) }
	oldSequence, err := nextEntitySequence(ctx, tx, entry.WorldInstanceID)
	if err != nil { _ = tx.Rollback(); t.Fatalf("allocate pre-sleep sequence: %v", err) }
	if _, err := tx.ExecContext(ctx, "INSERT INTO world_instance_events(instance_id,sequence,event_type,payload) VALUES($1,$2,'test.before_sleep','{}'::jsonb)", entry.WorldInstanceID, oldSequence); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert pre-sleep event: %v", err)
	}
	if err := tx.Commit(); err != nil { t.Fatalf("commit pre-sleep event: %v", err) }
	if _, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, oldSequence); err != nil {
		t.Fatalf("acknowledge pre-sleep event: %v", err)
	}
	if err := store.SaveWorldSessionCheckpoint(ctx, entry.SessionID, userID, WorldSessionCheckpointInput{
		Position: [3]float64{12, 34, 56}, Rotation: [4]float64{0, 0, 0, 1},
	}); err != nil { t.Fatalf("save pre-sleep checkpoint: %v", err) }
	if _, err := db.ExecContext(ctx, "UPDATE world_instances SET status='sleeping' WHERE id=$1", entry.WorldInstanceID); err != nil {
		t.Fatalf("put instance to sleep: %v", err)
	}

	// A node that already owns a cursor must pause fanout while the instance is
	// sleeping. Its durable cursor must remain behind until the instance wakes.
	existingNodeID := "dispatcher-sleeping-" + suffix
	if _, err := db.ExecContext(ctx, "INSERT INTO world_runtime_dispatch_cursors(node_id,instance_id,last_sequence) VALUES($1,$2,0)", existingNodeID, entry.WorldInstanceID); err != nil {
		t.Fatalf("seed existing sleeping-node cursor: %v", err)
	}
	defer func() {
		_, _ = db.ExecContext(context.Background(), "DELETE FROM world_runtime_dispatch_cursors WHERE node_id=$1", existingNodeID)
	}()
	sleepingConn, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire sleeping dispatcher connection: %v", err) }
	defer sleepingConn.Close()
	sleepingDispatcher := RuntimeEventDispatcher{DB: db, Hub: NewPresenceHub(), NodeID: existingNodeID, BatchSize: 64}
	if err := sleepingDispatcher.dispatchBatch(ctx, sleepingConn); err != nil {
		t.Fatalf("dispatch while instance sleeps: %v", err)
	}
	var sleepingCursor int64
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", existingNodeID, entry.WorldInstanceID).Scan(&sleepingCursor); err != nil {
		t.Fatalf("read sleeping dispatcher cursor: %v", err)
	}
	if sleepingCursor != 0 {
		t.Fatalf("sleeping instance events must not be dispatched: cursor=%d want=0", sleepingCursor)
	}

	// EnterWorld performs the production sleeping -> running transition and
	// must preserve the durable event high-water mark.
	woken, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
	})
	if err != nil { t.Fatalf("wake instance through EnterWorld: %v", err) }
	if woken.WorldInstanceID != entry.WorldInstanceID {
		t.Fatalf("wake created a different instance: got %s want %s", woken.WorldInstanceID, entry.WorldInstanceID)
	}
	if woken.RuntimeEpoch != entry.RuntimeEpoch+1 {
		t.Fatalf("sleeping -> running must advance the runtime epoch: got %d want %d", woken.RuntimeEpoch, entry.RuntimeEpoch+1)
	}
	if woken.SessionID == entry.SessionID {
		t.Fatal("wake must replace the previous runtime session generation")
	}
	if woken.LastAckServerSequence != 0 {
		t.Fatalf("new runtime session must not inherit the previous session ACK: got %d want 0", woken.LastAckServerSequence)
	}
	if _, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, oldSequence); !errors.Is(err, ErrRuntimeSessionExpired) {
		t.Fatalf("old-epoch ACK must be rejected: %v", err)
	}
	if _, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10); !errors.Is(err, ErrRuntimeSessionExpired) {
		t.Fatalf("old-epoch replay must be rejected: %v", err)
	}
	freshReplay, err := store.ReplayRuntimeEvents(ctx, woken.SessionID, userID, 0, 10)
	if err != nil { t.Fatalf("replay durable history in new epoch: %v", err) }
	if freshReplay.LatestSequence != oldSequence || len(freshReplay.Events) != 1 {
		t.Fatalf("new epoch must retain durable event history: latest=%d events=%d want latest=%d events=1", freshReplay.LatestSequence, len(freshReplay.Events), oldSequence)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, entry.WSTicket, entry.WorldInstanceID); !errors.Is(err, ErrRuntimeTicket) {
		t.Fatalf("pre-wake ticket must be rejected after epoch change: %v", err)
	}
	if err := store.RenewWorldSession(ctx, connectedPrincipal); !errors.Is(err, ErrRuntimeSessionExpired) {
		t.Fatalf("pre-wake connected session heartbeat must be rejected: %v", err)
	}
	if _, err := store.ResumeWorldSession(ctx, entry.SessionID, userID); !errors.Is(err, ErrRuntimeAccess) {
		t.Fatalf("pre-wake session must not resume after epoch change: %v", err)
	}
	resumed, err := store.ResumeWorldSession(ctx, woken.SessionID, userID)
	if err != nil { t.Fatalf("resume new-epoch session: %v", err) }
	if resumed.Checkpoint != nil {
		t.Fatal("checkpoint from the previous runtime epoch must not be restored")
	}
	var ownerID, leaseExpiresAt any
	if err := db.QueryRowContext(ctx, "SELECT runtime_owner_id, runtime_lease_expires_at FROM world_instances WHERE id=$1", entry.WorldInstanceID).Scan(&ownerID, &leaseExpiresAt); err != nil {
		t.Fatalf("read runtime ownership after wake: %v", err)
	}
	if ownerID != nil || leaseExpiresAt != nil {
		t.Fatalf("wake must clear stale runtime ownership: owner=%v lease=%v", ownerID, leaseExpiresAt)
	}
	if err := sleepingDispatcher.dispatchBatch(ctx, sleepingConn); err != nil {
		t.Fatalf("dispatch retained sleeping event after wake: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", existingNodeID, entry.WorldInstanceID).Scan(&sleepingCursor); err != nil {
		t.Fatalf("read awakened dispatcher cursor: %v", err)
	}
	if sleepingCursor != oldSequence {
		t.Fatalf("existing dispatcher must resume durable delivery after wake: cursor=%d want=%d", sleepingCursor, oldSequence)
	}

	nodeID := "dispatcher-wake-" + suffix
	defer func() { _, _ = db.ExecContext(context.Background(), "DELETE FROM world_runtime_dispatch_cursors WHERE node_id=$1", nodeID) }()
	conn, err := db.Conn(ctx)
	if err != nil { t.Fatalf("acquire dispatcher connection: %v", err) }
	defer conn.Close()
	dispatcher := RuntimeEventDispatcher{DB: db, Hub: NewPresenceHub(), NodeID: nodeID, BatchSize: 64}
	if err := dispatcher.dispatchBatch(ctx, conn); err != nil { t.Fatalf("dispatch after wake: %v", err) }
	var cursor int64
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", nodeID, entry.WorldInstanceID).Scan(&cursor); err != nil {
		t.Fatalf("read cursor after wake: %v", err)
	}
	if cursor != oldSequence {
		t.Fatalf("newly discovered instance must seed at wake high-water and skip old events: cursor=%d want=%d", cursor, oldSequence)
	}

	// Events committed after wake still travel through the normal dispatcher.
	newTx, err := db.BeginTx(ctx, nil)
	if err != nil { t.Fatalf("begin post-wake event: %v", err) }
	newSequence, err := nextEntitySequence(ctx, newTx, entry.WorldInstanceID)
	if err != nil { _ = newTx.Rollback(); t.Fatalf("allocate post-wake sequence: %v", err) }
	if _, err := newTx.ExecContext(ctx, "INSERT INTO world_instance_events(instance_id,sequence,event_type,payload) VALUES($1,$2,'test.after_wake','{}'::jsonb)", entry.WorldInstanceID, newSequence); err != nil {
		_ = newTx.Rollback()
		t.Fatalf("insert post-wake event: %v", err)
	}
	if err := newTx.Commit(); err != nil { t.Fatalf("commit post-wake event: %v", err) }
	if err := dispatcher.dispatchBatch(ctx, conn); err != nil { t.Fatalf("dispatch post-wake event: %v", err) }
	if err := db.QueryRowContext(ctx, "SELECT last_sequence FROM world_runtime_dispatch_cursors WHERE node_id=$1 AND instance_id=$2", nodeID, entry.WorldInstanceID).Scan(&cursor); err != nil {
		t.Fatalf("read cursor after post-wake event: %v", err)
	}
	if cursor != newSequence {
		t.Fatalf("dispatcher did not advance through the new post-wake event: cursor=%d want=%d", cursor, newSequence)
	}
}
