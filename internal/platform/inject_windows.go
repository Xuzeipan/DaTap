//go:build windows

package platform

import (
	"errors"
	"unsafe"
)

// InjectTag marks events injected by DaTap so our own hook ignores them.
const InjectTag = 0x44545031

const (
	inputMouse    = 0
	inputKeyboard = 1

	keyEventFExtendedKey = 0x0001
	keyEventFKeyUp       = 0x0002
	keyEventFScancode    = 0x0008

	mouseEventFMove       = 0x0001
	mouseEventFLeftDown   = 0x0002
	mouseEventFLeftUp     = 0x0004
	mouseEventFRightDown  = 0x0008
	mouseEventFRightUp    = 0x0010
	mouseEventFMiddleDown = 0x0020
	mouseEventFMiddleUp   = 0x0040
	mouseEventFWheel      = 0x0800
	mouseEventFHWheel     = 0x1000
	mouseEventFAbsolute   = 0x8000

	smCXScreen = 0
	smCYScreen = 1
)

var (
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procShowCursor       = user32.NewProc("ShowCursor")
	procSetCursorPos     = user32.NewProc("SetCursorPos")
	procSendInput        = user32.NewProc("SendInput")
)

type mouseInput struct {
	DX          int32
	DY          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winInput struct {
	Type uint32
	_    uint32
	Data [32]byte // union large enough for MOUSEINPUT/KEYBDINPUT on 64-bit Windows
}

func sendWinInput(in winInput) error {
	r, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r != 1 {
		return errors.New("Windows 拒绝输入，请检查目标窗口权限")
	}
	return nil
}

// ScreenSize returns the primary display dimensions in pixels.
func ScreenSize() (int32, int32) {
	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	wi, hi := int32(w), int32(h)
	if wi < 8 {
		wi = 8
	}
	if hi < 8 {
		hi = 8
	}
	return wi, hi
}

// HideCursor hides the cursor on Windows.
func HideCursor() error {
	procShowCursor.Call(0)
	return nil
}

// RestoreCursor restores cursor visibility and position on Windows.
func RestoreCursor(x, y int32) {
	procShowCursor.Call(1)
	procSetCursorPos.Call(uintptr(x), uintptr(y))
}

// InjectKey synthesizes a scan-code SendInput keyboard event from a USB HID usage ID.
func InjectKey(hid uint8, down bool) error {
	scan, ok := WinScanFromHID(hid)
	if !ok {
		return nil
	}
	flags := uint32(keyEventFScancode)
	if scan&0xE000 == 0xE000 {
		flags |= keyEventFExtendedKey
		scan &= 0x00FF
	}
	if !down {
		flags |= keyEventFKeyUp
	}
	var in winInput
	in.Type = inputKeyboard
	ki := (*keybdInput)(unsafe.Pointer(&in.Data[0]))
	ki.WScan = scan
	ki.DwFlags = flags
	ki.DwExtraInfo = InjectTag
	return sendWinInput(in)
}

// InjectMouseMove synthesizes a SendInput mouse move event.
func InjectMouseMove(dx, dy, absX, absY int32) error {
	w, h := ScreenSize()
	var in winInput
	in.Type = inputMouse
	mi := (*mouseInput)(unsafe.Pointer(&in.Data[0]))
	mi.DX = int32(int64(absX) * 65535 / int64(max(1, w-1)))
	mi.DY = int32(int64(absY) * 65535 / int64(max(1, h-1)))
	mi.DwFlags = mouseEventFMove | mouseEventFAbsolute
	mi.DwExtraInfo = InjectTag
	return sendWinInput(in)
}

// InjectMouseButton synthesizes a SendInput mouse button press or release.
func InjectMouseButton(button uint8, down bool, absX, absY int32) error {
	var flags uint32
	switch button {
	case 0:
		if down {
			flags = mouseEventFLeftDown
		} else {
			flags = mouseEventFLeftUp
		}
	case 1:
		if down {
			flags = mouseEventFRightDown
		} else {
			flags = mouseEventFRightUp
		}
	default:
		if down {
			flags = mouseEventFMiddleDown
		} else {
			flags = mouseEventFMiddleUp
		}
	}
	var in winInput
	in.Type = inputMouse
	mi := (*mouseInput)(unsafe.Pointer(&in.Data[0]))
	mi.DwFlags = flags
	mi.DwExtraInfo = InjectTag
	return sendWinInput(in)
}

// InjectScroll synthesizes a SendInput scroll wheel event.
func InjectScroll(dx, dy int32) error {
	if dy != 0 {
		var in winInput
		in.Type = inputMouse
		mi := (*mouseInput)(unsafe.Pointer(&in.Data[0]))
		mi.MouseData = uint32(dy)
		mi.DwFlags = mouseEventFWheel
		mi.DwExtraInfo = InjectTag
		if err := sendWinInput(in); err != nil {
			return err
		}
	}
	if dx != 0 {
		var in winInput
		in.Type = inputMouse
		mi := (*mouseInput)(unsafe.Pointer(&in.Data[0]))
		mi.MouseData = uint32(dx)
		mi.DwFlags = mouseEventFHWheel
		mi.DwExtraInfo = InjectTag
		return sendWinInput(in)
	}
	return nil
}
