package app

import (
	"os"
	"path/filepath"
	"runtime"
)

const AppIdentifier = "com.datap.app"

// LegacyDataDir returns DaTap 0.3.0's data directory so custom pets and link.json
// stay in place without moving files across the migration:
//   - macOS:   ~/Library/Application Support/com.datap.app
//   - Windows: %APPDATA%\com.datap.app
//   - Linux:   $XDG_DATA_HOME/com.datap.app (or ~/.local/share/com.datap.app)
func LegacyDataDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", AppIdentifier), nil
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, AppIdentifier), nil
		}
		cfg, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(cfg, AppIdentifier), nil
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, AppIdentifier), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", AppIdentifier), nil
	}
}

// PetsDir returns the custom pets directory inside dataDir and ensures it exists.
func PetsDir(dataDir string) string {
	dir := filepath.Join(dataDir, "pets")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}
