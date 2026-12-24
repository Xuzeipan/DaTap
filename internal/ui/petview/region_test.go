package petview

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/Xuzeipan/DaTap/assets"
)

func TestInputRegionFromImage_SquareMergedToSingleRect(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 20; y < 60; y++ {
		for x := 32; x < 72; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}

	rects := InputRegionFromImage(img, 100, 100, 4, DefaultAlphaThreshold)
	if len(rects) != 1 {
		t.Fatalf("expected 1 merged rect, got %d: %+v", len(rects), rects)
	}
	r := rects[0]
	if r.X != 32 || r.Y != 20 || r.Width != 40 || r.Height != 40 {
		t.Errorf("unexpected rect %+v, want {32 20 40 40}", r)
	}
}

func TestInputRegionFromImage_LowAlphaIgnored(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 100, G: 100, B: 100, A: DefaultAlphaThreshold})
		}
	}

	rects := InputRegionFromImage(img, 64, 64, 4, DefaultAlphaThreshold)
	if len(rects) != 0 {
		t.Fatalf("expected 0 rects for alpha <= threshold, got %d", len(rects))
	}
}

func TestInputRegionFromImage_DefaultPetSprite(t *testing.T) {
	raw, err := assets.FS.ReadFile("pets/default/desk_idle.png")
	if err != nil {
		t.Fatalf("read default pet sprite: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}

	rects := InputRegionFromImage(img, 320, 240, DefaultCellDIP, DefaultAlphaThreshold)
	if len(rects) == 0 {
		t.Fatal("expected non-empty input region for default pet")
	}
	if len(rects) > 256 {
		t.Errorf("too many rectangles (%d) for 4-DIP grid", len(rects))
	}
	t.Logf("default desk_idle.png -> %d merged rectangles at 320x240", len(rects))
}
