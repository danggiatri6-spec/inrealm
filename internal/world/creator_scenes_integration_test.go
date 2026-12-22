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

	// Save As must copy immutable asset pins as well as the source JSON.
	var pinnedAssetID string
	if err := db.QueryRowContext(ctx, `
		INSERT INTO creator_assets(owner_user_id, display_name, asset_kind)
		VALUES($1, 'Save As Asset', 'model') RETURNING id::text
	`, ownerID).Scan(&pinnedAssetID); err != nil {
		t.Fatalf("create Save As asset: %v", err)
	}
	const pinnedDigest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO creator_asset_versions(asset_id, owner_user_id, version, media_type, content_sha256, byte_size, storage_key, created_by)
		VALUES($1, $2, 1, 'model/gltf-binary', $3, 256, $4, $2)
	`, pinnedAssetID, ownerID, pinnedDigest, fmt.Sprintf("creator-assets/save-as/%s/v1.glb", suffix)); err != nil {
		t.Fatalf("create Save As asset version: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO creator_scene_revision_assets(project_id, owner_user_id, revision, asset_id, asset_version, logical_path, asset_role)
		VALUES($1, $2, 1, $3, 1, 'models/save-as.glb', 'scene_model')
	`, created.Project.ID, ownerID, pinnedAssetID); err != nil {
		t.Fatalf("pin source revision asset: %v", err)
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
	var copiedAssetID string
	var copiedAssetVersion int64
	if err := db.QueryRowContext(ctx, `
		SELECT asset_id::text, asset_version FROM creator_scene_revision_assets
		WHERE project_id=$1 AND revision=1 AND logical_path='models/save-as.glb'
	`, derived.Project.ID).Scan(&copiedAssetID, &copiedAssetVersion); err != nil {
		t.Fatalf("Save As did not copy source asset pin: %v", err)
	}
	if copiedAssetID != pinnedAssetID || copiedAssetVersion != 1 {
		t.Fatalf("Save As changed exact asset pin: asset=%s version=%d", copiedAssetID, copiedAssetVersion)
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


func TestSQLCreatorAssetVersionsAreImmutableAndRevisionPinned(t *testing.T) {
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

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("creator-assets-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, strangerID := createUser("owner"), createUser("stranger")
	store := SQLCreatorSceneProjectStore{DB: db}
	project, err := store.CreateCreatorSceneProject(ctx, ownerID, CreateCreatorSceneInput{
		Name: "Asset Pin Test",
		Document: json.RawMessage(`{"schema_version":"1.0","nodes":[]}`),
	})
	if err != nil { t.Fatalf("create source project: %v", err) }

	var assetID string
	if err := db.QueryRowContext(ctx, `
		INSERT INTO creator_assets(owner_user_id,display_name,asset_kind)
		VALUES($1,'Oak Tree','model') RETURNING id::text
	`, ownerID).Scan(&assetID); err != nil { t.Fatalf("create asset: %v", err) }
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO creator_asset_versions(asset_id,owner_user_id,version,media_type,content_sha256,byte_size,storage_key,created_by)
		VALUES($1,$2,1,'model/gltf-binary',$3,128,'creator-assets/test-owner/oak-tree/v1.glb',$2)
	`, assetID, ownerID, digest); err != nil { t.Fatalf("create verified asset version: %v", err) }

	if _, err := db.ExecContext(ctx, `
		INSERT INTO creator_scene_revision_assets(project_id,owner_user_id,revision,asset_id,asset_version,logical_path,asset_role)
		VALUES($1,$2,1,$3,1,'models/oak-tree.glb','scene_model')
	`, project.Project.ID, ownerID, assetID); err != nil { t.Fatalf("pin exact asset version to revision: %v", err) }

	// Logical paths are package-relative POSIX paths. Reject traversal,
	// absolute paths, and every backslash to avoid platform-specific aliases.
	for _, invalidPath := range []string{"models\\evil.glb", "../escape.glb", "/absolute.glb"} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO creator_scene_revision_assets(project_id,owner_user_id,revision,asset_id,asset_version,logical_path)
			VALUES($1,$2,1,$3,1,$4)
		`, project.Project.ID, ownerID, assetID, invalidPath); err == nil {
			t.Errorf("unsafe logical path %q unexpectedly accepted", invalidPath)
		}
	}

	var pinnedVersion int64
	if err := db.QueryRowContext(ctx, `
		SELECT asset_version FROM creator_scene_revision_assets
		WHERE project_id=$1 AND revision=1 AND logical_path='models/oak-tree.glb'
	`, project.Project.ID).Scan(&pinnedVersion); err != nil { t.Fatalf("read asset pin: %v", err) }
	if pinnedVersion != 1 { t.Fatalf("revision pinned version %d, want 1", pinnedVersion) }

	// Ownership is enforced by composite foreign keys, not just API convention.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO creator_scene_revision_assets(project_id,owner_user_id,revision,asset_id,asset_version,logical_path)
		VALUES($1,$2,1,$3,1,'models/stolen.glb')
	`, project.Project.ID, strangerID, assetID); err == nil {
		t.Fatal("cross-owner asset pin unexpectedly succeeded")
	}

	// A published version's digest and storage key cannot be rewritten in place.
	if _, err := db.ExecContext(ctx, `
		UPDATE creator_asset_versions SET storage_key='replacement.glb'
		WHERE asset_id=$1 AND version=1
	`, assetID); err == nil {
		t.Fatal("immutable asset version update unexpectedly succeeded")
	}
}
