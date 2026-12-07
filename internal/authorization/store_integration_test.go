package authorization

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLAuthorizerEnforcesMembershipVisibilityAndGrants(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	var ownerID, memberID, strangerID string
	for i, target := range []*string{&ownerID, &memberID, &strangerID} {
		email := fmt.Sprintf("authz-%s-%d@example.test", suffix, i)
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email, display_name) VALUES ($1,$2) RETURNING id::text", email, "Authz test").Scan(target); err != nil {
			t.Fatalf("create test user: %v", err)
		}
	}
	var privateWorldID, publicWorldID string
	if err := db.QueryRowContext(ctx, `
		INSERT INTO worlds(slug,name,world_type,visibility,lifecycle_state,owner_user_id)
		VALUES ($1,'Private Resident','resident','private','active',$2) RETURNING id::text
	`, "authz-private-"+suffix, ownerID).Scan(&privateWorldID); err != nil { t.Fatalf("create private world: %v", err) }
	if err := db.QueryRowContext(ctx, `
		INSERT INTO worlds(slug,name,world_type,visibility,lifecycle_state,owner_user_id)
		VALUES ($1,'Public Commercial','commercial','public','active',$2) RETURNING id::text
	`, "authz-public-"+suffix, ownerID).Scan(&publicWorldID); err != nil { t.Fatalf("create public world: %v", err) }
	if _, err := db.ExecContext(ctx, "INSERT INTO world_memberships(world_id,user_id,membership_role) VALUES ($1,$2,'editor')", privateWorldID, memberID); err != nil { t.Fatalf("create member: %v", err) }

	authz := SQLAuthorizer{DB: db}
	check := func(user, world string, cap Capability, want bool) {
		t.Helper()
		got, err := authz.Allows(ctx, user, world, cap)
		if err != nil { t.Fatalf("authorize %s on %s: %v", cap, world, err) }
		if got != want { t.Errorf("authorize %s on %s = %v, want %v", cap, world, got, want) }
	}
	check(strangerID, privateWorldID, WorldView, false)
	check(strangerID, publicWorldID, WorldView, true)
	check(strangerID, publicWorldID, TerrainEdit, false)
	check(memberID, privateWorldID, WorldView, true)
	check(memberID, privateWorldID, OwnershipTransfer, false)

	if _, err := db.ExecContext(ctx, `
		INSERT INTO authorization_grants(subject_user_id,resource_type,resource_id,capability,granted_by)
		VALUES ($1,'world',$2,$3,$4)
	`, memberID, privateWorldID, string(TerrainEdit), ownerID); err != nil { t.Fatalf("insert scoped grant: %v", err) }
	check(memberID, privateWorldID, TerrainEdit, false) // Resident worlds do not support terrain editing.

	if _, err := db.ExecContext(ctx, "UPDATE users SET status='suspended' WHERE id=$1", memberID); err != nil {
		t.Fatalf("suspend member account: %v", err)
	}
	check(memberID, privateWorldID, WorldView, false)
	if _, err := db.ExecContext(ctx, "UPDATE users SET status='suspended' WHERE id=$1", strangerID); err != nil {
		t.Fatalf("suspend visitor account: %v", err)
	}
	check(strangerID, publicWorldID, WorldView, false)
}
