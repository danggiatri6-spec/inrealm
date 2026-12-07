package identity

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLIdentityStoreExplicitLinkingAndVerifiedRegistration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	store := SQLIdentityStore{DB: db}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	if _, err := store.CreateUser(ctx, ExternalIdentity{Provider:"oidc-test", Subject:"unverified-"+suffix, Email:"unverified-"+suffix+"@example.test", DisplayName:"Unverified", EmailVerified:false}); err != ErrUnverifiedEmail {
		t.Fatalf("unverified registration should fail, got %v", err)
	}

	identity := ExternalIdentity{Provider:"oidc-test", Subject:"subject-"+suffix, Email:"new-"+suffix+"@example.test", DisplayName:"New User", EmailVerified:true}
	userID, err := store.CreateUser(ctx, identity)
	if err != nil { t.Fatalf("create user: %v", err) }
	resolved, err := store.FindUserID(ctx, identity.Provider, identity.Subject)
	if err != nil || resolved != userID { t.Fatalf("resolve identity = %q, %v; want %q", resolved, err, userID) }

	// An existing email is not an account-linking signal.
	if _, err := store.CreateUser(ctx, ExternalIdentity{Provider:"oidc-other", Subject:"different-"+suffix, Email:identity.Email, DisplayName:"Impostor", EmailVerified:true}); err != ErrIdentityConflict {
		t.Fatalf("duplicate email must not auto-link or create another user, got %v", err)
	}

	var secondUser string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES ($1,$2) RETURNING id::text", "second-"+suffix+"@example.test", "Second User").Scan(&secondUser); err != nil {
		t.Fatalf("create second user: %v", err)
	}
	if err := store.Link(ctx, secondUser, ExternalIdentity{Provider:"oidc-test", Subject:identity.Subject}); err != ErrIdentityConflict {
		t.Fatalf("same external subject must not link to a second user, got %v", err)
	}
	if err := store.Link(ctx, userID, ExternalIdentity{Provider:"oidc-secondary", Subject:"secondary-"+suffix}); err != nil {
		t.Fatalf("link additional identity to authenticated user: %v", err)
	}

	if _, err := db.ExecContext(ctx, "UPDATE users SET status='suspended' WHERE id=$1", userID); err != nil {
		t.Fatalf("suspend test user: %v", err)
	}
	if _, err := store.FindUserID(ctx, identity.Provider, identity.Subject); err != ErrIdentityInactive {
		t.Fatalf("suspended identity must not authenticate, got %v", err)
	}
	if err := store.Link(ctx, userID, ExternalIdentity{Provider:"oidc-new-provider", Subject:"linked-to-suspended-"+suffix}); err != ErrIdentityInactive {
		t.Fatalf("suspended users must not receive additional identities, got %v", err)
	}
	if _, err := store.Link(ctx, "00000000-0000-4000-8000-000000000000", ExternalIdentity{Provider:"oidc-new-provider", Subject:"missing-user-"+suffix}); err != ErrIdentityNotFound {
		t.Fatalf("identity must not be linked to a missing user, got %v", err)
	}
}
