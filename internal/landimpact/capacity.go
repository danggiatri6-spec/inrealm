package landimpact

import (
	"fmt"
	"math"
)

// RegionAreaSquareMeters is the fixed Second Life-compatible 256m x 256m region area.
const RegionAreaSquareMeters uint64 = 256 * 256

// CapacityInput describes the SL parcel capacity calculation. Area must be
// derived from authoritative parcel cells, never supplied by a Viewer.
type CapacityInput struct {
	RegionCapacity uint64
	AreaSquareMeters uint64
	ObjectBonus float64
}

// CalculateParcelCapacity returns floor(region capacity * parcel area / region
// area * object bonus), capped at region capacity. SL's documented parcel
// examples use integer capacities below the exact fractional value.
func CalculateParcelCapacity(input CapacityInput) (uint64, error) {
	if input.RegionCapacity == 0 || input.AreaSquareMeters == 0 || input.AreaSquareMeters > RegionAreaSquareMeters {
		return 0, fmt.Errorf("%w: invalid region capacity or parcel area", ErrInvalidInput)
	}
	if math.IsNaN(input.ObjectBonus) || math.IsInf(input.ObjectBonus, 0) || input.ObjectBonus < 1 || input.ObjectBonus > 10 {
		return 0, fmt.Errorf("%w: object bonus must be between 1 and 10", ErrInvalidInput)
	}
	value := float64(input.RegionCapacity) * float64(input.AreaSquareMeters) / float64(RegionAreaSquareMeters) * input.ObjectBonus
	if value >= float64(input.RegionCapacity) {
		return input.RegionCapacity, nil
	}
	return uint64(math.Floor(value + 1e-9)), nil
}

// CalculateOwnerPoolCapacity calculates the regional pool shared by parcels
// with the same owner (or deeded group) in one region. AreaSquareMeters must
// be the aggregate area of that owner's parcels in this region, derived from
// authoritative land cells. Pools cannot cross regions and cannot exceed the
// region's total LI capacity.
func CalculateOwnerPoolCapacity(input CapacityInput) (uint64, error) {
	return CalculateParcelCapacity(input)
}
