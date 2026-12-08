package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLCreatorSceneProjectSaveAndSaveAs(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
			fmt.Sprintf("creator-scene-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, strangerID := createUser("owner"), createUser("stranger")
	store := SQLCreatorSceneProjectStore{DB: db}
	original := json.RawMessage(`{"schema_version":"1.0","nodes":[{"id":"house","asset_id":"asset-house@1"}]}`)
	created, err := store.CreateCreatorSceneProject(ctx, ownerID, CreateCreatorSceneInput{
		Name: "Beach House", Description: "Original", Document: original,
	})
	if err != nil {
		t.Fatalf("create source project: %v", err)
	}
	if created.Project.CurrentRevision != 1 || created.Revision.Revision != 1 {
		t.Fatalf("new project must start at revision 1: %#v", created)
	}
	if created.Revision.DocumentSHA256 == "" {
		t.Fatal("source revision digest was not calculated")
	}

	edited := json.RawMessage(`{"schema_version":"1.0","nodes":[{"id":"house","asset_id":"asset-house@1"},{"id":"pool"}]}`)
	saved, err := store.SaveCreatorSceneProject(ctx, ownerID, created.Project.ID, SaveCreatorSceneInput{
		ExpectedRevision: 1, Document: edited,
	})
	if err != nil {
		t.Fatalf("save source revision: %v", err)
	}
	if saved.Project.CurrentRevision != 2 || saved.Revision.Revision != 2 {
		t.Fatalf("save must advance revision to 2: %#v", saved)
	}
	if _, err := store.SaveCreatorSceneProject(ctx, ownerID, created.Project.ID, SaveCreatorSceneInput{
		ExpectedRevision: 1, Document: original,
	}); !errors.Is(err, ErrCreatorSceneConflict) {
		t.Fatalf("stale save should conflict, got %v", err)
	}

	derived, err := store.SaveAsCreatorSceneProject(ctx, ownerID, created.Project.ID, SaveAsCreatorSceneInput{
		Name: "Beach House Garden Edition", Description: "Derived from original", SourceRevision: 1,
	})
	if err != nil {
		t.Fatalf("Save As from revision 1: %v", err)
	}
	if derived.Project.ID == created.Project.ID || derived.Project.CurrentRevision != 1 {
		t.Fatalf("Save As must create a new project at revision 1: %#v", derived.Project)
	}
	if derived.Project.SourceProjectID != created.Project.ID || derived.Project.SourceRevision != 1 {
		t.Fatalf("Save As lineage was not retained: %#v", derived.Project)
	}
	if string(derived.Revision.Document) != string(created.Revision.Document) {
		t.Fatalf("Save As did not copy the selected source snapshot: got %s want %s", derived.Revision.Document, created.Revision.Document)
	}

	derivedEdit := json.RawMessage(`{"schema_version":"1.0","nodes":[{"id":"garden-edition"}]}`)
	if _, err := store.SaveCreatorSceneProject(ctx, ownerID, derived.Project.ID, SaveCreatorSceneInput{
		ExpectedRevision: 1, Document: derivedEdit,
	}); err != nil {
		t.Fatalf("save derived project: %v", err)
	}
	sourceAfter, err := store.GetCreatorSceneProject(ctx, ownerID, created.Project.ID)
	if err != nil {
		t.Fatalf("reload source project: %v", err)
	}
	if sourceAfter.Project.CurrentRevision != 2 || string(sourceAfter.Revision.Document) != string(saved.Revision.Document) {
		t.Fatal("editing the Save As project changed the source project")
	}
	if _, err := store.GetCreatorSceneProject(ctx, strangerID, created.Project.ID); !errors.Is(err, ErrCreatorSceneNotFound) {
		t.Fatalf("another user must not read this source project, got %v", err)
	}
}
