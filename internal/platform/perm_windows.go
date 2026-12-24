//go:build windows

package platform

import "golang.org/x/sys/windows"

const desktopSwitchDesktop = 0x0100

var (
	procOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
)

// HasInputPermission reports whether the current Windows desktop accepts
// low-level input hooks (false on UAC / secure desktop).
func HasInputPermission() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopSwitchDesktop)
	if h == 0 {
		return false
	}
	procCloseDesktop.Call(h)
	return true
}

// RequestInputPermission is a no-op on Windows.
func RequestInputPermission() bool { return HasInputPermission() }

// OpenInputSettings is a no-op on Windows.
func OpenInputSettings() error {
	_ = windows.ERROR_SUCCESS
	return nil
}
