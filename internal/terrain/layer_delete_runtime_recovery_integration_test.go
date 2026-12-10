package terrain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

// This integration test proves the deletion tombstone is durable and ordered
// relative to runtime snapshots: an older snapshot still contains the layer,
// replay after that snapshot contains its deletion, and a newer snapshot does not.
func TestDeleteTerrainLayerRuntimeSnapshotAndReplay(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	var ownerID string
	if err := db.QueryRowContext(ctx,
		"INSERT INTO users(email,display_name) VALUES($1,$2) RETURNING id::text",
		"terrain-delete-recovery-"+suffix+"@example.test", "Terrain Delete Recovery",
	).Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}

	worldStore := world.SQLStore{DB: db}
	createdWorld, err := worldStore.Create(ctx, ownerID, world.CreateInput{
		Slug: "terrain-delete-recovery-" + strings.ReplaceAll(suffix, ".", "-"),
		Name: "Terrain Delete Recovery", Type: world.TypeResident, Visibility: world.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create world: %v", err)
	}
	active := world.StateActive
	if _, err := worldStore.Update(ctx, ownerID, createdWorld.ID, world.UpdateInput{State: &active}); err != nil {
		t.Fatalf("activate world: %v", err)
	}
	pkg, err := worldStore.PublishScenePackage(ctx, ownerID, createdWorld.ID, world.PublishScenePackageInput{
		SceneID: "terrain-delete-recovery", Version: "1", Name: "Terrain Delete Recovery",
		ManifestURL: "https://assets.example.test/terrain-delete-recovery/manifest.json",
		ManifestSHA256: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
	})
	if err != nil {
		t.Fatalf("publish scene package: %v", err)
	}
	entry, err := worldStore.EnterWorld(ctx, ownerID, createdWorld.ID, world.EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: world.RuntimeProtocolVersionForTest(),
	})
	if err != nil {
		t.Fatalf("enter runtime: %v", err)
	}

	store := SQLStore{DB: db, LayerEvents: world.TerrainReplication{DB: db}}
	layer, err := store.CreateLayer(ctx, ownerID, createdWorld.ID, CreateLayerInput{
		Name: "Recovery layer", ReferenceElevationM: 200, MinHeightOffsetM: -30, MaxHeightOffsetM: 80,
	})
	if err != nil {
		t.Fatalf("create terrain layer: %v", err)
	}

	before, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, entry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create pre-delete runtime snapshot: %v", err)
	}
	var beforePayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(before.SnapshotPayload, &beforePayload); err != nil {
		t.Fatalf("decode pre-delete snapshot: %v", err)
	}
	if !snapshotHasTerrainLayer(beforePayload, layer.ID) {
		t.Fatalf("pre-delete snapshot through sequence %d does not contain layer %s", before.ThroughSequence, layer.ID)
	}

	if err := store.DeleteLayer(ctx, ownerID, createdWorld.ID, layer.ID, layer.Version); err != nil {
		t.Fatalf("delete terrain layer: %v", err)
	}
	var eventSequence int64
	var eventPayload []byte
	if err := db.QueryRowContext(ctx, `
		SELECT sequence, payload FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.layer.deleted'
		ORDER BY sequence DESC LIMIT 1
	`, entry.WorldInstanceID).Scan(&eventSequence, &eventPayload); err != nil {
		t.Fatalf("read persisted layer deletion event: %v", err)
	}
	if eventSequence != before.ThroughSequence+1 {
		t.Fatalf("deletion event sequence=%d, pre-delete snapshot through=%d; want contiguous next sequence",
			eventSequence, before.ThroughSequence)
	}
	var deletion struct {
		WorldID string `json:"world_id"`
		LayerID string `json:"layer_id"`
		ResourceID string `json:"resource_id"`
		ResourceVersion uint64 `json:"resource_version"`
		FetchRequired bool `json:"fetch_required"`
	}
	if err := json.Unmarshal(eventPayload, &deletion); err != nil {
		t.Fatalf("decode deletion event: %v", err)
	}
	if deletion.WorldID != createdWorld.ID || deletion.LayerID != layer.ID ||
		deletion.ResourceID != layer.ID || deletion.ResourceVersion != layer.Version+1 || !deletion.FetchRequired {
		t.Fatalf("unexpected deletion tombstone payload: %+v", deletion)
	}

	replay, err := worldStore.ReplayRuntimeEvents(ctx, entry.SessionID, ownerID, before.ThroughSequence, 20)
	if err != nil {
		t.Fatalf("replay after pre-delete snapshot: %v", err)
	}
	if replay.SnapshotRequired || replay.LatestSequence != eventSequence {
		t.Fatalf("unexpected replay bounds after deletion: %+v", replay)
	}
	foundDeletion := false
	for _, event := range replay.Events {
		if event.Sequence == eventSequence && event.EventType == "terrain.layer.deleted" {
			foundDeletion = true
			if string(event.Payload) == "" {
				t.Fatal("deletion replay event has an empty payload")
			}
		}
	}
	if !foundDeletion {
		t.Fatalf("deletion event sequence %d was not replayed after snapshot: %+v", eventSequence, replay.Events)
	}

	after, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, entry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create post-delete runtime snapshot: %v", err)
	}
	if after.ThroughSequence != eventSequence {
		t.Fatalf("post-delete snapshot through=%d, deletion event sequence=%d", after.ThroughSequence, eventSequence)
	}
	var afterPayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(after.SnapshotPayload, &afterPayload); err != nil {
		t.Fatalf("decode post-delete snapshot: %v", err)
	}
	if snapshotHasTerrainLayer(afterPayload, layer.ID) {
		t.Fatalf("post-delete snapshot still contains deleted layer %s", layer.ID)
	}
	if len(afterPayload.TerrainLayers) == 0 {
		t.Fatal("post-delete snapshot unexpectedly omitted all terrain layers")
	}
}

func snapshotHasTerrainLayer(payload world.RuntimeSnapshotPayload, layerID string) bool {
	for _, layer := range payload.TerrainLayers {
		if layer.ID == layerID {
			return true
		}
	}
	return false
}

var _ = fmt.Sprintf
