package landimpact

import (
	"fmt"
	"math"
	"strings"
)

const (
	ProfileSL = "second-life"
	ProfileVersion2024 = "sl-li-2024-04"
)

// Calculate applies the SL-compatible linkset selection rule:
// legacy eligible prim-only linksets use prim count; modern-path linksets use
// max(Download Weight, Physics Weight, Server Weight), rounded to a whole LI.
//
// This function deliberately does not derive modern weights from GLB data.
// Unknown or untrusted modern inputs return ErrUnknownWeights and are never
// interpreted as zero cost.
func Calculate(input Input) (Result, error) {
	if strings.TrimSpace(input.Profile.ID) == "" || strings.TrimSpace(input.Profile.Version) == "" {
		return Result{}, fmt.Errorf("%w: profile id and version are required", ErrInvalidInput)
	}
	if input.Profile.ID != ProfileSL {
		return Result{}, ErrUnsupportedProfile
	}
	if input.Profile.Version != ProfileVersion2024 {
		return Result{}, ErrUnsupportedProfile
	}
	if input.PrimCount == 0 {
		return Result{}, fmt.Errorf("%w: linkset must contain at least one prim", ErrInvalidInput)
	}
	if input.PhysicsShape == "" {
		input.PhysicsShape = PhysicsShapePrim
	}
	if input.RootPhysicsShape == "" {
		input.RootPhysicsShape = PhysicsShapePrim
		if input.PrimCount == 1 {
			input.RootPhysicsShape = input.PhysicsShape
		}
	}
	if input.RootPhysicsShape != PhysicsShapePrim && input.RootPhysicsShape != PhysicsShapeConvexHull {
		return Result{}, fmt.Errorf("%w: root prim must use Prim or Convex Hull physics", ErrInvalidInput)
	}
	if input.PhysicsShape != PhysicsShapePrim && input.PhysicsShape != PhysicsShapeConvexHull && input.PhysicsShape != PhysicsShapeNone {
		return Result{}, fmt.Errorf("%w: unknown physics shape %q", ErrInvalidInput, input.PhysicsShape)
	}
	modern := input.HasMesh ||
		input.PhysicsShape != PhysicsShapePrim ||
		input.RootPhysicsShape != PhysicsShapePrim ||
		input.UsesNormalOrSpecularMap

	if !modern {
		return Result{
			Known: true,
			ModernPath: false,
			UnroundedWeight: float64(input.PrimCount),
			LandImpact: uint64(input.PrimCount),
			ProfileID: input.Profile.ID,
			ProfileVersion: input.Profile.Version,
			WeightSource: "legacy-prim-count",
		}, nil
	}

	if !input.WeightsAvailable || strings.TrimSpace(input.WeightSource) == "" {
		return Result{}, ErrUnknownWeights
	}
	weights := []float64{input.DownloadWeight, input.PhysicsWeight, input.ServerWeight}
	for _, weight := range weights {
		if math.IsNaN(weight) || math.IsInf(weight, 0) || weight < 0 {
			return Result{}, fmt.Errorf("%w: weights must be finite and non-negative", ErrInvalidInput)
		}
	}

	maxWeight := math.Max(input.DownloadWeight, math.Max(input.PhysicsWeight, input.ServerWeight))
	if maxWeight >= math.Exp2(64) {
		return Result{}, fmt.Errorf("%w: land impact exceeds supported range", ErrInvalidInput)
	}

	// SL's published examples use nearest-whole-number LI. Go's math.Round
	// rounds exact halves away from zero; retain the profile version so this
	// tie behavior can be revised if authoritative SL fixtures prove otherwise.
	return Result{
		Known: true,
		ModernPath: true,
		UnroundedWeight: maxWeight,
		DownloadWeight: input.DownloadWeight,
		PhysicsWeight: input.PhysicsWeight,
		ServerWeight: input.ServerWeight,
		LandImpact: maxUint64(1, uint64(math.Round(maxWeight))),
		ProfileID: input.Profile.ID,
		ProfileVersion: input.Profile.Version,
		WeightSource: input.WeightSource,
	}, nil
}


func maxUint64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}
