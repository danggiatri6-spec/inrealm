package terrain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)


type failingChunkEventWriter struct{}

func (failingChunkEventWriter) PersistTerrainChunkUpdated(context.Context, *sql.Tx, string, string, int32, int32, uint64, uint32, float64, float64) (func(), error) {
	return nil, errors.New("simulated event persistence failure")
}

func TestSQLStoreTerrainChunkPersistenceAndPermissions(t *testing.T) {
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
		email := fmt.Sprintf("%s-%s@example.test", label, suffix)
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES ($1, $2) RETURNING id::text",
			email, label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}

	ownerID := createUser("terrain-owner")
	editorID := createUser("terrain-editor")
	strangerID := createUser("terrain-stranger")

	worldStore := world.SQLStore{DB: db}
	created, err := worldStore.Create(ctx, ownerID, world.CreateInput{
		Slug: "terrain-" + time.Now().UTC().Format("150405.000000000"),
		Name: "Terrain Integration World",
		Type: world.TypeResident,
		Visibility: world.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE worlds SET lifecycle_state = 'active' WHERE id = $1", created.ID); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		"INSERT INTO world_memberships(world_id, user_id, membership_role) VALUES ($1, $2, 'editor')",
		created.ID, editorID); err != nil {
		t.Fatalf("add editor membership: %v", err)
	}

	store := SQLStore{DB: db}
	input := PutChunkInput{
		SamplesPerSide: 2,
		ChunkWorldSize: 10,
		SampleSpacing:  10,
		Elevations:     []float64{-5, -5, -20, -20},
	}
	if _, err := store.PutChunkWithEvent(ctx, ownerID, created.ID, -1, 2, input, failingChunkEventWriter{}); err == nil {
		t.Fatal("expected simulated event persistence failure")
	}
	var rolledBackCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM world_terrain_chunks WHERE world_id=$1 AND chunk_x=-1 AND chunk_y=2", created.ID).Scan(&rolledBackCount); err != nil {
		t.Fatalf("check rolled back terrain chunk: %v", err)
	}
	if rolledBackCount != 0 {
		t.Fatalf("terrain chunk count after event failure = %d, want 0", rolledBackCount)
	}

	input = PutChunkInput{
		SamplesPerSide: 2,
		ChunkWorldSize: 10,
		SampleSpacing:  10,
		Elevations:     []float64{-5, -5, -20, -20},
	}
	first, err := store.PutChunk(ctx, ownerID, created.ID, -1, 2, input)
	if err != nil {
		t.Fatalf("owner put terrain chunk: %v", err)
	}
	if first.Version != 1 {
		t.Fatalf("first chunk version = %d, want 1", first.Version)
	}

	readByEditor, err := store.GetChunk(ctx, editorID, created.ID, -1, 2)
	if err != nil {
		t.Fatalf("active editor read terrain chunk: %v", err)
	}
	if len(readByEditor.Elevations) != 4 || readByEditor.Elevations[2] != -20 {
		t.Fatalf("terrain elevations were not persisted: %+v", readByEditor)
	}

	input.ExpectedVersion = 1
	input.Elevations = []float64{-10, -10, -30, -30}
	updated, err := store.PutChunk(ctx, editorID, created.ID, -1, 2, input)
	if err != nil {
		t.Fatalf("editor update terrain chunk: %v", err)
	}
	if updated.Version != 2 {
		t.Fatalf("updated chunk version = %d, want 2", updated.Version)
	}

	if _, err := store.PutChunk(ctx, ownerID, created.ID, -1, 2, input); err != ErrVersionConflict {
		t.Fatalf("stale terrain write error = %v, want ErrVersionConflict", err)
	}

	if _, err := store.PutChunk(ctx, strangerID, created.ID, -1, 2, input); err != ErrForbidden {
		t.Fatalf("stranger write error = %v, want ErrForbidden", err)
	}
	if _, err := store.GetChunk(ctx, strangerID, created.ID, -1, 2); err != ErrNotFound {
		t.Fatalf("private-world stranger read error = %v, want ErrNotFound", err)
	}
}
