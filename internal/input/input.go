package input

import (
	"context"
	"time"

	"github.com/Xuzeipan/DaTap/internal/platform"
)

// Kind identifies a normalized pet animation input event.
type Kind uint8

const (
	KindKeyDown Kind = iota + 1
	KindKeyUp
	KindMouseMove
	KindMouseButton
)

// Event is a normalized, throttled input event delivered to the pet view.
type Event struct {
	Kind   Kind
	HID    uint8
	KeyID  string
	Button uint8 // 0=left, 1=right, 2=other
	Down   bool
	X, Y   float64
}

const (
	// MouseInterval throttles mouse move events to ~40Hz, matching 0.3.0.
	MouseInterval = 25 * time.Millisecond
	// stuckKeyTimeout automatically releases a held key if KeyUp was missed.
	stuckKeyTimeout = 3 * time.Second
	maxHeldKeys     = 16
)

type heldKey struct {
	hid uint8
	at  time.Time
}

// Filter suppresses OS key-repeat events while held and recovers from missed
// KeyUp events (ported from src-tauri/src/input/events.rs PetFilter).
type Filter struct {
	down []heldKey
}

// Route processes a raw platform.Event and invokes emit for each resulting
// pet input event. When active is false, no animation events are emitted,
// while KeyUp still clears held state so subsequent presses aren't suppressed.
func (f *Filter) Route(ev platform.Event, active bool, now time.Time, emit func(Event)) {
	if ev.Kind == platform.EventKeyUp {
		f.remove(ev.HID)
		if active {
			emit(Event{
				Kind:  KindKeyUp,
				HID:   ev.HID,
				KeyID: platform.KeyIDFromHID(ev.HID),
			})
		}
		return
	}
	if !active {
		return
	}

	switch ev.Kind {
	case platform.EventKeyDown:
		// Expire any stuck keys (>3s without KeyUp).
		kept := f.down[:0]
		for _, hk := range f.down {
			if now.Sub(hk.at) < stuckKeyTimeout {
				kept = append(kept, hk)
			} else {
				emit(Event{
					Kind:  KindKeyUp,
					HID:   hk.hid,
					KeyID: platform.KeyIDFromHID(hk.hid),
				})
			}
		}
		f.down = kept

		for _, hk := range f.down {
			if hk.hid == ev.HID && ev.HID != 0 {
				return // suppress OS auto-repeat
			}
		}
		if len(f.down) >= maxHeldKeys {
			for _, hk := range f.down {
				emit(Event{
					Kind:  KindKeyUp,
					HID:   hk.hid,
					KeyID: platform.KeyIDFromHID(hk.hid),
				})
			}
			f.down = f.down[:0]
		}
		if ev.HID != 0 {
			f.down = append(f.down, heldKey{hid: ev.HID, at: now})
		}
		emit(Event{
			Kind:  KindKeyDown,
			HID:   ev.HID,
			KeyID: platform.KeyIDFromHID(ev.HID),
		})

	case platform.EventMouseMove:
		emit(Event{
			Kind: KindMouseMove,
			X:    float64(ev.X),
			Y:    float64(ev.Y),
		})

	case platform.EventMouseDown, platform.EventMouseUp:
		btn := ev.Button
		if btn > 1 {
			btn = 2
		}
		emit(Event{
			Kind:   KindMouseButton,
			Button: btn,
			Down:   ev.Kind == platform.EventMouseDown,
		})
	}
}

func (f *Filter) remove(hid uint8) {
	if hid == 0 {
		return
	}
	kept := f.down[:0]
	for _, hk := range f.down {
		if hk.hid != hid {
			kept = append(kept, hk)
		}
	}
	f.down = kept
}

// Run consumes raw platform events, applies PetFilter and 40Hz mouse throttling
// (flushing the final mouse position when movement stops), and invokes onEvent.
func Run(ctx context.Context, raw <-chan platform.Event, isActive func() bool, onEvent func(Event)) {
	var (
		filter   Filter
		lastEmit time.Time
		hasEmit  bool
		pending  *Event
		timer    *time.Timer
		timerCh  <-chan time.Time
	)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timerCh = nil
		}
	}
	defer stopTimer()

	flushPending := func(now time.Time) {
		if pending == nil {
			return
		}
		ev := *pending
		pending = nil
		lastEmit = now
		hasEmit = true
		stopTimer()
		onEvent(ev)
	}

	armTimer := func(d time.Duration) {
		if d < 0 {
			d = 0
		}
		if timer == nil {
			timer = time.NewTimer(d)
		} else {
			stopTimer()
			timer.Reset(d)
		}
		timerCh = timer.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timerCh:
			timerCh = nil
			flushPending(now)
		case ev, ok := <-raw:
			if !ok {
				return
			}
			now := time.Now()
			active := isActive == nil || isActive()
			filter.Route(ev, active, now, func(out Event) {
				if out.Kind != KindMouseMove {
					onEvent(out)
					return
				}
				if !hasEmit || now.Sub(lastEmit) >= MouseInterval {
					pending = nil
					lastEmit = now
					hasEmit = true
					stopTimer()
					onEvent(out)
				} else {
					cp := out
					pending = &cp
					if timerCh == nil {
						armTimer(MouseInterval - now.Sub(lastEmit))
					}
				}
			})
		}
	}
}
