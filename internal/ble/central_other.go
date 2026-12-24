//go:build !windows

package ble

import (
	"context"
	"errors"
)

// Central is only implemented on Windows (macOS acts as the BLE Peripheral).
type Central struct{}

func NewCentral() *Central { return &Central{} }

func (c *Central) Dial(ctx context.Context) (*StreamConn, error) {
	return nil, errors.New("BLE central dial is only supported on Windows")
}
