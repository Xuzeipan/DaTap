package app

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/Xuzeipan/DaTap/internal/pets"
)

const settingsFilename = "settings.json"

// Settings stores persisted user preferences in <dataDir>/settings.json.
type Settings struct {
	PetID        string `json:"petId"`
	SizePct      int    `json:"sizePct"`
	Following    bool   `json:"following"`
	PosX         *int   `json:"posX,omitempty"`
	PosY         *int   `json:"posY,omitempty"`
	MigratedFrom string `json:"migratedFrom,omitempty"`
}

// DefaultSettings returns the default settings for a fresh install.
func DefaultSettings() Settings {
	return Settings{
		PetID:     pets.BuiltinDefault,
		SizePct:   80,
		Following: true,
	}
}

// LoadSettings reads settings.json from dataDir, falling back to DefaultSettings
// if the file does not exist or cannot be parsed.
func LoadSettings(dataDir string) Settings {
	def := DefaultSettings()
	raw, err := os.ReadFile(filepath.Join(dataDir, settingsFilename))
	if err != nil {
		return def
	}
	var s Settings
	// Pre-populate Following=true so older/partial JSON without the field keeps following enabled.
	s.Following = true
	if err := json.Unmarshal(raw, &s); err != nil {
		return def
	}
	if s.PetID == "" {
		s.PetID = def.PetID
	}
	if s.SizePct <= 0 {
		s.SizePct = def.SizePct
	}
	return s
}

// SaveSettings atomically writes settings.json inside dataDir.
func SaveSettings(dataDir string, s Settings) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dataDir, settingsFilename)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}
