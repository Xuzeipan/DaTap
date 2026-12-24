package app

import "testing"

func TestSettingsLoadSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()

	// Missing file returns defaults.
	got := LoadSettings(dir)
	if got.PetID != "__builtin__:default" || got.SizePct != 80 || !got.Following {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	x, y := 120, 240
	want := Settings{
		PetID:     "__builtin__:ggbond",
		SizePct:   100,
		Following: false,
		PosX:      &x,
		PosY:      &y,
	}
	if err := SaveSettings(dir, want); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	loaded := LoadSettings(dir)
	if loaded.PetID != want.PetID || loaded.SizePct != want.SizePct || loaded.Following != want.Following {
		t.Fatalf("loaded = %+v, want %+v", loaded, want)
	}
	if loaded.PosX == nil || *loaded.PosX != 120 || loaded.PosY == nil || *loaded.PosY != 240 {
		t.Fatalf("loaded pos = (%v, %v), want (120, 240)", loaded.PosX, loaded.PosY)
	}
}
