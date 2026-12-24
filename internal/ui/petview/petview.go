package petview

import (
	"image"
	"math"
	"sync"
	"time"

	"github.com/Xuzeipan/DaTap/internal/input"
	"github.com/Xuzeipan/DaTap/internal/pets"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// State manages all reactive rendering, animation timers, keyboard backlight,
// and alpha-derived click-through regions for the pet window.
type State struct {
	mu      sync.Mutex
	win     *mygo.Window
	winW    int
	winH    int
	pet     *pets.LoadedPet
	bitmaps map[string]*ui.Bitmap
	regions map[string][]mygo.Rectangle
	kb      *KeyboardLayout

	following bool

	// Current visual state (protected by mu; UI reads inside Draw via tick signal).
	curFile     string
	pressedKeys map[string]struct{}
	offX        float32
	offY        float32
	tiltDeg     float32

	// Animation state machine internals.
	keyIdx       int
	lastKeyAt    time.Time
	tapToggle    bool
	deskMouseDir string // "", "left", "right"
	mouseActive  bool
	hasLastPos   bool
	lastX        float64
	lastY        float64
	lastTouch    time.Time

	tapTimer       *time.Timer
	mouseTimer     *time.Timer
	sleepTimer     *time.Timer
	keyHoldTimers  map[string]*time.Timer
	hintClickFn    func()

	// Reactive signals driving MyGo UI repaints (zero work when idle).
	tick *ui.Signal[int]
	Hint *ui.Signal[string]
}

// NewState creates a PetView state initialized with the given LoadedPet and window dimensions.
func NewState(p *pets.LoadedPet, winW, winH int) *State {
	st := &State{
		winW:          winW,
		winH:          winH,
		following:     true,
		bitmaps:       make(map[string]*ui.Bitmap),
		regions:       make(map[string][]mygo.Rectangle),
		pressedKeys:   make(map[string]struct{}),
		keyHoldTimers: make(map[string]*time.Timer),
		tick:          ui.NewSignal(0),
		Hint:          ui.NewSignal(""),
	}
	if p != nil {
		st.applyPetLocked(p)
	}
	return st
}

// AttachWindow binds the MyGo window so pose/hint/resize changes update InputRegion
// and timers marshal UI repaints onto the main thread via win.Update.
func (st *State) AttachWindow(w *mygo.Window) {
	st.mu.Lock()
	st.win = w
	rects := st.currentInputRegionLocked()
	st.mu.Unlock()
	if w != nil {
		w.SetInputRegion(rects)
	}
}

// ApplyPet switches to a newly loaded pet pack (desk or classic) and refreshes InputRegion.
func (st *State) ApplyPet(p *pets.LoadedPet) {
	if p == nil {
		return
	}
	st.mu.Lock()
	st.applyPetLocked(p)
	w := st.win
	rects := st.currentInputRegionLocked()
	st.mu.Unlock()

	st.bump(w, rects)
}

func (st *State) applyPetLocked(p *pets.LoadedPet) {
	st.stopAllTimersLocked()
	st.clearPressedLocked()
	st.pet = p
	st.bitmaps = make(map[string]*ui.Bitmap, len(p.Images))
	st.regions = make(map[string][]mygo.Rectangle, len(p.Images))
	for file, img := range p.Images {
		st.bitmaps[file] = ui.NewBitmap(img)
		st.regions[file] = InputRegionFromImage(img, st.winW, st.winH, DefaultCellDIP, DefaultAlphaThreshold)
	}
	if p.Manifest.IsDesk() {
		st.kb = BuildKeyboardLayout(p.Manifest.Keyboard)
		st.curFile = p.Manifest.Desk.Body
	} else {
		st.kb = nil
		if p.Manifest.States != nil {
			st.curFile = p.Manifest.States.Idle
		}
	}
	st.keyIdx = 0
	st.deskMouseDir = ""
	st.mouseActive = false
	st.hasLastPos = false
	st.offX, st.offY, st.tiltDeg = 0, 0, 0
	st.armSleepLocked()
}

// Resize updates the logical window dimensions and recomputes alpha InputRegions.
func (st *State) Resize(winW, winH int) {
	if winW <= 0 || winH <= 0 {
		return
	}
	st.mu.Lock()
	st.winW = winW
	st.winH = winH
	if st.pet != nil {
		st.regions = make(map[string][]mygo.Rectangle, len(st.pet.Images))
		for file, img := range st.pet.Images {
			st.regions[file] = InputRegionFromImage(img, winW, winH, DefaultCellDIP, DefaultAlphaThreshold)
		}
	}
	w := st.win
	rects := st.currentInputRegionLocked()
	st.mu.Unlock()

	st.bump(w, rects)
}

// SetFollowing toggles whether global input drives pet animations.
func (st *State) SetFollowing(on bool) {
	st.mu.Lock()
	st.following = on
	if !on {
		st.stopAnimTimersLocked()
		st.clearPressedLocked()
		st.deskMouseDir = ""
		st.mouseActive = false
		st.hasLastPos = false
		st.offX, st.offY, st.tiltDeg = 0, 0, 0
		st.curFile = st.idleFileLocked()
	}
	w := st.win
	rects := st.currentInputRegionLocked()
	st.mu.Unlock()

	st.bump(w, rects)
}

// IsFollowing returns whether the pet currently follows keyboard/mouse input.
func (st *State) IsFollowing() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.following
}

// PetID returns the currently loaded pet ID.
func (st *State) PetID() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.pet == nil {
		return ""
	}
	return st.pet.ID
}

// CurrentFile returns the filename of the currently displayed sprite.
func (st *State) CurrentFile() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.curFile
}

// RegionCount returns the number of merged InputRegion rectangles for the active sprite.
func (st *State) RegionCount() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.regions[st.curFile])
}

// SetHint shows (non-empty msg) or hides (empty msg) the bottom status hint bar.
// When visible, its rectangle is added to InputRegion so clicks reach onClick.
func (st *State) SetHint(msg string, onClick func()) {
	st.mu.Lock()
	st.hintClickFn = onClick
	w := st.win
	st.mu.Unlock()

	apply := func() {
		st.Hint.Set(msg)
		st.mu.Lock()
		rects := st.currentInputRegionLocked()
		st.mu.Unlock()
		if w != nil {
			w.SetInputRegion(rects)
		}
	}
	if w != nil {
		w.Update(apply)
	} else {
		apply()
	}
}

// OnInput handles a normalized input.Event from internal/input.
func (st *State) OnInput(ev input.Event) {
	now := time.Now()
	st.mu.Lock()
	if st.pet == nil || !st.following {
		st.mu.Unlock()
		return
	}

	var changed bool
	var poseChanged bool
	isDesk := st.pet.Manifest.IsDesk()
	hold := time.Duration(st.pet.Manifest.EffectiveKeyHoldMs()) * time.Millisecond

	switch ev.Kind {
	case input.KindKeyDown:
		poseChanged = st.touchLocked(now) || poseChanged
		st.lastKeyAt = now
		if isDesk {
			st.pressedKeys[ev.KeyID] = struct{}{}
			st.resetKeyStuckTimerLocked(ev.KeyID)
			side := KeySide(ev.KeyID)
			var target string
			switch side {
			case "left":
				target = st.deskFileLocked(st.pet.Manifest.Desk.TapLeft)
			case "right":
				target = st.deskFileLocked(st.pet.Manifest.Desk.TapRight)
			default:
				st.tapToggle = !st.tapToggle
				if st.tapToggle {
					target = st.deskFileLocked(st.pet.Manifest.Desk.TapLeft)
				} else {
					target = st.deskFileLocked(st.pet.Manifest.Desk.TapRight)
				}
			}
			poseChanged = st.setFileLocked(target) || poseChanged
			changed = true
			st.resetTimerLocked(&st.tapTimer, hold, func() {
				st.onTapHoldExpired()
			})
		} else if st.pet.Manifest.States != nil && len(st.pet.Manifest.States.Key) > 0 {
			keys := st.pet.Manifest.States.Key
			st.keyIdx = (st.keyIdx + 1) % len(keys)
			poseChanged = st.setFileLocked(keys[st.keyIdx]) || poseChanged
			changed = true
			st.resetTimerLocked(&st.tapTimer, hold, func() {
				st.onTapHoldExpired()
			})
		}

	case input.KindKeyUp:
		if isDesk {
			if _, ok := st.pressedKeys[ev.KeyID]; ok {
				delete(st.pressedKeys, ev.KeyID)
				if t, ok := st.keyHoldTimers[ev.KeyID]; ok {
					t.Stop()
					delete(st.keyHoldTimers, ev.KeyID)
				}
				changed = true
				if len(st.pressedKeys) == 0 {
					poseChanged = st.setFileLocked(st.restFileLocked()) || poseChanged
				}
			}
		}

	case input.KindMouseMove:
		poseChanged = st.touchLocked(now) || poseChanged
		if isDesk {
			if st.hasLastPos {
				dx := ev.X - st.lastX
				if dx < -1.5 {
					st.deskMouseDir = "left"
				} else if dx > 1.5 {
					st.deskMouseDir = "right"
				}
			}
			st.lastX, st.lastY, st.hasLastPos = ev.X, ev.Y, true
			if now.Sub(st.lastKeyAt) > hold && st.deskMouseDir != "" {
				var target string
				if st.deskMouseDir == "left" {
					target = st.deskFileLocked(st.pet.Manifest.Desk.MouseLeft)
				} else {
					target = st.deskFileLocked(st.pet.Manifest.Desk.MouseRight)
				}
				if st.setFileLocked(target) {
					poseChanged = true
					changed = true
				}
			}
			st.resetTimerLocked(&st.mouseTimer, 350*time.Millisecond, func() {
				st.onMouseIdleExpired()
			})
		} else if st.pet.Manifest.States != nil {
			maxOff := 12.0
			maxTilt := 4.0
			if st.pet.Manifest.Mouse != nil {
				if st.pet.Manifest.Mouse.MaxOffsetPx > 0 {
					maxOff = st.pet.Manifest.Mouse.MaxOffsetPx
				}
				if st.pet.Manifest.Mouse.MaxTiltDeg > 0 {
					maxTilt = st.pet.Manifest.Mouse.MaxTiltDeg
				}
			}
			if st.hasLastPos {
				nx := math.Max(-1, math.Min(1, (ev.X-st.lastX)/20.0))
				ny := math.Max(-1, math.Min(1, (ev.Y-st.lastY)/20.0))
				st.offX = float32(nx * maxOff)
				st.offY = float32(ny * maxOff)
				st.tiltDeg = float32(nx * maxTilt)
				changed = true
			}
			st.lastX, st.lastY, st.hasLastPos = ev.X, ev.Y, true
			st.mouseActive = true
			if now.Sub(st.lastKeyAt) > hold {
				if st.setFileLocked(st.pet.Manifest.States.Mouse) {
					poseChanged = true
					changed = true
				}
			}
			st.resetTimerLocked(&st.mouseTimer, 400*time.Millisecond, func() {
				st.onMouseIdleExpired()
			})
		}

	case input.KindMouseButton:
		if isDesk && ev.Down {
			poseChanged = st.touchLocked(now) || poseChanged
			if now.Sub(st.lastKeyAt) > hold {
				if ev.Button == 1 {
					st.deskMouseDir = "right"
					poseChanged = st.setFileLocked(st.deskFileLocked(st.pet.Manifest.Desk.MouseRight)) || poseChanged
				} else {
					st.deskMouseDir = "left"
					poseChanged = st.setFileLocked(st.deskFileLocked(st.pet.Manifest.Desk.MouseLeft)) || poseChanged
				}
				changed = true
				st.resetTimerLocked(&st.mouseTimer, 220*time.Millisecond, func() {
					st.onMouseIdleExpired()
				})
			}
		}
	}

	w := st.win
	var rects []mygo.Rectangle
	if poseChanged {
		rects = st.currentInputRegionLocked()
	}
	st.mu.Unlock()

	if changed || poseChanged {
		st.bump(w, rects)
	}
}

// Close stops all pending animation timers.
func (st *State) Close() {
	st.mu.Lock()
	st.stopAllTimersLocked()
	st.mu.Unlock()
}

func (st *State) onTapHoldExpired() {
	st.mu.Lock()
	if st.pet == nil {
		st.mu.Unlock()
		return
	}
	changed := st.setFileLocked(st.restFileLocked())
	w := st.win
	var rects []mygo.Rectangle
	if changed {
		rects = st.currentInputRegionLocked()
	}
	st.mu.Unlock()
	if changed {
		st.bump(w, rects)
	}
}

func (st *State) onMouseIdleExpired() {
	st.mu.Lock()
	if st.pet == nil {
		st.mu.Unlock()
		return
	}
	st.deskMouseDir = ""
	st.mouseActive = false
	st.hasLastPos = false
	hadOffset := st.offX != 0 || st.offY != 0 || st.tiltDeg != 0
	st.offX, st.offY, st.tiltDeg = 0, 0, 0
	hold := time.Duration(st.pet.Manifest.EffectiveKeyHoldMs()) * time.Millisecond
	poseChanged := false
	if time.Since(st.lastKeyAt) > hold {
		poseChanged = st.setFileLocked(st.idleFileLocked())
	}
	w := st.win
	var rects []mygo.Rectangle
	if poseChanged {
		rects = st.currentInputRegionLocked()
	}
	st.mu.Unlock()
	if hadOffset || poseChanged {
		st.bump(w, rects)
	}
}

func (st *State) onSleepExpired() {
	st.mu.Lock()
	if st.pet == nil {
		st.mu.Unlock()
		return
	}
	st.deskMouseDir = ""
	st.mouseActive = false
	st.offX, st.offY, st.tiltDeg = 0, 0, 0
	changed := st.setFileLocked(st.sleepFileLocked())
	w := st.win
	var rects []mygo.Rectangle
	if changed {
		rects = st.currentInputRegionLocked()
	}
	st.mu.Unlock()
	if changed {
		st.bump(w, rects)
	}
}

func (st *State) resetKeyStuckTimerLocked(keyID string) {
	if prev, ok := st.keyHoldTimers[keyID]; ok {
		prev.Stop()
	}
	st.keyHoldTimers[keyID] = time.AfterFunc(600*time.Millisecond, func() {
		st.mu.Lock()
		_, existed := st.pressedKeys[keyID]
		delete(st.pressedKeys, keyID)
		delete(st.keyHoldTimers, keyID)
		w := st.win
		st.mu.Unlock()
		if existed {
			st.bump(w, nil)
		}
	})
}

func (st *State) touchLocked(now time.Time) bool {
	woke := false
	if st.pet.Manifest.IsDesk() && st.curFile == st.sleepFileLocked() && st.curFile != st.idleFileLocked() {
		woke = st.setFileLocked(st.idleFileLocked())
	}
	if now.Sub(st.lastTouch) > 500*time.Millisecond {
		st.lastTouch = now
		st.armSleepLocked()
	}
	return woke
}

func (st *State) armSleepLocked() {
	if st.pet == nil {
		return
	}
	d := time.Duration(st.pet.Manifest.EffectiveIdleToSleepSec()) * time.Second
	st.resetTimerLocked(&st.sleepTimer, d, func() {
		st.onSleepExpired()
	})
}

func (st *State) resetTimerLocked(slot **time.Timer, d time.Duration, fn func()) {
	if *slot != nil {
		(*slot).Stop()
	}
	*slot = time.AfterFunc(d, fn)
}

func (st *State) stopAnimTimersLocked() {
	if st.tapTimer != nil {
		st.tapTimer.Stop()
		st.tapTimer = nil
	}
	if st.mouseTimer != nil {
		st.mouseTimer.Stop()
		st.mouseTimer = nil
	}
}

func (st *State) stopAllTimersLocked() {
	st.stopAnimTimersLocked()
	if st.sleepTimer != nil {
		st.sleepTimer.Stop()
		st.sleepTimer = nil
	}
	for k, t := range st.keyHoldTimers {
		t.Stop()
		delete(st.keyHoldTimers, k)
	}
}

func (st *State) clearPressedLocked() {
	for k, t := range st.keyHoldTimers {
		t.Stop()
		delete(st.keyHoldTimers, k)
	}
	clear(st.pressedKeys)
}

func (st *State) deskFileLocked(opt string) string {
	if opt != "" {
		if _, ok := st.bitmaps[opt]; ok {
			return opt
		}
	}
	return st.pet.Manifest.Desk.Body
}

func (st *State) idleFileLocked() string {
	if st.pet == nil {
		return ""
	}
	if st.pet.Manifest.IsDesk() {
		return st.pet.Manifest.Desk.Body
	}
	if st.pet.Manifest.States != nil {
		return st.pet.Manifest.States.Idle
	}
	return ""
}

func (st *State) sleepFileLocked() string {
	if st.pet == nil {
		return ""
	}
	if st.pet.Manifest.IsDesk() {
		return st.deskFileLocked(st.pet.Manifest.Desk.Sleep)
	}
	if st.pet.Manifest.States != nil {
		if st.pet.Manifest.States.Sleep != "" {
			return st.pet.Manifest.States.Sleep
		}
		return st.pet.Manifest.States.Idle
	}
	return ""
}

func (st *State) restFileLocked() string {
	if st.pet == nil {
		return ""
	}
	if st.pet.Manifest.IsDesk() {
		switch st.deskMouseDir {
		case "left":
			return st.deskFileLocked(st.pet.Manifest.Desk.MouseLeft)
		case "right":
			return st.deskFileLocked(st.pet.Manifest.Desk.MouseRight)
		default:
			return st.pet.Manifest.Desk.Body
		}
	}
	if st.pet.Manifest.States != nil {
		if st.mouseActive {
			return st.pet.Manifest.States.Mouse
		}
		return st.pet.Manifest.States.Idle
	}
	return ""
}

func (st *State) setFileLocked(file string) bool {
	if file == "" || file == st.curFile {
		return false
	}
	if _, ok := st.bitmaps[file]; !ok {
		return false
	}
	st.curFile = file
	return true
}

func (st *State) currentInputRegionLocked() []mygo.Rectangle {
	base := st.regions[st.curFile]
	out := make([]mygo.Rectangle, len(base), len(base)+1)
	copy(out, base)
	if st.Hint.Peek() != "" && st.winW > 16 && st.winH > 48 {
		out = append(out, mygo.Rectangle{
			X:      8,
			Y:      st.winH - 42,
			Width:  st.winW - 16,
			Height: 34,
		})
	}
	return out
}

func (st *State) bump(w *mygo.Window, rects []mygo.Rectangle) {
	apply := func() {
		st.tick.Update(func(v int) int { return v + 1 })
		if w != nil && rects != nil {
			w.SetInputRegion(rects)
		}
	}
	if w != nil {
		w.Update(apply)
	} else {
		apply()
	}
}

// View renders the transparent, draggable pet canvas (sprite + backlit keyboard
// or classic transform) and optional bottom hint banner.
func (st *State) View() {
	// Native UI roots paint the theme background by default; clear it so
	// WindowOptions.Transparent actually shows the desktop behind the pet.
	ui.Current().Root().Style(s.Background(s.Transparent))

	ui.ZStack().
		Style(s.Width(s.Fill), s.Height(s.Fill)).
		Children(func() {
			canvas := ui.Box().
				DragWindow().
				Style(s.Width(s.Fill), s.Height(s.Fill)).
				Draw(func(p *ui.Painter, r ui.Rect) {
					st.mu.Lock()
					bm := st.bitmaps[st.curFile]
					kb := st.kb
					offX, offY, tilt := st.offX, st.offY, st.tiltDeg
					var pressed map[string]struct{}
					if kb != nil && len(st.pressedKeys) > 0 {
						pressed = make(map[string]struct{}, len(st.pressedKeys))
						for k := range st.pressedKeys {
							pressed[k] = struct{}{}
						}
					}
					st.mu.Unlock()

					if bm == nil {
						return
					}
					if offX != 0 || offY != 0 || tilt != 0 {
						m := ui.Rotation(tilt).Around(r.X+r.W/2, r.Y+r.H/2).Then(ui.Translation(offX, offY))
						p.Transform(m, func() {
							p.Image(bm, r, ui.Contain)
						})
					} else {
						p.Image(bm, r, ui.Contain)
					}
					if kb != nil && len(pressed) > 0 {
						kb.DrawPressedKeys(p, r, pressed)
					}
				})
			ui.Effect(func() {
				_ = st.tick.Get()
				canvas.Repaint()
			})

			ui.Show(func() bool { return st.Hint.Get() != "" }, func() {
				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Justify(s.End),
						s.Align(s.Center),
						s.Padding(8),
					).
					Children(func() {
						ui.Box().
							Style(
								s.Background(s.RGBA(0, 0, 0, 184)),
								s.Radius(8),
								s.PaddingX(10),
								s.PaddingY(6),
							).
							OnClick(func() {
								st.mu.Lock()
								fn := st.hintClickFn
								st.mu.Unlock()
								if fn != nil {
									fn()
								}
							}).
							Children(func() {
								ui.Text(st.Hint).Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, 255)))
							})
					})
			})
		})
}

// Keep unused import check satisfied when image is referenced in tests.
var _ image.Image
