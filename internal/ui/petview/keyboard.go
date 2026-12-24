package petview

import (
	"github.com/Xuzeipan/DaTap/internal/pets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// BaseWidth and BaseHeight match DaTap 0.3.0's logical reference viewport (420×315).
	BaseWidth  = 420
	BaseHeight = 315
)

// SizePreset represents one of the 5 standard pet window size presets.
type SizePreset struct {
	Pct   int
	Label string
}

// SizePresets matches DaTap 0.3.0's 5 tray size options.
var SizePresets = []SizePreset{
	{Pct: 50, Label: "迷你 (50%)"},
	{Pct: 65, Label: "小号 (65%)"},
	{Pct: 80, Label: "中号 (80%)"},
	{Pct: 100, Label: "标准 (100%)"},
	{Pct: 120, Label: "大号 (120%)"},
}

// DimensionsForPct returns the logical window width and height for a size percentage.
func DimensionsForPct(pct int) (int, int) {
	if pct <= 0 {
		pct = 80
	}
	return (BaseWidth * pct) / 100, (BaseHeight * pct) / 100
}

type keySpec struct {
	id   string
	w    float64
	side string // "left" or "right"
}

// kbRows matches src/main.ts KB_ROWS verbatim (180° rotated desk view:
// Q/A/Z are on the right side of the image, P/L/Enter on the left).
var kbRows = [][]keySpec{
	{
		{id: "Escape", w: 1.1, side: "right"},
		{id: "Num1", w: 1, side: "right"},
		{id: "Num2", w: 1, side: "right"},
		{id: "Num3", w: 1, side: "right"},
		{id: "Num4", w: 1, side: "right"},
		{id: "Num5", w: 1, side: "right"},
		{id: "Num6", w: 1, side: "right"},
		{id: "Num7", w: 1, side: "left"},
		{id: "Num8", w: 1, side: "left"},
		{id: "Num9", w: 1, side: "left"},
		{id: "Num0", w: 1, side: "left"},
		{id: "Minus", w: 1, side: "left"},
		{id: "Equal", w: 1, side: "left"},
		{id: "Backspace", w: 1.5, side: "left"},
	},
	{
		{id: "Tab", w: 1.4, side: "right"},
		{id: "KeyQ", w: 1, side: "right"},
		{id: "KeyW", w: 1, side: "right"},
		{id: "KeyE", w: 1, side: "right"},
		{id: "KeyR", w: 1, side: "right"},
		{id: "KeyT", w: 1, side: "right"},
		{id: "KeyY", w: 1, side: "left"},
		{id: "KeyU", w: 1, side: "left"},
		{id: "KeyI", w: 1, side: "left"},
		{id: "KeyO", w: 1, side: "left"},
		{id: "KeyP", w: 1, side: "left"},
		{id: "LeftBracket", w: 1, side: "left"},
		{id: "RightBracket", w: 1, side: "left"},
		{id: "BackSlash", w: 1.2, side: "left"},
	},
	{
		{id: "CapsLock", w: 1.7, side: "right"},
		{id: "KeyA", w: 1, side: "right"},
		{id: "KeyS", w: 1, side: "right"},
		{id: "KeyD", w: 1, side: "right"},
		{id: "KeyF", w: 1, side: "right"},
		{id: "KeyG", w: 1, side: "right"},
		{id: "KeyH", w: 1, side: "left"},
		{id: "KeyJ", w: 1, side: "left"},
		{id: "KeyK", w: 1, side: "left"},
		{id: "KeyL", w: 1, side: "left"},
		{id: "SemiColon", w: 1, side: "left"},
		{id: "Quote", w: 1, side: "left"},
		{id: "Return", w: 1.9, side: "left"},
	},
	{
		{id: "ShiftLeft", w: 2.2, side: "right"},
		{id: "KeyZ", w: 1, side: "right"},
		{id: "KeyX", w: 1, side: "right"},
		{id: "KeyC", w: 1, side: "right"},
		{id: "KeyV", w: 1, side: "right"},
		{id: "KeyB", w: 1, side: "right"},
		{id: "KeyN", w: 1, side: "left"},
		{id: "KeyM", w: 1, side: "left"},
		{id: "Comma", w: 1, side: "left"},
		{id: "Dot", w: 1, side: "left"},
		{id: "Slash", w: 1, side: "left"},
		{id: "ShiftRight", w: 2.4, side: "left"},
	},
	{
		{id: "ControlLeft", w: 1.4, side: "right"},
		{id: "AltLeft", w: 1.3, side: "right"},
		{id: "MetaLeft", w: 1.4, side: "right"},
		{id: "Space", w: 6.2, side: "left"},
		{id: "MetaRight", w: 1.3, side: "left"},
		{id: "AltRight", w: 1.3, side: "left"},
		{id: "ControlRight", w: 1.7, side: "left"},
	},
}

var keySideMap = func() map[string]string {
	m := make(map[string]string, 70)
	for _, row := range kbRows {
		for _, k := range row {
			m[k.id] = k.side
		}
	}
	return m
}()

// KeySide returns "left", "right", or "" for the given key ID.
func KeySide(keyID string) string {
	return keySideMap[keyID]
}

// normQuad stores the 4 vertices of a keycap normalized to [0..1]×[0..1] of the 420×315 viewBox.
type normQuad [4][2]float32

// KeyboardLayout holds precomputed normalized keycap quads for a desk pet's KeyboardQuad.
type KeyboardLayout struct {
	quads map[string]normQuad
}

// BuildKeyboardLayout projects all 5 rows of keys through the 3-point affine
// calibration (esc, backspace, lctrl) from manifest.json.
func BuildKeyboardLayout(q *pets.KeyboardQuad) *KeyboardLayout {
	if q == nil {
		return nil
	}
	ex, ey := q.Esc[0], q.Esc[1]
	bx, by := q.Backspace[0], q.Backspace[1]
	cx0, cy0 := q.LCtrl[0], q.LCtrl[1]

	a := (bx - ex) / 140.0
	b := (by - ey) / 140.0
	c := (cx0 - ex) / 52.0
	d := (cy0 - ey) / 52.0

	project := func(x, y float64) [2]float32 {
		px := a*x + c*y + ex
		py := b*x + d*y + ey
		return [2]float32{float32(px / BaseWidth), float32(py / BaseHeight)}
	}

	const gap = 1.6
	rowH := (52.0 - gap*float64(len(kbRows)-1)) / float64(len(kbRows))
	quads := make(map[string]normQuad, 70)

	for rIdx, row := range kbRows {
		totalUnits := 0.0
		for _, k := range row {
			totalUnits += k.w
		}
		unitW := (140.0 - gap*float64(len(row)-1)) / totalUnits
		cx := 0.0
		cy := float64(rIdx) * (rowH + gap)
		for _, k := range row {
			kw := unitW * k.w
			quads[k.id] = normQuad{
				project(cx, cy),
				project(cx+kw, cy),
				project(cx+kw, cy+rowH),
				project(cx, cy+rowH),
			}
			cx += kw + gap
		}
	}
	return &KeyboardLayout{quads: quads}
}

var (
	colorKeyGlowOuter  = s.RGBA(255, 126, 88, 76)  // soft bloom halo
	colorKeyGlowFill   = s.RGBA(255, 126, 88, 194) // rgba(255, 126, 88, 0.76)
	colorKeyGlowStroke = s.RGBA(255, 224, 200, 235)
)

// DrawPressedKeys renders glowing warm-orange keycaps for all currently pressed keys.
func (kl *KeyboardLayout) DrawPressedKeys(p *ui.Painter, r ui.Rect, pressed map[string]struct{}) {
	if kl == nil || len(pressed) == 0 {
		return
	}
	for id := range pressed {
		q, ok := kl.quads[id]
		if !ok {
			continue
		}
		var path ui.Path
		for i, pt := range q {
			x := r.X + pt[0]*r.W
			y := r.Y + pt[1]*r.H + 1.0 // subtle 1 DIP press depth
			if i == 0 {
				path.MoveTo(x, y)
			} else {
				path.LineTo(x, y)
			}
		}
		path.Close()
		p.StrokePath(&path, 3.0, colorKeyGlowOuter)
		p.FillPath(&path, colorKeyGlowFill)
		p.StrokePath(&path, 0.8, colorKeyGlowStroke)
	}
}
