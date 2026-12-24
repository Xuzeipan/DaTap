package link

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

const mdnsService = "_datap._tcp"

// LANInterface holds a private/link-local IPv4 address and its subnet prefix.
type LANInterface struct {
	Addr   netip.Addr
	Prefix netip.Prefix
}

// LocalInterfaces returns all local private or link-local IPv4 addresses.
func LocalInterfaces() []LANInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []LANInterface
	seen := make(map[netip.Addr]struct{})
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil {
				continue
			}
			addr, ok := netip.AddrFromSlice(v4)
			if !ok || (!addr.IsPrivate() && !addr.IsLinkLocalUnicast()) {
				continue
			}
			if _, dup := seen[addr]; dup {
				continue
			}
			seen[addr] = struct{}{}
			ones, _ := ipNet.Mask.Size()
			out = append(out, LANInterface{
				Addr:   addr,
				Prefix: netip.PrefixFrom(addr, ones).Masked(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Addr.Less(out[j].Addr) })
	return out
}

// AllowsPeerIP reports whether ip is a private/link-local IPv4 on one of our
// local subnets and is not one of our own local addresses.
func AllowsPeerIP(lan []LANInterface, ip netip.Addr) bool {
	if !ip.Is4() || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
		return false
	}
	for _, l := range lan {
		if l.Addr == ip {
			return false
		}
	}
	for _, l := range lan {
		if l.Prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// ParseUDPAd parses a LAN UDP discovery announcement ("DATAP2|id|os|name" or legacy "DATAP1|...").
func ParseUDPAd(raw []byte) (id, osName, name string, compatible bool, ok bool) {
	parts := strings.SplitN(string(raw), "|", 4)
	if len(parts) != 4 {
		return "", "", "", false, false
	}
	switch parts[0] {
	case "DATAP2":
		compatible = true
	case "DATAP1":
		compatible = false
	default:
		return "", "", "", false, false
	}
	if len(parts[1]) != 32 || !ValidDeviceName(parts[3]) {
		return "", "", "", false, false
	}
	return parts[1], parts[2], parts[3], compatible, true
}

// Discovery announces this device via mDNS (_datap._tcp, v=2) + UDP 47321
// broadcast and maintains a live list of nearby peers.
type Discovery struct {
	localID string
	name    string
	onPeers func([]Peer)

	mu     sync.Mutex
	seen   map[string]seenPeer
	server *zeroconf.Server
	udp    *net.UDPConn
	cancel context.CancelFunc
}

type seenPeer struct {
	peer Peer
	at   time.Time
}

// StartDiscovery starts mDNS + UDP LAN discovery until ctx is cancelled or Close is called.
func StartDiscovery(ctx context.Context, localID, name string, onPeers func([]Peer)) *Discovery {
	dCtx, cancel := context.WithCancel(ctx)
	d := &Discovery{
		localID: localID,
		name:    name,
		onPeers: onPeers,
		seen:    make(map[string]seenPeer),
		cancel:  cancel,
	}

	txt := []string{
		"v=2",
		"name=" + name,
		"os=" + runtime.GOOS,
		"app=1.0.0",
		"id=" + localID,
	}
	if srv, err := zeroconf.Register(localID, mdnsService, "local.", Port, txt, nil); err == nil {
		d.server = srv
	}

	if conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: Port}); err == nil {
		d.udp = conn
		go d.udpRecvLoop(dCtx)
		go d.udpBroadcastLoop(dCtx)
	}

	go d.mdnsBrowseLoop(dCtx)
	go d.pruneLoop(dCtx)
	return d
}

// Close shuts down mDNS registration, browsing, and the UDP socket.
func (d *Discovery) Close() {
	if d == nil {
		return
	}
	if d.cancel != nil {
		d.cancel()
	}
	if d.server != nil {
		d.server.Shutdown()
	}
	if d.udp != nil {
		_ = d.udp.Close()
	}
}

func (d *Discovery) recordPeer(p Peer) {
	if p.ID == "" || p.ID == d.localID {
		return
	}
	d.mu.Lock()
	if len(d.seen) < 64 || d.seen[p.ID].peer.ID != "" {
		d.seen[p.ID] = seenPeer{peer: p, at: time.Now()}
	}
	list := d.snapshotLocked()
	d.mu.Unlock()
	if d.onPeers != nil {
		d.onPeers(list)
	}
}

func (d *Discovery) snapshotLocked() []Peer {
	out := make([]Peer, 0, len(d.seen))
	for _, sp := range d.seen {
		out = append(out, sp.peer)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (d *Discovery) mdnsBrowseLoop(ctx context.Context) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return
	}
	entries := make(chan *zeroconf.ServiceEntry, 16)
	go func() {
		for e := range entries {
			if e == nil || len(e.AddrIPv4) == 0 {
				continue
			}
			kv := make(map[string]string, len(e.Text))
			for _, t := range e.Text {
				if k, v, ok := strings.Cut(t, "="); ok {
					kv[k] = v
				}
			}
			id := kv["id"]
			name := kv["name"]
			if id == "" || id == d.localID || !ValidDeviceName(name) {
				continue
			}
			ip, ok := netip.AddrFromSlice(e.AddrIPv4[0].To4())
			if !ok {
				continue
			}
			lan := LocalInterfaces()
			if !AllowsPeerIP(lan, ip) {
				continue
			}
			d.recordPeer(Peer{
				ID:         id,
				Name:       name,
				OS:         kv["os"],
				IP:         ip,
				Compatible: kv["v"] == "2" && e.Port == Port,
			})
		}
	}()
	_ = resolver.Browse(ctx, mdnsService, "local.", entries)
}

func (d *Discovery) udpRecvLoop(ctx context.Context) {
	buf := make([]byte, 512)
	for {
		if ctx.Err() != nil {
			return
		}
		_ = d.udp.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, src, err := d.udp.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		ip, ok := netip.AddrFromSlice(src.IP.To4())
		if !ok {
			continue
		}
		lan := LocalInterfaces()
		if !AllowsPeerIP(lan, ip) {
			continue
		}
		id, osName, name, compat, ok := ParseUDPAd(buf[:n])
		if !ok || id == d.localID {
			continue
		}
		d.recordPeer(Peer{
			ID:         id,
			Name:       name,
			OS:         osName,
			IP:         ip,
			Compatible: compat,
		})
	}
}

func (d *Discovery) udpBroadcastLoop(ctx context.Context) {
	packet := []byte(fmt.Sprintf("DATAP2|%s|%s|%s", d.localID, runtime.GOOS, d.name))
	send := func() {
		_, _ = d.udp.WriteToUDP(packet, &net.UDPAddr{IP: net.IPv4bcast, Port: Port})
	}
	send()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			send()
		}
	}
}

func (d *Discovery) pruneLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			d.mu.Lock()
			changed := false
			for id, sp := range d.seen {
				if now.Sub(sp.at) > 20*time.Second {
					delete(d.seen, id)
					changed = true
				}
			}
			var list []Peer
			if changed {
				list = d.snapshotLocked()
			}
			d.mu.Unlock()
			if changed && d.onPeers != nil {
				d.onPeers(list)
			}
		}
	}
}
