package world

import (
	"encoding/json"
	"testing"
)

func TestTerrainChunkUpdatedPayloadIsBoundedInvalidation(t *testing.T) {
	payload, err := json.Marshal(terrainChunkUpdatedPayload{
		WorldID: "00000000-0000-4000-8000-000000000001",
		ChunkX: -2,
		ChunkY: 7,
		TerrainVersion: 4,
		SamplesPerSide: 129,
		ChunkWorldSize: 128,
		SampleSpacing: 1,
		FetchRequired: true,
	})
	if err != nil {
		t.Fatalf("marshal terrain update payload: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("unmarshal terrain update payload: %v", err)
	}
	for _, key := range []string{
		"world_id", "chunk_x", "chunk_y", "terrain_version",
		"samples_per_side", "chunk_world_size", "sample_spacing", "fetch_required",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("terrain update payload missing %q", key)
		}
	}
	if _, ok := decoded["elevations"]; ok {
		t.Fatal("terrain update event must not broadcast the full height array")
	}
	if decoded["fetch_required"] != true {
		t.Fatal("terrain update must direct clients to fetch the authoritative chunk")
	}
}
