//go:build windows

package ble

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"tinygo.org/x/bluetooth"
)

// Central scans for and connects to a macOS DaTap v2 BLE peripheral on Windows.
type Central struct {
	mu      sync.Mutex
	adapter *bluetooth.Adapter
}

// NewCentral creates a Windows BLE GATT central controller.
func NewCentral() *Central {
	return &Central{adapter: bluetooth.DefaultAdapter}
}

// Dial scans for a DaTap v2 peripheral advertising ServiceUUID, connects,
// subscribes to TxUUID notifications, and returns a bidirectional *StreamConn.
func (c *Central) Dial(ctx context.Context) (*StreamConn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.adapter.Enable(); err != nil {
		return nil, fmt.Errorf("enable Bluetooth adapter: %w", err)
	}

	svcUUID, err := bluetooth.ParseUUID(ServiceUUID)
	if err != nil {
		return nil, err
	}
	txUUID, _ := bluetooth.ParseUUID(TxUUID)
	rxUUID, _ := bluetooth.ParseUUID(RxUUID)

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

	var target bluetooth.ScanResult
	select {
	case <-ctx.Done():
		_ = c.adapter.StopScan()
		return nil, ctx.Err()
	case err := <-scanDone:
		if err != nil {
			return nil, fmt.Errorf("BLE scan failed: %w", err)
		}
		select {
		case target = <-foundCh:
		default:
			return nil, errors.New("未发现 DaTap v2 蓝牙设备")
		}
	case target = <-foundCh:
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

	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{txUUID, rxUUID})
	if err != nil {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("discover characteristics: %w", err)
	}

	var txChar, rxChar bluetooth.DeviceCharacteristic
	var hasTx, hasRx bool
	for _, ch := range chars {
		switch ch.UUID() {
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

	mtu := 185
	if m, err := txChar.GetMTU(); err == nil && m >= 23 {
		mtu = int(m) - 3
	}

	conn := NewStreamConn(
		target.Address.String(),
		mtu,
		func(pkt []byte) error {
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
