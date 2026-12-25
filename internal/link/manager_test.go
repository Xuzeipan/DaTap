package link

import (
	"io"
	"net"
	"testing"
	"time"
)

// bufferedPipe returns a pair of in-memory net.Conns with a small write buffer
// (like TCP socket buffers) so simultaneous writes from both peers do not
// deadlock the way unbuffered net.Pipe does.
func bufferedPipe() (net.Conn, net.Conn) {
	aToB := make(chan []byte, 32)
	bToA := make(chan []byte, 32)
	done := make(chan struct{})
	closeOnce := func() {
		select {
		case <-done:
		default:
			close(done)
		}
	}
	return &chanConn{r: bToA, w: aToB, done: done, closeFn: closeOnce},
		&chanConn{r: aToB, w: bToA, done: done, closeFn: closeOnce}
}

type chanConn struct {
	r       chan []byte
	w       chan []byte
	buf     []byte
	done    chan struct{}
	closeFn func()
}

func (c *chanConn) Read(p []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	select {
	case data := <-c.r:
		n := copy(p, data)
		if n < len(data) {
			c.buf = append(c.buf[:0], data[n:]...)
		}
		return n, nil
	case <-c.done:
		return 0, io.EOF
	}
}

func (c *chanConn) Write(p []byte) (int, error) {
	cp := make([]byte, len(p))
	copy(cp, p)
	select {
	case c.w <- cp:
		return len(p), nil
	case <-c.done:
		return 0, io.ErrClosedPipe
	}
}

func (c *chanConn) Close() error                       { c.closeFn(); return nil }
func (c *chanConn) LocalAddr() net.Addr                { return &net.TCPAddr{} }
func (c *chanConn) RemoteAddr() net.Addr               { return &net.TCPAddr{} }
func (c *chanConn) SetDeadline(time.Time) error        { return nil }
func (c *chanConn) SetReadDeadline(time.Time) error    { return nil }
func (c *chanConn) SetWriteDeadline(time.Time) error   { return nil }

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

func connectRawPeer(t *testing.T, victim *Manager) (*Channel, func()) {
	t.Helper()
	peerPriv, err := RandomKey()
	if err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	victim.AttachConn(c1, false, PrologueLAN)

	ch, err := Handshake(c2, peerPriv, true, PrologueLAN)
	if err != nil {
		_ = c1.Close()
		_ = c2.Close()
		t.Fatalf("raw peer handshake: %v", err)
	}
	if err := ch.Send(&Msg{
		Kind:    MsgHello,
		Name:    "Attacker",
		Mac:     false,
		Trusted: false,
		Auto:    true,
		Mode:    ModeBoth,
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}
	hello, err := ch.Recv()
	if err != nil || hello.Kind != MsgHello {
		t.Fatalf("recv hello: msg=%+v err=%v", hello, err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if victim.View().Phase == "pairing" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if victim.View().Phase != "pairing" {
		t.Fatalf("victim phase = %q, want pairing", victim.View().Phase)
	}
	return ch, func() {
		_ = c1.Close()
		_ = c2.Close()
	}
}

func TestUnpairedPeerCannotInjectInput(t *testing.T) {
	k, _ := RandomKey()
	inj := &fakeInjector{}
	victim, err := NewManagerWithKey(t.TempDir(), k, inj)
	if err != nil {
		t.Fatalf("NewManagerWithKey: %v", err)
	}
	defer victim.Shutdown()

	ch, cleanup := connectRawPeer(t, victim)
	defer cleanup()

	// Unpaired peer attempts to take control and inject HID key 0x04 (KeyA).
	if err := ch.Send(&Msg{Kind: MsgRequest, Val: 1, Side: SideLeft, Ratio: 32768}); err != nil {
		t.Fatalf("send request: %v", err)
	}
	if err := ch.Send(&Msg{
		Kind:  MsgFrame,
		Val:   1,
		Seq:   1,
		Input: RemoteInput{Kind: InputKey, KeyHID: 0x04, Down: true},
	}); err != nil {
		t.Fatalf("send frame: %v", err)
	}
	// Sync with Ping/Pong to ensure the victim processed both prior messages.
	if err := ch.Send(&Msg{Kind: MsgPing, Val: 77}); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	pong, err := ch.Recv()
	if err != nil || pong.Kind != MsgPong || pong.Val != 77 {
		t.Fatalf("expected MsgPong(77) (and no MsgAccept), got msg=%+v err=%v", pong, err)
	}

	if len(inj.keys) != 0 {
		t.Fatalf("unpaired peer injected keys: %v", inj.keys)
	}
	if v := victim.View(); v.Phase != "pairing" || v.Confirmed {
		t.Fatalf("unexpected victim state: phase=%q confirmed=%v", v.Phase, v.Confirmed)
	}
}

func TestUnpairedPeerMsgReadyCannotForceConnected(t *testing.T) {
	k, _ := RandomKey()
	victim, err := NewManagerWithKey(t.TempDir(), k, &fakeInjector{})
	if err != nil {
		t.Fatalf("NewManagerWithKey: %v", err)
	}
	defer victim.Shutdown()

	ch, cleanup := connectRawPeer(t, victim)
	defer cleanup()

	if err := ch.Send(&Msg{Kind: MsgReady}); err != nil {
		t.Fatalf("send ready: %v", err)
	}

	// Victim must reject MsgReady when unconfirmed and close the session.
	_ = ch.SetReadDeadline(time.Now().Add(2 * time.Second))
	if msg, err := ch.Recv(); err == nil {
		t.Fatalf("expected session close after forged MsgReady, got msg=%+v", msg)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if victim.View().Phase != "pairing" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v := victim.View(); v.Phase == "connected" || v.Confirmed {
		t.Fatalf("forged MsgReady transitioned victim to connected: phase=%q confirmed=%v", v.Phase, v.Confirmed)
	}
}

func TestPairedPeerCanInjectInput(t *testing.T) {
	k, _ := RandomKey()
	inj := &fakeInjector{}
	victim, err := NewManagerWithKey(t.TempDir(), k, inj)
	if err != nil {
		t.Fatalf("NewManagerWithKey: %v", err)
	}
	defer victim.Shutdown()

	ch, cleanup := connectRawPeer(t, victim)
	defer cleanup()

	// Complete mutual pairing confirmation (run in goroutine because net.Pipe is unbuffered).
	go victim.ConfirmPairing(true)
	// Drain victim's MsgConfirm.
	msg, err := ch.Recv()
	if err != nil || msg.Kind != MsgConfirm {
		t.Fatalf("expected MsgConfirm from victim, got msg=%+v err=%v", msg, err)
	}
	if err := ch.Send(&Msg{Kind: MsgConfirm}); err != nil {
		t.Fatalf("send confirm: %v", err)
	}
	// Wait for victim's MsgReady.
	msg, err = ch.Recv()
	if err != nil || msg.Kind != MsgReady {
		t.Fatalf("expected MsgReady from victim, got msg=%+v err=%v", msg, err)
	}

	// Now paired: send Request, wait for Accept, then inject HID key 0x04.
	if err := ch.Send(&Msg{Kind: MsgRequest, Val: 1, Side: SideLeft, Ratio: 32768}); err != nil {
		t.Fatalf("send request: %v", err)
	}
	msg, err = ch.Recv()
	if err != nil || msg.Kind != MsgAccept {
		t.Fatalf("expected MsgAccept, got msg=%+v err=%v", msg, err)
	}
	if err := ch.Send(&Msg{
		Kind:  MsgFrame,
		Val:   1,
		Seq:   1,
		Input: RemoteInput{Kind: InputKey, KeyHID: 0x04, Down: true},
	}); err != nil {
		t.Fatalf("send frame: %v", err)
	}
	if err := ch.Send(&Msg{Kind: MsgPing, Val: 88}); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	pong, err := ch.Recv()
	if err != nil || pong.Kind != MsgPong || pong.Val != 88 {
		t.Fatalf("expected MsgPong(88), got msg=%+v err=%v", pong, err)
	}

	if len(inj.keys) != 1 || inj.keys[0] != 0x04 {
		t.Fatalf("expected injected key [4], got %v", inj.keys)
	}
}

func TestMutuallyTrustedReconnectSkipsConfirmation(t *testing.T) {
	k1, _ := RandomKey()
	k2, _ := RandomKey()
	dir1, dir2 := t.TempDir(), t.TempDir()

	m1, err := NewManagerWithKey(dir1, k1, &fakeInjector{})
	if err != nil {
		t.Fatal(err)
	}
	defer m1.Shutdown()
	m2, err := NewManagerWithKey(dir2, k2, &fakeInjector{})
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Shutdown()

	// First connection: pair and trust each other.
	c1, c2 := net.Pipe()
	m1.AttachConn(c1, false, PrologueLAN)
	m2.AttachConn(c2, true, PrologueLAN)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m1.View().Phase == "pairing" && m2.View().Phase == "pairing" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	m1.ConfirmPairing(true)
	m2.ConfirmPairing(true)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m1.View().Phase == "connected" && m2.View().Phase == "connected" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if m1.View().Phase != "connected" || m2.View().Phase != "connected" {
		t.Fatalf("initial pairing failed: m1=%s m2=%s", m1.View().Phase, m2.View().Phase)
	}

	// Disconnect first session.
	m1.Disconnect()
	_ = c1.Close()
	_ = c2.Close()

	// Reconnect on a fresh buffered pipe without calling ConfirmPairing.
	c3, c4 := bufferedPipe()
	defer c3.Close()
	defer c4.Close()
	m1.AttachConn(c3, false, PrologueLAN)
	m2.AttachConn(c4, true, PrologueLAN)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		v1, v2 := m1.View(), m2.View()
		if v1.Phase == "connected" && v1.Confirmed && v2.Phase == "connected" && v2.Confirmed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v1, v2 := m1.View(), m2.View(); v1.Phase != "connected" || !v1.Confirmed || v2.Phase != "connected" || !v2.Confirmed {
		t.Fatalf("trusted reconnect failed: m1=%s/%v m2=%s/%v", v1.Phase, v1.Confirmed, v2.Phase, v2.Confirmed)
	}

	// Verify control/layout messages work immediately on the trusted reconnect.
	m1.SetLayout(SideLeft)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m2.View().Side == SideRight {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if m2.View().Side != SideRight {
		t.Fatalf("expected m2 side=Right after trusted reconnect layout sync, got %s", m2.View().Side)
	}
}

func TestConfirmPairingWithoutValidIPSavesEmptyIP(t *testing.T) {
	k, _ := RandomKey()
	victim, err := NewManagerWithKey(t.TempDir(), k, &fakeInjector{})
	if err != nil {
		t.Fatal(err)
	}
	defer victim.Shutdown()

	ch, cleanup := connectRawPeer(t, victim)
	defer cleanup()

	go victim.ConfirmPairing(true)
	msg, err := ch.Recv()
	if err != nil || msg.Kind != MsgConfirm {
		t.Fatalf("expected MsgConfirm, got msg=%+v err=%v", msg, err)
	}

	trusted := victim.View().Config.Trusted
	if len(trusted) != 1 {
		t.Fatalf("expected 1 trusted peer, got %d", len(trusted))
	}
	if trusted[0].IP != "" {
		t.Fatalf("expected empty IP for non-IP/BLE peer, got %q", trusted[0].IP)
	}
}

func TestSetRouteUpdatesConfigAndTransports(t *testing.T) {
	k, _ := RandomKey()
	m, err := NewManagerWithKey(t.TempDir(), k, &fakeInjector{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown()

	for _, r := range []Route{RouteBluetooth, RouteAuto, RouteLan} {
		m.SetRoute(r)
		if got := m.View().Config.Route; got != r {
			t.Fatalf("Route = %q, want %q", got, r)
		}
	}
}
