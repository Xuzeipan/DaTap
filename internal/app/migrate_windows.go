//go:build windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// cleanupLegacyOSInstall removes DaTap 0.3.x's Windows NSIS install
// (%LOCALAPPDATA%\DaTap) and HKCU\...\Run\DaTap autostart entry when migrating
// to MyGo's %LOCALAPPDATA%\Programs\DaTap install location (plan §6.2 #4).
func cleanupLegacyOSInstall(enableAutostart func() error) bool {
	cleaned := false

	// 1) Remove old Tauri autostart Run key if present and migrate to SetOpenAtLogin.
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		if _, _, err := k.GetStringValue("DaTap"); err == nil {
			_ = k.DeleteValue("DaTap")
			cleaned = true
			if enableAutostart != nil {
				_ = enableAutostart()
			}
		}
		_ = k.Close()
	}

	// 2) Check old Uninstall entry pointing to %LOCALAPPDATA%\DaTap (not Programs\DaTap).
	localApp := os.Getenv("LOCALAPPDATA")
	if localApp == "" {
		return cleaned
	}
	oldDir := filepath.Clean(filepath.Join(localApp, "DaTap"))
	uninstPath := `Software\Microsoft\Windows\CurrentVersion\Uninstall\DaTap`
	if k, err := registry.OpenKey(registry.CURRENT_USER, uninstPath, registry.QUERY_VALUE); err == nil {
		loc, _, _ := k.GetStringValue("InstallLocation")
		uninstCmd, _, _ := k.GetStringValue("UninstallString")
		_ = k.Close()

		if strings.EqualFold(filepath.Clean(loc), oldDir) {
			cleaned = true
			ranUninstaller := false
			uninstExe := strings.Trim(strings.TrimSpace(uninstCmd), `"`)
			if uninstExe != "" && fileExists(uninstExe) {
				if err := exec.Command(uninstExe, "/S").Run(); err == nil {
					ranUninstaller = true
				}
			}
			if !ranUninstaller {
				_ = os.RemoveAll(oldDir)
				_ = registry.DeleteKey(registry.CURRENT_USER, uninstPath)
			}
		}
	}

	return cleaned
}
