package app

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"

	"github.com/Xuzeipan/DaTap/internal/ui/petview"
)

// MigrationResult summarizes actions performed during first-start 0.3.x migration.
type MigrationResult struct {
	Migrated           bool
	ImportedWindowPos  bool
	ImportedSizePct    int
	CleanedOldAutostart bool
}

type legacyWindowEntry struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	X      int `json:"x"`
	Y      int `json:"y"`
}

// MigrateFromLegacy performs idempotent first-start migration from DaTap 0.3.x
// (Tauri 2) into settings.json, preserving custom pets and link.json in place.
func MigrateFromLegacy(dataDir string, settings *Settings, enableAutostart func() error) MigrationResult {
	var res MigrationResult
	if settings.MigratedFrom != "" {
		return res
	}

	// Detect whether this machine had a 0.3.x installation.
	winStatePath := filepath.Join(dataDir, ".window-state.json")
	linkPath := filepath.Join(dataDir, "link.json")
	petsDir := filepath.Join(dataDir, "pets")

	hasWinState := fileExists(winStatePath)
	hasLegacyData := hasWinState || fileExists(linkPath) || hasCustomPets(petsDir)

	if hasWinState {
		if raw, err := os.ReadFile(winStatePath); err == nil {
			var parsed map[string]legacyWindowEntry
			if err := json.Unmarshal(raw, &parsed); err == nil {
				if petWin, ok := parsed["pet"]; ok && petWin.Width > 0 {
					// Tauri window-state stores physical pixels; approximate logical DIPs
					// (scale 1.0 or 2.0 on Retina: if width > 600 assume 2x Retina).
					logicalW := float64(petWin.Width)
					scale := 1.0
					if logicalW > 600 {
						scale = 2.0
						logicalW /= scale
					}
					pct := nearestSizePct(logicalW)
					settings.SizePct = pct
					res.ImportedSizePct = pct

					if petWin.X != 0 || petWin.Y != 0 {
						x := int(math.Round(float64(petWin.X) / scale))
						y := int(math.Round(float64(petWin.Y) / scale))
						settings.PosX = &x
						settings.PosY = &y
						res.ImportedWindowPos = true
					}
				}
			}
			_ = os.Rename(winStatePath, winStatePath+".bak")
		}
	}

	if cleaned := cleanupLegacyOSInstall(enableAutostart); cleaned {
		res.CleanedOldAutostart = true
		hasLegacyData = true
	}

	if hasLegacyData {
		settings.MigratedFrom = "0.3.x"
		res.Migrated = true
	} else {
		settings.MigratedFrom = "fresh"
	}
	_ = SaveSettings(dataDir, *settings)
	return res
}

func nearestSizePct(logicalW float64) int {
	pct := int(math.Round(logicalW / float64(petview.BaseWidth) * 100.0))
	best := 80
	bestDiff := 1<<30 - 1
	for _, preset := range petview.SizePresets {
		diff := preset.Pct - pct
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			bestDiff = diff
			best = preset.Pct
		}
	}
	return best
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func hasCustomPets(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	return len(entries) > 0
}
