package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateFromLegacyWindowState(t *testing.T) {
	dir := t.TempDir()
	winState := `{"pet":{"width":840,"height":630,"x":200,"y":300}}`
	if err := os.WriteFile(filepath.Join(dir, ".window-state.json"), []byte(winState), 0o644); err != nil {
		t.Fatal(err)
	}

	s := DefaultSettings()
	res := MigrateFromLegacy(dir, &s, nil)
	if !res.Migrated {
		t.Fatal("expected Migrated=true")
	}
	if s.MigratedFrom != "0.3.x" {
		t.Errorf("MigratedFrom = %q, want 0.3.x", s.MigratedFrom)
	}
	// 840 physical px on 2x Retina -> 420 logical DIP -> 100% preset.
	if s.SizePct != 100 {
		t.Errorf("SizePct = %d, want 100", s.SizePct)
	}
	if s.PosX == nil || *s.PosX != 100 || s.PosY == nil || *s.PosY != 150 {
		t.Errorf("Pos = (%v, %v), want (100, 150)", s.PosX, s.PosY)
	}
	if fileExists(filepath.Join(dir, ".window-state.json")) {
		t.Error("expected .window-state.json to be renamed to .bak")
	}
	if !fileExists(filepath.Join(dir, ".window-state.json.bak")) {
		t.Error("expected .window-state.json.bak to exist")
	}

	// Second call must be idempotent.
	res2 := MigrateFromLegacy(dir, &s, nil)
	if res2.Migrated {
		t.Error("second migration call should be a no-op")
	}
}
