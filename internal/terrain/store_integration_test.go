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

type failingLayerEventWriter struct{}

func (failingLayerEventWriter) PersistTerrainLayerMutation(context.Context, *sql.Tx, string, string, string, string, string, uint64, int32, int32) (func(), error) {
	return nil, errors.New("simulated layer event persistence failure")
}

type recordingLayerEventWriter struct {
	called    bool
	layerID   string
	eventType string
	version   uint64
	published bool
}

func (w *recordingLayerEventWriter) PersistTerrainLayerMutation(_ context.Context, _ *sql.Tx, _, _, layerID, eventType, _ string, version uint64, _, _ int32) (func(), error) {
	w.called = true
	w.layerID = layerID
	w.eventType = eventType
	w.version = version
	return func() { w.published = true }, nil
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

	var defaultLayerID string
	if err := db.QueryRowContext(ctx, `
		SELECT id::text FROM world_terrain_layers
		WHERE world_id=$1 ORDER BY created_at,id LIMIT 1
	`, created.ID).Scan(&defaultLayerID); err != nil {
		t.Fatalf("load default terrain layer: %v", err)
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
	initialLayerRecorder := &recordingLayerEventWriter{}
	initialBridgeStore := SQLStore{DB: db, LayerEvents: initialLayerRecorder}
	first, err := initialBridgeStore.PutChunk(ctx, ownerID, created.ID, -1, 2, input)
	if err != nil {
		t.Fatalf("owner put terrain chunk: %v", err)
	}
	if first.Version != 1 {
		t.Fatalf("first chunk version = %d, want 1", first.Version)
	}
	if !initialLayerRecorder.called || !initialLayerRecorder.published ||
		initialLayerRecorder.eventType != "terrain.layer.chunk.updated" ||
		initialLayerRecorder.version != 1 {
		t.Fatalf("initial legacy write did not publish the default-layer invalidation: %+v", initialLayerRecorder)
	}

	readByEditor, err := store.GetChunk(ctx, editorID, created.ID, -1, 2)
	if err != nil {
		t.Fatalf("active editor read terrain chunk: %v", err)
	}
	if len(readByEditor.Elevations) != 4 || readByEditor.Elevations[2] != -20 {
		t.Fatalf("terrain elevations were not persisted: %+v", readByEditor)
	}

	// Layer-aware chunks are isolated by layer identity even at equal XY chunk
	// coordinates. Elevations are offsets relative to each layer's reference plane.
	upper, err := store.CreateLayer(ctx, ownerID, created.ID, CreateLayerInput{
		Name: "Upper", ReferenceElevationM: 200, MinHeightOffsetM: -30, MaxHeightOffsetM: 80,
	})
	if err != nil { t.Fatalf("create upper terrain layer: %v", err) }
	upperChunk, err := store.PutLayerChunk(ctx, ownerID, created.ID, upper.ID, -1, 2, PutLayerChunkInput{
		SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{10, 10, 20, 20},
	})
	if err != nil { t.Fatalf("write upper layer chunk: %v", err) }
	if upperChunk.Version != 1 || upperChunk.HeightOffsets[2] != 20 {
		t.Fatalf("unexpected upper layer chunk: %+v", upperChunk)
	}

	updatedUpper, err := store.UpdateLayer(ctx, ownerID, created.ID, upper.ID, UpdateLayerInput{
		ExpectedVersion:1, Name:"Upper Revised", ReferenceElevationM:210,
		MinHeightOffsetM:-40, MaxHeightOffsetM:90,
	})
	if err != nil { t.Fatalf("update terrain layer configuration: %v",err) }
	if updatedUpper.Version!=2 || updatedUpper.ReferenceElevationM!=210 { t.Fatalf("unexpected updated layer: %+v",updatedUpper) }
	if _,err:=store.UpdateLayer(ctx,ownerID,created.ID,upper.ID,UpdateLayerInput{
		ExpectedVersion:2,Name:"Upper Narrow",ReferenceElevationM:210,MinHeightOffsetM:-40,MaxHeightOffsetM:15,
	});err!=ErrLayerRangeConflict { t.Fatalf("range-conflicting layer update error=%v, want ErrLayerRangeConflict",err) }
	if _,err:=store.UpdateLayer(ctx,ownerID,created.ID,upper.ID,UpdateLayerInput{
		ExpectedVersion:1,Name:"Stale",ReferenceElevationM:200,MinHeightOffsetM:-30,MaxHeightOffsetM:80,
	});err!=ErrVersionConflict { t.Fatalf("stale layer update error=%v, want ErrVersionConflict",err) }
	upperRead, err := store.GetLayerChunk(ctx, editorID, created.ID, upper.ID, -1, 2)
	if err != nil { t.Fatalf("read upper layer chunk as editor: %v", err) }
	if upperRead.HeightOffsets[2] != 20 { t.Fatalf("upper layer offset was not persisted: %+v", upperRead) }

	lower, err := store.CreateLayer(ctx, ownerID, created.ID, CreateLayerInput{
		Name: "Lower", ReferenceElevationM: -100, MinHeightOffsetM: -20, MaxHeightOffsetM: 20,
	})
	if err != nil { t.Fatalf("create lower terrain layer: %v", err) }
	lowerChunk, err := store.PutLayerChunk(ctx, ownerID, created.ID, lower.ID, -1, 2, PutLayerChunkInput{
		SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{-10, -10, 0, 0},
	})
	if err != nil { t.Fatalf("write lower layer chunk at same coordinates: %v", err) }
	if lowerChunk.HeightOffsets[0] != -10 {
		t.Fatalf("lower layer chunk was not isolated: %+v", lowerChunk)
	}
	if _, err := store.PutLayerChunk(ctx, ownerID, created.ID, upper.ID, -1, 2, PutLayerChunkInput{
		ExpectedVersion: 1, SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{100, 100, 100, 100},
	}); err == nil {
		t.Fatal("out-of-range layer offsets must be rejected")
	}
	if _, err := store.PutLayerChunk(ctx, strangerID, created.ID, upper.ID, -1, 2, PutLayerChunkInput{
		ExpectedVersion: 1, SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{0, 0, 0, 0},
	}); err != ErrForbidden {
		t.Fatalf("stranger layer write error = %v, want ErrForbidden", err)
	}

	defaultWater, err := store.GetWaterConfig(ctx, ownerID, created.ID, upper.ID)
	if err != nil { t.Fatalf("read default layer water config: %v", err) }
	if defaultWater.SurfaceElevationM != 0 || defaultWater.WaterConfigVersion != 1 {
		t.Fatalf("unexpected default layer water config: %+v", defaultWater)
	}
	// A newly-created layer must receive its own default water surface from the
	// database trigger; changing another layer must not mutate this configuration.
	lowerDefaultWater, err := store.GetWaterConfig(ctx, ownerID, created.ID, lower.ID)
	if err != nil {
		t.Fatalf("read lower layer default water config: %v", err)
	}
	if lowerDefaultWater.SurfaceElevationM != 0 || lowerDefaultWater.WaterConfigVersion != 1 {
		t.Fatalf("unexpected lower layer default water config: %+v", lowerDefaultWater)
	}
	if _, err := store.GetWaterConfig(ctx, strangerID, created.ID, upper.ID); err != ErrForbidden {
		t.Fatalf("private-world stranger water read error = %v, want ErrForbidden", err)
	}
	if _, err := store.PutWaterConfig(ctx, strangerID, created.ID, upper.ID, 1, 220); err != ErrForbidden {
		t.Fatalf("private-world stranger water write error = %v, want ErrForbidden", err)
	}
	if _, err := store.PutWaterConfig(ctx, ownerID, created.ID, upper.ID, 0, 220); err != ErrVersionConflict {
		t.Fatalf("zero-version water config insert over existing row error = %v, want ErrVersionConflict", err)
	}
	// Water configuration and its durable invalidation event must commit atomically.
	// A failed event write must roll back the configuration version and value.
	failingEventStore := SQLStore{DB: db, LayerEvents: failingLayerEventWriter{}}
	if _, err := failingEventStore.PutWaterConfig(ctx, ownerID, created.ID, upper.ID, 1, 213); err == nil {
		t.Fatal("expected simulated layer event persistence failure")
	}
	waterAfterRollback, err := store.GetWaterConfig(ctx, ownerID, created.ID, upper.ID)
	if err != nil {
		t.Fatalf("read water config after event rollback: %v", err)
	}
	if waterAfterRollback.WaterConfigVersion != 1 || waterAfterRollback.SurfaceElevationM != 0 {
		t.Fatalf("water config changed despite event transaction rollback: %+v", waterAfterRollback)
	}
	updatedWater, err := store.PutWaterConfig(ctx, editorID, created.ID, upper.ID, 1, 215)
	if err != nil { t.Fatalf("update layer water config: %v", err) }
	if updatedWater.SurfaceElevationM != 215 || updatedWater.WaterConfigVersion != 2 {
		t.Fatalf("unexpected updated layer water config: %+v", updatedWater)
	}
	if _, err := store.PutWaterConfig(ctx, ownerID, created.ID, upper.ID, 1, 220); err != ErrVersionConflict {
		t.Fatalf("stale water config update error = %v, want ErrVersionConflict", err)
	}

	riverGeometry := map[string]any{"type":"LineString","coordinates":[]any{
		[]any{0.0,0.0},[]any{10.0,5.0},[]any{20.0,8.0},
	}}
	river, err := store.CreateWaterBody(ctx, ownerID, created.ID, upper.ID, CreateWaterBodyInput{
		Type:WaterRiver, Name:"Creek", Geometry:riverGeometry,
	})
	if err != nil { t.Fatalf("create river water body: %v",err) }
	if river.Type!=WaterRiver || river.Version!=1 { t.Fatalf("unexpected created river: %+v",river) }
	lake, err := store.CreateWaterBody(ctx, ownerID, created.ID, upper.ID, CreateWaterBodyInput{
		Type: WaterLake, Name: "Pond", Geometry: map[string]any{"type":"Polygon","coordinates":[]any{
			[]any{[]any{0.0,0.0},[]any{10.0,0.0},[]any{10.0,10.0},[]any{0.0,0.0}},
		}},
	})
	if err != nil { t.Fatalf("create lake water body: %v", err) }
	bodies, nextCursor, err := store.ListWaterBodies(ctx, editorID, created.ID, upper.ID, "", 1)
	if err != nil { t.Fatalf("list water bodies as editor: %v",err) }
	if len(bodies) != 1 || nextCursor == "" { t.Fatalf("first water body page should contain one item and a cursor: items=%+v cursor=%q", bodies, nextCursor) }
	firstPageID := bodies[0].ID
	secondPage, secondCursor, err := store.ListWaterBodies(ctx, editorID, created.ID, upper.ID, nextCursor, 1)
	if err != nil { t.Fatalf("list second water body page: %v", err) }
	if len(secondPage) != 1 || secondCursor != "" { t.Fatalf("unexpected final water body page: items=%+v cursor=%q", secondPage, secondCursor) }
	if secondPage[0].ID == firstPageID { t.Fatalf("cursor pagination repeated item %s", firstPageID) }
	updatedRiver, err := store.UpdateWaterBody(ctx, editorID, created.ID, upper.ID, river.ID, UpdateWaterBodyInput{
		ExpectedVersion:1,Type:WaterRiver,Name:"Updated creek",
		Geometry:map[string]any{"type":"LineString","coordinates":[]any{[]any{0.0,0.0},[]any{15.0,6.0}}},
	})
	if err != nil { t.Fatalf("update river water body: %v",err) }
	if updatedRiver.Version!=2 || updatedRiver.Name!="Updated creek" { t.Fatalf("unexpected updated river: %+v",updatedRiver) }
	if _,err:=store.UpdateWaterBody(ctx,ownerID,created.ID,upper.ID,river.ID,UpdateWaterBodyInput{
		ExpectedVersion:1,Type:WaterRiver,Name:"Stale",Geometry:riverGeometry,
	});err!=ErrVersionConflict { t.Fatalf("stale water body update error=%v, want ErrVersionConflict",err) }
	if err:=store.DeleteWaterBody(ctx,ownerID,created.ID,upper.ID,river.ID,2);err!=nil { t.Fatalf("delete river water body: %v",err) }
	if err := store.DeleteWaterBody(ctx, ownerID, created.ID, upper.ID, lake.ID, 1); err != nil { t.Fatalf("delete lake water body: %v", err) }
	bodies,_,err=store.ListWaterBodies(ctx,ownerID,created.ID,upper.ID,"",50)
	if err!=nil { t.Fatalf("list water bodies after delete: %v",err) }
	if len(bodies)!=0 { t.Fatalf("water body remained after delete: %+v",bodies) }

	// A layer-event persistence failure must roll back both the legacy chunk
	// update and its default-layer mirror.
	input.ExpectedVersion = 1
	input.Elevations = []float64{-10, -10, -30, -30}
	failingBridgeStore := SQLStore{DB: db, LayerEvents: failingLayerEventWriter{}}
	if _, err := failingBridgeStore.PutChunkWithEvent(ctx, editorID, created.ID, -1, 2, input, nil); err == nil {
		t.Fatal("expected legacy bridge layer-event failure")
	}
	var legacyVersion uint64
	var persistedLayerVersion uint64
	if err := db.QueryRowContext(ctx, `
		SELECT version FROM world_terrain_chunks
		WHERE world_id=$1 AND chunk_x=-1 AND chunk_y=2
	`, created.ID).Scan(&legacyVersion); err != nil {
		t.Fatalf("read legacy chunk after event rollback: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
		SELECT version FROM world_terrain_layer_chunks
		WHERE world_id=$1 AND layer_id=$2 AND chunk_x=-1 AND chunk_y=2
	`, created.ID, defaultLayerID).Scan(&persistedLayerVersion); err != nil {
		t.Fatalf("read default-layer chunk after event rollback: %v", err)
	}
	if legacyVersion != 1 || persistedLayerVersion != 1 {
		t.Fatalf("legacy event failure did not roll back both representations: legacy=%d layer=%d", legacyVersion, persistedLayerVersion)
	}

	// A successful legacy write advances both independent version domains and
	// emits a layer-specific invalidation using the resulting Layer version.
	layerRecorder := &recordingLayerEventWriter{}
	legacyBridgeStore := SQLStore{DB: db, LayerEvents: layerRecorder}
	updatedLegacy, err := legacyBridgeStore.PutChunkWithEvent(ctx, editorID, created.ID, -1, 2, input, nil)
	if err != nil {
		t.Fatalf("editor update terrain chunk through legacy bridge: %v", err)
	}
	if updatedLegacy.Version != 2 {
		t.Fatalf("updated legacy chunk version = %d, want 2", updatedLegacy.Version)
	}
	if !layerRecorder.called || !layerRecorder.published ||
		layerRecorder.layerID != defaultLayerID ||
		layerRecorder.eventType != "terrain.layer.chunk.updated" ||
		layerRecorder.version != 2 {
		t.Fatalf("legacy write did not publish the correct default-layer invalidation: %+v", layerRecorder)
	}

	// Advance the default Layer independently. The next legacy write must be
	// rejected rather than overwrite this newer layer-aware edit.
	advancedDefault, err := store.PutLayerChunk(ctx, ownerID, created.ID, defaultLayerID, -1, 2, PutLayerChunkInput{
		ExpectedVersion: 2, SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{1, 1, 2, 2},
	})
	if err != nil {
		t.Fatalf("advance default layer chunk version: %v", err)
	}
	if advancedDefault.Version != 3 {
		t.Fatalf("advanced default layer version=%d, want 3", advancedDefault.Version)
	}

	input.ExpectedVersion = 2
	layerConflictRecorder := &recordingLayerEventWriter{}
	conflictBridgeStore := SQLStore{DB: db, LayerEvents: layerConflictRecorder}
	if _, err := conflictBridgeStore.PutChunkWithEvent(ctx, editorID, created.ID, -1, 2, input, nil); !errors.Is(err, ErrLegacyLayerConflict) {
		t.Fatalf("legacy write over a newer layer-aware edit error=%v, want ErrLegacyLayerConflict", err)
	}
	if layerConflictRecorder.called || layerConflictRecorder.published {
		t.Fatalf("rejected legacy write must not persist or publish a layer event: %+v", layerConflictRecorder)
	}
	if err := db.QueryRowContext(ctx, `
		SELECT version FROM world_terrain_chunks
		WHERE world_id=$1 AND chunk_x=-1 AND chunk_y=2
	`, created.ID).Scan(&legacyVersion); err != nil {
		t.Fatalf("read legacy chunk version after rejected bridge write: %v", err)
	}
	if legacyVersion != 2 {
		t.Fatalf("legacy chunk changed despite bridge conflict: version=%d, want 2", legacyVersion)
	}
	if err := db.QueryRowContext(ctx, `
		SELECT version FROM world_terrain_layer_chunks
		WHERE world_id=$1 AND layer_id=$2 AND chunk_x=-1 AND chunk_y=2
	`, created.ID, defaultLayerID).Scan(&persistedLayerVersion); err != nil {
		t.Fatalf("read default-layer chunk version after rejected bridge write: %v", err)
	}
	if persistedLayerVersion != 3 {
		t.Fatalf("default-layer chunk changed despite rejected bridge write: got %d, want 3", persistedLayerVersion)
	}

	input.ExpectedVersion = 0 // The existing legacy chunk is version 2.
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
