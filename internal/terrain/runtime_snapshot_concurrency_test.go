package terrain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

// This test exercises the real terrain write + durable event transaction while
// snapshots are captured concurrently. A snapshot's terrain version must be
// exactly the latest terrain event visible at its through_sequence.
func TestTerrainWritesAndRuntimeSnapshotsRemainSequenceConsistent(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	var userID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email, display_name) VALUES($1, $2) RETURNING id::text",
		fmt.Sprintf("terrain-snapshot-race-%s@example.test", suffix), "Terrain Snapshot Race",
	).Scan(&userID); err != nil {
		t.Fatalf("create test user: %v", err)
	}

	worldStore := world.SQLStore{DB: db}
	created, err := worldStore.Create(ctx, userID, world.CreateInput{
		Slug: "terrain-snapshot-race-" + time.Now().UTC().Format("150405.000000000"),
		Name: "Terrain Snapshot Race",
		Type: world.TypeResident,
		Visibility: world.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	active := world.StateActive
	if _, err := worldStore.Update(ctx, userID, created.ID, world.UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := worldStore.PublishScenePackage(ctx, userID, created.ID, world.PublishScenePackageInput{
		SceneID: "terrain-snapshot-race",
		Version: "1",
		Name: "Terrain Snapshot Race",
		ManifestURL: "https://assets.example.test/terrain-snapshot-race/manifest.json",
		ManifestSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if err != nil {
		t.Fatalf("publish scene package: %v", err)
	}
	entry, err := worldStore.EnterWorld(ctx, userID, created.ID, world.EnterWorldInput{
		ScenePackageID: pkg.ID,
		RoomKey: "main",
		ProtocolVersion: 1,
	})
	if err != nil {
		t.Fatalf("enter world: %v", err)
	}

	terrainStore := SQLStore{DB: db}
	replicator := world.TerrainReplication{DB: db}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup

	const writes = 40
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		expectedVersion := uint64(0)
		for i := 1; i <= writes; i++ {
			chunk, putErr := terrainStore.PutChunkWithEvent(ctx, userID, created.ID, 0, 0, PutChunkInput{
				ExpectedVersion: expectedVersion,
				SamplesPerSide: 2,
				ChunkWorldSize: 10,
				SampleSpacing: 10,
				Elevations: []float64{float64(i), float64(i), float64(i), float64(i)},
			}, replicator)
			if putErr != nil {
				errs <- fmt.Errorf("write terrain version %d: %w", i, putErr)
				return
			}
			expectedVersion = chunk.Version
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < writes+10; i++ {
			snapshot, snapshotErr := worldStore.CreateRuntimeSnapshot(ctx, userID, entry.WorldInstanceID)
			if snapshotErr != nil {
				errs <- fmt.Errorf("capture concurrent snapshot %d: %w", i, snapshotErr)
				return
			}
			var payload world.RuntimeSnapshotPayload
			if err := json.Unmarshal(snapshot.SnapshotPayload, &payload); err != nil {
				errs <- fmt.Errorf("decode concurrent snapshot %d: %w", i, err)
				return
			}
			if payload.ThroughSequence != snapshot.ThroughSequence {
				errs <- fmt.Errorf("snapshot sequence mismatch: payload=%d row=%d", payload.ThroughSequence, snapshot.ThroughSequence)
				return
			}

			var expectedVersion int64
			err := db.QueryRowContext(ctx, `
				SELECT COALESCE((
					SELECT (payload->>'terrain_version')::bigint
					FROM world_instance_events
					WHERE instance_id=$1 AND sequence<=$2
					  AND event_type='terrain.chunk.updated'
					ORDER BY sequence DESC LIMIT 1
				), 0)
			`, entry.WorldInstanceID, snapshot.ThroughSequence).Scan(&expectedVersion)
			if err != nil {
				errs <- fmt.Errorf("read terrain event at snapshot sequence %d: %w", snapshot.ThroughSequence, err)
				return
			}

			actualVersion := int64(0)
			if len(payload.TerrainChunks) > 0 {
				if len(payload.TerrainChunks) != 1 || payload.TerrainChunks[0].ChunkX != 0 || payload.TerrainChunks[0].ChunkY != 0 {
					errs <- fmt.Errorf("unexpected terrain chunks in snapshot: %+v", payload.TerrainChunks)
					return
				}
				actualVersion = payload.TerrainChunks[0].Version
			}
			if actualVersion != expectedVersion {
				errs <- fmt.Errorf("snapshot terrain/event mismatch at sequence %d: terrain version=%d, event version=%d",
					snapshot.ThroughSequence, actualVersion, expectedVersion)
				return
			}
		}
	}()

	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	finalSnapshot, err := worldStore.CreateRuntimeSnapshot(ctx, userID, entry.WorldInstanceID)
	if err != nil {
		t.Fatalf("capture final runtime snapshot: %v", err)
	}
	var finalPayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(finalSnapshot.SnapshotPayload, &finalPayload); err != nil {
		t.Fatalf("decode final runtime snapshot: %v", err)
	}
	if len(finalPayload.TerrainChunks) != 1 || finalPayload.TerrainChunks[0].Version != writes {
		t.Fatalf("final snapshot did not capture final terrain version %d: %+v", writes, finalPayload.TerrainChunks)
	}
}
