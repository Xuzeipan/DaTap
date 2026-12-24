package wizardview

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// BgMode selects green-screen or magenta-screen chroma keying.
type BgMode string

const (
	BgGreen   BgMode = "green"
	BgMagenta BgMode = "magenta"
)

// PoseSpec maps a 3×2 grid cell to its DaTap desk filename and display label.
type PoseSpec struct {
	File  string
	Label string
	Col   int
	Row   int
}

// PoseSpecs matches src/wizard.ts POSE_SPECS verbatim.
var PoseSpecs = [6]PoseSpec{
	{File: "desk_idle.png", Label: "待机 (Idle)", Col: 0, Row: 0},
	{File: "desk_tap_left.png", Label: "敲左键区", Col: 1, Row: 0},
	{File: "desk_tap_right.png", Label: "敲右键区", Col: 2, Row: 0},
	{File: "desk_mouse_left.png", Label: "鼠标左摆", Col: 0, Row: 1},
	{File: "desk_mouse_right.png", Label: "鼠标右摆", Col: 1, Row: 1},
	{File: "desk_sleep.png", Label: "闭眼睡觉", Col: 2, Row: 1},
}

// StylePreset represents a prompt art style chip.
type StylePreset struct {
	Label string
	Prompt string
}

// StylePresets lists the art style chips offered in the wizard.
var StylePresets = []StylePreset{
	{Label: "3D 盲盒手办", Prompt: "3D clay / blind-box vinyl toy style, velvety matte texture, warm studio rim lighting"},
	{Label: "扁平矢量", Prompt: "clean flat vector illustration style, crisp outlines, vibrant pastel palette"},
	{Label: "像素风", Prompt: "cozy high-detail 16-bit pixel art style, crisp pixel edges, warm colors"},
	{Label: "二次元厚涂", Prompt: "anime cel-shaded illustration style, soft painterly highlights, cute chibi proportions"},
}

// ChromaParams controls green/magenta background removal.
type ChromaParams struct {
	Mode      BgMode
	Threshold float64 // low cutoff (default 35)
	Softness  float64 // ramp width above threshold (default 45)
	Spill     float64 // spill suppression 0..1 (default 0.85)
}

// DefaultChromaParams returns the default wizard chroma-key tuning.
func DefaultChromaParams() ChromaParams {
	return ChromaParams{
		Mode:      BgGreen,
		Threshold: 35,
		Softness:  45,
		Spill:     0.85,
	}
}

// BuildPrompt generates the exact 3×2 AI sprite sheet prompt from DaTap 0.3.0.
func BuildPrompt(charDesc, styleDesc string, mode BgMode) string {
	char := strings.TrimSpace(charDesc)
	if char == "" {
		char = "cute plump shadow cat"
	}
	if strings.TrimSpace(styleDesc) == "" {
		styleDesc = StylePresets[0].Prompt
	}
	bgDesc := "solid pure flat chroma-key green (#00FF00)"
	if mode == BgMagenta {
		bgDesc = "solid pure flat chroma-key magenta (#FF00FF)"
	}

	return fmt.Sprintf(
		"A clean 3x2 sprite sheet grid (6 equal-sized panels, 3 columns by 2 rows) of a cute plump %s in %s, sitting closely behind a compact floating desk, elevated top-down 3/4 BongoCat desk perspective. "+
			"All 6 panels MUST have the EXACT same camera angle, framing, scale, lighting, and identical positioning of the character's head, floating cream-white rounded desk (angled slightly upward from left to right), soft slate-gray rounded mousepad on the left half, and chunky minimalist mini mechanical keyboard (blank rounded keycaps in 4-5 rows, oriented facing the character with the spacebar on the back edge) on the right half. "+
			"BOTH paws are seamlessly attached to the character's body: the left paw (viewer's left) rests on a cute wireless mouse on the mousepad, and the right paw (viewer's right) rests at the keyboard. Only the paw positions, mouse position, and eyes differ across the 6 panels:\n"+
			"- Row 1, Col 1 (Idle): Left paw holding mouse in center of mousepad, right paw resting on back edge of keyboard, bright eyes looking forward.\n"+
			"- Row 1, Col 2 (Tap Left): Right paw pressing down onto the left-middle keys of the keyboard, left paw holding mouse in center, eyes looking down at keyboard.\n"+
			"- Row 1, Col 3 (Tap Right): Right paw pressing down onto the right-middle keys of the keyboard, left paw holding mouse in center, eyes looking down at keyboard.\n"+
			"- Row 2, Col 1 (Mouse Left): Left paw sliding the mouse clearly toward the LEFT edge of the mousepad, right paw resting on keyboard edge, eyes glancing toward mouse.\n"+
			"- Row 2, Col 2 (Mouse Right): Left paw sliding the mouse clearly toward the RIGHT edge of the mousepad, right paw resting on keyboard edge, eyes glancing toward mouse.\n"+
			"- Row 2, Col 3 (Sleep): Eyes gently closed in peaceful curved sleeping eyelids, left paw resting on mouse in center, right paw resting on keyboard edge, no \"Zzz\".\n"+
			"CRITICAL: %s background across the entire image, NO grid lines, NO borders, NO panel dividers, NO cast shadows on the background, NO text, NO labels, NO watermarks. 3:2 aspect ratio.",
		char, styleDesc, bgDesc,
	)
}

// ProcessedSheet holds the 6 cropped, chroma-keyed 840×630 sprites and their PNG bytes.
type ProcessedSheet struct {
	Images   map[string]*image.NRGBA
	PNGBytes map[string][]byte
}

// ProcessSheet slices a 3×2 sprite sheet, applies chroma-key removal, computes
// the joint non-transparent 4:3 bounding box, scales each pose to 840×630, and
// encodes each as PNG.
func ProcessSheet(src image.Image, params ChromaParams) (*ProcessedSheet, error) {
	if src == nil {
		return nil, errors.New("source image is nil")
	}
	b := src.Bounds()
	cw := b.Dx() / 3
	ch := b.Dy() / 2
	if cw < 32 || ch < 32 {
		return nil, errors.New("图片尺寸过小，请上传高分辨率 3×2 精灵图")
	}

	soft := params.Softness
	if soft < 1 {
		soft = 1
	}

	// 1) Slice and chroma-key all 6 panels.
	panels := make([]*image.NRGBA, 6)
	for i, spec := range PoseSpecs {
		panels[i] = chromaKeyPanel(
			src,
			b.Min.X+spec.Col*cw,
			b.Min.Y+spec.Row*ch,
			cw, ch,
			params.Mode,
			params.Threshold,
			soft,
			params.Spill,
		)
	}

	// 2) Compute joint non-transparent bounding box across all 6 panels.
	minX, minY := cw, ch
	maxX, maxY := 0, 0
	for _, p := range panels {
		for y := 0; y < ch; y++ {
			rowOff := y * p.Stride
			for x := 0; x < cw; x++ {
				if p.Pix[rowOff+x*4+3] > 20 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
	}
	if minX >= maxX || minY >= maxY {
		minX, minY, maxX, maxY = 0, 0, cw-1, ch-1
	}

	bw := maxX - minX + 1
	bh := maxY - minY + 1
	pad := int(math.Round(float64(max(bw, bh)) * 0.04))
	cx := float64(minX+maxX) / 2.0
	cy := float64(minY+maxY) / 2.0
	cropW := bw + pad*2
	cropH := bh + pad*2
	if float64(cropW)/float64(cropH) > 4.0/3.0 {
		cropH = int(math.Ceil(float64(cropW) * 3.0 / 4.0))
	} else {
		cropW = int(math.Ceil(float64(cropH) * 4.0 / 3.0))
	}
	lx := int(math.Round(cx - float64(cropW)/2.0))
	ty := int(math.Round(cy - float64(cropH)/2.0))

	// 3) Crop (padding transparent outside panel bounds) and scale to 840×630.
	const outW, outH = 840, 630
	res := &ProcessedSheet{
		Images:   make(map[string]*image.NRGBA, 6),
		PNGBytes: make(map[string][]byte, 6),
	}
	for i, spec := range PoseSpecs {
		cropped := image.NewNRGBA(image.Rect(0, 0, cropW, cropH))
		// Copy overlapping region from panel into cropped.
		srcRect := image.Rect(lx, ty, lx+cropW, ty+cropH).Intersect(panels[i].Bounds())
		if !srcRect.Empty() {
			dstPt := image.Pt(srcRect.Min.X-lx, srcRect.Min.Y-ty)
			draw.Copy(cropped, dstPt, panels[i], srcRect, draw.Src, nil)
		}

		scaled := image.NewNRGBA(image.Rect(0, 0, outW, outH))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), cropped, cropped.Bounds(), draw.Src, nil)

		var buf bytes.Buffer
		if err := png.Encode(&buf, scaled); err != nil {
			return nil, fmt.Errorf("encode %s: %w", spec.File, err)
		}
		res.Images[spec.File] = scaled
		res.PNGBytes[spec.File] = buf.Bytes()
	}

	return res, nil
}

func chromaKeyPanel(src image.Image, sx, sy, sw, sh int, mode BgMode, low, softRange, spill float64) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, sw, sh))
	high := low + softRange

	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			c := color.NRGBAModel.Convert(src.At(sx+x, sy+y)).(color.NRGBA)
			r, g, b := float64(c.R), float64(c.G), float64(c.B)
			nr, ng, nb := r, g, b

			var excess float64
			if mode == BgGreen {
				maxRB := math.Max(r, b)
				excess = g - maxRB
				if excess > 0 {
					ng = math.Max(0, math.Round(g-excess*spill))
				}
			} else {
				minRB := math.Min(r, b)
				excess = minRB - g
				if excess > 0 {
					nr = math.Max(0, math.Round(r-excess*spill))
					nb = math.Max(0, math.Round(b-excess*spill))
				}
			}

			t := (excess - low) / (high - low)
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			alpha := 1.0 - t
			if alpha < 0.02 {
				out.SetNRGBA(x, y, color.NRGBA{})
				continue
			}
			out.SetNRGBA(x, y, color.NRGBA{
				R: clampByte(nr),
				G: clampByte(ng),
				B: clampByte(nb),
				A: clampByte(math.Round(alpha * 255.0)),
			})
		}
	}
	return out
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}
