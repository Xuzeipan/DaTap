//go:build darwin

package platform

import (
	"errors"
	"sync"

	"github.com/ebitengine/purego"
)

// InjectTag marks events injected by DaTap so our own hook ignores them.
const InjectTag = 0x44545031

const (
	cgHIDEventTap                 = 0
	cgEventSourceUserData         = 42
	cgScrollEventUnitPixel        = 0
	cgMouseButtonLeft             = 0
	cgMouseButtonRight            = 1
	cgMouseButtonCenter           = 2
)

type cgRect struct {
	Origin cgPoint
	Size   struct{ W, H float64 }
}

var (
	injectOnce sync.Once
	injectErr  error

	cgMainDisplayID             func() uint32
	cgDisplayBounds             func(display uint32) cgRect
	cgDisplayHideCursor         func(display uint32) int32
	cgDisplayShowCursor         func(display uint32) int32
	cgAssociateMouseAndCursor   func(connected bool) int32
	cgWarpMouseCursorPosition   func(pt cgPoint) int32
	cgEventCreateKeyboardEvent  func(src uintptr, vk uint16, keyDown bool) uintptr
	cgEventCreateMouseEvent     func(src uintptr, kind uint32, pos cgPoint, btn uint32) uintptr
	cgEventCreateScrollEvent    func(src uintptr, units uint32, wheelCount uint32, wheel1 int32, wheel2 int32) uintptr
	cgEventSetIntegerValueField func(ev uintptr, field uint32, val int64)
	cgEventPost                 func(tap uint32, ev uintptr)
)

func loadDarwinInject() error {
	if err := loadDarwinFrameworks(); err != nil {
		return err
	}
	injectOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			injectErr = err
			return
		}
		purego.RegisterLibFunc(&cgMainDisplayID, cg, "CGMainDisplayID")
		purego.RegisterLibFunc(&cgDisplayBounds, cg, "CGDisplayBounds")
		purego.RegisterLibFunc(&cgDisplayHideCursor, cg, "CGDisplayHideCursor")
		purego.RegisterLibFunc(&cgDisplayShowCursor, cg, "CGDisplayShowCursor")
		purego.RegisterLibFunc(&cgAssociateMouseAndCursor, cg, "CGAssociateMouseAndMouseCursorPosition")
		purego.RegisterLibFunc(&cgWarpMouseCursorPosition, cg, "CGWarpMouseCursorPosition")
		purego.RegisterLibFunc(&cgEventCreateKeyboardEvent, cg, "CGEventCreateKeyboardEvent")
		purego.RegisterLibFunc(&cgEventCreateMouseEvent, cg, "CGEventCreateMouseEvent")
		purego.RegisterLibFunc(&cgEventCreateScrollEvent, cg, "CGEventCreateScrollWheelEvent2")
		purego.RegisterLibFunc(&cgEventSetIntegerValueField, cg, "CGEventSetIntegerValueField")
		purego.RegisterLibFunc(&cgEventPost, cg, "CGEventPost")
	})
	return injectErr
}

// ScreenSize returns the primary display dimensions in logical points.
func ScreenSize() (int32, int32) {
	if err := loadDarwinInject(); err != nil {
		return 1920, 1080
	}
	r := cgDisplayBounds(cgMainDisplayID())
	w, h := int32(r.Size.W), int32(r.Size.H)
	if w < 8 {
		w = 8
	}
	if h < 8 {
		h = 8
	}
	return w, h
}

// HideCursor hides and dissociates the local cursor while controlling a remote peer.
func HideCursor() error {
	if err := loadDarwinInject(); err != nil {
		return err
	}
	if cgDisplayHideCursor(cgMainDisplayID()) != 0 {
		return errors.New("无法隐藏光标")
	}
	if cgAssociateMouseAndCursor(false) != 0 {
		return errors.New("无法分离光标")
	}
	return nil
}

// RestoreCursor re-associates, warps, and shows the local cursor.
func RestoreCursor(x, y int32) {
	if err := loadDarwinInject(); err != nil {
		return
	}
	cgAssociateMouseAndCursor(true)
	cgWarpMouseCursorPosition(cgPoint{X: float64(x), Y: float64(y)})
	cgDisplayShowCursor(cgMainDisplayID())
}

// InjectKey synthesizes a tagged keyboard event from a USB HID usage ID.
func InjectKey(hid uint8, down bool) error {
	if err := loadDarwinInject(); err != nil {
		return err
	}
	code, ok := MacKeycodeFromHID(hid)
	if !ok {
		return nil
	}
	ev := cgEventCreateKeyboardEvent(0, code, down)
	if ev == 0 {
		return errors.New("CGEventCreateKeyboardEvent failed")
	}
	defer cfRelease(ev)
	cgEventSetIntegerValueField(ev, cgEventSourceUserData, InjectTag)
	cgEventPost(cgHIDEventTap, ev)
	return nil
}

// InjectMouseMove synthesizes a tagged mouse move event to (absX, absY).
func InjectMouseMove(dx, dy, absX, absY int32) error {
	if err := loadDarwinInject(); err != nil {
		return err
	}
	ev := cgEventCreateMouseEvent(0, cgEventMouseMoved, cgPoint{X: float64(absX), Y: float64(absY)}, cgMouseButtonLeft)
	if ev == 0 {
		return errors.New("CGEventCreateMouseEvent failed")
	}
	defer cfRelease(ev)
	cgEventSetIntegerValueField(ev, cgEventSourceUserData, InjectTag)
	cgEventSetIntegerValueField(ev, cgMouseEventDeltaX, int64(dx))
	cgEventSetIntegerValueField(ev, cgMouseEventDeltaY, int64(dy))
	cgEventPost(cgHIDEventTap, ev)
	return nil
}

// InjectMouseButton synthesizes a tagged mouse button press or release.
func InjectMouseButton(button uint8, down bool, absX, absY int32) error {
	if err := loadDarwinInject(); err != nil {
		return err
	}
	var kind uint32
	var btn uint32
	switch button {
	case 0:
		btn = cgMouseButtonLeft
		if down {
			kind = cgEventLeftMouseDown
		} else {
			kind = cgEventLeftMouseUp
		}
	case 1:
		btn = cgMouseButtonRight
		if down {
			kind = cgEventRightMouseDown
		} else {
			kind = cgEventRightMouseUp
		}
	default:
		btn = cgMouseButtonCenter
		if down {
			kind = cgEventOtherMouseDown
		} else {
			kind = cgEventOtherMouseUp
		}
	}
	ev := cgEventCreateMouseEvent(0, kind, cgPoint{X: float64(absX), Y: float64(absY)}, btn)
	if ev == 0 {
		return errors.New("CGEventCreateMouseEvent failed")
	}
	defer cfRelease(ev)
	cgEventSetIntegerValueField(ev, cgEventSourceUserData, InjectTag)
	cgEventPost(cgHIDEventTap, ev)
	return nil
}

// InjectScroll synthesizes a tagged scroll wheel event.
func InjectScroll(dx, dy int32) error {
	if err := loadDarwinInject(); err != nil {
		return err
	}
	ev := cgEventCreateScrollEvent(0, cgScrollEventUnitPixel, 2, dy, dx)
	if ev == 0 {
		return errors.New("CGEventCreateScrollWheelEvent2 failed")
	}
	defer cfRelease(ev)
	cgEventSetIntegerValueField(ev, cgEventSourceUserData, InjectTag)
	cgEventPost(cgHIDEventTap, ev)
	return nil
}
