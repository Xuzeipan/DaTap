//go:build windows

package ble

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"tinygo.org/x/bluetooth"
)

// centralScanMu serializes all WinRT DefaultAdapter.Scan lifecycles across the
// process because tinygo.org/x/bluetooth's DefaultAdapter is a global singleton
// that returns "bluetooth: a scan is already in progress" if another scan is
// still active or stopping.
var centralScanMu sync.Mutex

// Central scans for and connects to a macOS DaTap v2 BLE peripheral on Windows.
type Central struct {
	adapter *bluetooth.Adapter
}

// NewCentral creates a Windows BLE GATT central controller.
func NewCentral() *Central {
	return &Central{adapter: bluetooth.DefaultAdapter}
}

// Dial scans for a DaTap v2 peripheral advertising ServiceUUID, connects,
// verifies InfoUUID ("DaTap/2"), subscribes to TxUUID notifications, and
// returns a bidirectional *StreamConn.
func (c *Central) Dial(ctx context.Context) (*StreamConn, error) {
	svcUUID, err := bluetooth.ParseUUID(ServiceUUID)
	if err != nil {
		return nil, err
	}
	infoUUID, _ := bluetooth.ParseUUID(InfoUUID)
	txUUID, _ := bluetooth.ParseUUID(TxUUID)
	rxUUID, _ := bluetooth.ParseUUID(RxUUID)

	target, err := c.scanForService(ctx, svcUUID)
	if err != nil {
		return nil, err
	}

	dev, err := c.adapter.Connect(target.Address, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, fmt.Errorf("BLE connect failed: %w", err)
	}

	svcs, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil || len(svcs) == 0 {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("discover DaTap GATT service: %w", err)
	}

	chars, err := svcs[0].DiscoverCharacteristics(nil)
	if err != nil {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("discover characteristics: %w", err)
	}

	var infoChar, txChar, rxChar bluetooth.DeviceCharacteristic
	var hasInfo, hasTx, hasRx bool
	for _, ch := range chars {
		switch ch.UUID() {
		case infoUUID:
			infoChar, hasInfo = ch, true
		case txUUID:
			txChar, hasTx = ch, true
		case rxUUID:
			rxChar, hasRx = ch, true
		}
	}
	if !hasTx || !hasRx {
		_ = dev.Disconnect()
		return nil, errors.New("missing TX or RX GATT characteristic")
	}

	if hasInfo {
		buf := make([]byte, 32)
		if n, err := infoChar.Read(buf); err == nil && n > 0 && string(buf[:n]) != "DaTap/2" {
			_ = dev.Disconnect()
			return nil, errors.New("蓝牙协议版本不兼容（需两端均为 DaTap v2）")
		}
	}

	mtu := 185
	if m, err := txChar.GetMTU(); err == nil && m >= 23 {
		mtu = int(m) - 3
	}

	conn := NewStreamConn(
		target.Address.String(),
		mtu,
		func(pkt []byte) error {
			// Match 0.3.0: use WriteWithResponse for the first 5 frames
			// (Noise XX handshake + Commit/Reveal + Hello) for reliability,
			// then WriteWithoutResponse for low-latency input frames.
			if len(pkt) > 0 && pkt[0] < 5 {
				if _, err := rxChar.Write(pkt); err == nil {
					return nil
				}
			}
			_, err := rxChar.WriteWithoutResponse(pkt)
			return err
		},
		func() {
			_ = dev.Disconnect()
		},
	)

	if err := txChar.EnableNotifications(func(buf []byte) {
		cp := make([]byte, len(buf))
		copy(cp, buf)
		_ = conn.PushIncomingChunk(cp)
	}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("enable TX notifications: %w", err)
	}

	return conn, nil
}

func (c *Central) scanForService(ctx context.Context, svcUUID bluetooth.UUID) (bluetooth.ScanResult, error) {
	centralScanMu.Lock()
	defer centralScanMu.Unlock()

	if err := c.adapter.Enable(); err != nil {
		return bluetooth.ScanResult{}, fmt.Errorf("enable Bluetooth adapter: %w", err)
	}

	// Defensively clear any leftover watcher before starting a fresh scan.
	_ = c.adapter.StopScan()

	foundCh := make(chan bluetooth.ScanResult, 1)
	scanDone := make(chan error, 1)
	go func() {
		scanDone <- c.adapter.Scan(func(adapter *bluetooth.Adapter, res bluetooth.ScanResult) {
			if res.HasServiceUUID(svcUUID) {
				select {
				case foundCh <- res:
					_ = adapter.StopScan()
				default:
				}
			}
		})
	}()

	select {
	case <-ctx.Done():
		_ = c.adapter.StopScan()
		<-scanDone
		if errors.Is(ctx.Err(), context.Canceled) {
			return bluetooth.ScanResult{}, ctx.Err()
		}
		return bluetooth.ScanResult{}, errors.New("未发现正在广播的 Mac 蓝牙设备（请确认 Mac 已开启键鼠共享并允许蓝牙）")
	case err := <-scanDone:
		if err != nil {
			return bluetooth.ScanResult{}, fmt.Errorf("BLE scan failed: %w", err)
		}
		select {
		case target := <-foundCh:
			return target, nil
		default:
			return bluetooth.ScanResult{}, errors.New("未发现 DaTap v2 蓝牙设备")
		}
	case target := <-foundCh:
		_ = c.adapter.StopScan()
		<-scanDone
		return target, nil
	}
}
