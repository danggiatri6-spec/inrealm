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

func TestSQLStoreRuntimeEventAckAndReplay(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var userID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("event-recovery-%s@example.test", suffix), "Event Recovery").Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	store := SQLStore{DB:db}
	world, err := store.Create(ctx, userID, CreateInput{
		Slug:"event-recovery-"+time.Now().UTC().Format("20060102150405"),
		Name:"Event Recovery", Type:TypeResident, Visibility:VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, world.ID, UpdateInput{State:&active}); err != nil { t.Fatalf("activate world: %v", err) }
	pkg, err := store.PublishScenePackage(ctx, userID, world.ID, PublishScenePackageInput{
		SceneID:"event-recovery", Version:"1", Name:"Event Recovery",
		ManifestURL:"https://assets.example.test/event-recovery/manifest.json",
		ManifestSHA256:"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	})
	if err != nil { t.Fatalf("publish package: %v", err) }
	entry, err := store.EnterWorld(ctx, userID, world.ID, EnterWorldInput{ScenePackageID:pkg.ID, RoomKey:"main", ProtocolVersion:runtimeProtocolVersion})
	if err != nil { t.Fatalf("enter world: %v", err) }

	for i := 0; i < 3; i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil { t.Fatalf("begin event tx: %v", err) }
		sequence, err := nextEntitySequence(ctx, tx, entry.WorldInstanceID)
		if err != nil { _ = tx.Rollback(); t.Fatalf("allocate event sequence: %v", err) }
		if _, err := tx.ExecContext(ctx, `INSERT INTO world_instance_events(instance_id,sequence,event_type,payload)
			VALUES($1,$2,'test.recovery',$3::jsonb)`, entry.WorldInstanceID, sequence, fmt.Sprintf(`{"n":%d}`, i)); err != nil {
			_ = tx.Rollback(); t.Fatalf("insert event: %v", err)
		}
		if err := tx.Commit(); err != nil { t.Fatalf("commit event: %v", err) }
	}

	page, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 2)
	if err != nil { t.Fatalf("replay first page: %v", err) }
	if len(page.Events) != 2 || !page.HasMore || page.NextAfterSequence != 2 || page.LatestSequence != 3 {
		t.Fatalf("unexpected first replay page: %+v", page)
	}
	page, err = store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, page.NextAfterSequence, 2)
	if err != nil { t.Fatalf("replay second page: %v", err) }
	if len(page.Events) != 1 || page.HasMore || page.Events[0].Sequence != 3 {
		t.Fatalf("unexpected second replay page: %+v", page)
	}

	// A retention gap must stop replay rather than silently returning a partial
	// stream that could leave the Viewer with an inconsistent state.
	if _, err := db.ExecContext(ctx, `DELETE FROM world_instance_events WHERE instance_id=$1 AND sequence=1`, entry.WorldInstanceID); err != nil {
		t.Fatalf("simulate expired event history: %v", err)
	}
	gap, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil { t.Fatalf("replay across retained-history gap: %v", err) }
	if !gap.SnapshotRequired || gap.OldestSequence != 2 || len(gap.Events) != 0 {
		t.Fatalf("expected snapshot-required response for event gap, got %+v", gap)
	}

	// Also detect an interior gap even when the oldest retained event is the
	// expected first sequence. A MIN(sequence)-only check would miss this case.
	if _, err := db.ExecContext(ctx, `INSERT INTO world_instance_events(instance_id,sequence,event_type,payload)
		VALUES($1,1,'test.recovery', '{}'::jsonb)`, entry.WorldInstanceID); err != nil {
		t.Fatalf("restore first event for interior-gap test: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM world_instance_events WHERE instance_id=$1 AND sequence=2`, entry.WorldInstanceID); err != nil {
		t.Fatalf("simulate interior event gap: %v", err)
	}
	interiorGap, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 0, 10)
	if err != nil { t.Fatalf("replay across interior gap: %v", err) }
	if !interiorGap.SnapshotRequired || interiorGap.OldestSequence != 1 || len(interiorGap.Events) != 0 {
		t.Fatalf("expected snapshot-required response for interior event gap, got %+v", interiorGap)
	}

	ack, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, 2)
	if err != nil || ack != 2 { t.Fatalf("ack sequence 2 = %d, %v", ack, err) }
	ack, err = store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, 1)
	if err != nil || ack != 2 { t.Fatalf("older ack must not move cursor backwards: %d, %v", ack, err) }
	if _, err := store.AcknowledgeRuntimeEvents(ctx, entry.SessionID, userID, 4); !errors.Is(err, ErrRuntimeAckAhead) {
		t.Fatalf("ack beyond high-water mark must be rejected, got %v", err)
	}
	if _, err := store.ReplayRuntimeEvents(ctx, entry.SessionID, userID, 4, 10); !errors.Is(err, ErrRuntimeAckAhead) {
		t.Fatalf("replay beyond high-water mark must be rejected, got %v", err)
	}
}
