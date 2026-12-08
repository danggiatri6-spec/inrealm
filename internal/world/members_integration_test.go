package world

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLStoreWorldMemberManagement(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open test database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("apply migrations: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		err := db.QueryRowContext(ctx, "INSERT INTO users(email, display_name) VALUES ($1,$2) RETURNING id::text",
			fmt.Sprintf("%s-%s@example.test", label, suffix), label).Scan(&id)
		if err != nil { t.Fatalf("create %s: %v", label, err) }
		return id
	}
	ownerID, adminID, editorID, residentID := createUser("owner"), createUser("admin"), createUser("editor"), createUser("resident")
	store := SQLStore{DB:db}
	w, err := store.Create(ctx, ownerID, CreateInput{
		Slug:"members-" + time.Now().UTC().Format("20060102150405"), Name:"Members Test",
		Type:TypeResident, Visibility:VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }

	if _, err := store.AddMember(ctx, ownerID, w.ID, adminID, "admin"); err != nil { t.Fatalf("owner add admin: %v", err) }
	if _, err := store.AddMember(ctx, adminID, w.ID, editorID, "editor"); err != nil { t.Fatalf("admin add editor: %v", err) }
	if _, err := store.AddMember(ctx, adminID, w.ID, residentID, "admin"); err != ErrMemberForbidden {
		t.Fatalf("admin must not promote another user to admin, got %v", err)
	}
	if _, err := store.AddMember(ctx, editorID, w.ID, residentID, "resident"); err != ErrMemberForbidden {
		t.Fatalf("editor must not manage members, got %v", err)
	}
	if _, err := store.AddMember(ctx, ownerID, w.ID, ownerID, "resident"); err != ErrMemberNotFound {
		t.Fatalf("owner role must not be replaced, got %v", err)
	}
	if _, err := store.AddMember(ctx, ownerID, w.ID, residentID, "resident"); err != nil { t.Fatalf("owner add resident: %v", err) }
	if _, err := store.AddMember(ctx, ownerID, w.ID, residentID, "resident"); err != ErrMemberConflict {
		t.Fatalf("duplicate membership should conflict, got %v", err)
	}
	members, err := store.ListMembers(ctx, adminID, w.ID)
	if err != nil { t.Fatalf("admin list members: %v", err) }
	if len(members) != 4 { t.Fatalf("expected owner, admin, editor and resident; got %d", len(members)) }
	if _, err := store.ListMembers(ctx, editorID, w.ID); err != ErrMemberForbidden {
		t.Fatalf("editor member listing should be forbidden, got %v", err)
	}
	if err := store.RemoveMember(ctx, adminID, w.ID, ownerID); err != ErrMemberNotFound {
		t.Fatalf("admin must not remove owner, got %v", err)
	}
	if err := store.RemoveMember(ctx, adminID, w.ID, editorID); err != nil { t.Fatalf("admin remove editor: %v", err) }
	if _, err := store.AddMember(ctx, ownerID, w.ID, editorID, "admin"); err != nil { t.Fatalf("owner promote editor to admin: %v", err) }
	if err := store.RemoveMember(ctx, adminID, w.ID, editorID); err != ErrMemberForbidden {
		t.Fatalf("admin must not remove another admin, got %v", err)
	}
	if err := store.RemoveMember(ctx, adminID, w.ID, residentID); err != nil { t.Fatalf("admin remove resident: %v", err) }
	if err := store.RemoveMember(ctx, editorID, w.ID, adminID); err != ErrMemberForbidden {
		t.Fatalf("editor must not remove members, got %v", err)
	}
}
