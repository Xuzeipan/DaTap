package link

import (
	"net/netip"
	"testing"
)

func TestAllowsPeerIP(t *testing.T) {
	lan := []LANInterface{
		{
			Addr:   netip.MustParseAddr("192.168.1.10"),
			Prefix: netip.MustParsePrefix("192.168.1.0/24"),
		},
	}
	if AllowsPeerIP(lan, netip.MustParseAddr("192.168.1.10")) {
		t.Error("should reject own local IP")
	}
	if !AllowsPeerIP(lan, netip.MustParseAddr("192.168.1.42")) {
		t.Error("should allow peer on same subnet")
	}
	if AllowsPeerIP(lan, netip.MustParseAddr("10.0.0.5")) {
		t.Error("should reject peer on different subnet")
	}
	if AllowsPeerIP(lan, netip.MustParseAddr("8.8.8.8")) {
		t.Error("should reject public IP")
	}
}

func TestParseUDPAdV1AndV2(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	gotID, gotOS, gotName, compat, ok := ParseUDPAd([]byte("DATAP2|" + id + "|darwin|MyMac"))
	if !ok || !compat || gotID != id || gotOS != "darwin" || gotName != "MyMac" {
		t.Fatalf("v2 parse failed: id=%q os=%q name=%q compat=%v ok=%v", gotID, gotOS, gotName, compat, ok)
	}
	_, _, _, compat1, ok1 := ParseUDPAd([]byte("DATAP1|" + id + "|windows|OldPC"))
	if !ok1 || compat1 {
		t.Fatalf("v1 should parse as incompatible: compat=%v ok=%v", compat1, ok1)
	}
}
