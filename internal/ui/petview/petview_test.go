package petview

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/Xuzeipan/DaTap/assets"
	"github.com/Xuzeipan/DaTap/internal/input"
	"github.com/Xuzeipan/DaTap/internal/pets"
	"github.com/egoist/mygo/ui"
)

func TestPetViewDeskModeAndBacklitKeyboard(t *testing.T) {
	loaded, err := pets.Load(pets.BuiltinDefault, "", assets.FS)
	if err != nil {
		t.Fatalf("Load default pet: %v", err)
	}

	w, h := DimensionsForPct(80)
	st := NewState(loaded, w, h)
	defer st.Close()

	tt := ui.NewTester(st.View, float32(w), float32(h))
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if st.CurrentFile() != "desk_idle.png" {
		t.Fatalf("initial file = %q, want desk_idle.png", st.CurrentFile())
	}
	if st.RegionCount() == 0 {
		t.Fatal("expected non-empty input region")
	}

	// KeyA is on the "right" side in rotated desk view -> desk_tap_right.png.
	st.OnInput(input.Event{Kind: input.KindKeyDown, HID: 0x04, KeyID: "KeyA"})
	if st.CurrentFile() != "desk_tap_right.png" {
		t.Errorf("after KeyA down, file = %q, want desk_tap_right.png", st.CurrentFile())
	}

	// KeyL is on the "left" side -> desk_tap_left.png.
	st.OnInput(input.Event{Kind: input.KindKeyDown, HID: 0x0F, KeyID: "KeyL"})
	if st.CurrentFile() != "desk_tap_left.png" {
		t.Errorf("after KeyL down, file = %q, want desk_tap_left.png", st.CurrentFile())
	}

	// Releasing both keys returns to idle.
	st.OnInput(input.Event{Kind: input.KindKeyUp, HID: 0x04, KeyID: "KeyA"})
	st.OnInput(input.Event{Kind: input.KindKeyUp, HID: 0x0F, KeyID: "KeyL"})
	if st.CurrentFile() != "desk_idle.png" {
		t.Errorf("after releasing all keys, file = %q, want desk_idle.png", st.CurrentFile())
	}

	// Pause following -> ignores input.
	st.SetFollowing(false)
	st.OnInput(input.Event{Kind: input.KindKeyDown, HID: 0x04, KeyID: "KeyA"})
	if st.CurrentFile() != "desk_idle.png" {
		t.Errorf("while paused, file = %q, want desk_idle.png", st.CurrentFile())
	}
}

func TestPetViewClassicModeOffsetsAndCycling(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	img.SetNRGBA(32, 32, color.NRGBA{R: 255, G: 255, B: 255, A: 255})

	classic := &pets.LoadedPet{
		ID: "test-classic",
		Manifest: pets.Manifest{
			Name: "Classic",
			Mode: "classic",
			States: &pets.States{
				Idle:  "idle.png",
				Key:   []string{"k1.png", "k2.png"},
				Mouse: "mouse.png",
				Sleep: "sleep.png",
			},
			KeyHoldMs:      50,
			IdleToSleepSec: 1,
		},
		Images: map[string]image.Image{
			"idle.png":  img,
			"k1.png":    img,
			"k2.png":    img,
			"mouse.png": img,
			"sleep.png": img,
		},
	}

	st := NewState(classic, 336, 252)
	defer st.Close()

	_ = ui.NewTester(st.View, 336, 252)

	// Cycles through key frames k2 -> k1.
	st.OnInput(input.Event{Kind: input.KindKeyDown, HID: 0x04, KeyID: "KeyA"})
	if st.CurrentFile() != "k2.png" {
		t.Errorf("first key frame = %q, want k2.png", st.CurrentFile())
	}
	st.OnInput(input.Event{Kind: input.KindKeyDown, HID: 0x05, KeyID: "KeyB"})
	if st.CurrentFile() != "k1.png" {
		t.Errorf("second key frame = %q, want k1.png", st.CurrentFile())
	}

	// Wait past hold time and move mouse -> switches to mouse pose + non-zero offset.
	time.Sleep(70 * time.Millisecond)
	st.OnInput(input.Event{Kind: input.KindMouseMove, X: 100, Y: 100})
	st.OnInput(input.Event{Kind: input.KindMouseMove, X: 120, Y: 110})
	if st.CurrentFile() != "mouse.png" {
		t.Errorf("mouse move pose = %q, want mouse.png", st.CurrentFile())
	}
	st.mu.Lock()
	offX, tilt := st.offX, st.tiltDeg
	st.mu.Unlock()
	if offX <= 0 || tilt <= 0 {
		t.Errorf("expected positive offset/tilt on rightward move, got offX=%v tilt=%v", offX, tilt)
	}
}
