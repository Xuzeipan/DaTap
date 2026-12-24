//go:build darwin

package platform

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cgSessionEventTap        = 1
	cgHeadInsertEventTap     = 0
	cgEventTapOptionListen   = 1
	cgEventLeftMouseDown     = 1
	cgEventLeftMouseUp       = 2
	cgEventRightMouseDown    = 3
	cgEventRightMouseUp      = 4
	cgEventMouseMoved        = 5
	cgEventLeftMouseDragged  = 6
	cgEventRightMouseDragged = 7
	cgEventKeyDown           = 10
	cgEventKeyUp             = 11
	cgEventFlagsChanged      = 12
	cgEventScrollWheel       = 22
	cgEventOtherMouseDown    = 25
	cgEventOtherMouseUp      = 26
	cgEventOtherMouseDragged = 27

	cgEventTapDisabledByTimeout   = 0xFFFFFFFE
	cgEventTapDisabledByUserInput = 0xFFFFFFFF

	cgMouseEventButtonNumber      = 3
	cgMouseEventDeltaX            = 4
	cgMouseEventDeltaY            = 5
	cgKeyboardEventKeycode        = 9
	cgScrollWheelPointDeltaAxis1  = 96
	cgScrollWheelPointDeltaAxis2  = 97
)

type cgPoint struct {
	X, Y float64
}

var (
	darwinOnce sync.Once
	darwinErr  error

	cgEventTapCreate            func(tap uint32, place uint32, opts uint32, mask uint64, cb uintptr, userInfo uintptr) uintptr
	cgEventTapEnable            func(tap uintptr, enable bool)
	cgEventGetIntegerValueField func(ev uintptr, field uint32) int64
	cgEventGetLocation          func(ev uintptr) cgPoint
	cgEventGetFlags             func(ev uintptr) uint64
	cgPreflightListenEvent      func() bool
	cgRequestListenEvent        func() bool

	cfMachPortCreateRunLoopSource func(alloc uintptr, port uintptr, order int64) uintptr
	cfRunLoopGetCurrent           func() uintptr
	cfRunLoopAddSource            func(rl uintptr, src uintptr, mode uintptr)
	cfRunLoopRemoveSource         func(rl uintptr, src uintptr, mode uintptr)
	cfRunLoopRunInMode            func(mode uintptr, seconds float64, returnAfterSourceHandled bool) int32
	cfRunLoopStop                 func(rl uintptr)
	cfRelease                     func(cf uintptr)
	kCFRunLoopDefaultMode         uintptr

	darwinCallbackPtr uintptr
	activeDarwinHook  atomic.Pointer[darwinHookState]
)

type darwinHookState struct {
	ch    chan Event
	stats *atomicStats
	tap   atomic.Uintptr
}

func loadDarwinFrameworks() error {
	darwinOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			darwinErr = fmt.Errorf("dlopen CoreGraphics: %w", err)
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			darwinErr = fmt.Errorf("dlopen CoreFoundation: %w", err)
			return
		}

		purego.RegisterLibFunc(&cgEventTapCreate, cg, "CGEventTapCreate")
		purego.RegisterLibFunc(&cgEventTapEnable, cg, "CGEventTapEnable")
		purego.RegisterLibFunc(&cgEventGetIntegerValueField, cg, "CGEventGetIntegerValueField")
		purego.RegisterLibFunc(&cgEventGetLocation, cg, "CGEventGetLocation")
		purego.RegisterLibFunc(&cgEventGetFlags, cg, "CGEventGetFlags")
		purego.RegisterLibFunc(&cgPreflightListenEvent, cg, "CGPreflightListenEventAccess")
		purego.RegisterLibFunc(&cgRequestListenEvent, cg, "CGRequestListenEventAccess")

		purego.RegisterLibFunc(&cfMachPortCreateRunLoopSource, cf, "CFMachPortCreateRunLoopSource")
		purego.RegisterLibFunc(&cfRunLoopGetCurrent, cf, "CFRunLoopGetCurrent")
		purego.RegisterLibFunc(&cfRunLoopAddSource, cf, "CFRunLoopAddSource")
		purego.RegisterLibFunc(&cfRunLoopRemoveSource, cf, "CFRunLoopRemoveSource")
		purego.RegisterLibFunc(&cfRunLoopRunInMode, cf, "CFRunLoopRunInMode")
		purego.RegisterLibFunc(&cfRunLoopStop, cf, "CFRunLoopStop")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")

		sym, err := purego.Dlsym(cf, "kCFRunLoopDefaultMode")
		if err != nil {
			darwinErr = fmt.Errorf("dlsym kCFRunLoopDefaultMode: %w", err)
			return
		}
		kCFRunLoopDefaultMode = *(*uintptr)(unsafe.Pointer(sym))

		darwinCallbackPtr = purego.NewCallback(darwinEventTapCallback)
	})
	return darwinErr
}

// darwinEventTapCallback must remain non-blocking so macOS never disables the
// event tap for exceeding the callback timeout.
func darwinEventTapCallback(proxy uintptr, kind uint32, event uintptr, userInfo uintptr) uintptr {
	st := activeDarwinHook.Load()
	if st == nil {
		return event
	}

	if kind == cgEventTapDisabledByTimeout || kind == cgEventTapDisabledByUserInput {
		if tap := st.tap.Load(); tap != 0 {
			cgEventTapEnable(tap, true)
			st.stats.tapReenabled.Add(1)
		}
		return event
	}

	var ev Event
	switch kind {
	case cgEventKeyDown:
		ev.Kind = EventKeyDown
		ev.KeyCode = uint32(cgEventGetIntegerValueField(event, cgKeyboardEventKeycode))
		if hid, ok := HIDFromMacKeycode(uint16(ev.KeyCode)); ok {
			ev.HID = hid
		}
	case cgEventKeyUp:
		ev.Kind = EventKeyUp
		ev.KeyCode = uint32(cgEventGetIntegerValueField(event, cgKeyboardEventKeycode))
		if hid, ok := HIDFromMacKeycode(uint16(ev.KeyCode)); ok {
			ev.HID = hid
		}
	case cgEventFlagsChanged:
		code := uint16(cgEventGetIntegerValueField(event, cgKeyboardEventKeycode))
		ev.KeyCode = uint32(code)
		if hid, ok := HIDFromMacKeycode(code); ok {
			ev.HID = hid
		}
		if macModifierPressed(code, cgEventGetFlags(event)) {
			ev.Kind = EventKeyDown
		} else {
			ev.Kind = EventKeyUp
		}
	case cgEventLeftMouseDown:
		ev.Kind = EventMouseDown
		ev.Button = 0
	case cgEventLeftMouseUp:
		ev.Kind = EventMouseUp
		ev.Button = 0
	case cgEventRightMouseDown:
		ev.Kind = EventMouseDown
		ev.Button = 1
	case cgEventRightMouseUp:
		ev.Kind = EventMouseUp
		ev.Button = 1
	case cgEventOtherMouseDown:
		ev.Kind = EventMouseDown
		ev.Button = uint8(cgEventGetIntegerValueField(event, cgMouseEventButtonNumber))
	case cgEventOtherMouseUp:
		ev.Kind = EventMouseUp
		ev.Button = uint8(cgEventGetIntegerValueField(event, cgMouseEventButtonNumber))
	case cgEventMouseMoved, cgEventLeftMouseDragged, cgEventRightMouseDragged, cgEventOtherMouseDragged:
		ev.Kind = EventMouseMove
		ev.DX = int32(cgEventGetIntegerValueField(event, cgMouseEventDeltaX))
		ev.DY = int32(cgEventGetIntegerValueField(event, cgMouseEventDeltaY))
		loc := cgEventGetLocation(event)
		ev.X = int32(loc.X)
		ev.Y = int32(loc.Y)
	case cgEventScrollWheel:
		ev.Kind = EventScroll
		ev.DX = int32(cgEventGetIntegerValueField(event, cgScrollWheelPointDeltaAxis2))
		ev.DY = int32(cgEventGetIntegerValueField(event, cgScrollWheelPointDeltaAxis1))
	default:
		return event
	}

	st.stats.received.Add(1)
	select {
	case st.ch <- ev:
	default:
		st.stats.dropped.Add(1)
	}
	return event
}

func macModifierPressed(code uint16, flags uint64) bool {
	const (
		flagCapsLock  = 0x00010000
		flagShift     = 0x00020000
		flagControl   = 0x00040000
		flagAlternate = 0x00080000
		flagCommand   = 0x00100000
	)
	switch code {
	case 0x38, 0x3C: // ShiftLeft, ShiftRight
		return flags&flagShift != 0
	case 0x3B, 0x3E: // ControlLeft, ControlRight
		return flags&flagControl != 0
	case 0x3A, 0x3D: // AltLeft, AltRight
		return flags&flagAlternate != 0
	case 0x37, 0x36: // MetaLeft, MetaRight
		return flags&flagCommand != 0
	case 0x39: // CapsLock
		return flags&flagCapsLock != 0
	default:
		return true
	}
}

func startPlatformHook(ctx context.Context) (*Hook, error) {
	if err := loadDarwinFrameworks(); err != nil {
		return nil, err
	}

	mask := uint64(0)
	for _, k := range []uint32{
		cgEventLeftMouseDown, cgEventLeftMouseUp,
		cgEventRightMouseDown, cgEventRightMouseUp,
		cgEventMouseMoved, cgEventLeftMouseDragged, cgEventRightMouseDragged,
		cgEventKeyDown, cgEventKeyUp, cgEventFlagsChanged,
		cgEventScrollWheel,
		cgEventOtherMouseDown, cgEventOtherMouseUp, cgEventOtherMouseDragged,
	} {
		mask |= 1 << k
	}

	st := &darwinHookState{
		ch:    make(chan Event, 2048),
		stats: &atomicStats{},
	}
	activeDarwinHook.Store(st)

	ready := make(chan error, 1)
	done := make(chan struct{})
	var rlPtr atomic.Uintptr
	var stopOnce sync.Once
	stopFlag := &atomic.Bool{}

	stopFn := func() {
		stopOnce.Do(func() {
			stopFlag.Store(true)
			if rl := rlPtr.Load(); rl != 0 {
				cfRunLoopStop(rl)
			}
			<-done
		})
	}

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		defer close(st.ch)
		defer activeDarwinHook.CompareAndSwap(st, nil)

		tap := cgEventTapCreate(
			cgSessionEventTap,
			cgHeadInsertEventTap,
			cgEventTapOptionListen,
			mask,
			darwinCallbackPtr,
			0,
		)
		if tap == 0 {
			ready <- errors.New("CGEventTapCreate returned NULL (missing Input Monitoring permission?)")
			return
		}
		st.tap.Store(tap)
		defer cfRelease(tap)

		src := cfMachPortCreateRunLoopSource(0, tap, 0)
		if src == 0 {
			ready <- errors.New("CFMachPortCreateRunLoopSource returned NULL")
			return
		}
		defer cfRelease(src)

		rl := cfRunLoopGetCurrent()
		rlPtr.Store(rl)
		cfRunLoopAddSource(rl, src, kCFRunLoopDefaultMode)
		defer cfRunLoopRemoveSource(rl, src, kCFRunLoopDefaultMode)

		cgEventTapEnable(tap, true)
		ready <- nil

		for !stopFlag.Load() {
			cfRunLoopRunInMode(kCFRunLoopDefaultMode, 0.05, false)
		}
	}()

	if err := <-ready; err != nil {
		<-done
		return nil, err
	}

	go func() {
		<-ctx.Done()
		stopFn()
	}()

	return &Hook{
		events: st.ch,
		stats:  st.stats,
		stop:   stopFn,
	}, nil
}
