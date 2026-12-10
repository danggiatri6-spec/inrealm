package terrain

import (
	"context"
	"encoding/json"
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
		ScenePackageID: pkg.ID, RoomKey: "main", ProtocolVersion: 1,
	})
	if err != nil {
		t.Fatalf("enter runtime: %v", err)
	}

	// A second running room must receive its own durable deletion event and
	// maintain an independent sequence/snapshot recovery boundary.
	secondEntry, err := worldStore.EnterWorld(ctx, ownerID, createdWorld.ID, world.EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "side", ProtocolVersion: 1,
	})
	if err != nil {
		t.Fatalf("enter second runtime room: %v", err)
	}
	if secondEntry.WorldInstanceID == entry.WorldInstanceID {
		t.Fatal("different room keys must create independent runtime instances")
	}
	sleepingEntry, err := worldStore.EnterWorld(ctx, ownerID, createdWorld.ID, world.EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "sleeping", ProtocolVersion: 1,
	})
	if err != nil {
		t.Fatalf("enter sleeping test room: %v", err)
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

	secondBefore, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, secondEntry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create second-room pre-delete snapshot: %v", err)
	}
	var secondBeforePayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(secondBefore.SnapshotPayload, &secondBeforePayload); err != nil {
		t.Fatalf("decode second-room pre-delete snapshot: %v", err)
	}
	if !snapshotHasTerrainLayer(secondBeforePayload, layer.ID) {
		t.Fatalf("second-room pre-delete snapshot does not contain layer %s", layer.ID)
	}

	// Simulate the runtime scheduler putting this room to sleep after its last
	// complete snapshot. A terrain mutation must still advance its durable log.
	sleepingBefore, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, sleepingEntry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create sleeping-room pre-delete snapshot: %v", err)
	}
	var sleepingBeforePayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(sleepingBefore.SnapshotPayload, &sleepingBeforePayload); err != nil {
		t.Fatalf("decode sleeping-room pre-delete snapshot: %v", err)
	}
	if !snapshotHasTerrainLayer(sleepingBeforePayload, layer.ID) {
		t.Fatalf("sleeping-room pre-delete snapshot does not contain layer %s", layer.ID)
	}
	if _, err := db.ExecContext(ctx, "UPDATE world_instances SET status='sleeping' WHERE id=$1", sleepingEntry.WorldInstanceID); err != nil {
		t.Fatalf("put runtime instance to sleep: %v", err)
	}

	// Legacy terrain writes mirror into the default layer. They must also
	// advance the sleeping instance's durable event sequence, even though no
	// live socket notification is sent until the instance wakes.
	legacyStore := SQLStore{DB: db}
	legacyChunk, err := legacyStore.PutChunkWithEvent(ctx, ownerID, createdWorld.ID, 0, 0, PutChunkInput{
		ExpectedVersion: 0, SamplesPerSide: 2, ChunkWorldSize: 16, SampleSpacing: 16,
		Elevations: []float64{0, 1, 2, 3},
	}, world.TerrainReplication{DB: db})
	if err != nil {
		t.Fatalf("write legacy terrain chunk while instance sleeps: %v", err)
	}
	var sleepingChunkEventSequence int64
	if err := db.QueryRowContext(ctx, `
		SELECT sequence FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.chunk.updated'
		ORDER BY sequence DESC LIMIT 1
	`, sleepingEntry.WorldInstanceID).Scan(&sleepingChunkEventSequence); err != nil {
		t.Fatalf("read sleeping legacy terrain event: %v", err)
	}
	if sleepingChunkEventSequence != sleepingBefore.ThroughSequence+1 {
		t.Fatalf("sleeping legacy terrain event sequence=%d, snapshot through=%d",
			sleepingChunkEventSequence, sleepingBefore.ThroughSequence)
	}
	if legacyChunk.Version != 1 {
		t.Fatalf("legacy terrain chunk version=%d, want 1", legacyChunk.Version)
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

	var secondEventSequence int64
	if err := db.QueryRowContext(ctx, `
		SELECT sequence FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.layer.deleted'
		ORDER BY sequence DESC LIMIT 1
	`, secondEntry.WorldInstanceID).Scan(&secondEventSequence); err != nil {
		t.Fatalf("read second-room layer deletion event: %v", err)
	}
	if secondEventSequence != secondBefore.ThroughSequence+1 {
		t.Fatalf("second-room deletion sequence=%d, snapshot through=%d",
			secondEventSequence, secondBefore.ThroughSequence)
	}
	var sleepingEventSequence int64
	if err := db.QueryRowContext(ctx, `
		SELECT sequence FROM world_instance_events
		WHERE instance_id=$1 AND event_type='terrain.layer.deleted'
		ORDER BY sequence DESC LIMIT 1
	`, sleepingEntry.WorldInstanceID).Scan(&sleepingEventSequence); err != nil {
		t.Fatalf("read sleeping-room layer deletion event: %v", err)
	}
	if sleepingEventSequence != sleepingBefore.ThroughSequence+1 {
		t.Fatalf("sleeping-room deletion sequence=%d, snapshot through=%d",
			sleepingEventSequence, sleepingBefore.ThroughSequence)
	}
	// Retention may prune only through the last valid snapshot. The deletion
	// tombstone is newer than that snapshot and must survive until replay.
	_, safeThrough, err := worldStore.PruneRuntimeEvents(ctx, sleepingEntry.WorldInstanceID)
	if err != nil {
		t.Fatalf("prune sleeping-room runtime events: %v", err)
	}
	if safeThrough >= sleepingEventSequence {
		t.Fatalf("retention advanced through %d and would remove sleeping deletion event %d",
			safeThrough, sleepingEventSequence)
	}
	var retainedDeletionCount int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM world_instance_events
		WHERE instance_id=$1 AND sequence=$2 AND event_type='terrain.layer.deleted'
	`, sleepingEntry.WorldInstanceID, sleepingEventSequence).Scan(&retainedDeletionCount); err != nil {
		t.Fatalf("verify sleeping deletion event retention: %v", err)
	}
	if retainedDeletionCount != 1 {
		t.Fatalf("sleeping deletion event was not retained; count=%d", retainedDeletionCount)
	}
	wokenEntry, err := worldStore.EnterWorld(ctx, ownerID, createdWorld.ID, world.EnterWorldInput{
		ScenePackageID: pkg.ID, RoomKey: "sleeping", ProtocolVersion: 1,
	})
	if err != nil {
		t.Fatalf("wake runtime instance through normal World Enter: %v", err)
	}
	if wokenEntry.WorldInstanceID != sleepingEntry.WorldInstanceID {
		t.Fatalf("wake created a different runtime instance: old=%s new=%s",
			sleepingEntry.WorldInstanceID, wokenEntry.WorldInstanceID)
	}
	if wokenEntry.SessionID != sleepingEntry.SessionID {
		t.Fatalf("wake did not reuse the resumable user session: old=%s new=%s",
			sleepingEntry.SessionID, wokenEntry.SessionID)
	}
	sleepingReplay, err := worldStore.ReplayRuntimeEvents(ctx, wokenEntry.SessionID, ownerID, sleepingBefore.ThroughSequence, 20)
	if err != nil {
		t.Fatalf("replay sleeping-room events after wake: %v", err)
	}
	sleepingFoundDeletion := false
	for _, event := range sleepingReplay.Events {
		if event.Sequence == sleepingEventSequence && event.EventType == "terrain.layer.deleted" {
			sleepingFoundDeletion = true
		}
	}
	if !sleepingFoundDeletion {
		t.Fatalf("sleeping-room deletion event sequence %d was not replayed after wake: %+v",
			sleepingEventSequence, sleepingReplay.Events)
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

	secondReplay, err := worldStore.ReplayRuntimeEvents(ctx, secondEntry.SessionID, ownerID, secondBefore.ThroughSequence, 20)
	if err != nil {
		t.Fatalf("replay second-room events after pre-delete snapshot: %v", err)
	}
	secondFoundDeletion := false
	for _, event := range secondReplay.Events {
		if event.Sequence == secondEventSequence && event.EventType == "terrain.layer.deleted" {
			secondFoundDeletion = true
		}
	}
	if !secondFoundDeletion {
		t.Fatalf("second-room deletion event sequence %d was not replayed: %+v", secondEventSequence, secondReplay.Events)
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

	sleepingAfter, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, sleepingEntry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create sleeping-room post-wake snapshot: %v", err)
	}
	if sleepingAfter.ThroughSequence != sleepingEventSequence {
		t.Fatalf("sleeping-room post-wake snapshot through=%d, deletion event sequence=%d",
			sleepingAfter.ThroughSequence, sleepingEventSequence)
	}
	var sleepingAfterPayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(sleepingAfter.SnapshotPayload, &sleepingAfterPayload); err != nil {
		t.Fatalf("decode sleeping-room post-wake snapshot: %v", err)
	}
	if snapshotHasTerrainLayer(sleepingAfterPayload, layer.ID) {
		t.Fatalf("sleeping-room post-wake snapshot still contains deleted layer %s", layer.ID)
	}

	secondAfter, err := worldStore.CreateRuntimeSnapshot(ctx, ownerID, secondEntry.WorldInstanceID)
	if err != nil {
		t.Fatalf("create second-room post-delete snapshot: %v", err)
	}
	var secondAfterPayload world.RuntimeSnapshotPayload
	if err := json.Unmarshal(secondAfter.SnapshotPayload, &secondAfterPayload); err != nil {
		t.Fatalf("decode second-room post-delete snapshot: %v", err)
	}
	if snapshotHasTerrainLayer(secondAfterPayload, layer.ID) {
		t.Fatalf("second-room post-delete snapshot still contains deleted layer %s", layer.ID)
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

