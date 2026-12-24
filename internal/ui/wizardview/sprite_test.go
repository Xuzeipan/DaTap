package wizardview

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestBuildPromptModes(t *testing.T) {
	pGreen := BuildPrompt("shiba inu", "", BgGreen)
	if !strings.Contains(pGreen, "shiba inu") || !strings.Contains(pGreen, "#00FF00") {
		t.Errorf("unexpected green prompt: %s", pGreen)
	}
	pMag := BuildPrompt("", "pixel art", BgMagenta)
	if !strings.Contains(pMag, "cute plump shadow cat") || !strings.Contains(pMag, "#FF00FF") {
		t.Errorf("unexpected magenta prompt: %s", pMag)
	}
}

func TestProcessSheetChromaKeyAndSlice(t *testing.T) {
	// Create a synthetic 300x200 3x2 sheet with pure green background and a red square in each panel.
	sheet := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	green := color.NRGBA{R: 0, G: 255, B: 0, A: 255}
	red := color.NRGBA{R: 220, G: 40, B: 40, A: 255}

	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			sheet.SetNRGBA(x, y, green)
		}
	}
	for _, spec := range PoseSpecs {
		ox := spec.Col * 100
		oy := spec.Row * 100
		for y := 25; y < 75; y++ {
			for x := 25; x < 75; x++ {
				sheet.SetNRGBA(ox+x, oy+y, red)
			}
		}
	}

	res, err := ProcessSheet(sheet, DefaultChromaParams())
	if err != nil {
		t.Fatalf("ProcessSheet: %v", err)
	}
	if len(res.Images) != 6 || len(res.PNGBytes) != 6 {
		t.Fatalf("expected 6 processed images, got %d / %d", len(res.Images), len(res.PNGBytes))
	}

	idle := res.Images["desk_idle.png"]
	if idle.Bounds().Dx() != 840 || idle.Bounds().Dy() != 630 {
		t.Fatalf("expected 840x630 output, got %dx%d", idle.Bounds().Dx(), idle.Bounds().Dy())
	}
	// Corner should be fully transparent (green removed), center should be opaque red.
	if a := idle.NRGBAAt(0, 0).A; a != 0 {
		t.Errorf("corner alpha = %d, want 0", a)
	}
	center := idle.NRGBAAt(420, 315)
	if center.A < 250 || center.R < 200 {
		t.Errorf("center pixel = %+v, want opaque red", center)
	}
}
