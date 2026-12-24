//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	whKeyboardLL = 13
	whMouseLL    = 14

	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105

	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmMouseWheel  = 0x020A
	wmMouseHWheel = 0x020E

	pmRemove    = 0x0001
	qsAllInput  = 0x04FF
	llkhfInject = 0x00000010
	llmhfInject = 0x00000001
)

type point struct {
	X, Y int32
}

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type msLLHookStruct struct {
	Pt          point
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSetWindowsHookExW         = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx       = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx            = user32.NewProc("CallNextHookEx")
	procPeekMessageW              = user32.NewProc("PeekMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procMsgWaitForMultipleObjects = user32.NewProc("MsgWaitForMultipleObjects")
	procGetCursorPos              = user32.NewProc("GetCursorPos")
	procGetModuleHandleW          = kernel32.NewProc("GetModuleHandleW")

	winCallbackOnce sync.Once
	winKbdCallback  uintptr
	winMsCallback   uintptr
	activeWinHook   atomic.Pointer[winHookState]
)

type winHookState struct {
	ch    chan Event
	stats *atomicStats
}

func initWinCallbacks() {
	winCallbackOnce.Do(func() {
		winKbdCallback = windows.NewCallback(winKeyboardProc)
		winMsCallback = windows.NewCallback(winMouseProc)
	})
}

func winKeyboardProc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode == 0 {
		if st := activeWinHook.Load(); st != nil {
			data := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
			if data.Flags&llkhfInject == 0 {
				scan := uint16(data.ScanCode)
				if data.Flags&0x01 != 0 { // LLKHF_EXTENDED
					scan |= 0xE000
				}
				var ev Event
				switch wParam {
				case wmKeyDown, wmSysKeyDown:
					ev.Kind = EventKeyDown
					ev.KeyCode = data.VkCode
				case wmKeyUp, wmSysKeyUp:
					ev.Kind = EventKeyUp
					ev.KeyCode = data.VkCode
				}
				if ev.Kind != 0 {
					if hid, ok := HIDFromWinKey(uint16(data.VkCode), scan); ok {
						ev.HID = hid
					}
					st.stats.received.Add(1)
					select {
					case st.ch <- ev:
					default:
						st.stats.dropped.Add(1)
					}
				}
			}
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

func winMouseProc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode == 0 {
		if st := activeWinHook.Load(); st != nil {
			data := (*msLLHookStruct)(unsafe.Pointer(lParam))
			if data.Flags&llmhfInject == 0 {
				var ev Event
				delta := int32(int16(data.MouseData >> 16))
				switch wParam {
				case wmMouseMove:
					var prev point
					procGetCursorPos.Call(uintptr(unsafe.Pointer(&prev)))
					ev.Kind = EventMouseMove
					ev.X = data.Pt.X
					ev.Y = data.Pt.Y
					ev.DX = data.Pt.X - prev.X
					ev.DY = data.Pt.Y - prev.Y
				case wmLButtonDown:
					ev.Kind = EventMouseDown
					ev.Button = 0
				case wmLButtonUp:
					ev.Kind = EventMouseUp
					ev.Button = 0
				case wmRButtonDown:
					ev.Kind = EventMouseDown
					ev.Button = 1
				case wmRButtonUp:
					ev.Kind = EventMouseUp
					ev.Button = 1
				case wmMButtonDown:
					ev.Kind = EventMouseDown
					ev.Button = 2
				case wmMButtonUp:
					ev.Kind = EventMouseUp
					ev.Button = 2
				case wmMouseWheel:
					ev.Kind = EventScroll
					ev.DY = delta
				case wmMouseHWheel:
					ev.Kind = EventScroll
					ev.DX = delta
				}
				if ev.Kind != 0 {
					st.stats.received.Add(1)
					select {
					case st.ch <- ev:
					default:
						st.stats.dropped.Add(1)
					}
				}
			}
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

func startPlatformHook(ctx context.Context) (*Hook, error) {
	initWinCallbacks()

	st := &winHookState{
		ch:    make(chan Event, 2048),
		stats: &atomicStats{},
	}
	activeWinHook.Store(st)

	ready := make(chan error, 1)
	done := make(chan struct{})
	var stopOnce sync.Once
	stopFlag := &atomic.Bool{}

	stopFn := func() {
		stopOnce.Do(func() {
			stopFlag.Store(true)
			<-done
		})
	}

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		defer close(st.ch)
		defer activeWinHook.CompareAndSwap(st, nil)

		hMod, _, _ := procGetModuleHandleW.Call(0)
		hKbd, _, errK := procSetWindowsHookExW.Call(whKeyboardLL, winKbdCallback, hMod, 0)
		hMs, _, errM := procSetWindowsHookExW.Call(whMouseLL, winMsCallback, hMod, 0)
		if hKbd == 0 || hMs == 0 {
			if hKbd != 0 {
				procUnhookWindowsHookEx.Call(hKbd)
			}
			if hMs != 0 {
				procUnhookWindowsHookEx.Call(hMs)
			}
			ready <- fmt.Errorf("SetWindowsHookExW failed: kbd=%v ms=%v", errK, errM)
			return
		}
		defer procUnhookWindowsHookEx.Call(hKbd)
		defer procUnhookWindowsHookEx.Call(hMs)

		ready <- nil

		var msg winMsg
		for !stopFlag.Load() {
			for {
				ret, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
				if ret == 0 {
					break
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
			}
			procMsgWaitForMultipleObjects.Call(0, 0, 0, 30, qsAllInput)
		}
	}()

	if err := <-ready; err != nil {
		<-done
		return nil, errors.New(err.Error())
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
