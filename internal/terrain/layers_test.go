package terrain

import "testing"

func TestLayerHeightRangeValidation(t *testing.T) {
	valid := CreateLayerInput{Name: "Upper land", ReferenceElevationM: 200, MinHeightOffsetM: -30, MaxHeightOffsetM: 80}
	if err := ValidateCreateLayerInput(valid); err != nil { t.Fatalf("valid layer rejected: %v", err) }
	valid.MinHeightOffsetM = 80
	if err := ValidateCreateLayerInput(valid); err == nil { t.Fatal("expected inverted range to be rejected") }
}

func TestLayerChunkUsesIndependentLayerRange(t *testing.T) {
	layer := Layer{ID: "layer-a", WorldID: "world-a", MinHeightOffsetM: -30, MaxHeightOffsetM: 80}
	chunk := LayerChunk{WorldID:"world-a", LayerID:"layer-a", SamplesPerSide:2, ChunkWorldSize:10, SampleSpacing:10, HeightOffsets:[]float64{-30,0,80,25}}
	if err := ValidateLayerChunk(chunk, layer); err != nil { t.Fatalf("valid chunk rejected: %v", err) }
	chunk.HeightOffsets[2] = 81
	if err := ValidateLayerChunk(chunk, layer); err == nil { t.Fatal("height outside layer range was accepted") }
	chunk.LayerID = "layer-b"
	if err := ValidateLayerChunk(chunk, layer); err == nil { t.Fatal("chunk for another layer was accepted") }
}

func TestWaterDepthIsDerivedAndNeverNegative(t *testing.T) {
	cases := []struct{ terrain, water, want float64 }{
		{170, 200, 30},
		{200, 200, 0},
		{210, 200, 0},
	}
	for _, tc := range cases {
		if got := WaterDepth(tc.terrain, tc.water); got != tc.want { t.Fatalf("WaterDepth(%v,%v)=%v want %v",tc.terrain,tc.water,got,tc.want) }
	}
}

func TestWaterTypeValidation(t *testing.T) {
	for _, valid := range []WaterType{WaterRiver, WaterLake, WaterOcean} {
		if err := ValidateWaterType(valid); err != nil { t.Fatalf("valid water type %q rejected: %v", valid, err) }
	}
	if err := ValidateWaterType("pond"); err == nil { t.Fatal("unknown water type must be rejected") }
}

func TestLayerRelativeElevationAndWaterDepth(t *testing.T) {
	layer := Layer{
		ID: "upper", WorldID: "world", ReferenceElevationM: 200,
		MinHeightOffsetM: -30, MaxHeightOffsetM: 80,
	}
	elevation, err := layer.WorldElevationM(-30)
	if err != nil || elevation != 170 {
		t.Fatalf("WorldElevationM(-30) = %v, %v; want 170, nil", elevation, err)
	}
	depth, err := layer.WaterDepthAtOffset(-30, 200)
	if err != nil || depth != 30 {
		t.Fatalf("WaterDepthAtOffset(-30, 200) = %v, %v; want 30, nil", depth, err)
	}
	depth, err = layer.WaterDepthAtOffset(80, 200)
	if err != nil || depth != 0 {
		t.Fatalf("above-water terrain depth = %v, %v; want 0, nil", depth, err)
	}
	if _, err := layer.WorldElevationM(81); err == nil {
		t.Fatal("height offset outside the layer range was accepted")
	}
}
