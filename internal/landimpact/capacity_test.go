package landimpact

import "testing"

func TestSLParcelCapacityExamples(t *testing.T) {
	cases := []struct {
		name string
		region uint64
		area uint64
		bonus float64
		want uint64
	}{
		{"mainland 512 sqm", 22500, 512, 1, 175},
		{"private full region 2048 sqm", 20000, 2048, 1, 625},
		{"homestead 512 sqm", 5000, 512, 1, 39},
		{"object bonus doubles 2048 sqm", 20000, 2048, 2, 1250},
		{"bonus capped by region", 20000, 32768, 10, 20000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CalculateParcelCapacity(CapacityInput{
				RegionCapacity: tc.region,
				AreaSquareMeters: tc.area,
				ObjectBonus: tc.bonus,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestParcelCapacityRejectsInvalidInputs(t *testing.T) {
	cases := []CapacityInput{
		{RegionCapacity: 0, AreaSquareMeters: 512, ObjectBonus: 1},
		{RegionCapacity: 1000, AreaSquareMeters: 0, ObjectBonus: 1},
		{RegionCapacity: 1000, AreaSquareMeters: 65537, ObjectBonus: 1},
		{RegionCapacity: 1000, AreaSquareMeters: 512, ObjectBonus: 0.9},
		{RegionCapacity: 1000, AreaSquareMeters: 512, ObjectBonus: 11},
	}
	for _, input := range cases {
		if _, err := CalculateParcelCapacity(input); err == nil {
			t.Fatalf("expected invalid input for %+v", input)
		}
	}
}

 
func TestOwnerPoolCapacityUsesAggregateSameRegionArea(t *testing.T) {
	got, err := CalculateOwnerPoolCapacity(CapacityInput{
		RegionCapacity: 22500,
		AreaSquareMeters: 4096, // aggregate of multiple parcels owned by one owner in this region
		ObjectBonus: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != 1406 {
		t.Fatalf("got %d, want 1406", got)
	}
}
