package terrain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func TestWaterBodyPermissionsAndEventAtomicity(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := platform.OpenDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000000")
	createUser := func(label string) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx,
			"INSERT INTO users(email, display_name) VALUES($1,$2) RETURNING id::text",
			fmt.Sprintf("water-body-%s-%s@example.test", label, suffix), label).Scan(&id); err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		return id
	}
	ownerID := createUser("owner")
	strangerID := createUser("stranger")

	worldStore := world.SQLStore{DB: db}
	createdWorld, err := worldStore.Create(ctx, ownerID, world.CreateInput{
		Slug: "water-body-" + strings.ReplaceAll(time.Now().UTC().Format("150405.000000000"), ".", "-"),
		Name: "Water Body Security Test",
		Type: world.TypeResident,
		Visibility: world.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	store := SQLStore{DB: db}
	layers, err := store.ListLayers(ctx, ownerID, createdWorld.ID)
	if err != nil || len(layers) != 1 {
		t.Fatalf("list default terrain layer: layers=%+v err=%v", layers, err)
	}
	layerID := layers[0].ID
	geometry := map[string]any{
		"type": "LineString",
		"coordinates": []any{[]any{0.0, 0.0}, []any{10.0, 5.0}},
	}
	body, err := store.CreateWaterBody(ctx, ownerID, createdWorld.ID, layerID, CreateWaterBodyInput{
		Type: WaterRiver, Name: "Owner river", Geometry: geometry,
	})
	if err != nil {
		t.Fatalf("owner create water body: %v", err)
	}

	if _, _, err := store.ListWaterBodies(ctx, strangerID, createdWorld.ID, layerID, "", 50); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger list error=%v, want ErrForbidden", err)
	}
	if _, err := store.CreateWaterBody(ctx, strangerID, createdWorld.ID, layerID, CreateWaterBodyInput{
		Type: WaterRiver, Name: "Unauthorized river", Geometry: geometry,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger create error=%v, want ErrForbidden", err)
	}
	if _, err := store.UpdateWaterBody(ctx, strangerID, createdWorld.ID, layerID, body.ID, UpdateWaterBodyInput{
		ExpectedVersion: 1, Type: WaterRiver, Name: "Unauthorized update", Geometry: geometry,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger update error=%v, want ErrForbidden", err)
	}
	if err := store.DeleteWaterBody(ctx, strangerID, createdWorld.ID, layerID, body.ID, 1); !errors.Is(err, ErrForbidden) {
		t.Fatalf("private-world stranger delete error=%v, want ErrForbidden", err)
	}
	ownerBodies, _, err := store.ListWaterBodies(ctx, ownerID, createdWorld.ID, layerID, "", 50)
	if err != nil || len(ownerBodies) != 1 || ownerBodies[0].ID != body.ID || ownerBodies[0].Version != 1 {
		t.Fatalf("unauthorized operations changed owner water body: items=%+v err=%v", ownerBodies, err)
	}

	failingStore := SQLStore{DB: db, LayerEvents: failingLayerEventWriter{}}
	if _, err := failingStore.CreateWaterBody(ctx, ownerID, createdWorld.ID, layerID, CreateWaterBodyInput{
		Type: WaterRiver, Name: "Must roll back", Geometry: geometry,
	}); err == nil {
		t.Fatal("expected create event failure")
	}
	if _, err := failingStore.UpdateWaterBody(ctx, ownerID, createdWorld.ID, layerID, body.ID, UpdateWaterBodyInput{
		ExpectedVersion: 1, Type: WaterRiver, Name: "Must roll back", Geometry: geometry,
	}); err == nil {
		t.Fatal("expected update event failure")
	}
	if err := failingStore.DeleteWaterBody(ctx, ownerID, createdWorld.ID, layerID, body.ID, 1); err == nil {
		t.Fatal("expected delete event failure")
	}
	ownerBodies, _, err = store.ListWaterBodies(ctx, ownerID, createdWorld.ID, layerID, "", 50)
	if err != nil || len(ownerBodies) != 1 || ownerBodies[0].ID != body.ID ||
		ownerBodies[0].Version != 1 || ownerBodies[0].Name != "Owner river" {
		t.Fatalf("water body mutation escaped failed event transaction: items=%+v err=%v", ownerBodies, err)
	}
}
