package ble

// v2 BLE GATT service and characteristic UUIDs (per migration plan §5).
const (
	ServiceUUID = "d47a1000-6258-483d-9e1c-809e9fc00113"
	InfoUUID    = "d47a1001-6258-483d-9e1c-809e9fc00113"
	TxUUID      = "d47a1002-6258-483d-9e1c-809e9fc00113"
	RxUUID      = "d47a1003-6258-483d-9e1c-809e9fc00113"
)

// PeripheralState describes the lifecycle of the macOS BLE peripheral.
type PeripheralState int32

const (
	StateStopped PeripheralState = iota
	StateStarting
	StatePoweredOff
	StateUnauthorized
	StateAddingService
	StateAdvertising
	StateError
)

func (s PeripheralState) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateStarting:
		return "starting"
	case StatePoweredOff:
		return "powered_off"
	case StateUnauthorized:
		return "unauthorized"
	case StateAddingService:
		return "adding_service"
	case StateAdvertising:
		return "advertising"
	case StateError:
		return "error"
	default:
		return "unknown"
	}
}
