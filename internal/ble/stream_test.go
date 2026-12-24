package ble

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestBLEStreamChunkingAndReassembly(t *testing.T) {
	// Build a synthetic 200-byte length-prefixed Noise frame (2-byte len + 198 payload).
	frame := make([]byte, 200)
	binary.BigEndian.PutUint16(frame[:2], 198)
	for i := 2; i < len(frame); i++ {
		frame[i] = byte(i)
	}

	var peerConn *StreamConn
	localConn := NewStreamConn("peer", 23, func(pkt []byte) error {
		return peerConn.PushIncomingChunk(pkt)
	}, nil)
	peerConn = NewStreamConn("local", 23, func(pkt []byte) error {
		return localConn.PushIncomingChunk(pkt)
	}, nil)
	defer localConn.Close()
	defer peerConn.Close()

	if _, err := localConn.Write(frame); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got := make([]byte, len(frame))
	n := 0
	for n < len(got) {
		r, err := peerConn.Read(got[n:])
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		n += r
	}
	if !bytes.Equal(got, frame) {
		t.Fatal("reassembled BLE frame does not match original")
	}
}
