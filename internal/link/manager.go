package link

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"time"

	"github.com/Xuzeipan/DaTap/internal/ble"
)

// Manager orchestrates LAN discovery, TCP/BLE Noise XX sessions, pairing,
// heartbeat/RTT monitoring, and control handoff.
type Manager struct {
	dataDir    string
	priv       Key
	pub        Key
	localID    string
	ctrl       *Controller
	allowOSBLE bool

	mu            sync.Mutex
	cfg           Config
	view          View
	disc          *Discovery
	listener      net.Listener
	listenPort    int
	blePeriph     *ble.Peripheral
	bleScanCancel context.CancelFunc
	chanMu        sync.Mutex
	ch            *Channel
	sessStop      context.CancelFunc
	epoch         uint64
	seq           uint64
	pingSent      map[uint64]time.Time
	listeners     map[int]func(View)
	nextSub       int
	rootCtx       context.Context
	rootStop      context.CancelFunc
}

// NewManager initializes a Link Manager with the given dataDir and optional
// custom Injector (nil uses OSInjector).
func NewManager(dataDir string, inj Injector) (*Manager, error) {
	priv, err := LoadOrCreateIdentity(dataDir)
	if err != nil {
		return nil, err
	}
	return newManager(dataDir, priv, inj, true)
}

// NewManagerWithKey initializes a Link Manager with an explicit X25519 private key
// (disables automatic OS BLE advertising so unit tests remain hermetic).
func NewManagerWithKey(dataDir string, priv Key, inj Injector) (*Manager, error) {
	return newManager(dataDir, priv, inj, false)
}

func newManager(dataDir string, priv Key, inj Injector, allowOSBLE bool) (*Manager, error) {
	pub, err := PublicKey(priv)
	if err != nil {
		return nil, err
	}
	cfg := LoadConfig(dataDir)
	ctx, cancel := context.WithCancel(context.Background())

	m := &Manager{
		dataDir:    dataDir,
		priv:       priv,
		pub:        pub,
		localID:    DeviceID(pub),
		ctrl:       NewController(inj, cfg.Options),
		allowOSBLE: allowOSBLE,
		cfg:        cfg,
		listenPort: Port,
		pingSent:   make(map[uint64]time.Time),
		listeners:  make(map[int]func(View)),
		rootCtx:    ctx,
		rootStop:   cancel,
	}
	m.view = View{
		Config:    cfg,
		LocalID:   m.localID,
		LocalIPs:  localIPStrings(),
		Phase:     "off",
		Status:    "键鼠共享已关闭",
		Side:      SideRight,
		LocalMode: cfg.Options.Mode,
	}
	m.blePeriph = ble.NewPeripheral(func(st ble.PeripheralState, errMsg string) {
		m.mu.Lock()
		m.view.Radio = bleRadioText(st)
		m.view.BLEAdvertising = st == ble.StateAdvertising || st == ble.StateStarting || st == ble.StateAddingService
		if errMsg != "" {
			m.view.Error = "蓝牙广播异常：" + errMsg
		} else if st == ble.StateAdvertising {
			m.view.Error = ""
		}
		if m.view.Phase == "idle" && m.cfg.Enabled {
			m.view.Status = m.idleStatusLocked()
		}
		m.notifyLocked()
		m.mu.Unlock()
	})
	m.blePeriph.OnConnect(func(conn *ble.StreamConn) {
		m.AttachConn(conn, false, PrologueBLE)
	})
	if cfg.Enabled {
		m.syncTransports()
	}
	return m, nil
}

func bleRadioText(st ble.PeripheralState) string {
	switch st {
	case ble.StateAdvertising:
		return "蓝牙广播中"
	case ble.StateStarting, ble.StateAddingService:
		return "蓝牙启动中…"
	case ble.StatePoweredOff:
		return "系统蓝牙已关闭"
	case ble.StateUnauthorized:
		return "未授予蓝牙权限"
	case ble.StateError:
		return "蓝牙异常"
	default:
		return ""
	}
}

// Subscribe registers a callback invoked with a View snapshot on every state change.
func (m *Manager) Subscribe(fn func(View)) func() {
	m.mu.Lock()
	id := m.nextSub
	m.nextSub++
	m.listeners[id] = fn
	snap := m.view
	m.mu.Unlock()
	if fn != nil {
		fn(snap)
	}
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

// View returns a snapshot of the current link UI state.
func (m *Manager) View() View {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.view
}

// MenuSummary returns (enabled, statusText, canSwitchDevice, route) for the tray menu.
func (m *Manager) MenuSummary() (bool, string, bool, Route) {
	m.mu.Lock()
	defer m.mu.Unlock()
	canSwitch := !m.view.HeartbeatPaused &&
		m.view.Phase == "connected" &&
		(m.view.LocalMode.Allows(m.view.RemoteMode) || m.view.Role == "receiving")
	return m.cfg.Enabled, m.view.Status, canSwitch, m.cfg.Route
}

// ListenAddr returns the active TCP listener address (useful for tests on port 0).
func (m *Manager) ListenAddr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listener == nil {
		return ""
	}
	return m.listener.Addr().String()
}

// SetEnabled enables or disables link discovery, listening, and BLE advertising.
func (m *Manager) SetEnabled(on bool) {
	m.mu.Lock()
	m.cfg.Enabled = on
	_ = SaveConfig(m.dataDir, m.cfg)
	m.view.Config = m.cfg
	if !on {
		m.closeSessionLocked()
		m.view.Phase = "off"
		m.view.Status = "键鼠共享已关闭"
		m.view.Error = ""
		m.view.Peer = nil
		m.view.Code = ""
		m.view.Role = ""
	}
	m.mu.Unlock()
	m.syncTransports()
}

// StartOnPort starts the TCP listener on a specific port (0 for ephemeral in tests).
func (m *Manager) StartOnPort(port int) error {
	m.mu.Lock()
	m.listenPort = port
	m.cfg.Enabled = true
	m.view.Config = m.cfg
	err := m.startLANLocked(port)
	if err == nil && m.view.Phase == "off" {
		m.view.Phase = "idle"
		m.view.Status = m.idleStatusLocked()
	}
	m.notifyLocked()
	m.mu.Unlock()
	return err
}

func (m *Manager) idleStatusLocked() string {
	switch m.cfg.Route {
	case RouteLan:
		return "等待连接（仅局域网 v2）"
	case RouteBluetooth:
		if runtime.GOOS == "darwin" {
			return "蓝牙广播中，请在 Windows 点击「扫描蓝牙设备」"
		}
		return "等待蓝牙连接（点击「扫描蓝牙设备」连接 Mac）"
	default:
		if runtime.GOOS == "darwin" {
			return "等待连接（局域网 + 蓝牙广播 v2）"
		}
		return "等待连接（局域网 / 蓝牙 v2）"
	}
}

func (m *Manager) startLANLocked(port int) error {
	if m.listener == nil {
		ln, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
		if err != nil {
			m.view.Error = fmt.Sprintf("TCP %d 监听失败：%v", port, err)
			return err
		}
		m.listener = ln
		go m.acceptLoop(ln)
	}
	if port == Port && m.disc == nil {
		m.disc = StartDiscovery(m.rootCtx, m.localID, m.cfg.Options.Name, func(peers []Peer) {
			m.mu.Lock()
			m.view.Nearby = peers
			m.view.LocalIPs = localIPStrings()
			m.notifyLocked()
			m.mu.Unlock()
		})
	}
	m.view.LocalIPs = localIPStrings()
	return nil
}

func (m *Manager) stopLANLocked() {
	if m.disc != nil {
		m.disc.Close()
		m.disc = nil
	}
	if m.listener != nil {
		_ = m.listener.Close()
		m.listener = nil
	}
	m.view.Nearby = nil
}

// syncTransports reconciles LAN listener/discovery and OS BLE peripheral/scan
// state against m.cfg.Enabled and m.cfg.Route. Calls blePeriph.Start/Stop
// strictly outside m.mu to avoid deadlocking with the synchronous onChange callback.
func (m *Manager) syncTransports() {
	var (
		bleStart   bool
		bleStop    bool
		cancelScan context.CancelFunc
	)

	m.mu.Lock()
	wantLAN := m.cfg.Enabled && (m.cfg.Route == RouteLan || m.cfg.Route == RouteAuto)
	wantBLE := m.cfg.Enabled && (m.cfg.Route == RouteBluetooth || m.cfg.Route == RouteAuto)

	if wantLAN {
		_ = m.startLANLocked(m.listenPort)
	} else {
		m.stopLANLocked()
	}

	if wantBLE {
		if runtime.GOOS == "darwin" && m.allowOSBLE {
			bleStart = true
		}
	} else {
		if runtime.GOOS == "darwin" && m.allowOSBLE {
			bleStop = true
		}
		if m.bleScanCancel != nil {
			cancelScan = m.bleScanCancel
			m.bleScanCancel = nil
			m.view.BLEScanning = false
		}
	}

	if !m.cfg.Enabled {
		m.view.Phase = "off"
		m.view.Status = "键鼠共享已关闭"
	} else if m.view.Phase == "off" || m.view.Phase == "idle" {
		m.view.Phase = "idle"
		m.view.Status = m.idleStatusLocked()
	}
	m.view.LocalIPs = localIPStrings()
	m.notifyLocked()
	m.mu.Unlock()

	if cancelScan != nil {
		cancelScan()
	}
	if bleStop && m.blePeriph != nil {
		m.blePeriph.Stop()
	}
	if bleStart && m.blePeriph != nil {
		if err := m.blePeriph.Start(); err != nil {
			m.mu.Lock()
			m.view.Error = "蓝牙广播启动失败：" + err.Error()
			m.notifyLocked()
			m.mu.Unlock()
		}
	}
}

func (m *Manager) stopNetworkLocked() {
	m.closeSessionLocked()
	m.stopLANLocked()
}

// SetRoute changes the transport preference (Lan / Auto / Bluetooth).
func (m *Manager) SetRoute(r Route) {
	m.mu.Lock()
	m.cfg.Route = r
	_ = SaveConfig(m.dataDir, m.cfg)
	m.view.Config = m.cfg
	m.view.Error = ""
	m.mu.Unlock()
	m.syncTransports()
}

// BLEAdvertising reports whether macOS BLE peripheral advertising is active.
func (m *Manager) BLEAdvertising() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.view.BLEAdvertising
}

// ToggleBLEAdvertising toggles macOS BLE peripheral advertising (used by the tray menu).
func (m *Manager) ToggleBLEAdvertising() (bool, error) {
	if runtime.GOOS != "darwin" {
		return false, errors.New("仅 macOS 支持蓝牙外设广播")
	}
	if m.BLEAdvertising() {
		m.blePeriph.Stop()
		return false, nil
	}
	if err := m.blePeriph.Start(); err != nil {
		return false, err
	}
	return true, nil
}

// SetLayout sets which screen edge the peer sits on and syncs the flipped side to the peer.
func (m *Manager) SetLayout(side Side) {
	m.mu.Lock()
	m.view.Side = side
	if m.view.Peer != nil {
		for i := range m.cfg.Trusted {
			if m.cfg.Trusted[i].ID == m.view.Peer.ID {
				m.cfg.Trusted[i].Side = side
				break
			}
		}
		_ = SaveConfig(m.dataDir, m.cfg)
		m.view.Config = m.cfg
	}
	m.notifyLocked()
	m.mu.Unlock()

	_ = m.sendMsg(&Msg{Kind: MsgLayout, Side: side.Flip()})
}

// SetOptions updates link options and notifies any connected peer.
func (m *Manager) SetOptions(opts Options) {
	m.mu.Lock()
	m.cfg.Options = opts
	m.view.Config = m.cfg
	m.view.LocalMode = opts.Mode
	m.ctrl.UpdateOptions(opts)
	_ = SaveConfig(m.dataDir, m.cfg)
	m.notifyLocked()
	m.mu.Unlock()

	_ = m.sendMsg(&Msg{Kind: MsgSettings, Mode: opts.Mode, Auto: true})
}

// ConnectBLE refreshes macOS BLE advertising (on darwin) or toggles a Windows
// BLE scan/dial for a macOS DaTap v2 peripheral (on windows).
func (m *Manager) ConnectBLE() {
	if runtime.GOOS == "darwin" {
		m.mu.Lock()
		if !m.cfg.Enabled {
			m.cfg.Enabled = true
		}
		if m.cfg.Route == RouteLan {
			m.cfg.Route = RouteAuto
		}
		_ = SaveConfig(m.dataDir, m.cfg)
		m.view.Config = m.cfg
		m.view.Error = ""
		if m.view.Phase == "off" {
			m.view.Phase = "idle"
		}
		m.view.Status = "蓝牙广播已刷新，请在 Windows 端点击「扫描蓝牙设备」"
		m.notifyLocked()
		allow := m.allowOSBLE
		m.mu.Unlock()

		if allow && m.blePeriph != nil {
			m.blePeriph.Stop()
			if err := m.blePeriph.Start(); err != nil {
				m.mu.Lock()
				m.view.Error = "蓝牙广播启动失败：" + err.Error()
				m.notifyLocked()
				m.mu.Unlock()
			}
		}
		m.syncTransports()
		return
	}

	if runtime.GOOS != "windows" {
		m.mu.Lock()
		m.view.Error = "当前系统不支持蓝牙中心端扫描"
		m.notifyLocked()
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	if m.bleScanCancel != nil {
		cancel := m.bleScanCancel
		m.bleScanCancel = nil
		m.view.BLEScanning = false
		if m.view.Phase == "connecting" {
			m.view.Phase = "idle"
			m.view.Status = m.idleStatusLocked()
		}
		m.view.Error = ""
		m.notifyLocked()
		m.mu.Unlock()
		cancel()
		return
	}
	if !m.cfg.Enabled {
		m.cfg.Enabled = true
	}
	if m.cfg.Route == RouteLan {
		m.cfg.Route = RouteAuto
	}
	_ = SaveConfig(m.dataDir, m.cfg)
	m.view.Config = m.cfg
	m.closeSessionLocked()

	dialCtx, cancel := context.WithTimeout(m.rootCtx, 15*time.Second)
	m.bleScanCancel = cancel
	m.view.BLEScanning = true
	m.view.Phase = "connecting"
	m.view.Status = "正在扫描 Mac 蓝牙广播 (15s)…"
	m.view.Error = ""
	m.notifyLocked()
	m.mu.Unlock()

	m.syncTransports()

	go func() {
		defer cancel()
		central := ble.NewCentral()
		conn, err := central.Dial(dialCtx)

		m.mu.Lock()
		m.bleScanCancel = nil
		m.view.BLEScanning = false
		if err != nil {
			if m.view.Phase == "connecting" {
				m.view.Phase = "idle"
				m.view.Status = m.idleStatusLocked()
			}
			if !errors.Is(err, context.Canceled) && dialCtx.Err() != context.Canceled {
				m.view.Error = fmt.Sprintf("蓝牙连接失败：%v", err)
			}
			m.notifyLocked()
			m.mu.Unlock()
			return
		}
		m.notifyLocked()
		m.mu.Unlock()

		m.runSession(conn, true, PrologueBLE)
	}()
}

// ConnectAddr dials a peer at addr ("ip:port") and runs Noise XX + pairing/session setup.
func (m *Manager) ConnectAddr(addr string) {
	go func() {
		m.mu.Lock()
		m.closeSessionLocked()
		m.view.Phase = "connecting"
		m.view.Status = "正在连接 " + addr + "…"
		m.view.Error = ""
		m.notifyLocked()
		m.mu.Unlock()

		conn, err := net.DialTimeout("tcp4", addr, 5*time.Second)
		if err != nil {
			m.mu.Lock()
			m.view.Phase = "idle"
			m.view.Status = "等待连接（局域网 v2）"
			m.view.Error = fmt.Sprintf("连接失败：%v", err)
			m.notifyLocked()
			m.mu.Unlock()
			return
		}
		m.runSession(conn, true, PrologueLAN)
	}()
}

// ConfirmPairing confirms the 6-digit SAS code and optionally adds the peer to Trusted.
func (m *Manager) ConfirmPairing(trust bool) {
	m.mu.Lock()
	if m.view.Phase != "pairing" {
		m.mu.Unlock()
		return
	}
	m.view.Confirmed = true
	if trust && m.view.Peer != nil {
		m.chanMu.Lock()
		var peerKey Key
		if m.ch != nil {
			peerKey = m.ch.Peer
		}
		m.chanMu.Unlock()
		ipStr := ""
		if m.view.Peer.IP.IsValid() {
			ipStr = m.view.Peer.IP.String()
		}
		m.upsertTrustLocked(Trust{
			Public: peerKey,
			ID:     m.view.Peer.ID,
			Name:   m.view.Peer.Name,
			OS:     m.view.Peer.OS,
			Auto:   true,
			Mode:   m.cfg.Options.Mode,
			Side:   m.view.Side,
			IP:     ipStr,
		})
	}
	m.notifyLocked()
	m.mu.Unlock()

	_ = m.sendMsg(&Msg{Kind: MsgConfirm})
}

// Forget removes a trusted peer from link.json.
func (m *Manager) Forget(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.cfg.Trusted[:0]
	for _, t := range m.cfg.Trusted {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	m.cfg.Trusted = kept
	_ = SaveConfig(m.dataDir, m.cfg)
	m.view.Config = m.cfg
	m.notifyLocked()
}

// ToggleControl requests or releases remote keyboard/mouse control.
func (m *Manager) ToggleControl() {
	m.mu.Lock()
	if m.view.Phase != "connected" {
		m.mu.Unlock()
		return
	}
	role := m.view.Role
	side := m.view.Side
	m.epoch++
	ep := m.epoch
	m.mu.Unlock()

	if role == "sending" || role == "receiving" {
		m.ctrl.ReleaseAll()
		_ = m.sendMsg(&Msg{Kind: MsgRelease, Val: ep, Ratio: 32768})
		m.mu.Lock()
		m.view.Role = ""
		m.notifyLocked()
		m.mu.Unlock()
	} else {
		_ = m.sendMsg(&Msg{Kind: MsgRequest, Val: ep, Side: side.Flip(), Ratio: 32768, Edge: false})
	}
}

// Disconnect terminates any active peer session.
func (m *Manager) Disconnect() {
	_ = m.sendMsg(&Msg{Kind: MsgDisconnect})
	m.mu.Lock()
	m.closeSessionLocked()
	if m.cfg.Enabled {
		m.view.Phase = "idle"
		m.view.Status = "等待连接（局域网 v2）"
	} else {
		m.view.Phase = "off"
		m.view.Status = "键鼠共享已关闭"
	}
	m.view.Peer = nil
	m.view.Code = ""
	m.view.Role = ""
	m.notifyLocked()
	m.mu.Unlock()
}

// Shutdown cleanly stops discovery, listener, BLE peripheral/scan, active session,
// and releases any remote keys.
func (m *Manager) Shutdown() {
	m.rootStop()
	m.mu.Lock()
	cancelScan := m.bleScanCancel
	m.bleScanCancel = nil
	m.stopNetworkLocked()
	m.mu.Unlock()

	if cancelScan != nil {
		cancelScan()
	}
	if m.blePeriph != nil {
		m.blePeriph.Stop()
	}
}

// AttachConn runs a Noise XX + pairing/control session over any net.Conn
// (TCP, in-memory net.Pipe, or P5 BLE GATT stream).
func (m *Manager) AttachConn(conn net.Conn, initiator bool, prologue string) {
	go m.runSession(conn, initiator, prologue)
}

func (m *Manager) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go m.runSession(conn, false, PrologueLAN)
	}
}

func (m *Manager) runSession(conn net.Conn, initiator bool, prologue string) {
	ch, err := Handshake(conn, m.priv, initiator, prologue)
	if err != nil {
		_ = conn.Close()
		m.mu.Lock()
		if m.view.Phase == "connecting" {
			m.view.Phase = "idle"
			m.view.Status = "等待连接（局域网 v2）"
			m.view.Error = fmt.Sprintf("握手失败（请确认两端均为 v2 版本）：%v", err)
			m.notifyLocked()
		}
		m.mu.Unlock()
		return
	}

	peerID := DeviceID(ch.Peer)
	var peerIP netip.Addr
	if ta, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		peerIP, _ = netip.AddrFromSlice(ta.IP.To4())
	}

	sessCtx, sessCancel := context.WithCancel(m.rootCtx)
	m.mu.Lock()
	m.closeSessionLocked()
	m.chanMu.Lock()
	m.ch = ch
	m.chanMu.Unlock()
	m.sessStop = sessCancel

	trusted := m.isTrustedLocked(peerID, ch.Peer)
	hello := Msg{
		Kind:    MsgHello,
		Name:    m.cfg.Options.Name,
		Mac:     runtime.GOOS == "darwin",
		Trusted: trusted,
		Auto:    true,
		Mode:    m.cfg.Options.Mode,
	}
	m.mu.Unlock()

	defer func() {
		m.ctrl.ReleaseAll()
		sessCancel()
		_ = ch.Close()
		m.mu.Lock()
		m.chanMu.Lock()
		if m.ch == ch {
			m.ch = nil
		}
		m.chanMu.Unlock()
		if m.view.Phase != "off" {
			m.view.Phase = "idle"
			m.view.Status = "等待连接（局域网 v2）"
			m.view.Peer = nil
			m.view.Code = ""
			m.view.Role = ""
			m.notifyLocked()
		}
		m.mu.Unlock()
	}()

	// Exchange Hello
	if initiator {
		if err := ch.Send(&hello); err != nil {
			return
		}
	}
	remoteHello, err := ch.Recv()
	if err != nil || remoteHello.Kind != MsgHello {
		return
	}
	if !initiator {
		if err := ch.Send(&hello); err != nil {
			return
		}
	}

	osName := "windows"
	if remoteHello.Mac {
		osName = "darwin"
	}
	peer := &Peer{
		ID:         peerID,
		Name:       remoteHello.Name,
		OS:         osName,
		IP:         peerIP,
		Compatible: true,
	}

	bothTrusted := trusted && remoteHello.Trusted
	m.mu.Lock()
	m.view.Peer = peer
	m.view.RemoteMode = remoteHello.Mode
	m.view.Code = ch.Code
	m.view.Error = ""
	if bothTrusted {
		m.view.Phase = "connected"
		m.view.Status = "已连接 " + peer.Name
		m.view.Confirmed = true
		m.view.Ready = true
		m.view.RemoteReady = true
	} else {
		m.view.Phase = "pairing"
		m.view.Status = "请核对 6 位配对码"
		m.view.Confirmed = false
	}
	m.notifyLocked()
	m.mu.Unlock()

	if bothTrusted {
		_ = ch.Send(&Msg{Kind: MsgReady})
	}

	// Start heartbeat loop
	go m.heartbeatLoop(sessCtx, ch)

	remoteConfirmed := bothTrusted
	for {
		if sessCtx.Err() != nil {
			return
		}
		msg, err := ch.Recv()
		if err != nil {
			return
		}
		switch msg.Kind {
		case MsgRequest, MsgAccept, MsgRelease, MsgFrame, MsgLayout, MsgSettings:
			if !m.paired(ch) {
				continue
			}
		}
		switch msg.Kind {
		case MsgConfirm:
			remoteConfirmed = true
			m.mu.Lock()
			if m.view.Confirmed && m.view.Phase == "pairing" {
				m.view.Phase = "connected"
				m.view.Status = "已连接 " + peer.Name
				m.view.Ready = true
				m.view.RemoteReady = true
				m.notifyLocked()
				m.mu.Unlock()
				_ = ch.Send(&Msg{Kind: MsgReady})
			} else {
				m.mu.Unlock()
			}
		case MsgReady:
			m.mu.Lock()
			if !m.view.Confirmed {
				m.mu.Unlock()
				return
			}
			m.view.Phase = "connected"
			m.view.Status = "已连接 " + peer.Name
			m.view.Ready = true
			m.view.RemoteReady = true
			m.notifyLocked()
			m.mu.Unlock()
		case MsgPing:
			_ = ch.Send(&Msg{Kind: MsgPong, Val: msg.Val})
		case MsgPong:
			m.mu.Lock()
			if sent, ok := m.pingSent[msg.Val]; ok {
				delete(m.pingSent, msg.Val)
				m.view.RTTMs = uint64(time.Since(sent).Milliseconds())
				m.notifyLocked()
			}
			m.mu.Unlock()
		case MsgLayout:
			m.mu.Lock()
			m.view.Side = msg.Side
			m.notifyLocked()
			m.mu.Unlock()
		case MsgSettings:
			m.mu.Lock()
			m.view.RemoteMode = msg.Mode
			m.notifyLocked()
			m.mu.Unlock()
		case MsgRequest:
			m.ctrl.BeginReceiving(msg.Side, msg.Ratio)
			m.mu.Lock()
			m.epoch = msg.Val
			m.view.Role = "receiving"
			m.notifyLocked()
			m.mu.Unlock()
			_ = ch.Send(&Msg{Kind: MsgAccept, Val: msg.Val})
		case MsgAccept:
			m.mu.Lock()
			m.view.Role = "sending"
			m.notifyLocked()
			m.mu.Unlock()
		case MsgRelease:
			m.ctrl.ReleaseAll()
			m.mu.Lock()
			m.view.Role = ""
			m.notifyLocked()
			m.mu.Unlock()
		case MsgFrame:
			m.mu.Lock()
			returnSide := m.view.Side
			ep := m.epoch
			m.mu.Unlock()
			if returned, ratio := m.ctrl.ApplyRemote(msg.Input, returnSide); returned {
				_ = ch.Send(&Msg{Kind: MsgRelease, Val: ep, Ratio: ratio})
				m.mu.Lock()
				m.view.Role = ""
				m.notifyLocked()
				m.mu.Unlock()
			}
		case MsgDisconnect:
			return
		}

		// If local confirmed while remote was already confirmed, finalize connected state.
		if remoteConfirmed {
			m.mu.Lock()
			if m.view.Phase == "pairing" && m.view.Confirmed {
				m.view.Phase = "connected"
				m.view.Status = "已连接 " + peer.Name
				m.view.Ready = true
				m.view.RemoteReady = true
				m.notifyLocked()
				m.mu.Unlock()
				_ = ch.Send(&Msg{Kind: MsgReady})
			} else {
				m.mu.Unlock()
			}
		}
	}
}

func (m *Manager) heartbeatLoop(ctx context.Context, ch *Channel) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			seq++
			m.mu.Lock()
			if m.view.Phase != "connected" {
				m.mu.Unlock()
				continue
			}
			m.pingSent[seq] = time.Now()
			m.mu.Unlock()
			if err := ch.Send(&Msg{Kind: MsgPing, Val: seq}); err != nil {
				return
			}
		}
	}
}

func (m *Manager) sendMsg(msg *Msg) error {
	m.chanMu.Lock()
	ch := m.ch
	m.chanMu.Unlock()
	if ch == nil {
		return nil
	}
	return ch.Send(msg)
}

func (m *Manager) closeSessionLocked() {
	if m.sessStop != nil {
		m.sessStop()
		m.sessStop = nil
	}
	m.chanMu.Lock()
	if m.ch != nil {
		_ = m.ch.Close()
		m.ch = nil
	}
	m.chanMu.Unlock()
	m.ctrl.ReleaseAll()
}

// paired reports whether ch is the current session and the local user has
// confirmed pairing (or both sides already trust each other).
func (m *Manager) paired(ch *Channel) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chanMu.Lock()
	defer m.chanMu.Unlock()
	return m.ch == ch && m.view.Phase == "connected" && m.view.Confirmed
}

func (m *Manager) isTrustedLocked(id string, pub Key) bool {
	for _, t := range m.cfg.Trusted {
		if t.ID == id && t.Public == pub && !t.Paused {
			return true
		}
	}
	return false
}

func (m *Manager) upsertTrustLocked(t Trust) {
	for i := range m.cfg.Trusted {
		if m.cfg.Trusted[i].ID == t.ID {
			m.cfg.Trusted[i] = t
			_ = SaveConfig(m.dataDir, m.cfg)
			m.view.Config = m.cfg
			return
		}
	}
	m.cfg.Trusted = append(m.cfg.Trusted, t)
	_ = SaveConfig(m.dataDir, m.cfg)
	m.view.Config = m.cfg
}

func (m *Manager) notifyLocked() {
	snap := m.view
	for _, fn := range m.listeners {
		if fn != nil {
			fn(snap)
		}
	}
}

func localIPStrings() []string {
	lan := LocalInterfaces()
	out := make([]string, 0, len(lan))
	for _, l := range lan {
		out = append(out, l.Addr.String())
	}
	return out
}
