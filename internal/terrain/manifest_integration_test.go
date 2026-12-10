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

func TestTerrainManifestSnapshotAndPermissions(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil { t.Fatalf("open database: %v", err) }
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil { t.Fatalf("migrate: %v", err) }

	suffix := strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "-")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, "INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("manifest-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID, strangerID := createUser("owner"), createUser("stranger")
	worldStore := world.SQLStore{DB: db}
	created, err := worldStore.Create(ctx, ownerID, world.CreateInput{
		Slug: "manifest-" + suffix, Name: "Terrain Manifest Test",
		Type: world.TypeResident, Visibility: world.VisibilityPrivate,
	})
	if err != nil { t.Fatalf("create world: %v", err) }
	store := SQLStore{DB: db}

	layers, err := store.ListLayers(ctx, ownerID, created.ID)
	if err != nil || len(layers) != 1 { t.Fatalf("list default layer: layers=%+v err=%v", layers, err) }
	layer := layers[0]
	chunk, err := store.PutLayerChunk(ctx, ownerID, created.ID, layer.ID, -2, 3, PutLayerChunkInput{
		SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{0, 1, 2, 3},
	})
	if err != nil { t.Fatalf("create layer chunk: %v", err) }
	water, err := store.PutWaterConfig(ctx, ownerID, created.ID, layer.ID, 1, 15)
	if err != nil { t.Fatalf("update water config: %v", err) }
	body, err := store.CreateWaterBody(ctx, ownerID, created.ID, layer.ID, CreateWaterBodyInput{
		Type: WaterLake, Name: "Manifest Lake",
		Geometry: map[string]any{"type":"Polygon","coordinates":[]any{[]any{
			[]any{0.0,0.0},[]any{0.0,10.0},[]any{10.0,10.0},[]any{0.0,0.0},
		}}},
	})
	if err != nil { t.Fatalf("create water body: %v", err) }

	batch, err := store.GetLayerChunks(ctx, ownerID, created.ID, layer.ID, -4, 4, 0, 6)
	if err != nil { t.Fatalf("read terrain chunk batch: %v", err) }
	if len(batch) != 1 || batch[0].Version != chunk.Version || batch[0].HeightOffsets[3] != 3 {
		t.Fatalf("unexpected batch terrain chunk result: %+v", batch)
	}
	if _, err := store.GetLayerChunks(ctx, strangerID, created.ID, layer.ID, -4, 4, 0, 6); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger batch read error=%v, want ErrForbidden", err)
	}
	manifest, err := store.GetTerrainManifest(ctx, ownerID, created.ID)
	if err != nil { t.Fatalf("get terrain manifest: %v", err) }
	if manifest.WorldID != created.ID || len(manifest.Layers) != 1 { t.Fatalf("unexpected manifest envelope: %+v", manifest) }
	got := manifest.Layers[0]
	if got.Layer.ID != layer.ID || got.WaterConfig.WaterConfigVersion != water.WaterConfigVersion ||
		got.WaterConfig.SurfaceElevationM != water.SurfaceElevationM {
		t.Fatalf("manifest water/layer metadata mismatch: %+v", got)
	}
	if len(got.Chunks) != 1 || got.Chunks[0].ChunkX != -2 || got.Chunks[0].ChunkY != 3 || got.Chunks[0].Version != chunk.Version {
		t.Fatalf("manifest chunk revision mismatch: %+v", got.Chunks)
	}
	if len(got.WaterBodies) != 1 || got.WaterBodies[0].ID != body.ID || got.WaterBodies[0].Version != body.Version {
		t.Fatalf("manifest water body revision mismatch: %+v", got.WaterBodies)
	}
	if _, err := store.GetTerrainManifest(ctx, strangerID, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger manifest error=%v, want ErrForbidden", err)
	}
}
