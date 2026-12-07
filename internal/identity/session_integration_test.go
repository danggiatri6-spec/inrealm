package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLSessionStoreLifecycle(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	var userID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES ($1,$2) RETURNING id::text", "session-"+suffix+"@example.test", "Session User").Scan(&userID); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	store := SQLSessionStore{DB:db}
	raw, err := store.Create(ctx, userID, time.Now().Add(time.Hour))
	if err != nil { t.Fatalf("create session: %v", err) }
	if len(raw) < 40 { t.Fatalf("session token is unexpectedly short: %d",len(raw)) }
	principal, err := store.Resolve(ctx, raw)
	if err != nil || principal.UserID != userID { t.Fatalf("resolve session = %#v, %v",principal,err) }

	if err := store.Revoke(ctx, raw); err != nil { t.Fatalf("revoke session: %v",err) }
	if _, err := store.Resolve(ctx, raw); !errors.Is(err,ErrSessionNotFound) { t.Fatalf("revoked session must not resolve, got %v",err) }
	if err := store.Revoke(ctx, raw); !errors.Is(err,ErrSessionNotFound) { t.Fatalf("second revoke must report not found, got %v",err) }

	expired, err := store.Create(ctx,userID,time.Now().Add(-time.Minute))
	if err == nil { t.Fatalf("expired session creation should fail, token=%q",expired) }
	if _, err := store.Create(ctx,"00000000-0000-4000-8000-000000000000",time.Now().Add(time.Hour)); !errors.Is(err,ErrIdentityInactive) {
		t.Fatalf("missing/inactive account must not receive a session, got %v",err)
	}
	activeBeforeSuspend, err := store.Create(ctx,userID,time.Now().Add(time.Hour))
	if err != nil { t.Fatalf("create session before suspension: %v",err) }
	if _, err := db.ExecContext(ctx,"UPDATE users SET status='suspended' WHERE id=$1",userID); err != nil { t.Fatalf("suspend user: %v",err) }
	if _, err := store.Resolve(ctx,activeBeforeSuspend); !errors.Is(err,ErrSessionNotFound) { t.Fatalf("session for suspended account must not resolve, got %v",err) }
}
