package landimpact

import (
	"errors"
	"math"
	"testing"
)

func baseInput() Input {
	return Input{
		Profile: Profile{ID: ProfileSL, Version: ProfileVersion2024},
		PrimCount: 1,
		PhysicsShape: PhysicsShapePrim,
	}
}

func TestLegacyPrimLinksetUsesPrimCount(t *testing.T) {
	input := baseInput()
	input.PrimCount = 7

	got, err := Calculate(input)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Known || got.ModernPath || got.LandImpact != 7 {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestModernPathUsesMaximumWeightAndRounds(t *testing.T) {
	input := baseInput()
	input.HasMesh = true
	input.WeightsAvailable = true
	input.WeightSource = "trusted-sl-import-fixture"
	input.DownloadWeight = 1.48
	input.PhysicsWeight = 1.52
	input.ServerWeight = 1.1

	got, err := Calculate(input)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ModernPath || got.LandImpact != 2 || got.UnroundedWeight != 1.52 {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestModernPathWithoutTrustedWeightsFailsClosed(t *testing.T) {
	input := baseInput()
	input.HasMesh = true

	_, err := Calculate(input)
	if !errors.Is(err, ErrUnknownWeights) {
		t.Fatalf("expected ErrUnknownWeights, got %v", err)
	}
}

func TestNormalMapTriggersModernPath(t *testing.T) {
	input := baseInput()
	input.UsesNormalOrSpecularMap = true
	input.WeightsAvailable = true
	input.WeightSource = "fixture"
	input.DownloadWeight = 0.2
	input.PhysicsWeight = 0.3
	input.ServerWeight = 0.4

	got, err := Calculate(input)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ModernPath || got.LandImpact != 1 {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestInvalidWeightsRejected(t *testing.T) {
	for _, value := range []float64{-0.1, math.NaN(), math.Inf(1)} {
		input := baseInput()
		input.HasMesh = true
		input.WeightsAvailable = true
		input.WeightSource = "fixture"
		input.DownloadWeight = value
		input.PhysicsWeight = 1
		input.ServerWeight = 1

		if _, err := Calculate(input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %v, got %v", value, err)
		}
	}
}

func TestRootPrimCannotUsePhysicsNone(t *testing.T) {
	input := baseInput()
	input.PhysicsShape = PhysicsShapeNone

	if _, err := Calculate(input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
}

func TestUnsupportedProfileRejected(t *testing.T) {
	input := baseInput()
	input.Profile.ID = "other"

	if _, err := Calculate(input); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("expected ErrUnsupportedProfile, got %v", err)
	}
}

func TestChildPhysicsNoneTriggersModernPathButRootMustRemainPhysical(t *testing.T) {
	input := baseInput()
	input.PrimCount = 2
	input.PhysicsShape = PhysicsShapeNone
	input.RootPhysicsShape = PhysicsShapeConvexHull
	input.WeightsAvailable = true
	input.WeightSource = "fixture"
	input.DownloadWeight = 0.2
	input.PhysicsWeight = 0.3
	input.ServerWeight = 0.4

	got, err := Calculate(input)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ModernPath || got.LandImpact != 1 {
		t.Fatalf("unexpected result: %+v", got)
	}
}

 
func TestUnsupportedProfileVersionRejected(t *testing.T) {
	input := baseInput()
	input.Profile.Version = "unknown-future-version"
	if _, err := Calculate(input); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("expected ErrUnsupportedProfile, got %v", err)
	}
}

func TestModernWeightOverflowRejected(t *testing.T) {
	input := baseInput()
	input.HasMesh = true
	input.WeightsAvailable = true
	input.WeightSource = "fixture"
	input.DownloadWeight = math.Exp2(64)
	input.PhysicsWeight = 1
	input.ServerWeight = 1
	if _, err := Calculate(input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for overflowing weight, got %v", err)
	}
}
