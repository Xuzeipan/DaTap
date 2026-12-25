package app

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestResolvePetPositionClampsOffScreenWindowsDPI(t *testing.T) {
	// 1920x1080 at 150% DPI scaling -> 1280x720 logical DIPs (work area 1280x680).
	displays := []mygo.Display{
		{
			Primary:  true,
			Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
			WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 680},
		},
	}

	// Migrated physical coordinates (1648, 910) are completely off-screen in DIPs.
	px, py := 1648, 910
	x, y, adjusted := ResolvePetPosition(&px, &py, 336, 252, displays)
	if !adjusted {
		t.Fatal("expected off-screen (1648, 910) to be adjusted")
	}
	if x != 1280-336-24 || y != 680-252-24 {
		t.Errorf("got (%d, %d), want (%d, %d)", x, y, 1280-336-24, 680-252-24)
	}

	// In-bounds position is preserved.
	vx, vy := 400, 300
	x2, y2, adj2 := ResolvePetPosition(&vx, &vy, 336, 252, displays)
	if adj2 || x2 != 400 || y2 != 300 {
		t.Errorf("expected in-bounds (400, 300) unchanged, got (%d, %d, adj=%v)", x2, y2, adj2)
	}
}
