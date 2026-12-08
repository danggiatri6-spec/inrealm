package world

import (
	"math"
	"testing"
)

func TestKinematicControllerCannotStandThroughCeiling(t *testing.T) {
	c := newTestController(t)
	c.SetColliders([]RuntimeAABB{{
		Min: RuntimeVector3{X: -1, Y: -1, Z: 1.4},
		Max: RuntimeVector3{X: 1, Y: 1, Z: 1.5},
	}})
	c.Step(MovementIntent{Crouch: true})
	if !c.State().Crouched {
		t.Fatal("avatar did not enter crouch")
	}
	c.Step(MovementIntent{})
	if !c.State().Crouched {
		t.Fatal("avatar stood up through the ceiling")
	}
}

func TestKinematicControllerCanStandWhenClear(t *testing.T) {
	c := newTestController(t)
	c.Step(MovementIntent{Crouch: true})
	c.Step(MovementIntent{})
	if c.State().Crouched {
		t.Fatal("avatar remained crouched despite clear standing space")
	}
}

func TestKinematicControllerSprintsAtConfiguredSpeed(t *testing.T) {
	c := newTestController(t)
	for i := 0; i < RuntimeSimulationHz; i++ {
		c.Step(MovementIntent{MoveY: 1, Sprint: true})
	}
	if got := c.State().Position.X; math.Abs(got-c.config.SprintSpeed) > 0.02 {
		t.Fatalf("sprint distance = %v, want %v", got, c.config.SprintSpeed)
	}
}
