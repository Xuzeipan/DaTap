//go:build darwin

package ble

import "testing"

func TestCoreBluetoothInitAndDelegateRegistration(t *testing.T) {
	if err := initCoreBluetooth(); err != nil {
		t.Fatalf("initCoreBluetooth: %v", err)
	}
	if clsDelegate == 0 {
		t.Fatal("expected registered DaTapPeripheralDelegate class")
	}
	if advKeyServiceUUIDs == 0 || advKeyLocalName == 0 {
		t.Fatal("expected CoreBluetooth advertisement key constants to be non-nil")
	}
	u := cbUUID(ServiceUUID)
	if u == 0 {
		t.Fatal("expected valid CBUUID for ServiceUUID")
	}
}
