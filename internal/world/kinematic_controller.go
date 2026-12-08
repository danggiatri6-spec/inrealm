package world

import (
	"errors"
	"math"
)

const (
	RuntimeSimulationHz = 20
	runtimeTickSeconds  = 1.0 / RuntimeSimulationHz
	maxRuntimeMoveInput = 1.0
	maxRuntimeLookYaw   = math.Pi * 4
)

var ErrInvalidKinematicConfig = errors.New("invalid kinematic controller configuration")

// MovementIntent is untrusted client input. It never contains a client position.
type MovementIntent struct {
	MoveX         float64 // strafe: -1..1
	MoveY         float64 // forward: -1..1
	LookYaw       float64 // radians, scene-local +X is zero
	JumpPressed   bool    // edge-triggered pulse
	Sprint        bool
	Crouch        bool
	InputSequence uint64
}

type RuntimeVector3 struct {
	X, Y, Z float64
}

type RuntimeAABB struct {
	Min, Max RuntimeVector3
	IsRamp   bool // top surface rises linearly along +X
}

type RuntimeHeightField struct {
	Width, Height uint32
	OriginX, OriginY float64
	CellSize float64
	Samples []float64 // row-major, Width*Height
}

type KinematicConfig struct {
	WalkSpeed, SprintSpeed float64
	JumpSpeed, Gravity float64
	Radius, StandingHeight, CrouchingHeight float64
	MaxStepHeight, MaxSlopeDegrees float64
	GroundZ float64
}

func DefaultKinematicConfig() KinematicConfig {
	return KinematicConfig{
		WalkSpeed: 3.5, SprintSpeed: 6.5, JumpSpeed: 5.5, Gravity: 15,
		Radius: 0.35, StandingHeight: 1.8, CrouchingHeight: 1.2,
		MaxStepHeight: 0.45, MaxSlopeDegrees: 50, GroundZ: 0,
	}
}

type KinematicState struct {
	Position RuntimeVector3
	Velocity RuntimeVector3
	Yaw float64
	Grounded bool
	Crouched bool
	MotionState string
}

type KinematicController struct {
	config KinematicConfig
	state KinematicState
	colliders []RuntimeAABB
	heightField RuntimeHeightField
	jumpWasDown bool
}

func NewKinematicController(config KinematicConfig, spawn RuntimeVector3, yaw float64) (*KinematicController, error) {
	if config.WalkSpeed <= 0 || config.SprintSpeed < config.WalkSpeed ||
		config.JumpSpeed <= 0 || config.Gravity <= 0 || config.Radius <= 0 ||
		config.StandingHeight <= 0 || config.CrouchingHeight <= 0 ||
		config.CrouchingHeight > config.StandingHeight || config.MaxStepHeight < 0 ||
		config.MaxSlopeDegrees <= 0 || config.MaxSlopeDegrees >= 90 ||
		!finiteRuntimeVector(spawn) || !finite(yaw) {
		return nil, ErrInvalidKinematicConfig
	}
	c := &KinematicController{config: config}
	c.Reset(spawn, yaw)
	return c, nil
}

func (c *KinematicController) Reset(spawn RuntimeVector3, yaw float64) {
	if !finiteRuntimeVector(spawn) || !finite(yaw) {
		spawn, yaw = RuntimeVector3{}, 0
	}
	c.state = KinematicState{Position: spawn, Yaw: normalizeYaw(yaw), Grounded: true, MotionState: "idle"}
	c.jumpWasDown = false
}

func (c *KinematicController) State() KinematicState { return c.state }

func (c *KinematicController) SetColliders(input []RuntimeAABB) {
	out := make([]RuntimeAABB, 0, len(input))
	for _, b := range input {
		if !finiteRuntimeVector(b.Min) || !finiteRuntimeVector(b.Max) ||
			b.Min.X >= b.Max.X || b.Min.Y >= b.Max.Y || b.Min.Z > b.Max.Z ||
			(b.IsRamp && b.Max.X-b.Min.X <= 0.001) {
			continue
		}
		out = append(out, b)
	}
	c.colliders = out
}

func (c *KinematicController) SetHeightField(h RuntimeHeightField) {
	expected := uint64(h.Width) * uint64(h.Height)
	if h.Width < 2 || h.Height < 2 || expected != uint64(len(h.Samples)) ||
		!finite(h.OriginX) || !finite(h.OriginY) || !finite(h.CellSize) || h.CellSize <= 0 {
		c.heightField = RuntimeHeightField{}
		return
	}
	for _, v := range h.Samples {
		if !finite(v) {
			c.heightField = RuntimeHeightField{}
			return
		}
	}
	c.heightField = h
}

// Step advances exactly one authoritative 20 Hz simulation tick.
func (c *KinematicController) Step(in MovementIntent) KinematicState {
	if !finite(in.MoveX) || !finite(in.MoveY) || !finite(in.LookYaw) ||
		math.Abs(in.MoveX) > maxRuntimeMoveInput || math.Abs(in.MoveY) > maxRuntimeMoveInput ||
		math.Abs(in.LookYaw) > maxRuntimeLookYaw {
		in.MoveX, in.MoveY, in.JumpPressed, in.Sprint, in.Crouch = 0, 0, false, false, false
		in.LookYaw = c.state.Yaw
	}
	dt := runtimeTickSeconds
	c.state.Yaw = normalizeYaw(in.LookYaw)
	// Do not let a crouched avatar stand up through a ceiling or low obstacle.
	if c.state.Crouched && !in.Crouch && !c.canOccupyHeight(c.state.Position, c.config.StandingHeight) {
		in.Crouch = true
	}
	c.state.Crouched = in.Crouch
	height := c.config.StandingHeight
	if in.Crouch { height = c.config.CrouchingHeight }

	// Input is camera-relative. Diagonal input is normalized to prevent speed gain.
	moveX := math.Cos(in.LookYaw)*in.MoveY + math.Sin(in.LookYaw)*in.MoveX
	moveY := math.Sin(in.LookYaw)*in.MoveY - math.Cos(in.LookYaw)*in.MoveX
	length := math.Hypot(moveX, moveY)
	if length > 1 { moveX, moveY = moveX/length, moveY/length }
	speed := c.config.WalkSpeed
	if in.Sprint && !in.Crouch { speed = c.config.SprintSpeed }
	c.state.Velocity.X, c.state.Velocity.Y = moveX*speed, moveY*speed

	wasGrounded := c.state.Grounded
	if wasGrounded && in.JumpPressed && !c.jumpWasDown {
		c.state.Velocity.Z = c.config.JumpSpeed
		c.state.Grounded = false
	} else if !wasGrounded {
		c.state.Velocity.Z -= c.config.Gravity*dt
	} else {
		c.state.Velocity.Z = 0
	}
	c.jumpWasDown = in.JumpPressed

	from := c.state.Position
	nextX := from
	nextX.X += c.state.Velocity.X*dt
	if !c.blocksHorizontal(from, nextX, height) { c.state.Position.X = nextX.X }
	from = c.state.Position
	nextY := from
	nextY.Y += c.state.Velocity.Y*dt
	if !c.blocksHorizontal(from, nextY, height) { c.state.Position.Y = nextY.Y }

	if wasGrounded && (math.Abs(in.MoveX) > 0.001 || math.Abs(in.MoveY) > 0.001) {
		support := c.groundAt(c.state.Position, c.state.Position.Z+c.config.MaxStepHeight)
		if support.hit && support.walkable && math.Abs(support.z-c.state.Position.Z) <= c.config.MaxStepHeight {
			c.state.Position.Z, c.state.Velocity.Z, c.state.Grounded = support.z, 0, true
		}
	}

	previousZ := c.state.Position.Z
	proposedZ := previousZ+c.state.Velocity.Z*dt
	if proposedZ > previousZ {
		ceiling := proposedZ+height
		for _, b := range c.colliders {
			overlap := c.overlapXY(c.state.Position, b)
			crosses := previousZ+height <= b.Min.Z && proposedZ+height > b.Min.Z
			if overlap && crosses && b.Min.Z < ceiling { ceiling = b.Min.Z }
		}
		if ceiling < proposedZ+height { c.state.Position.Z, c.state.Velocity.Z = ceiling-height, 0 } else { c.state.Position.Z = proposedZ }
	} else {
		c.state.Position.Z = proposedZ
	}
	probe := c.state.Position
	probe.Z = previousZ
	support := c.groundAt(probe, previousZ)
	if support.hit && support.walkable && previousZ >= support.z && c.state.Position.Z <= support.z {
		c.state.Position.Z, c.state.Velocity.Z, c.state.Grounded = support.z, 0, true
	} else {
		c.state.Grounded = false
	}

	switch {
	case !c.state.Grounded && c.state.Velocity.Z > 0: c.state.MotionState = "jump"
	case !c.state.Grounded: c.state.MotionState = "fall"
	case moveX != 0 || moveY != 0:
		if in.Sprint && !in.Crouch { c.state.MotionState = "run" } else { c.state.MotionState = "walk" }
	default: c.state.MotionState = "idle"
	}
	return c.state
}

type groundSample struct { hit, walkable bool; z float64 }

func (c *KinematicController) groundAt(p RuntimeVector3, maxZ float64) groundSample {
	best := groundSample{}
	consider := func(z float64, walkable bool) {
		if finite(z) && z <= maxZ && (!best.hit || z > best.z) { best = groundSample{true, walkable, z} }
	}
	consider(c.config.GroundZ, true)
	h := c.heightField
	if h.Width >= 2 && h.Height >= 2 {
		gx, gy := (p.X-h.OriginX)/h.CellSize, (p.Y-h.OriginY)/h.CellSize
		if gx >= 0 && gy >= 0 && gx <= float64(h.Width-1) && gy <= float64(h.Height-1) {
			x0, y0 := uint32(gx), uint32(gy)
			if x0 >= h.Width-1 { x0 = h.Width-2 }; if y0 >= h.Height-1 { y0 = h.Height-2 }
			tx, ty := gx-float64(x0), gy-float64(y0)
			s := func(x,y uint32) float64 { return h.Samples[int(y*h.Width+x)] }
			h00,h10,h01,h11 := s(x0,y0),s(x0+1,y0),s(x0,y0+1),s(x0+1,y0+1)
			a,b := h00*(1-tx)+h10*tx,h01*(1-tx)+h11*tx
			z := a*(1-ty)+b*ty
			dx := ((h10-h00)*(1-ty)+(h11-h01)*ty)/h.CellSize
			dy := ((h01-h00)*(1-tx)+(h11-h10)*tx)/h.CellSize
			consider(z, math.Hypot(dx,dy) <= math.Tan(c.config.MaxSlopeDegrees*math.Pi/180))
		}
	}
	for _, b := range c.colliders {
		if p.X+c.config.Radius < b.Min.X || p.X-c.config.Radius > b.Max.X ||
			p.Y+c.config.Radius < b.Min.Y || p.Y-c.config.Radius > b.Max.Y { continue }
		z, walkable := b.Max.Z, true
		if b.IsRamp {
			run, rise := b.Max.X-b.Min.X, b.Max.Z-b.Min.Z
			t := math.Max(0, math.Min(1, (p.X-b.Min.X)/run))
			z = b.Min.Z+t*rise
			walkable = math.Abs(rise/run) <= math.Tan(c.config.MaxSlopeDegrees*math.Pi/180)
		}
		consider(z, walkable)
	}
	return best
}

func (c *KinematicController) blocksHorizontal(from, to RuntimeVector3, height float64) bool {
	ground := c.groundAt(to, to.Z+c.config.MaxStepHeight)
	if ground.hit && ground.z > from.Z+c.config.MaxStepHeight { return true }
	dx,dy := to.X-from.X,to.Y-from.Y
	for _, b := range c.colliders {
		overlap := c.overlapXY(to,b)
		if !overlap { continue }
		// If a restored/spawned avatar already overlaps a solid collider, do not
		// allow movement that increases penetration. Movement that reduces
		// penetration remains possible so the avatar can escape the collider.
		if c.overlapXY(from,b) && !b.IsRamp {
			fromDepth := c.overlapDepthXY(from,b)
			toDepth := c.overlapDepthXY(to,b)
			if toDepth >= fromDepth-1e-9 { return true }
			continue
		}
		if b.IsRamp {
			run,rise := b.Max.X-b.Min.X,b.Max.Z-b.Min.Z
			if math.Abs(rise/run) > math.Tan(c.config.MaxSlopeDegrees*math.Pi/180) { return true }
			t := math.Max(0,math.Min(1,(to.X-b.Min.X)/run))
			if b.Min.Z+t*rise > from.Z+c.config.MaxStepHeight { return true }
			continue
		}
		if b.Max.Z <= from.Z+c.config.MaxStepHeight || b.Min.Z >= from.Z+height { continue }
		crossX := (dx>0 && from.X+c.config.Radius<=b.Min.X && to.X+c.config.Radius>b.Min.X) ||
			(dx<0 && from.X-c.config.Radius>=b.Max.X && to.X-c.config.Radius<b.Max.X)
		crossY := (dy>0 && from.Y+c.config.Radius<=b.Min.Y && to.Y+c.config.Radius>b.Min.Y) ||
			(dy<0 && from.Y-c.config.Radius>=b.Max.Y && to.Y-c.config.Radius<b.Max.Y)
		if (crossX && to.Y+c.config.Radius>b.Min.Y && to.Y-c.config.Radius<b.Max.Y) ||
			(crossY && to.X+c.config.Radius>b.Min.X && to.X-c.config.Radius<b.Max.X) { return true }
	}
	return false
}

func (c *KinematicController) canOccupyHeight(p RuntimeVector3, height float64) bool {
	for _, b := range c.colliders {
		if !c.overlapXY(p, b) {
			continue
		}
		if p.Z < b.Max.Z && p.Z+height > b.Min.Z {
			return false
		}
	}
	return true
}

func (c *KinematicController) overlapXY(p RuntimeVector3, b RuntimeAABB) bool {
	return p.X+c.config.Radius>b.Min.X && p.X-c.config.Radius<b.Max.X &&
		p.Y+c.config.Radius>b.Min.Y && p.Y-c.config.Radius<b.Max.Y
}

func (c *KinematicController) overlapDepthXY(p RuntimeVector3, b RuntimeAABB) float64 {
	x := math.Min(p.X+c.config.Radius-b.Min.X, b.Max.X-(p.X-c.config.Radius))
	y := math.Min(p.Y+c.config.Radius-b.Min.Y, b.Max.Y-(p.Y-c.config.Radius))
	return math.Min(x, y)
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v,0) }
func finiteRuntimeVector(v RuntimeVector3) bool { return finite(v.X)&&finite(v.Y)&&finite(v.Z) }
func normalizeYaw(v float64) float64 { return math.Atan2(math.Sin(v),math.Cos(v)) }
