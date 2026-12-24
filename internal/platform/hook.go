package platform

import (
	"context"
	"fmt"
	"sync/atomic"
)

// EventKind categorizes a global input event.
type EventKind uint8

const (
	EventKeyDown EventKind = iota + 1
	EventKeyUp
	EventMouseMove
	EventMouseDown
	EventMouseUp
	EventScroll
)

func (k EventKind) String() string {
	switch k {
	case EventKeyDown:
		return "KeyDown"
	case EventKeyUp:
		return "KeyUp"
	case EventMouseMove:
		return "MouseMove"
	case EventMouseDown:
		return "MouseDown"
	case EventMouseUp:
		return "MouseUp"
	case EventScroll:
		return "Scroll"
	default:
		return fmt.Sprintf("EventKind(%d)", k)
	}
}

// Event is a lightweight, non-allocating global input event emitted by the
// platform hook callback into a buffered channel.
type Event struct {
	Kind    EventKind
	KeyCode uint32 // platform raw keycode (macOS kVK_* or Windows VK)
	HID     uint8  // normalized USB HID usage ID (0 if unmapped)
	Button  uint8  // 0=left, 1=right, 2=middle
	X, Y    int32
	DX, DY  int32
}

// HookStats records runtime health metrics for the global input listener.
type HookStats struct {
	Received     uint64
	Dropped      uint64
	TapReenabled uint64
}

func (s HookStats) String() string {
	return fmt.Sprintf("事件统计：收 %d / 丢 %d / 重启 %d", s.Received, s.Dropped, s.TapReenabled)
}

type atomicStats struct {
	received     atomic.Uint64
	dropped      atomic.Uint64
	tapReenabled atomic.Uint64
}

func (a *atomicStats) snapshot() HookStats {
	return HookStats{
		Received:     a.received.Load(),
		Dropped:      a.dropped.Load(),
		TapReenabled: a.tapReenabled.Load(),
	}
}

// Hook represents a running global input listener.
type Hook struct {
	events <-chan Event
	stats  *atomicStats
	stop   func()
}

// Events returns the buffered channel of global input events.
func (h *Hook) Events() <-chan Event { return h.events }

// Stats returns a snapshot of received, dropped, and re-enabled counts.
func (h *Hook) Stats() HookStats {
	if h == nil || h.stats == nil {
		return HookStats{}
	}
	return h.stats.snapshot()
}

// Close stops the input hook and waits for its OS thread to exit.
func (h *Hook) Close() {
	if h != nil && h.stop != nil {
		h.stop()
	}
}

// StartHook starts the OS-specific global input listener.
func StartHook(ctx context.Context) (*Hook, error) {
	return startPlatformHook(ctx)
}
