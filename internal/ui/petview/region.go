package petview

import (
	"image"
	"math"

	"github.com/egoist/mygo"
)

// DefaultCellDIP is the grid cell size in DIPs used to approximate the
// non-transparent silhouette of a pet sprite into merged rectangles.
const DefaultCellDIP = 4

// DefaultAlphaThreshold matches DaTap 0.3.0's alpha hit-test threshold (>16).
const DefaultAlphaThreshold = 16

// InputRegionFromImage builds a coarse, merged list of clickable rectangles
// (in window DIPs) covering all pixels of img whose alpha exceeds threshold.
// The image is fitted into (winW, winH) using aspect-preserving FitContain
// centered in the window.
func InputRegionFromImage(img image.Image, winW, winH int, cellDIP int, threshold uint8) []mygo.Rectangle {
	if img == nil || winW <= 0 || winH <= 0 {
		return nil
	}
	if cellDIP <= 0 {
		cellDIP = DefaultCellDIP
	}

	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	// Compute FitContain placement of the image inside (winW, winH).
	scale := math.Min(float64(winW)/float64(srcW), float64(winH)/float64(srcH))
	drawW := float64(srcW) * scale
	drawH := float64(srcH) * scale
	offX := (float64(winW) - drawW) / 2.0
	offY := (float64(winH) - drawH) / 2.0

	cols := (winW + cellDIP - 1) / cellDIP
	rows := (winH + cellDIP - 1) / cellDIP

	// Mark each grid cell opaque if any sampled pixel within that cell has alpha > threshold.
	grid := make([]bool, cols*rows)
	thresh16 := uint32(threshold) * 257 // convert 8-bit threshold to 16-bit RGBA alpha

	for py := b.Min.Y; py < b.Max.Y; py++ {
		wy := offY + float64(py-b.Min.Y)*scale
		gy := int(wy) / cellDIP
		if gy < 0 || gy >= rows {
			continue
		}
		rowOff := gy * cols
		for px := b.Min.X; px < b.Max.X; px++ {
			_, _, _, a := img.At(px, py).RGBA()
			if a <= thresh16 {
				continue
			}
			wx := offX + float64(px-b.Min.X)*scale
			gx := int(wx) / cellDIP
			if gx >= 0 && gx < cols {
				grid[rowOff+gx] = true
			}
		}
	}

	// Horizontal run-length encoding per row, followed by vertical merging of
	// adjacent runs that share the exact same X and Width.
	type span struct {
		x, w int
	}
	active := make(map[span]int) // span -> index in rects
	var rects []mygo.Rectangle

	for gy := 0; gy < rows; gy++ {
		rowOff := gy * cols
		y := gy * cellDIP
		h := cellDIP
		if y+h > winH {
			h = winH - y
		}

		nextActive := make(map[span]int)
		gx := 0
		for gx < cols {
			if !grid[rowOff+gx] {
				gx++
				continue
			}
			start := gx
			for gx < cols && grid[rowOff+gx] {
				gx++
			}
			x := start * cellDIP
			w := (gx - start) * cellDIP
			if x+w > winW {
				w = winW - x
			}
			sp := span{x: x, w: w}
			if idx, ok := active[sp]; ok && rects[idx].Y+rects[idx].Height == y {
				rects[idx].Height += h
				nextActive[sp] = idx
			} else {
				idx := len(rects)
				rects = append(rects, mygo.Rectangle{
					X:      x,
					Y:      y,
					Width:  w,
					Height: h,
				})
				nextActive[sp] = idx
			}
		}
		active = nextActive
	}

	return rects
}
