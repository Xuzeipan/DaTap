package platform

import "testing"

func TestKeymapRoundTrip(t *testing.T) {
	for hid, id := range hidToKeyID {
		if got := KeyIDFromHID(hid); got != id {
			t.Errorf("KeyIDFromHID(0x%02X) = %q, want %q", hid, got, id)
		}
		if mac, ok := MacKeycodeFromHID(hid); ok {
			if back, ok := HIDFromMacKeycode(mac); !ok || back != hid {
				t.Errorf("mac round-trip 0x%02X (%s): mac=0x%02X -> 0x%02X (ok=%v)", hid, id, mac, back, ok)
			}
		}
		if scan, ok := WinScanFromHID(hid); ok {
			if back, ok := HIDFromWinKey(0, scan); !ok || back != hid {
				t.Errorf("win scan round-trip 0x%02X (%s): scan=0x%04X -> 0x%02X (ok=%v)", hid, id, scan, back, ok)
			}
		}
	}
	if got := KeyIDFromHID(0); got != "Other" {
		t.Errorf("KeyIDFromHID(0) = %q, want Other", got)
	}
}
