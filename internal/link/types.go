package link

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Side describes which edge of the local screen the peer's display sits on.
type Side string

const (
	SideLeft   Side = "Left"
	SideRight  Side = "Right"
	SideTop    Side = "Top"
	SideBottom Side = "Bottom"
)

// Flip returns the opposite screen edge.
func (s Side) Flip() Side {
	switch s {
	case SideLeft:
		return SideRight
	case SideRight:
		return SideLeft
	case SideTop:
		return SideBottom
	case SideBottom:
		return SideTop
	default:
		return SideLeft
	}
}

func sideToByte(s Side) byte {
	switch s {
	case SideLeft:
		return 0
	case SideRight:
		return 1
	case SideTop:
		return 2
	case SideBottom:
		return 3
	default:
		return 1
	}
}

func byteToSide(b byte) (Side, bool) {
	switch b {
	case 0:
		return SideLeft, true
	case 1:
		return SideRight, true
	case 2:
		return SideTop, true
	case 3:
		return SideBottom, true
	default:
		return "", false
	}
}

// Mode controls whether this machine can send, receive, or both.
type Mode string

const (
	ModeBoth    Mode = "Both"
	ModeSend    Mode = "Send"
	ModeReceive Mode = "Receive"
)

// Allows reports whether a local device in mode m can send control to a peer in mode other.
func (m Mode) Allows(other Mode) bool {
	return m != ModeReceive && other != ModeSend
}

func modeToByte(m Mode) byte {
	switch m {
	case ModeBoth:
		return 0
	case ModeSend:
		return 1
	case ModeReceive:
		return 2
	default:
		return 0
	}
}

func byteToMode(b byte) (Mode, bool) {
	switch b {
	case 0:
		return ModeBoth, true
	case 1:
		return ModeSend, true
	case 2:
		return ModeReceive, true
	default:
		return "", false
	}
}

// Route selects transport preference.
type Route string

const (
	RouteLan       Route = "Lan"
	RouteAuto      Route = "Auto"
	RouteBluetooth Route = "Bluetooth"
)

// Options stores user-configurable link behavior (JSON-compatible with 0.3.0 link.json).
type Options struct {
	Name    string `json:"name"`
	Mode    Mode   `json:"mode"`
	Edge    bool   `json:"edge"`
	Dwell   uint16 `json:"dwell"`
	Speed   uint16 `json:"speed"`
	Reverse bool   `json:"reverse"`
	Smart   bool   `json:"smart"`
	Switch  uint8  `json:"switch"` // HID keycode for Ctrl+Alt+<Switch> (default 44 = Space)
	Escape  uint8  `json:"escape"` // HID keycode for Ctrl+Alt+<Escape> (default 41 = Esc)
	Tips    bool   `json:"tips"`
}

// DefaultOptions returns DaTap's default link options.
func DefaultOptions() Options {
	name, _ := os.Hostname()
	if !ValidDeviceName(name) {
		name = "DaTap"
	}
	return Options{
		Name:    name,
		Mode:    ModeBoth,
		Edge:    true,
		Dwell:   100,
		Speed:   100,
		Reverse: false,
		Smart:   true,
		Switch:  44, // Space
		Escape:  41, // Escape
		Tips:    true,
	}
}

// ValidDeviceName rejects empty, overly long, control, or bidi-override device names.
func ValidDeviceName(s string) bool {
	if strings.TrimSpace(s) == "" || len(s) > 96 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return false
		}
	}
	return true
}

// Trust stores a paired peer record in link.json.
type Trust struct {
	Public [32]byte `json:"public"`
	Paused bool     `json:"paused"`
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	OS     string   `json:"os"`
	Auto   bool     `json:"auto"`
	Mode   Mode     `json:"mode"`
	Side   Side     `json:"side"`
	IP     string   `json:"ip"`
}

// Config is persisted to <dataDir>/link.json (compatible with 0.3.0 schema).
type Config struct {
	Route   Route   `json:"route"`
	Enabled bool    `json:"enabled"`
	Options Options `json:"options"`
	Trusted []Trust `json:"trusted"`
}

// DefaultConfig returns a fresh disabled link config.
func DefaultConfig() Config {
	return Config{
		Route:   RouteLan,
		Enabled: false,
		Options: DefaultOptions(),
	}
}

// LoadConfig reads link.json from dataDir, returning DefaultConfig if absent.
func LoadConfig(dataDir string) Config {
	def := DefaultConfig()
	raw, err := os.ReadFile(filepath.Join(dataDir, "link.json"))
	if err != nil {
		return def
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return def
	}
	if cfg.Route == "" {
		cfg.Route = RouteLan
	}
	if cfg.Options.Name == "" {
		cfg.Options = DefaultOptions()
	}
	return cfg
}

// SaveConfig atomically persists link.json to dataDir.
func SaveConfig(dataDir string, cfg Config) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dataDir, "link.json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// Peer represents a discovered nearby device.
type Peer struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	OS         string     `json:"os"`
	IP         netip.Addr `json:"ip"`
	Compatible bool       `json:"compatible"`
	NeedsPair  bool       `json:"needsPair,omitempty"`
}

// View is a read-only snapshot pushed to linkview whenever manager state changes.
type View struct {
	Config          Config
	LocalID         string
	Radio           string
	BLEScanning     bool
	BLEAdvertising  bool
	LocalIPs        []string
	Nearby          []Peer
	Peer            *Peer
	Phase           string // "off", "idle", "connecting", "pairing", "connected"
	Status          string
	Error           string
	Code            string // 6-digit SAS code during pairing
	Confirmed       bool
	RTTMs           uint64
	Side            Side
	LocalMode       Mode
	RemoteMode      Mode
	Ready           bool
	RemoteReady     bool
	HeartbeatPaused bool
	Verified        uint8
	Role            string // "", "sending", "receiving"
}
