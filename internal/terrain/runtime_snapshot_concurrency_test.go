package terrain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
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

	replicator := world.TerrainReplication{DB: db}
	terrainStore := SQLStore{DB: db}
	layerStore := SQLStore{DB: db, LayerEvents: replicator}
	upperLayer, err := layerStore.CreateLayer(ctx, userID, created.ID, CreateLayerInput{
		Name: "Upper snapshot layer", ReferenceElevationM: 200,
		MinHeightOffsetM: -30, MaxHeightOffsetM: 80,
	})
	if err != nil { t.Fatalf("create upper snapshot layer: %v", err) }
	upperChunk, err := layerStore.PutLayerChunk(ctx, userID, created.ID, upperLayer.ID, 3, -2, PutLayerChunkInput{
		SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{10, 10, 20, 20},
	})
	if err != nil { t.Fatalf("write upper snapshot layer chunk: %v", err) }
	waterConfig, err := layerStore.GetWaterConfig(ctx, userID, created.ID, upperLayer.ID)
	if err != nil { t.Fatalf("read upper snapshot layer water config: %v", err) }
	waterConfig, err = layerStore.PutWaterConfig(ctx, userID, created.ID, upperLayer.ID,
		waterConfig.WaterConfigVersion, 205)
	if err != nil { t.Fatalf("update upper snapshot layer water config: %v", err) }
	waterBody, err := layerStore.CreateWaterBody(ctx, userID, created.ID, upperLayer.ID, CreateWaterBodyInput{
		Type: WaterLake, Name: "Snapshot lake", Geometry: map[string]any{
			"type": "Polygon", "coordinates": []any{[]any{
				[]any{0.0, 0.0}, []any{10.0, 0.0}, []any{10.0, 10.0}, []any{0.0, 0.0},
			}},
		},
	})
	if err != nil { t.Fatalf("create snapshot water body: %v", err) }
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup

	const writes = 40
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		expectedVersion := uint64(0)
		layerExpectedVersion := upperChunk.Version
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

			layerChunk, layerErr := layerStore.PutLayerChunk(ctx, userID, created.ID, upperLayer.ID, 3, -2, PutLayerChunkInput{
				ExpectedVersion: layerExpectedVersion,
				SamplesPerSide: 2,
				ChunkWorldSize: 10,
				SampleSpacing: 10,
				HeightOffsets: []float64{float64(i), float64(i), float64(i), float64(i)},
			})
			if layerErr != nil {
				errs <- fmt.Errorf("write layered terrain version %d: %w", i, layerErr)
				return
			}
			layerExpectedVersion = layerChunk.Version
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

			var expectedLayerVersion int64
			err = db.QueryRowContext(ctx, `
				SELECT COALESCE((
					SELECT (payload->>'resource_version')::bigint
					FROM world_instance_events
					WHERE instance_id=$1 AND sequence<=$2
					  AND event_type='terrain.layer.chunk.updated'
					  AND payload->>'layer_id'=$3
					  AND (payload->>'chunk_x')::integer=3
					  AND (payload->>'chunk_y')::integer=-2
					ORDER BY sequence DESC LIMIT 1
				), 0)
			`, entry.WorldInstanceID, snapshot.ThroughSequence, upperLayer.ID).Scan(&expectedLayerVersion)
			if err != nil {
				errs <- fmt.Errorf("read layered terrain event at snapshot sequence %d: %w", snapshot.ThroughSequence, err)
				return
			}
			actualLayerVersion := int64(0)
			for _, layer := range payload.TerrainLayers {
				if layer.ID != upperLayer.ID { continue }
				for _, layerChunk := range layer.Chunks {
					if layerChunk.ChunkX == 3 && layerChunk.ChunkY == -2 {
						actualLayerVersion = layerChunk.Version
					}
				}
			}
			if actualLayerVersion != expectedLayerVersion {
				errs <- fmt.Errorf("snapshot layered terrain/event mismatch at sequence %d: layer chunk version=%d, event version=%d",
					snapshot.ThroughSequence, actualLayerVersion, expectedLayerVersion)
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
	if finalPayload.FormatVersion != 2 {
		t.Fatalf("runtime snapshot format version = %d, want 2", finalPayload.FormatVersion)
	}
	var snapshotLayer *world.RuntimeSnapshotTerrainLayer
	for i := range finalPayload.TerrainLayers {
		if finalPayload.TerrainLayers[i].ID == upperLayer.ID {
			snapshotLayer = &finalPayload.TerrainLayers[i]
			break
		}
	}
	if snapshotLayer == nil {
		t.Fatalf("upper terrain layer %s missing from runtime snapshot: %+v", upperLayer.ID, finalPayload.TerrainLayers)
	}
	if len(snapshotLayer.Chunks) != 1 || snapshotLayer.Chunks[0].Version != int64(upperChunk.Version+writes) {
		t.Fatalf("final layered terrain snapshot version = %+v, want %d", snapshotLayer.Chunks, upperChunk.Version+writes)
	}
	if snapshotLayer.ReferenceElevationM != 200 || uint64(snapshotLayer.Version) != upperLayer.Version {
		t.Fatalf("unexpected upper layer metadata in snapshot: %+v", snapshotLayer)
	}
	if len(snapshotLayer.Chunks) != 1 ||
		snapshotLayer.Chunks[0].Version != int64(upperChunk.Version+writes) ||
		string(snapshotLayer.Chunks[0].HeightOffsets) != "[40, 40, 40, 40]" {
		t.Fatalf("upper layer chunk missing or incorrect in final snapshot: %+v", snapshotLayer.Chunks)
	}
	if snapshotLayer.WaterConfig.SurfaceElevationM != 205 ||
		uint64(snapshotLayer.WaterConfig.WaterConfigVersion) != waterConfig.WaterConfigVersion {
		t.Fatalf("upper layer water config missing or incorrect in snapshot: %+v", snapshotLayer.WaterConfig)
	}
	if len(snapshotLayer.WaterBodies) != 1 || snapshotLayer.WaterBodies[0].ID != waterBody.ID ||
		snapshotLayer.WaterBodies[0].Type != string(WaterLake) {
		t.Fatalf("upper layer water body missing or incorrect in snapshot: %+v", snapshotLayer.WaterBodies)
	}

	updatedBody, err := layerStore.UpdateWaterBody(ctx, userID, created.ID, upperLayer.ID, waterBody.ID, UpdateWaterBodyInput{
		ExpectedVersion: waterBody.Version,
		Type: WaterLake,
		Name: "Snapshot lake updated",
		Geometry: waterBody.Geometry,
	})
	if err != nil {
		t.Fatalf("update snapshot water body: %v", err)
	}
	if updatedBody.Version != waterBody.Version+1 {
		t.Fatalf("water body version after update = %d, want %d", updatedBody.Version, waterBody.Version+1)
	}
	_, err = layerStore.UpdateWaterBody(ctx, userID, created.ID, upperLayer.ID, waterBody.ID, UpdateWaterBodyInput{
		ExpectedVersion: waterBody.Version,
		Type: WaterLake,
		Name: "Stale update",
		Geometry: waterBody.Geometry,
	})
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale water body update error = %v, want ErrVersionConflict", err)
	}
	if err := layerStore.DeleteWaterBody(ctx, userID, created.ID, upperLayer.ID, waterBody.ID, updatedBody.Version); err != nil {
		t.Fatalf("delete snapshot water body: %v", err)
	}
	var deleteRevision int64
	if err := db.QueryRowContext(ctx, `
		SELECT (payload->>'resource_version')::bigint
		FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.layer.water_body.deleted'
		  AND payload->>'resource_id'=$2
		ORDER BY sequence DESC LIMIT 1
	`, entry.WorldInstanceID, waterBody.ID).Scan(&deleteRevision); err != nil {
		t.Fatalf("read water body deletion event: %v", err)
	}
	if deleteRevision != int64(updatedBody.Version+1) {
		t.Fatalf("water body deletion event revision = %d, want %d", deleteRevision, updatedBody.Version+1)
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM world_terrain_layer_water WHERE world_id=$1 AND layer_id=$2`, created.ID, upperLayer.ID); err != nil {
		t.Fatalf("remove water config for invariant test: %v", err)
	}
	_, err = worldStore.CreateRuntimeSnapshot(ctx, userID, entry.WorldInstanceID)
	if err == nil || !strings.Contains(err.Error(), "missing a valid water configuration") {
		t.Fatalf("snapshot without required layer water config error = %v, want explicit invariant failure", err)
	}
}
