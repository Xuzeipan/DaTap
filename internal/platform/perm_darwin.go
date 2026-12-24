//go:build darwin

package platform

import (
	"os/exec"
)

// HasInputPermission reports whether macOS Input Monitoring permission is granted.
func HasInputPermission() bool {
	if err := loadDarwinFrameworks(); err != nil {
		return false
	}
	return cgPreflightListenEvent()
}

// RequestInputPermission prompts macOS to register the app in Input Monitoring.
func RequestInputPermission() bool {
	if err := loadDarwinFrameworks(); err != nil {
		return false
	}
	return cgRequestListenEvent()
}

// OpenInputSettings opens macOS System Settings -> Privacy & Security -> Input Monitoring.
func OpenInputSettings() error {
	return exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent").Start()
}
