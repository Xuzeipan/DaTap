package pets

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Xuzeipan/DaTap/assets"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestLoadBuiltins(t *testing.T) {
	for _, b := range Builtins {
		p, err := Load(b.ID, "", assets.FS)
		if err != nil {
			t.Fatalf("Load(%q): %v", b.ID, err)
		}
		if !p.Manifest.IsDesk() {
			t.Errorf("%q: expected desk mode", b.ID)
		}
		if p.Manifest.Keyboard == nil {
			t.Errorf("%q: expected keyboard quad", b.ID)
		}
		if len(p.Images) < 6 {
			t.Errorf("%q: expected >= 6 decoded images, got %d", b.ID, len(p.Images))
		}
	}
}

func TestValidNameAndSafeJoin(t *testing.T) {
	invalid := []string{"", ".", "..", ".hidden", "../escape", "a/b", `a\b`, "C:foo"}
	for _, name := range invalid {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}

	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secret, makePNG(t, 2, 2), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "evil.png")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := SafeJoin(root, "evil.png"); err == nil {
		t.Fatal("SafeJoin allowed symlink escaping root")
	}
}

func TestSaveScanLoadClassicPet(t *testing.T) {
	dir := t.TempDir()
	pngData := makePNG(t, 16, 16)
	m := Manifest{
		Name: "测试经典宠",
		Mode: "classic",
		States: &States{
			Idle:  "idle.png",
			Key:   []string{"key1.png", "key2.png"},
			Mouse: "mouse.png",
			Sleep: "sleep.png",
		},
		Mouse:          &MouseCfg{MaxOffsetPx: 14, MaxTiltDeg: 5},
		KeyHoldMs:      130,
		IdleToSleepSec: 45,
	}
	imgs := map[string][]byte{
		"idle.png":  pngData,
		"key1.png":  pngData,
		"key2.png":  pngData,
		"mouse.png": pngData,
		"sleep.png": pngData,
	}

	if err := Save("my-classic", dir, m, imgs); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Hidden/reserved folder should be ignored by ScanDir.
	if err := os.MkdirAll(filepath.Join(dir, "__reserved"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "__reserved", "manifest.json"), []byte("{}"), 0o644)

	ids := ScanDir(dir)
	if len(ids) != 1 || ids[0] != "my-classic" {
		t.Fatalf("ScanDir = %v, want [my-classic]", ids)
	}

	loaded, err := Load("my-classic", dir, assets.FS)
	if err != nil {
		t.Fatalf("Load custom: %v", err)
	}
	if loaded.Manifest.IsDesk() {
		t.Fatal("expected classic mode")
	}
	if len(loaded.Images) != 5 {
		t.Fatalf("expected 5 decoded images, got %d", len(loaded.Images))
	}
}
