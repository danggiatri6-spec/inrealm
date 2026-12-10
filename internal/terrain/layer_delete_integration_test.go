package terrain

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func TestDeleteTerrainLayerProtectsDefaultAndCascadesOwnedData(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	var ownerID, strangerID string
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		"terrain-delete-owner-"+suffix+"@example.test", "Terrain delete owner").Scan(&ownerID); err != nil { t.Fatalf("create owner: %v", err) }
	if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		"terrain-delete-stranger-"+suffix+"@example.test", "Terrain delete stranger").Scan(&strangerID); err != nil { t.Fatalf("create stranger: %v", err) }
	createdWorld, err := (world.SQLStore{DB: db}).Create(ctx, ownerID, world.CreateInput{
		Slug: "terrain-delete-"+strings.ReplaceAll(suffix, ".", "-"),
		Name: "Terrain Layer Delete Test", Type: world.TypeResident, Visibility: world.VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }

	store := SQLStore{DB: db, LayerEvents: world.TerrainReplication{DB: db}}
	layers, err := store.ListLayers(ctx, ownerID, createdWorld.ID)
	if err != nil || len(layers) != 1 { t.Fatalf("load default layer: layers=%+v err=%v", layers, err) }
	defaultLayer := layers[0]
	if err := store.DeleteLayer(ctx, ownerID, createdWorld.ID, defaultLayer.ID, defaultLayer.Version); !errors.Is(err, ErrDefaultLayerCannotDelete) {
		t.Fatalf("default layer delete error=%v, want ErrDefaultLayerCannotDelete", err)
	}

	layer, err := store.CreateLayer(ctx, ownerID, createdWorld.ID, CreateLayerInput{
		Name: "Upper", ReferenceElevationM: 200, MinHeightOffsetM: -30, MaxHeightOffsetM: 80,
	})
	if err != nil { t.Fatalf("create deletable layer: %v", err) }
	if err := store.DeleteLayer(ctx, strangerID, createdWorld.ID, layer.ID, layer.Version); !errors.Is(err, ErrForbidden) {
		t.Fatalf("stranger delete error=%v, want ErrForbidden", err)
	}
	if err := store.DeleteLayer(ctx, ownerID, createdWorld.ID, layer.ID, layer.Version+1); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale delete error=%v, want ErrVersionConflict", err)
	}

	if _, err := store.PutLayerChunk(ctx, ownerID, createdWorld.ID, layer.ID, -1, 2, PutLayerChunkInput{
		ExpectedVersion: 0, SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{0, 1, 2, 3},
	}); err != nil { t.Fatalf("create layer chunk: %v", err) }
	if _, err := store.CreateWaterBody(ctx, ownerID, createdWorld.ID, layer.ID, CreateWaterBodyInput{
		Type: WaterLake, Name: "Upper lake",
		Geometry: map[string]any{"type":"Polygon","coordinates": []any{[]any{
			[]any{0.0,0.0}, []any{10.0,0.0}, []any{10.0,10.0}, []any{0.0,0.0},
		}}},
	}); err != nil { t.Fatalf("create layer water body: %v", err) }

	failingStore := SQLStore{DB: db, LayerEvents: failingLayerEventWriter{}}
	if err := failingStore.DeleteLayer(ctx, ownerID, createdWorld.ID, layer.ID, layer.Version); err == nil {
		t.Fatal("expected deletion event failure")
	}
	var stillExists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2)", createdWorld.ID, layer.ID).Scan(&stillExists); err != nil {
		t.Fatalf("check rollback layer: %v", err)
	}
	if !stillExists { t.Fatal("layer deletion escaped failed event transaction") }

	if err := store.DeleteLayer(ctx, ownerID, createdWorld.ID, layer.ID, layer.Version); err != nil {
		t.Fatalf("delete terrain layer: %v", err)
	}
	for _, table := range []string{"world_terrain_layer_chunks", "world_terrain_layer_water", "world_water_bodies"} {
		query := fmt.Sprintf("SELECT count(*) FROM %s WHERE world_id=$1 AND layer_id=$2", table)
		var count int
		if err := db.QueryRowContext(ctx, query, createdWorld.ID, layer.ID).Scan(&count); err != nil { t.Fatalf("count %s: %v", table, err) }
		if count != 0 { t.Fatalf("%s retained %d rows after layer deletion", table, count) }
	}
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM world_terrain_layers WHERE world_id=$1 AND id=$2)", createdWorld.ID, defaultLayer.ID).Scan(&stillExists); err != nil {
		t.Fatalf("check default layer after deletion: %v", err)
	}
	if !stillExists { t.Fatal("default layer was removed while deleting a non-default layer") }
}
