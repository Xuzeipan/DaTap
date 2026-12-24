package link

import (
	"net"
	"reflect"
	"testing"
)

func TestMsgBinaryRoundTrip(t *testing.T) {
	var k Key
	for i := range k {
		k[i] = byte(i + 1)
	}
	var keys [32]byte
	keys[0] = 0xFF
	keys[31] = 0xAA

	cases := []Msg{
		{Kind: MsgCommit, Key: k},
		{Kind: MsgReveal, Key: k},
		{Kind: MsgHello, Name: "MacBook-Pro", Mac: true, Trusted: true, Auto: true, Mode: ModeBoth},
		{Kind: MsgConfirm},
		{Kind: MsgReady},
		{Kind: MsgPing, Val: 123456789},
		{Kind: MsgPong, Val: 987654321},
		{Kind: MsgDisconnect},
		{Kind: MsgSettings, Mode: ModeSend, Auto: true},
		{Kind: MsgLayout, Side: SideTop},
		{Kind: MsgRequest, Val: 7, Side: SideLeft, Ratio: 32768, Edge: true},
		{Kind: MsgAccept, Val: 7},
		{Kind: MsgRelease, Val: 7, Ratio: 1024},
		{Kind: MsgFrame, Val: 3, Seq: 42, Input: RemoteInput{Kind: InputMove, X: -15, Y: 28}},
		{Kind: MsgFrame, Val: 3, Seq: 43, Input: RemoteInput{Kind: InputScroll, X: 0, Y: -120}},
		{Kind: MsgFrame, Val: 3, Seq: 44, Input: RemoteInput{Kind: InputButton, Button: 1, Down: true}},
		{Kind: MsgFrame, Val: 3, Seq: 45, Input: RemoteInput{Kind: InputKey, KeyHID: 0x04, Down: true}},
		{Kind: MsgState, Val: 9, Seq: 100, Keys: keys, Buttons: 0x05},
		{Kind: MsgLanAvailable, Available: true},
	}

	for _, want := range cases {
		raw, err := want.MarshalBinary()
		if err != nil {
			t.Fatalf("MarshalBinary(%d): %v", want.Kind, err)
		}
		var got Msg
		if err := got.UnmarshalBinary(raw); err != nil {
			t.Fatalf("UnmarshalBinary(%d): %v", want.Kind, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round-trip mismatch for kind %d:\n got: %+v\nwant: %+v", want.Kind, got, want)
		}
	}
}

func TestNoiseXXHandshakeAndSAS(t *testing.T) {
	priv1, err := RandomKey()
	if err != nil {
		t.Fatal(err)
	}
	priv2, err := RandomKey()
	if err != nil {
		t.Fatal(err)
	}
	pub1, _ := PublicKey(priv1)
	pub2, _ := PublicKey(priv2)

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	type res struct {
		ch  *Channel
		err error
	}
	done := make(chan res, 1)
	go func() {
		ch, err := Handshake(c2, priv2, false, PrologueLAN)
		done <- res{ch, err}
	}()

	initCh, err := Handshake(c1, priv1, true, PrologueLAN)
	if err != nil {
		t.Fatalf("initiator handshake: %v", err)
	}
	resp := <-done
	if resp.err != nil {
		t.Fatalf("responder handshake: %v", resp.err)
	}

	if initCh.Peer != pub2 || resp.ch.Peer != pub1 {
		t.Fatalf("remote static key mismatch")
	}
	if len(initCh.Code) != 6 || initCh.Code != resp.ch.Code {
		t.Fatalf("SAS mismatch: init=%q resp=%q", initCh.Code, resp.ch.Code)
	}

	// Exchange encrypted messages.
	go func() {
		_ = initCh.Send(&Msg{Kind: MsgConfirm})
	}()
	m, err := resp.ch.Recv()
	if err != nil || m.Kind != MsgConfirm {
		t.Fatalf("recv confirm: msg=%+v err=%v", m, err)
	}
}

func TestPrologueMismatchFailsCleanly(t *testing.T) {
	priv1, _ := RandomKey()
	priv2, _ := RandomKey()
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	errCh := make(chan error, 1)
	go func() {
		_, err := Handshake(c2, priv2, false, "DaTap LAN v1")
		errCh <- err
	}()

	_, err1 := Handshake(c1, priv1, true, PrologueLAN)
	_ = c1.Close()
	err2 := <-errCh
	if err1 == nil && err2 == nil {
		t.Fatal("expected handshake failure when v1 and v2 prologues differ")
	}
}

func FuzzUnmarshalMsg(f *testing.F) {
	f.Add([]byte{byte(MsgConfirm)})
	f.Add([]byte{byte(MsgHello), 3, 'a', 'b', 'c', 7, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		var m Msg
		_ = m.UnmarshalBinary(data)
	})
}
