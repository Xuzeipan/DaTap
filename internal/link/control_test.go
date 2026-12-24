package link

import "testing"

type fakeInjector struct {
	keys    []uint8
	keyUp   []uint8
	buttons []uint8
	btnUp   []uint8
	lastX   int32
	lastY   int32
}

func (f *fakeInjector) ScreenSize() (int32, int32) { return 1920, 1080 }
func (f *fakeInjector) HideCursor() error          { return nil }
func (f *fakeInjector) RestoreCursor(x, y int32)   {}
func (f *fakeInjector) InjectKey(hid uint8, down bool) error {
	if down {
		f.keys = append(f.keys, hid)
	} else {
		f.keyUp = append(f.keyUp, hid)
	}
	return nil
}
func (f *fakeInjector) InjectMouseMove(dx, dy, ax, ay int32) error {
	f.lastX, f.lastY = ax, ay
	return nil
}
func (f *fakeInjector) InjectMouseButton(b uint8, down bool, ax, ay int32) error {
	if down {
		f.buttons = append(f.buttons, b)
	} else {
		f.btnUp = append(f.btnUp, b)
	}
	return nil
}
func (f *fakeInjector) InjectScroll(dx, dy int32) error { return nil }

func TestControllerReleaseAllClearsStuckKeysAndButtons(t *testing.T) {
	inj := &fakeInjector{}
	ctrl := NewController(inj, DefaultOptions())
	ctrl.BeginReceiving(SideLeft, 32768)

	ctrl.ApplyRemote(RemoteInput{Kind: InputKey, KeyHID: 0x04, Down: true}, SideLeft)
	ctrl.ApplyRemote(RemoteInput{Kind: InputButton, Button: 0, Down: true}, SideLeft)
	ctrl.ReleaseAll()

	if len(inj.keyUp) != 1 || inj.keyUp[0] != 0x04 {
		t.Errorf("expected key 0x04 released on ReleaseAll, got %v", inj.keyUp)
	}
	if len(inj.btnUp) != 1 || inj.btnUp[0] != 0 {
		t.Errorf("expected button 0 released on ReleaseAll, got %v", inj.btnUp)
	}
}

func TestControllerEdgeReturnTriggersRelease(t *testing.T) {
	inj := &fakeInjector{}
	ctrl := NewController(inj, DefaultOptions())
	ctrl.BeginReceiving(SideLeft, 32768)

	// Move left past x=0 -> triggers return across SideLeft.
	returned, _ := ctrl.ApplyRemote(RemoteInput{Kind: InputMove, X: -10, Y: 0}, SideLeft)
	if !returned {
		t.Fatal("expected outward left move to return control to peer")
	}
}
