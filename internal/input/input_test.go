package input

import (
	"context"
	"testing"
	"time"

	"github.com/Xuzeipan/DaTap/internal/platform"
)

func TestFilterInactiveEmitsNothing(t *testing.T) {
	var f Filter
	now := time.Now()
	events := []platform.Event{
		{Kind: platform.EventKeyDown, HID: 0x04},
		{Kind: platform.EventKeyUp, HID: 0x04},
		{Kind: platform.EventMouseMove, X: 10, Y: 20},
		{Kind: platform.EventMouseDown, Button: 0},
		{Kind: platform.EventMouseUp, Button: 0},
		{Kind: platform.EventScroll, DX: -1, DY: 2},
	}
	for _, ev := range events {
		f.Route(ev, false, now, func(out Event) {
			t.Fatalf("unexpected event while inactive: %+v", out)
		})
	}
}

func TestFilterSuppressesRepeatsAndRecoversMissingReleases(t *testing.T) {
	var f Filter
	var got []Event
	start := time.Now()

	steps := []struct {
		sec    int
		active bool
		ev     platform.Event
	}{
		{0, true, platform.Event{Kind: platform.EventKeyDown, HID: 0x04}},
		{1, true, platform.Event{Kind: platform.EventKeyDown, HID: 0x04}},
		{3, true, platform.Event{Kind: platform.EventKeyDown, HID: 0x04}},
		{4, false, platform.Event{Kind: platform.EventKeyUp, HID: 0x04}},
		{5, true, platform.Event{Kind: platform.EventKeyDown, HID: 0x04}},
	}
	for _, st := range steps {
		f.Route(st.ev, st.active, start.Add(time.Duration(st.sec)*time.Second), func(out Event) {
			got = append(got, out)
		})
	}

	want := []Kind{KindKeyDown, KindKeyUp, KindKeyDown, KindKeyDown}
	if len(got) != len(want) {
		t.Fatalf("got %d events (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Kind != w || got[i].KeyID != "KeyA" {
			t.Errorf("event[%d] = %+v, want kind=%v KeyID=KeyA", i, got[i], w)
		}
	}
}

func TestRunThrottlesMouseAndFlushesFinalPosition(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	raw := make(chan platform.Event, 32)
	emitted := make(chan Event, 32)

	go Run(ctx, raw, func() bool { return true }, func(ev Event) {
		emitted <- ev
	})

	// Send a burst of 10 mouse moves within <1ms.
	for i := int32(1); i <= 10; i++ {
		raw <- platform.Event{Kind: platform.EventMouseMove, X: i * 10, Y: i * 5}
	}

	// First move should arrive immediately, final move (100, 50) after ~25ms.
	first := <-emitted
	if first.X != 10 || first.Y != 5 {
		t.Fatalf("first mouse = (%v, %v), want (10, 5)", first.X, first.Y)
	}

	select {
	case last := <-emitted:
		if last.X != 100 || last.Y != 50 {
			t.Fatalf("flushed final mouse = (%v, %v), want (100, 50)", last.X, last.Y)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("timed out waiting for flushed final mouse position")
	}
}
