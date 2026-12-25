package app

import "github.com/egoist/mygo"

const (
	petEdgeMargin  = 24
	minVisibleOverlap = 64
)

// DefaultPetPosition places the pet in the bottom-right corner of the primary
// display's work area (in logical DIPs).
func DefaultPetPosition(winW, winH int, displays []mygo.Display) (x, y int) {
	if len(displays) == 0 {
		return 100, 100
	}
	primary := displays[0]
	for _, d := range displays {
		if d.Primary {
			primary = d
			break
		}
	}
	area := primary.WorkArea
	if area.Width <= 0 || area.Height <= 0 {
		area = primary.Bounds
	}
	x = area.X + area.Width - winW - petEdgeMargin
	y = area.Y + area.Height - winH - petEdgeMargin
	if x < area.X {
		x = area.X
	}
	if y < area.Y {
		y = area.Y
	}
	return x, y
}

// ResolvePetPosition validates a saved (posX, posY) against all connected
// displays. If nil or off-screen (e.g. physical pixel coordinates migrated from
// 0.3.x under Windows DPI scaling, or an unplugged monitor), it falls back to
// DefaultPetPosition and returns adjusted=true.
func ResolvePetPosition(posX, posY *int, winW, winH int, displays []mygo.Display) (x, y int, adjusted bool) {
	if posX != nil && posY != nil {
		px, py := *posX, *posY
		if len(displays) == 0 || isVisibleOnAnyDisplay(px, py, winW, winH, displays) {
			return px, py, false
		}
	}
	dx, dy := DefaultPetPosition(winW, winH, displays)
	return dx, dy, true
}

func isVisibleOnAnyDisplay(x, y, w, h int, displays []mygo.Display) bool {
	minW := min(minVisibleOverlap, max(1, w/2))
	minH := min(minVisibleOverlap, max(1, h/2))
	for _, d := range displays {
		area := d.WorkArea
		if area.Width <= 0 || area.Height <= 0 {
			area = d.Bounds
		}
		ox := min(x+w, area.X+area.Width) - max(x, area.X)
		oy := min(y+h, area.Y+area.Height) - max(y, area.Y)
		if ox >= minW && oy >= minH {
			return true
		}
	}
	return false
}
