package ble

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	minPacketLen = 4
	maxPacketLen = 512
	minFrameLen  = 18
	maxFrameLen  = 2050
	fragTimeout  = time.Second
)

// Assembly reassembles 3-byte-header BLE GATT chunks into complete Noise frames.
// Header: [0]=wrapping frame seq, [1..2]=BE byte offset.
type Assembly struct {
	seq   uint8
	data  []byte
	start time.Time
}

// Push appends one GATT packet and returns a completed Noise frame when all
// bytes of the length-prefixed frame have arrived.
func (a *Assembly) Push(p []byte) ([]byte, error) {
	if !a.start.IsZero() && time.Since(a.start) >= fragTimeout {
		return nil, errors.New("蓝牙分片超时")
	}
	if len(p) < minPacketLen || len(p) > maxPacketLen {
		return nil, errors.New("蓝牙分片长度无效")
	}
	offset := int(binary.BigEndian.Uint16(p[1:3]))
	if p[0] != a.seq || offset != len(a.data) {
		return nil, errors.New("蓝牙分片乱序")
	}
	if a.start.IsZero() {
		a.start = time.Now()
	}
	a.data = append(a.data, p[3:]...)
	if len(a.data) < 2 {
		return nil, errors.New("缺少长度")
	}
	size := int(binary.BigEndian.Uint16(a.data[:2])) + 2
	if size < minFrameLen || size > maxFrameLen || len(a.data) > size {
		return nil, errors.New("蓝牙消息长度异常")
	}
	if len(a.data) < size {
		return nil, nil
	}
	out := make([]byte, size)
	copy(out, a.data)
	a.data = a.data[:0]
	a.seq++
	a.start = time.Time{}
	return out, nil
}

// ChunkFrame splits a length-prefixed Noise frame into MTU-bounded GATT chunks.
func ChunkFrame(seq uint8, frame []byte, mtu int) [][]byte {
	if mtu < 20 {
		mtu = 20
	}
	if mtu > maxPacketLen {
		mtu = maxPacketLen
	}
	payloadCap := mtu - 3
	var chunks [][]byte
	for off := 0; off < len(frame); off += payloadCap {
		end := off + payloadCap
		if end > len(frame) {
			end = len(frame)
		}
		pkt := make([]byte, 3+(end-off))
		pkt[0] = seq
		binary.BigEndian.PutUint16(pkt[1:3], uint16(off))
		copy(pkt[3:], frame[off:end])
		chunks = append(chunks, pkt)
	}
	return chunks
}

type bleAddr string

func (a bleAddr) Network() string { return "ble" }
func (a bleAddr) String() string  { return string(a) }

// StreamConn adapts packet-oriented BLE GATT TX/RX into a standard net.Conn
// suitable for link.Handshake and link.Manager.AttachConn.
type StreamConn struct {
	remote   string
	mtu      int
	sendPkt  func([]byte) error
	onClose  func()

	rxMu     sync.Mutex
	asm      Assembly
	rxCh     chan []byte
	readBuf  bytes.Buffer
	deadline atomic.Int64 // unix nanos, 0 = none

	txMu   sync.Mutex
	txSeq  uint8
	txBuf  []byte
	closed atomic.Bool
	done   chan struct{}
}

// NewStreamConn creates a BLE GATT net.Conn with the given MTU and packet writer.
func NewStreamConn(remote string, mtu int, sendPkt func([]byte) error, onClose func()) *StreamConn {
	if mtu < 20 {
		mtu = 20
	}
	if mtu > maxPacketLen {
		mtu = maxPacketLen
	}
	return &StreamConn{
		remote:  remote,
		mtu:     mtu,
		sendPkt: sendPkt,
		onClose: onClose,
		rxCh:    make(chan []byte, 64),
		done:    make(chan struct{}),
	}
}

// PushIncomingChunk feeds a received GATT write/notification packet into the stream.
func (c *StreamConn) PushIncomingChunk(pkt []byte) error {
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	c.rxMu.Lock()
	frame, err := c.asm.Push(pkt)
	c.rxMu.Unlock()
	if err != nil {
		_ = c.Close()
		return err
	}
	if frame != nil {
		select {
		case c.rxCh <- frame:
		default:
			_ = c.Close()
			return errors.New("BLE incoming queue overflow")
		}
	}
	return nil
}

func (c *StreamConn) Read(b []byte) (int, error) {
	if c.readBuf.Len() > 0 {
		return c.readBuf.Read(b)
	}
	if c.closed.Load() {
		return 0, io.EOF
	}

	var timer <-chan time.Time
	if dl := c.deadline.Load(); dl > 0 {
		d := time.Until(time.Unix(0, dl))
		if d <= 0 {
			return 0, osTimeoutErr{}
		}
		t := time.NewTimer(d)
		defer t.Stop()
		timer = t.C
	}

	select {
	case <-c.done:
		return 0, io.EOF
	case <-timer:
		return 0, osTimeoutErr{}
	case frame := <-c.rxCh:
		c.readBuf.Write(frame)
		return c.readBuf.Read(b)
	}
}

// Write buffers incoming bytes until a full length-prefixed Noise frame is
// present, then chunks and transmits it over GATT.
func (c *StreamConn) Write(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	c.txMu.Lock()
	defer c.txMu.Unlock()

	c.txBuf = append(c.txBuf, b...)
	for len(c.txBuf) >= 2 {
		size := int(binary.BigEndian.Uint16(c.txBuf[:2])) + 2
		if size < minFrameLen || size > maxFrameLen {
			c.txBuf = c.txBuf[:0]
			return 0, errors.New("invalid outgoing BLE frame length")
		}
		if len(c.txBuf) < size {
			break
		}
		frame := make([]byte, size)
		copy(frame, c.txBuf[:size])
		c.txBuf = c.txBuf[size:]

		chunks := ChunkFrame(c.txSeq, frame, c.mtu)
		c.txSeq++
		for _, ch := range chunks {
			if err := c.sendPkt(ch); err != nil {
				_ = c.Close()
				return 0, err
			}
		}
	}
	return len(b), nil
}

func (c *StreamConn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	close(c.done)
	if c.onClose != nil {
		c.onClose()
	}
	return nil
}

func (c *StreamConn) LocalAddr() net.Addr  { return bleAddr("local") }
func (c *StreamConn) RemoteAddr() net.Addr { return bleAddr(c.remote) }

func (c *StreamConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}

func (c *StreamConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.deadline.Store(0)
	} else {
		c.deadline.Store(t.UnixNano())
	}
	return nil
}

func (c *StreamConn) SetWriteDeadline(t time.Time) error { return nil }

type osTimeoutErr struct{}

func (osTimeoutErr) Error() string   { return "i/o timeout" }
func (osTimeoutErr) Timeout() bool   { return true }
func (osTimeoutErr) Temporary() bool { return true }
