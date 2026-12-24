//go:build darwin

package app

import (
	"os"
	"path/filepath"
)

// cleanupLegacyOSInstall removes the old Tauri autostart LaunchAgent
// (~/Library/LaunchAgents/DaTap.plist) if present, and migrates the user's
// autostart preference to MyGo's SetOpenAtLogin.
func cleanupLegacyOSInstall(enableAutostart func() error) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "DaTap.plist")
	if !fileExists(plist) {
		return false
	}
	_ = os.Remove(plist)
	if enableAutostart != nil {
		_ = enableAutostart()
	}
	return true
}
