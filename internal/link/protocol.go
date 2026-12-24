package link

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/flynn/noise"
)

const (
	// Port is the TCP/UDP port for DaTap LAN link & discovery.
	Port = 47321

	maxFrameBytes = 2048
	minFrameBytes = 16

	// Protocol v2 prologues: v1 peers use "DaTap LAN v1" / "DaTap BLE GATT v1",
	// so Noise XX handshake fails cleanly rather than decoding garbage.
	PrologueLAN = "datap-link/2"
	PrologueBLE = "datap-ble/2"
)

// Key is a 32-byte X25519 private or public key.
type Key [32]byte

// DeviceID derives the 32-char lowercase hex device identifier from a public key.
func DeviceID(pub Key) string {
	sum := sha256.Sum256(pub[:])
	return hex.EncodeToString(sum[:16])
}

// PublicKey derives the X25519 public key corresponding to priv.
func PublicKey(priv Key) (Key, error) {
	k, err := ecdh.X25519().NewPrivateKey(priv[:])
	if err != nil {
		return Key{}, err
	}
	var pub Key
	copy(pub[:], k.PublicKey().Bytes())
	return pub, nil
}

// RandomKey generates a cryptographically random 32-byte key or nonce.
func RandomKey() (Key, error) {
	var k Key
	if _, err := io.ReadFull(rand.Reader, k[:]); err != nil {
		return Key{}, err
	}
	return k, nil
}

// InputKind identifies a remote input event carried in MsgFrame.
type InputKind uint8

const (
	InputMove   InputKind = 1
	InputButton InputKind = 2
	InputScroll InputKind = 3
	InputKey    InputKind = 4
)

// RemoteInput is a single keyboard/mouse event transmitted over the encrypted link.
type RemoteInput struct {
	Kind   InputKind
	X, Y   int32
	Button uint8
	KeyHID uint8
	Down   bool
}

// MsgKind tags a protocol v2 plaintext message.
type MsgKind uint8

const (
	MsgCommit MsgKind = iota + 1
	MsgReveal
	MsgHello
	MsgConfirm
	MsgReady
	MsgPing
	MsgPong
	MsgDisconnect
	MsgSettings
	MsgLayout
	MsgRequest
	MsgAccept
	MsgRelease
	MsgFrame
	MsgState
	MsgLanAvailable
)

// Msg is a protocol v2 message serialized with compact binary encoding (no postcard).
type Msg struct {
	Kind MsgKind

	// Commit / Reveal
	Key Key

	// Hello
	Name    string
	Mac     bool
	Trusted bool
	Auto    bool
	Mode    Mode

	// Ping / Pong / Request / Accept / Release / Frame / State
	Val   uint64 // Ping/Pong timestamp or Epoch
	Seq   uint64
	Side  Side
	Ratio uint16
	Edge  bool

	// Frame
	Input RemoteInput

	// State
	Keys    [32]byte
	Buttons uint8

	// LanAvailable
	Available bool
}

// MarshalBinary encodes Msg into DaTap v2 binary wire format.
func (m *Msg) MarshalBinary() ([]byte, error) {
	buf := make([]byte, 0, 64)
	buf = append(buf, byte(m.Kind))
	switch m.Kind {
	case MsgCommit, MsgReveal:
		buf = append(buf, m.Key[:]...)
	case MsgHello:
		if len(m.Name) > 255 {
			return nil, errors.New("device name too long")
		}
		buf = append(buf, byte(len(m.Name)))
		buf = append(buf, m.Name...)
		var flags byte
		if m.Mac {
			flags |= 1
		}
		if m.Trusted {
			flags |= 2
		}
		if m.Auto {
			flags |= 4
		}
		buf = append(buf, flags, modeToByte(m.Mode))
	case MsgConfirm, MsgReady, MsgDisconnect:
		// Tag only
	case MsgPing, MsgPong, MsgAccept:
		buf = binary.AppendUvarint(buf, m.Val)
	case MsgSettings:
		var b byte
		if m.Auto {
			b = 1
		}
		buf = append(buf, modeToByte(m.Mode), b)
	case MsgLayout:
		buf = append(buf, sideToByte(m.Side))
	case MsgRequest:
		buf = binary.AppendUvarint(buf, m.Val)
		var edge byte
		if m.Edge {
			edge = 1
		}
		buf = append(buf, sideToByte(m.Side))
		buf = binary.BigEndian.AppendUint16(buf, m.Ratio)
		buf = append(buf, edge)
	case MsgRelease:
		buf = binary.AppendUvarint(buf, m.Val)
		buf = binary.BigEndian.AppendUint16(buf, m.Ratio)
	case MsgFrame:
		buf = binary.AppendUvarint(buf, m.Val)
		buf = binary.AppendUvarint(buf, m.Seq)
		buf = append(buf, byte(m.Input.Kind))
		switch m.Input.Kind {
		case InputMove, InputScroll:
			buf = binary.AppendVarint(buf, int64(m.Input.X))
			buf = binary.AppendVarint(buf, int64(m.Input.Y))
		case InputButton:
			var d byte
			if m.Input.Down {
				d = 1
			}
			buf = append(buf, m.Input.Button, d)
		case InputKey:
			var d byte
			if m.Input.Down {
				d = 1
			}
			buf = append(buf, m.Input.KeyHID, d)
		default:
			return nil, fmt.Errorf("unknown input kind %d", m.Input.Kind)
		}
	case MsgState:
		buf = binary.AppendUvarint(buf, m.Val)
		buf = binary.AppendUvarint(buf, m.Seq)
		buf = append(buf, m.Keys[:]...)
		buf = append(buf, m.Buttons)
	case MsgLanAvailable:
		var b byte
		if m.Available {
			b = 1
		}
		buf = append(buf, b)
	default:
		return nil, fmt.Errorf("unknown msg kind %d", m.Kind)
	}
	return buf, nil
}

// UnmarshalBinary decodes a DaTap v2 binary message and rejects trailing bytes.
func (m *Msg) UnmarshalBinary(data []byte) error {
	if len(data) == 0 {
		return errors.New("empty message")
	}
	*m = Msg{Kind: MsgKind(data[0])}
	b := data[1:]

	readUvarint := func() (uint64, error) {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, errors.New("invalid uvarint")
		}
		b = b[n:]
		return v, nil
	}
	readVarint := func() (int64, error) {
		v, n := binary.Varint(b)
		if n <= 0 {
			return 0, errors.New("invalid varint")
		}
		b = b[n:]
		return v, nil
	}

	switch m.Kind {
	case MsgCommit, MsgReveal:
		if len(b) != 32 {
			return errors.New("invalid key length")
		}
		copy(m.Key[:], b)
		b = b[32:]
	case MsgHello:
		if len(b) < 1 {
			return errors.New("truncated hello")
		}
		nLen := int(b[0])
		b = b[1:]
		if len(b) != nLen+2 {
			return errors.New("invalid hello length")
		}
		m.Name = string(b[:nLen])
		flags := b[nLen]
		m.Mac = flags&1 != 0
		m.Trusted = flags&2 != 0
		m.Auto = flags&4 != 0
		mode, ok := byteToMode(b[nLen+1])
		if !ok {
			return errors.New("invalid mode")
		}
		m.Mode = mode
		b = nil
	case MsgConfirm, MsgReady, MsgDisconnect:
		// no payload
	case MsgPing, MsgPong, MsgAccept:
		v, err := readUvarint()
		if err != nil {
			return err
		}
		m.Val = v
	case MsgSettings:
		if len(b) != 2 {
			return errors.New("invalid settings length")
		}
		mode, ok := byteToMode(b[0])
		if !ok {
			return errors.New("invalid mode")
		}
		m.Mode = mode
		m.Auto = b[1] != 0
		b = nil
	case MsgLayout:
		if len(b) != 1 {
			return errors.New("invalid layout length")
		}
		side, ok := byteToSide(b[0])
		if !ok {
			return errors.New("invalid side")
		}
		m.Side = side
		b = nil
	case MsgRequest:
		v, err := readUvarint()
		if err != nil {
			return err
		}
		if len(b) != 4 {
			return errors.New("invalid request length")
		}
		side, ok := byteToSide(b[0])
		if !ok {
			return errors.New("invalid side")
		}
		m.Val = v
		m.Side = side
		m.Ratio = binary.BigEndian.Uint16(b[1:3])
		m.Edge = b[3] != 0
		b = nil
	case MsgRelease:
		v, err := readUvarint()
		if err != nil {
			return err
		}
		if len(b) != 2 {
			return errors.New("invalid release length")
		}
		m.Val = v
		m.Ratio = binary.BigEndian.Uint16(b[0:2])
		b = nil
	case MsgFrame:
		v, err := readUvarint()
		if err != nil {
			return err
		}
		seq, err := readUvarint()
		if err != nil {
			return err
		}
		if len(b) < 1 {
			return errors.New("truncated frame input")
		}
		m.Val = v
		m.Seq = seq
		m.Input.Kind = InputKind(b[0])
		b = b[1:]
		switch m.Input.Kind {
		case InputMove, InputScroll:
			x, err := readVarint()
			if err != nil {
				return err
			}
			y, err := readVarint()
			if err != nil {
				return err
			}
			m.Input.X = int32(x)
			m.Input.Y = int32(y)
		case InputButton:
			if len(b) != 2 {
				return errors.New("invalid button input")
			}
			m.Input.Button = b[0]
			m.Input.Down = b[1] != 0
			b = nil
		case InputKey:
			if len(b) != 2 {
				return errors.New("invalid key input")
			}
			m.Input.KeyHID = b[0]
			m.Input.Down = b[1] != 0
			b = nil
		default:
			return fmt.Errorf("unknown input kind %d", m.Input.Kind)
		}
	case MsgState:
		v, err := readUvarint()
		if err != nil {
			return err
		}
		seq, err := readUvarint()
		if err != nil {
			return err
		}
		if len(b) != 33 {
			return errors.New("invalid state length")
		}
		m.Val = v
		m.Seq = seq
		copy(m.Keys[:], b[:32])
		m.Buttons = b[32]
		b = nil
	case MsgLanAvailable:
		if len(b) != 1 {
			return errors.New("invalid lan-available length")
		}
		m.Available = b[0] != 0
		b = nil
	default:
		return fmt.Errorf("unknown msg kind %d", m.Kind)
	}

	if len(b) != 0 {
		return errors.New("消息包含多余字段")
	}
	return nil
}

// Channel is a Noise XX encrypted bidirectional message channel.
type Channel struct {
	conn net.Conn
	send *noise.CipherState
	recv *noise.CipherState
	Peer Key
	Code string
}

// Close closes the underlying transport connection.
func (c *Channel) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// SetReadDeadline forwards a read deadline to the underlying net.Conn.
func (c *Channel) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

func writeFrame(w io.Writer, payload []byte) error {
	if len(payload) < minFrameBytes || len(payload) > maxFrameBytes {
		return fmt.Errorf("invalid frame size %d", len(payload))
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n < minFrameBytes || n > maxFrameBytes {
		return nil, errors.New("无效帧长度或协议版本不匹配")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// Send encrypts and writes a v2 Msg to the peer.
func (c *Channel) Send(m *Msg) error {
	plain, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	ct, err := c.send.Encrypt(nil, nil, plain)
	if err != nil {
		return err
	}
	return writeFrame(c.conn, ct)
}

// Recv reads, decrypts, and decodes the next v2 Msg from the peer.
func (c *Channel) Recv() (Msg, error) {
	ct, err := readFrame(c.conn)
	if err != nil {
		return Msg{}, err
	}
	plain, err := c.recv.Decrypt(nil, nil, ct)
	if err != nil {
		return Msg{}, err
	}
	var m Msg
	if err := m.UnmarshalBinary(plain); err != nil {
		return Msg{}, err
	}
	return m, nil
}

// Handshake performs Noise_XX_25519_ChaChaPoly_SHA256 with the given prologue
// followed by commit-reveal 6-digit SAS derivation.
func Handshake(conn net.Conn, priv Key, initiator bool, prologue string) (*Channel, error) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	pub, err := PublicKey(priv)
	if err != nil {
		return nil, err
	}

	cs := noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:   cs,
		Pattern:       noise.HandshakeXX,
		Initiator:     initiator,
		Prologue:      []byte(prologue),
		StaticKeypair: noise.DHKey{Private: priv[:], Public: pub[:]},
	})
	if err != nil {
		return nil, err
	}

	var cs1, cs2 *noise.CipherState
	for _, sending := range []bool{initiator, !initiator, initiator} {
		if sending {
			var out []byte
			out, cs1, cs2, err = hs.WriteMessage(nil, nil)
			if err != nil {
				return nil, fmt.Errorf("noise write: %w", err)
			}
			if err := writeFrame(conn, out); err != nil {
				return nil, err
			}
		} else {
			in, err := readFrame(conn)
			if err != nil {
				return nil, err
			}
			var payload []byte
			payload, cs1, cs2, err = hs.ReadMessage(nil, in)
			if err != nil {
				return nil, fmt.Errorf("noise read: %w", err)
			}
			if len(payload) != 0 {
				return nil, errors.New("意外的握手载荷")
			}
		}
	}

	remoteStatic := hs.PeerStatic()
	if len(remoteStatic) != 32 {
		return nil, errors.New("对端未提供身份")
	}
	var peer Key
	copy(peer[:], remoteStatic)
	if peer == pub {
		return nil, errors.New("不能连接本机")
	}

	sendState, recvState := cs1, cs2
	if !initiator {
		sendState, recvState = cs2, cs1
	}
	transcript := hs.ChannelBinding()

	ch := &Channel{
		conn: conn,
		send: sendState,
		recv: recvState,
		Peer: peer,
	}

	// Commit-reveal 6-digit SAS bound to role and Noise handshake hash.
	commitFn := func(role bool, nonce Key) Key {
		h := sha256.New()
		h.Write([]byte("DaTap commit v2"))
		h.Write(transcript)
		if role {
			h.Write([]byte{1})
		} else {
			h.Write([]byte{0})
		}
		h.Write(nonce[:])
		var out Key
		copy(out[:], h.Sum(nil))
		return out
	}

	nonce, err := RandomKey()
	if err != nil {
		return nil, err
	}
	myCommit := commitFn(initiator, nonce)
	var peerCommit Key
	var peerReveal Key
	if initiator {
		if err := ch.Send(&Msg{Kind: MsgCommit, Key: myCommit}); err != nil {
			return nil, err
		}
		cm, err := ch.Recv()
		if err != nil || cm.Kind != MsgCommit {
			return nil, errors.New("配对承诺缺失")
		}
		peerCommit = cm.Key
		if err := ch.Send(&Msg{Kind: MsgReveal, Key: nonce}); err != nil {
			return nil, err
		}
		rm, err := ch.Recv()
		if err != nil || rm.Kind != MsgReveal {
			return nil, errors.New("配对随机数缺失")
		}
		peerReveal = rm.Key
	} else {
		cm, err := ch.Recv()
		if err != nil || cm.Kind != MsgCommit {
			return nil, errors.New("配对承诺缺失")
		}
		peerCommit = cm.Key
		if err := ch.Send(&Msg{Kind: MsgCommit, Key: myCommit}); err != nil {
			return nil, err
		}
		rm, err := ch.Recv()
		if err != nil || rm.Kind != MsgReveal {
			return nil, errors.New("配对随机数缺失")
		}
		peerReveal = rm.Key
		if err := ch.Send(&Msg{Kind: MsgReveal, Key: nonce}); err != nil {
			return nil, err
		}
	}
	if commitFn(!initiator, peerReveal) != peerCommit {
		return nil, errors.New("配对承诺不匹配")
	}

	a, b := nonce, peerReveal
	if !initiator {
		a, b = peerReveal, nonce
	}
	h := sha256.New()
	h.Write([]byte("DaTap SAS v2"))
	h.Write(transcript)
	h.Write(a[:])
	h.Write(b[:])
	sum := h.Sum(nil)
	codeNum := binary.BigEndian.Uint64(sum[:8]) % 1_000_000
	ch.Code = fmt.Sprintf("%06d", codeNum)
	return ch, nil
}
