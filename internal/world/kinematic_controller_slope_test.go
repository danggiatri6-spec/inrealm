package world

import "testing"

func TestKinematicControllerDoesNotLandOnSteepRamp(t *testing.T) {
	c := newTestController(t)
	c.Reset(RuntimeVector3{X: 0.5, Z: 2}, 0)
	c.SetColliders([]RuntimeAABB{{
		Min: RuntimeVector3{X: 0, Y: -1, Z: 0},
		Max: RuntimeVector3{X: 1, Y: 1, Z: 2},
		IsRamp: true,
	}})
	s := c.Step(MovementIntent{})
	if s.Grounded {
		t.Fatalf("avatar incorrectly landed on an unwalkable ramp: %+v", s)
	}
}
