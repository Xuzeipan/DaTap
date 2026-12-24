package link

import (
	"math"
	"sync"

	"github.com/Xuzeipan/DaTap/internal/platform"
)

// Injector abstracts OS input synthesis for unit testing.
type Injector interface {
	ScreenSize() (int32, int32)
	HideCursor() error
	RestoreCursor(x, y int32)
	InjectKey(hid uint8, down bool) error
	InjectMouseMove(dx, dy, absX, absY int32) error
	InjectMouseButton(button uint8, down bool, absX, absY int32) error
	InjectScroll(dx, dy int32) error
}

// OSInjector forwards injection calls to internal/platform.
type OSInjector struct{}

func (OSInjector) ScreenSize() (int32, int32)                        { return platform.ScreenSize() }
func (OSInjector) HideCursor() error                                 { return platform.HideCursor() }
func (OSInjector) RestoreCursor(x, y int32)                          { platform.RestoreCursor(x, y) }
func (OSInjector) InjectKey(hid uint8, down bool) error              { return platform.InjectKey(hid, down) }
func (OSInjector) InjectMouseMove(dx, dy, ax, ay int32) error        { return platform.InjectMouseMove(dx, dy, ax, ay) }
func (OSInjector) InjectMouseButton(b uint8, d bool, ax, ay int32) error {
	return platform.InjectMouseButton(b, d, ax, ay)
}
func (OSInjector) InjectScroll(dx, dy int32) error { return platform.InjectScroll(dx, dy) }

// Ratio maps a screen coordinate along the crossing edge to [0..65535].
func Ratio(side Side, x, y, w, h int32) uint16 {
	var n, d float64
	if side == SideLeft || side == SideRight {
		n, d = float64(y), float64(max(1, h))
	} else {
		n, d = float64(x), float64(max(1, w))
	}
	v := math.Max(0, math.Min(65535, n/d*65535.0))
	return uint16(v)
}

// EntryPoint computes the entry cursor coordinate on the receiving screen.
func EntryPoint(side Side, r uint16, w, h int32) (int32, int32) {
	scale := func(n int32) int32 {
		v := int32(math.Round(float64(n) * float64(r) / 65535.0))
		if v < 1 {
			return 1
		}
		if v > n-2 {
			return max(1, n-2)
		}
		return v
	}
	switch side {
	case SideLeft:
		return 2, scale(h)
	case SideRight:
		return max(2, w-3), scale(h)
	case SideTop:
		return scale(w), 2
	case SideBottom:
		return scale(w), max(2, h-3)
	default:
		return w / 2, h / 2
	}
}

// Outward reports whether pointer (x,y) moving by (dx,dy) is pushing past side.
func Outward(side Side, x, y, dx, dy, w, h int32) bool {
	switch side {
	case SideLeft:
		return x <= 1 && dx < 0
	case SideRight:
		return x >= w-2 && dx > 0
	case SideTop:
		return y <= 1 && dy < 0
	case SideBottom:
		return y >= h-2 && dy > 0
	default:
		return false
	}
}

// Controller manages remote input injection, cursor coordinates, and safe
// key/button release on disconnect or handoff.
type Controller struct {
	mu          sync.Mutex
	inj         Injector
	opts        Options
	receiving   bool
	curX, curY  int32
	heldKeys    map[uint8]struct{}
	heldButtons map[uint8]struct{}
}

// NewController creates a remote input controller with the given injector.
func NewController(inj Injector, opts Options) *Controller {
	if inj == nil {
		inj = OSInjector{}
	}
	return &Controller{
		inj:         inj,
		opts:        opts,
		heldKeys:    make(map[uint8]struct{}),
		heldButtons: make(map[uint8]struct{}),
	}
}

// UpdateOptions updates speed/reverse settings.
func (c *Controller) UpdateOptions(opts Options) {
	c.mu.Lock()
	c.opts = opts
	c.mu.Unlock()
}

// BeginReceiving positions the local cursor at the entry edge and enters receiving mode.
func (c *Controller) BeginReceiving(side Side, ratio uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w, h := c.inj.ScreenSize()
	x, y := EntryPoint(side, ratio, w, h)
	c.curX, c.curY = x, y
	c.receiving = true
	_ = c.inj.InjectMouseMove(0, 0, x, y)
}

// ApplyRemote injects a remote input event and returns (releasedToPeer, exitRatio)
// if the cursor crossed back across returnSide.
func (c *Controller) ApplyRemote(in RemoteInput, returnSide Side) (bool, uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.receiving {
		return false, 0
	}
	w, h := c.inj.ScreenSize()

	switch in.Kind {
	case InputMove:
		speed := float64(c.opts.Speed) / 100.0
		if speed <= 0 {
			speed = 1.0
		}
		dx := int32(math.Round(float64(in.X) * speed))
		dy := int32(math.Round(float64(in.Y) * speed))
		nx := c.curX + dx
		ny := c.curY + dy
		if nx < 0 {
			nx = 0
		} else if nx >= w {
			nx = w - 1
		}
		if ny < 0 {
			ny = 0
		} else if ny >= h {
			ny = h - 1
		}
		c.curX, c.curY = nx, ny
		_ = c.inj.InjectMouseMove(dx, dy, nx, ny)
		if c.opts.Edge && Outward(returnSide, nx, ny, dx, dy, w, h) {
			r := Ratio(returnSide, nx, ny, w, h)
			c.releaseAllLocked()
			c.receiving = false
			return true, r
		}

	case InputButton:
		if in.Down {
			c.heldButtons[in.Button] = struct{}{}
		} else {
			delete(c.heldButtons, in.Button)
		}
		_ = c.inj.InjectMouseButton(in.Button, in.Down, c.curX, c.curY)

	case InputScroll:
		dx, dy := in.X, in.Y
		if c.opts.Reverse {
			dx, dy = -dx, -dy
		}
		_ = c.inj.InjectScroll(dx, dy)

	case InputKey:
		if in.Down {
			c.heldKeys[in.KeyHID] = struct{}{}
		} else {
			delete(c.heldKeys, in.KeyHID)
		}
		_ = c.inj.InjectKey(in.KeyHID, in.Down)
	}
	return false, 0
}

// ReleaseAll releases every remotely pressed key and mouse button and exits receiving mode.
func (c *Controller) ReleaseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseAllLocked()
	c.receiving = false
}

func (c *Controller) releaseAllLocked() {
	for hid := range c.heldKeys {
		_ = c.inj.InjectKey(hid, false)
		delete(c.heldKeys, hid)
	}
	for btn := range c.heldButtons {
		_ = c.inj.InjectMouseButton(btn, false, c.curX, c.curY)
		delete(c.heldButtons, btn)
	}
}
