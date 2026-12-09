package scenedelivery

import (
	"bytes"
	"math"
	"testing"
)

func validManifestInput() ManifestV1Input {
	return ManifestV1Input{
		SceneID: "forest", SceneVersion: "1.2.0",
		SceneFile: "scene/main.glb",
		SceneSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CoordinateSystem: "gltf_y_up",
		SpawnX: 1.25, SpawnY: -2.5, SpawnZ: 3,
		SpawnYaw: 0.75, GroundZ: -0.25,
		License: "CC0-1.0", Source: "creator-project:revision-7",
	}
}

func TestBuildManifestV1IsDeterministic(t *testing.T) {
	input := validManifestInput()
	first, err := BuildManifestV1(input)
	if err != nil { t.Fatalf("build first manifest: %v", err) }
	second, err := BuildManifestV1(input)
	if err != nil { t.Fatalf("build second manifest: %v", err) }
	if !bytes.Equal(first, second) {
		t.Fatalf("same pinned input produced different bytes:\n%s\n%s", first, second)
	}
	if len(first) == 0 { t.Fatal("manifest must not be empty") }
}

func TestBuildManifestV1NormalizesNegativeZero(t *testing.T) {
	input := validManifestInput()
	input.SpawnX = math.Copysign(0, -1)
	negativeZero, err := BuildManifestV1(input)
	if err != nil { t.Fatal(err) }
	input.SpawnX = 0
	positiveZero, err := BuildManifestV1(input)
	if err != nil { t.Fatal(err) }
	if !bytes.Equal(negativeZero, positiveZero) {
		t.Fatalf("negative zero changed canonical manifest bytes: %s != %s", negativeZero, positiveZero)
	}
}

func TestBuildManifestV1SupportsPinnedOptionalAssets(t *testing.T) {
	input := validManifestInput()
	input.CollisionFile = "physics/collision.csv"
	input.CollisionSHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	input.HeightmapFile = "terrain/heightmap.csv"
	input.HeightmapSHA256 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	if _, err := BuildManifestV1(input); err != nil {
		t.Fatalf("build manifest with optional assets: %v", err)
	}
}

func TestBuildManifestV1RejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name string
		edit func(*ManifestV1Input)
	}{
		{"non-finite spawn", func(in *ManifestV1Input) { in.SpawnY = math.NaN() }},
		{"infinite ground", func(in *ManifestV1Input) { in.GroundZ = math.Inf(1) }},
		{"path traversal", func(in *ManifestV1Input) { in.SceneFile = "../outside.glb" }},
		{"invalid digest", func(in *ManifestV1Input) { in.SceneSHA256 = "not-a-digest" }},
		{"unsupported coordinates", func(in *ManifestV1Input) { in.CoordinateSystem = "world_xyz" }},
		{"missing license", func(in *ManifestV1Input) { in.License = "" }},
		{"collision without digest", func(in *ManifestV1Input) { in.CollisionFile = "physics/collision.csv" }},
		{"heightmap digest without file", func(in *ManifestV1Input) { in.HeightmapSHA256 = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validManifestInput()
			test.edit(&input)
			if _, err := BuildManifestV1(input); err == nil {
				t.Fatal("invalid manifest input unexpectedly accepted")
			}
		})
	}
}
