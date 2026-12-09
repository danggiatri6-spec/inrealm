package scenedelivery

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/danggiatri6-spec/inrealm/internal/world"
)

// ManifestV1Input is the deterministic, pinned input to the v1 package manifest.
// Asset bytes must already be immutable and their SHA-256 values verified by the
// caller before this function is used.
type ManifestV1Input struct {
	SceneID          string
	SceneVersion     string
	SceneFile        string
	SceneSHA256      string
	CoordinateSystem string
	CollisionFile    string
	CollisionSHA256  string
	HeightmapFile    string
	HeightmapSHA256  string
	SpawnX           float64
	SpawnY           float64
	SpawnZ           float64
	SpawnYaw         float64
	GroundZ          float64
	License          string
	Source           string
}

// BuildManifestV1 returns the exact stable JSON representation accepted by the
// Scene Delivery v1 validator. It deliberately accepts no maps, URLs, timestamps,
// random identifiers or unpinned "latest" asset references.
func BuildManifestV1(input ManifestV1Input) ([]byte, error) {
	values := []*float64{
		&input.SpawnX, &input.SpawnY, &input.SpawnZ,
		&input.SpawnYaw, &input.GroundZ,
	}
	for _, value := range values {
		if math.IsNaN(*value) || math.IsInf(*value, 0) {
			return nil, errors.New("manifest spawn and ground values must be finite")
		}
		// Normalize negative zero so semantically identical inputs serialize
		// to identical bytes on every build.
		if *value == 0 {
			*value = 0
		}
	}

	manifest := manifestV1{
		SchemaVersion: 1,
		SceneID: input.SceneID,
		SceneVersion: input.SceneVersion,
		SceneFile: input.SceneFile,
		SceneSHA256: input.SceneSHA256,
		CoordinateSystem: input.CoordinateSystem,
		CollisionFile: input.CollisionFile,
		CollisionSHA256: input.CollisionSHA256,
		HeightmapFile: input.HeightmapFile,
		HeightmapSHA256: input.HeightmapSHA256,
		SpawnX: input.SpawnX,
		SpawnY: input.SpawnY,
		SpawnZ: input.SpawnZ,
		SpawnYaw: input.SpawnYaw,
		GroundZ: input.GroundZ,
		License: input.License,
		Source: input.Source,
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}

	claims := world.SceneDownloadGrantClaims{
		SceneID: input.SceneID,
		Version: input.SceneVersion,
	}
	if _, err := decodeManifest(data, claims); err != nil {
		return nil, err
	}
	return data, nil
}
