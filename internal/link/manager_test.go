package link

import (
	"net"
	"testing"
	"time"
)

func TestManagerEndToEndPairingAndLayoutSync(t *testing.T) {
	k1, _ := RandomKey()
	k2, _ := RandomKey()
	m1, err := NewManagerWithKey(t.TempDir(), k1, &fakeInjector{})
	if err != nil {
		t.Fatalf("NewManager 1: %v", err)
	}
	defer m1.Shutdown()

	m2, err := NewManagerWithKey(t.TempDir(), k2, &fakeInjector{})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}
	defer m2.Shutdown()

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	m1.AttachConn(c1, false, PrologueLAN)
	m2.AttachConn(c2, true, PrologueLAN)

	// Wait for both sides to enter pairing with identical 6-digit SAS code.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		v1, v2 := m1.View(), m2.View()
		if v1.Phase == "pairing" && v2.Phase == "pairing" {
			if len(v1.Code) != 6 || v1.Code != v2.Code {
				t.Fatalf("SAS mismatch: m1=%q m2=%q", v1.Code, v2.Code)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m1.View().Phase != "pairing" || m2.View().Phase != "pairing" {
		t.Fatalf("did not reach pairing: m1=%s (err=%q) m2=%s (err=%q)", m1.View().Phase, m1.View().Error, m2.View().Phase, m2.View().Error)
	}

	m1.ConfirmPairing(true)
	m2.ConfirmPairing(true)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m1.View().Phase == "connected" && m2.View().Phase == "connected" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m1.View().Phase != "connected" || m2.View().Phase != "connected" {
		t.Fatalf("did not reach connected: m1=%s m2=%s", m1.View().Phase, m2.View().Phase)
	}

	// Layout sync: setting m1's peer to Top should set m2's peer to Bottom.
	m1.SetLayout(SideTop)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m2.View().Side == SideBottom {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m2.View().Side != SideBottom {
		t.Fatalf("expected m2 side=Bottom after m1 set Top, got %s", m2.View().Side)
	}
}
