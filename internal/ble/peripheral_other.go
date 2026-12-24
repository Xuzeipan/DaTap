//go:build !darwin

package ble

import "errors"

// Peripheral is a stub on non-macOS platforms (Windows acts as BLE Central in P5).
type Peripheral struct{}

func NewPeripheral(onChange func(PeripheralState, string)) *Peripheral {
	return &Peripheral{}
}

func (p *Peripheral) OnConnect(fn func(*StreamConn)) {}

func (p *Peripheral) State() (PeripheralState, string) {
	return StateStopped, ""
}

func (p *Peripheral) Start() error {
	return errors.New("BLE peripheral advertising is only supported on macOS")
}

func (p *Peripheral) Stop() {}
