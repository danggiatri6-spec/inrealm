package terrain

import (
	"errors"
	"math"
	"strings"
)

type Layer struct {
	ID                  string  `json:"id"`
	WorldID             string  `json:"world_id"`
	Name                string  `json:"name"`
	ReferenceElevationM float64 `json:"reference_elevation_m"`
	MinHeightOffsetM    float64 `json:"min_height_offset_m"`
	MaxHeightOffsetM    float64 `json:"max_height_offset_m"`
	Version             uint64  `json:"version"`
}

type CreateLayerInput struct {
	Name                string  `json:"name"`
	ReferenceElevationM float64 `json:"reference_elevation_m"`
	MinHeightOffsetM    float64 `json:"min_height_offset_m"`
	MaxHeightOffsetM    float64 `json:"max_height_offset_m"`
}

type LayerChunk struct {
	WorldID        string    `json:"world_id"`
	LayerID        string    `json:"layer_id"`
	ChunkX         int32     `json:"chunk_x"`
	ChunkY         int32     `json:"chunk_y"`
	SamplesPerSide uint32    `json:"samples_per_side"`
	ChunkWorldSize float64   `json:"chunk_world_size"`
	SampleSpacing  float64   `json:"sample_spacing"`
	HeightOffsets  []float64 `json:"height_offsets"`
	Version        uint64    `json:"version"`
}

type WaterConfig struct {
	WorldID             string  `json:"world_id"`
	LayerID             string  `json:"layer_id"`
	SurfaceElevationM   float64 `json:"surface_elevation_m"`
	WaterConfigVersion  uint64  `json:"water_config_version"`
}

type WaterType string

const (
	WaterRiver WaterType = "river"
	WaterLake  WaterType = "lake"
	WaterOcean WaterType = "ocean"
)

type WaterBody struct {
	ID       string         `json:"id"`
	WorldID  string         `json:"world_id"`
	LayerID  string         `json:"layer_id"`
	Type     WaterType      `json:"water_type"`
	Name     string         `json:"name"`
	Geometry map[string]any `json:"geometry"`
	Version  uint64         `json:"version"`
}

func ValidateCreateLayerInput(in CreateLayerInput) error {
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 120 {
		return errors.New("name must contain 1 to 120 characters")
	}
	if !finite(in.ReferenceElevationM) || !finite(in.MinHeightOffsetM) || !finite(in.MaxHeightOffsetM) {
		return errors.New("layer elevations must be finite numbers")
	}
	if in.MinHeightOffsetM >= in.MaxHeightOffsetM {
		return errors.New("min_height_offset_m must be less than max_height_offset_m")
	}
	return nil
}

func ValidateLayerChunk(in LayerChunk, layer Layer) error {
	if in.LayerID != layer.ID || in.WorldID != layer.WorldID {
		return errors.New("terrain chunk does not belong to the selected layer")
	}
	if in.SamplesPerSide < 2 || in.SamplesPerSide > 129 {
		return errors.New("samples_per_side must be between 2 and 129")
	}
	if !finitePositive(in.ChunkWorldSize) || !finitePositive(in.SampleSpacing) {
		return errors.New("chunk_world_size and sample_spacing must be finite, positive and below 1000000")
	}
	span := float64(in.SamplesPerSide-1) * in.SampleSpacing
	if math.Abs(span-in.ChunkWorldSize) > math.Max(0.0001, in.ChunkWorldSize*0.000001) {
		return errors.New("sample_spacing must span exactly one chunk")
	}
	if len(in.HeightOffsets) != int(in.SamplesPerSide)*int(in.SamplesPerSide) {
		return errors.New("height_offsets length must equal samples_per_side squared")
	}
	for _, h := range in.HeightOffsets {
		if !finite(h) || h < layer.MinHeightOffsetM || h > layer.MaxHeightOffsetM {
			return errors.New("height offset is non-finite or outside the layer's configured range")
		}
	}
	return nil
}

func ValidateWaterConfig(in WaterConfig) error {
	if strings.TrimSpace(in.WorldID) == "" || strings.TrimSpace(in.LayerID) == "" {
		return errors.New("world_id and layer_id are required")
	}
	if !finite(in.SurfaceElevationM) {
		return errors.New("surface_elevation_m must be finite")
	}
	return nil
}

// WorldElevationM converts a layer-relative terrain sample into absolute Scene elevation.
func (layer Layer) WorldElevationM(heightOffsetM float64) (float64, error) {
	if !finite(layer.ReferenceElevationM) || !finite(heightOffsetM) {
		return 0, errors.New("layer reference elevation and height offset must be finite")
	}
	if heightOffsetM < layer.MinHeightOffsetM || heightOffsetM > layer.MaxHeightOffsetM {
		return 0, errors.New("height offset is outside the layer's configured range")
	}
	elevation := layer.ReferenceElevationM + heightOffsetM
	if !finite(elevation) {
		return 0, errors.New("absolute terrain elevation must be finite")
	}
	return elevation, nil
}

// WaterDepthAtOffset derives wet/dry state from a layer-relative terrain sample
// and that layer's absolute water-surface elevation. A zero depth is dry.
func (layer Layer) WaterDepthAtOffset(heightOffsetM, waterSurfaceElevationM float64) (float64, error) {
	terrainElevation, err := layer.WorldElevationM(heightOffsetM)
	if err != nil {
		return 0, err
	}
	if !finite(waterSurfaceElevationM) {
		return 0, errors.New("water surface elevation must be finite")
	}
	return WaterDepth(terrainElevation, waterSurfaceElevationM), nil
}

func WaterDepth(terrainWorldElevationM, waterSurfaceElevationM float64) float64 {
	if !finite(terrainWorldElevationM) || !finite(waterSurfaceElevationM) {
		return 0
	}
	depth := waterSurfaceElevationM - terrainWorldElevationM
	if depth <= 0 {
		return 0
	}
	return depth
}

func ValidateWaterType(t WaterType) error {
	switch t {
	case WaterRiver, WaterLake, WaterOcean:
		return nil
	default:
		return errors.New("water_type must be river, lake or ocean")
	}
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

