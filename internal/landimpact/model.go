package landimpact

import "errors"

var (
	ErrInvalidInput = errors.New("invalid land impact input")
	ErrUnknownWeights = errors.New("modern-path land impact requires trusted SL weight inputs")
	ErrUnsupportedProfile = errors.New("unsupported land impact profile")
)

// PhysicsShape mirrors the SL object physics-shape selector relevant to LI triggers.
type PhysicsShape string

const (
	PhysicsShapePrim PhysicsShape = "prim"
	PhysicsShapeConvexHull PhysicsShape = "convex_hull"
	PhysicsShapeNone PhysicsShape = "none"
)

// Profile identifies the compatibility rules used for a calculation.
// Version must be explicit so future SL rule changes never silently alter old records.
type Profile struct {
	ID string
	Version string
}

// Input describes one linkset. Modern-path weights must come from a trusted,
// versioned SL measurement/import pipeline; the calculator never guesses them
// from GLB triangle counts or file size.
type Input struct {
	Profile Profile
	PrimCount uint32
	HasMesh bool
	PhysicsShape PhysicsShape // Shape used by any non-root prim; non-Prim triggers modern LI.
	RootPhysicsShape PhysicsShape // Root prim must remain Prim or Convex Hull.
	UsesNormalOrSpecularMap bool
	// WeightsAvailable is true only when all three weights were produced by a
	// trusted source using the declared profile/version.
	WeightsAvailable bool
	WeightSource string
	DownloadWeight float64
	PhysicsWeight float64
	ServerWeight float64
}

type Result struct {
	Known bool
	ModernPath bool
	UnroundedWeight float64
	DownloadWeight float64
	PhysicsWeight float64
	ServerWeight float64
	LandImpact uint64
	ProfileID string
	ProfileVersion string
	WeightSource string
}
