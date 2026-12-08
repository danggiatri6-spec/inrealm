package world

import (
	"math"
	"testing"
)

func newTestController(t *testing.T) *KinematicController {
	t.Helper()
	c, err := NewKinematicController(DefaultKinematicConfig(), RuntimeVector3{}, 0)
	if err != nil { t.Fatal(err) }
	return c
}

func TestKinematicControllerWalksAtConfiguredSpeed(t *testing.T) {
	c := newTestController(t)
	for i:=0;i<20;i++ { c.Step(MovementIntent{MoveY:1,LookYaw:0}) }
	s := c.State()
	if math.Abs(s.Position.X-3.5)>0.02 || math.Abs(s.Position.Y)>1e-9 { t.Fatalf("unexpected position: %+v",s.Position) }
	if s.MotionState!="walk" { t.Fatalf("motion state = %q",s.MotionState) }
}

func TestKinematicControllerNormalizesDiagonalInput(t *testing.T) {
	c := newTestController(t)
	for i:=0;i<20;i++ { c.Step(MovementIntent{MoveX:1,MoveY:1,LookYaw:0}) }
	s := c.State()
	if math.Abs(math.Hypot(s.Position.X,s.Position.Y)-3.5)>0.03 { t.Fatalf("diagonal speed exceeded walk speed: %+v",s.Position) }
}

func TestKinematicControllerStopsAtWall(t *testing.T) {
	c := newTestController(t)
	c.SetColliders([]RuntimeAABB{{Min:RuntimeVector3{X:1,Y:-2,Z:0},Max:RuntimeVector3{X:2,Y:2,Z:3}}})
	for i:=0;i<20;i++ { c.Step(MovementIntent{MoveY:1,LookYaw:0}) }
	if c.State().Position.X > 0.651 { t.Fatalf("avatar penetrated wall: %+v",c.State().Position) }
}

func TestKinematicControllerJumpAndLand(t *testing.T) {
	c := newTestController(t)
	c.Step(MovementIntent{JumpPressed:true})
	if c.State().Grounded || c.State().Velocity.Z<=0 || c.State().MotionState!="jump" { t.Fatalf("jump did not launch: %+v",c.State()) }
	for i:=0;i<100;i++ { c.Step(MovementIntent{}) }
	s:=c.State()
	if !s.Grounded || math.Abs(s.Position.Z)>1e-9 || s.Velocity.Z!=0 { t.Fatalf("avatar did not land: %+v",s) }
}

func TestKinematicControllerHeightFieldSupport(t *testing.T) {
	c := newTestController(t)
	c.SetHeightField(RuntimeHeightField{Width:2,Height:2,CellSize:1,Samples:[]float64{0.2,0.2,0.2,0.2}})
	c.Step(MovementIntent{MoveY:1})
	if math.Abs(c.State().Position.Z-0.2)>1e-9 { t.Fatalf("did not follow heightfield: %+v",c.State()) }
}

func TestKinematicControllerRejectsMalformedColliderAndInput(t *testing.T) {
	c:=newTestController(t)
	c.SetColliders([]RuntimeAABB{{Min:RuntimeVector3{X:2},Max:RuntimeVector3{X:1}}})
	c.Step(MovementIntent{MoveX:math.NaN(),MoveY:1,LookYaw:0})
	if c.State().Position.X!=0 || c.State().Position.Y!=0 { t.Fatalf("malformed input moved avatar: %+v",c.State().Position) }
}

func TestNewKinematicControllerRejectsInvalidConfig(t *testing.T) {
	cfg:=DefaultKinematicConfig(); cfg.Gravity=0
	if _,err:=NewKinematicController(cfg,RuntimeVector3{},0); err!=ErrInvalidKinematicConfig { t.Fatalf("expected config error, got %v",err) }
}
