package world

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLWorldSessionTicketExpiryAndConcurrentConsumption(t *testing.T) {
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
		"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		fmt.Sprintf("ticket-race-%s@example.test", suffix), "Ticket Race").Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	store := SQLStore{DB: db}
	w, err := store.Create(ctx, userID, CreateInput{
		Slug: "ticket-race-" + suffix, Name: "Ticket Race",
		Type: TypeResident, Visibility: VisibilityPublic,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	active := StateActive
	if _, err := store.Update(ctx, userID, w.ID, UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := store.PublishScenePackage(ctx, userID, w.ID, PublishScenePackageInput{
		SceneID: "ticket-race", Version: "1", Name: "Ticket Race",
		ManifestURL: "https://assets.example.test/ticket-race/manifest.json",
		ManifestSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if err != nil { t.Fatalf("publish package: %v", err) }

	enter := func() EnterWorldResult {
		t.Helper()
		result, enterErr := store.EnterWorld(ctx, userID, w.ID, EnterWorldInput{
			ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: runtimeProtocolVersion,
		})
		if enterErr != nil { t.Fatalf("enter world: %v", enterErr) }
		return result
	}

	// A ticket whose database expiry has passed must not be accepted.
	expired := enter()
	expiredHash := sha256.Sum256([]byte(expired.WSTicket))
	if _, err := db.ExecContext(ctx, `
		UPDATE world_session_tickets
		SET created_at = now() - interval '2 minutes', expires_at = now() - interval '1 second'
		WHERE token_hash = $1
	`, expiredHash[:]); err != nil {
		t.Fatalf("expire ticket: %v", err)
	}
	if _, err := store.ConsumeWorldSessionTicket(ctx, expired.WSTicket, expired.WorldInstanceID); !errors.Is(err, ErrRuntimeTicket) {
		t.Fatalf("expired ticket error=%v, want ErrRuntimeTicket", err)
	}

	// Two simultaneous consumers must never both acquire the same single-use ticket.
	racing := enter()
	start := make(chan struct{})
	var successes atomic.Int32
	var rejected atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, consumeErr := store.ConsumeWorldSessionTicket(ctx, racing.WSTicket, racing.WorldInstanceID)
			switch {
			case consumeErr == nil:
				successes.Add(1)
			case errors.Is(consumeErr, ErrRuntimeTicket):
				rejected.Add(1)
			default:
				t.Errorf("unexpected concurrent ticket consumption error: %v", consumeErr)
			}
		}()
	}
	close(start)
	wg.Wait()
	if successes.Load() != 1 || rejected.Load() != 1 {
		t.Fatalf("single-use race: successes=%d rejected=%d; want exactly one of each",
			successes.Load(), rejected.Load())
	}
}
