//go:build darwin

package ble

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	cbManagerStateUnauthorized = 3
	cbManagerStatePoweredOff   = 4
	cbManagerStatePoweredOn    = 5

	cbCharacteristicPropertyRead                 = 0x02
	cbCharacteristicPropertyWriteWithoutResponse = 0x04
	cbCharacteristicPropertyWrite                = 0x08
	cbCharacteristicPropertyNotify               = 0x10

	cbAttributePermissionsReadable  = 0x01
	cbAttributePermissionsWriteable = 0x02
)

var (
	bleInitOnce sync.Once
	bleInitErr  error

	clsNSObject                objc.Class
	clsNSString                objc.Class
	clsNSData                  objc.Class
	clsNSArray                 objc.Class
	clsNSDictionary            objc.Class
	clsCBUUID                  objc.Class
	clsCBMutableService        objc.Class
	clsCBMutableCharacteristic objc.Class
	clsCBPeripheralManager     objc.Class
	clsDelegate                objc.Class

	advKeyServiceUUIDs objc.ID
	advKeyLocalName    objc.ID

	selAlloc                 objc.SEL
	selInit                  objc.SEL
	selRelease               objc.SEL
	selStringWithUTF8        objc.SEL
	selUTF8String            objc.SEL
	selLocalizedDesc         objc.SEL
	selDataWithBytesLen      objc.SEL
	selArrayWithObjectsCount objc.SEL
	selDictWithObjForKey     objc.SEL
	selUUIDWithString        objc.SEL
	selInitWithTypePrimary   objc.SEL
	selInitChar              objc.SEL
	selSetCharacteristics    objc.SEL
	selInitWithDelegateQueue objc.SEL
	selState                 objc.SEL
	selAddService            objc.SEL
	selRemoveAllServices     objc.SEL
	selStartAdvertising      objc.SEL
	selStopAdvertising       objc.SEL
	selSetDelegate               objc.SEL
	selCount                     objc.SEL
	selObjectAtIndex             objc.SEL
	selValue                     objc.SEL
	selBytes                     objc.SEL
	selLength                    objc.SEL
	selMaxUpdateValueLength      objc.SEL
	selUpdateValueForChar        objc.SEL
	selRespondToRequest          objc.SEL

	dispatchQueueCreate func(label string, attr uintptr) uintptr

	activePeripheral atomic.Pointer[Peripheral]
)

func initCoreBluetooth() error {
	bleInitOnce.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			bleInitErr = fmt.Errorf("dlopen Foundation: %w", err)
			return
		}
		cb, err := purego.Dlopen("/System/Library/Frameworks/CoreBluetooth.framework/CoreBluetooth", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			bleInitErr = fmt.Errorf("dlopen CoreBluetooth: %w", err)
			return
		}
		libSys, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			bleInitErr = fmt.Errorf("dlopen libSystem: %w", err)
			return
		}
		purego.RegisterLibFunc(&dispatchQueueCreate, libSys, "dispatch_queue_create")

		symUUIDs, err := purego.Dlsym(cb, "CBAdvertisementDataServiceUUIDsKey")
		if err != nil {
			bleInitErr = fmt.Errorf("dlsym CBAdvertisementDataServiceUUIDsKey: %w", err)
			return
		}
		advKeyServiceUUIDs = *(*objc.ID)(unsafe.Pointer(symUUIDs))

		symName, err := purego.Dlsym(cb, "CBAdvertisementDataLocalNameKey")
		if err != nil {
			bleInitErr = fmt.Errorf("dlsym CBAdvertisementDataLocalNameKey: %w", err)
			return
		}
		advKeyLocalName = *(*objc.ID)(unsafe.Pointer(symName))

		clsNSObject = objc.GetClass("NSObject")
		clsNSString = objc.GetClass("NSString")
		clsNSData = objc.GetClass("NSData")
		clsNSArray = objc.GetClass("NSArray")
		clsNSDictionary = objc.GetClass("NSDictionary")
		clsCBUUID = objc.GetClass("CBUUID")
		clsCBMutableService = objc.GetClass("CBMutableService")
		clsCBMutableCharacteristic = objc.GetClass("CBMutableCharacteristic")
		clsCBPeripheralManager = objc.GetClass("CBPeripheralManager")

		selAlloc = objc.RegisterName("alloc")
		selInit = objc.RegisterName("init")
		selRelease = objc.RegisterName("release")
		selStringWithUTF8 = objc.RegisterName("stringWithUTF8String:")
		selUTF8String = objc.RegisterName("UTF8String")
		selLocalizedDesc = objc.RegisterName("localizedDescription")
		selDataWithBytesLen = objc.RegisterName("dataWithBytes:length:")
		selArrayWithObjectsCount = objc.RegisterName("arrayWithObjects:count:")
		selDictWithObjForKey = objc.RegisterName("dictionaryWithObjects:forKeys:count:")
		selUUIDWithString = objc.RegisterName("UUIDWithString:")
		selInitWithTypePrimary = objc.RegisterName("initWithType:primary:")
		selInitChar = objc.RegisterName("initWithType:properties:value:permissions:")
		selSetCharacteristics = objc.RegisterName("setCharacteristics:")
		selInitWithDelegateQueue = objc.RegisterName("initWithDelegate:queue:")
		selState = objc.RegisterName("state")
		selAddService = objc.RegisterName("addService:")
		selRemoveAllServices = objc.RegisterName("removeAllServices")
		selStartAdvertising = objc.RegisterName("startAdvertising:")
		selStopAdvertising = objc.RegisterName("stopAdvertising")
		selSetDelegate = objc.RegisterName("setDelegate:")
		selCount = objc.RegisterName("count")
		selObjectAtIndex = objc.RegisterName("objectAtIndex:")
		selValue = objc.RegisterName("value")
		selBytes = objc.RegisterName("bytes")
		selLength = objc.RegisterName("length")
		selMaxUpdateValueLength = objc.RegisterName("maximumUpdateValueLength")
		selUpdateValueForChar = objc.RegisterName("updateValue:forCharacteristic:onSubscribedCentrals:")
		selRespondToRequest = objc.RegisterName("respondToRequest:withResult:")

		cls, err := objc.RegisterClass(
			"DaTapPeripheralDelegate",
			clsNSObject,
			nil,
			nil,
			[]objc.MethodDef{
				{
					Cmd: objc.RegisterName("peripheralManagerDidUpdateState:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID) {
						onDidUpdateState(mgr)
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManager:didAddService:error:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID, svc objc.ID, nsErr objc.ID) {
						onDidAddService(mgr, nsErr)
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManagerDidStartAdvertising:error:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID, nsErr objc.ID) {
						onDidStartAdvertising(nsErr)
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManager:central:didSubscribeToCharacteristic:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID, central objc.ID, ch objc.ID) {
						onDidSubscribe(mgr, central, ch)
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManager:central:didUnsubscribeFromCharacteristic:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID, central objc.ID, ch objc.ID) {
						onDidUnsubscribe(central)
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManagerIsReadyToUpdateSubscribers:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID) {
						onReadyToUpdate()
					},
				},
				{
					Cmd: objc.RegisterName("peripheralManager:didReceiveWriteRequests:"),
					Fn: func(self objc.ID, _cmd objc.SEL, mgr objc.ID, reqs objc.ID) {
						onDidReceiveWrites(mgr, reqs)
					},
				},
			},
		)
		if err != nil {
			bleInitErr = fmt.Errorf("register DaTapPeripheralDelegate: %w", err)
			return
		}
		clsDelegate = cls
	})
	return bleInitErr
}

func nsString(s string) objc.ID {
	return objc.Send[objc.ID](objc.ID(clsNSString), selStringWithUTF8, s)
}

func nsData(b []byte) objc.ID {
	if len(b) == 0 {
		return 0
	}
	return objc.Send[objc.ID](objc.ID(clsNSData), selDataWithBytesLen, unsafe.Pointer(&b[0]), uintptr(len(b)))
}

func nsArray(items ...objc.ID) objc.ID {
	if len(items) == 0 {
		return objc.Send[objc.ID](objc.ID(clsNSArray), selArrayWithObjectsCount, uintptr(0), uintptr(0))
	}
	return objc.Send[objc.ID](objc.ID(clsNSArray), selArrayWithObjectsCount, unsafe.Pointer(&items[0]), uintptr(len(items)))
}

func nsDict(keys, vals []objc.ID) objc.ID {
	return objc.Send[objc.ID](objc.ID(clsNSDictionary), selDictWithObjForKey, unsafe.Pointer(&vals[0]), unsafe.Pointer(&keys[0]), uintptr(len(keys)))
}

func cbUUID(s string) objc.ID {
	return objc.Send[objc.ID](objc.ID(clsCBUUID), selUUIDWithString, nsString(s))
}

func nsErrorString(nsErr objc.ID) string {
	if nsErr == 0 {
		return ""
	}
	desc := objc.Send[objc.ID](nsErr, selLocalizedDesc)
	if desc == 0 {
		return "unknown CoreBluetooth error"
	}
	cstr := objc.Send[string](desc, selUTF8String)
	return cstr
}

func onDidUpdateState(mgr objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	st := objc.Send[int64](mgr, selState)
	switch st {
	case cbManagerStatePoweredOn:
		p.setState(StateAddingService, "")
		svc := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsCBMutableService), selAlloc), selInitWithTypePrimary, cbUUID(ServiceUUID), true)

		infoVal := nsData([]byte("DaTap/2"))
		infoChar := objc.Send[objc.ID](
			objc.Send[objc.ID](objc.ID(clsCBMutableCharacteristic), selAlloc),
			selInitChar,
			cbUUID(InfoUUID),
			uintptr(cbCharacteristicPropertyRead),
			infoVal,
			uintptr(cbAttributePermissionsReadable),
		)
		txChar := objc.Send[objc.ID](
			objc.Send[objc.ID](objc.ID(clsCBMutableCharacteristic), selAlloc),
			selInitChar,
			cbUUID(TxUUID),
			uintptr(cbCharacteristicPropertyNotify),
			objc.ID(0),
			uintptr(0),
		)
		rxChar := objc.Send[objc.ID](
			objc.Send[objc.ID](objc.ID(clsCBMutableCharacteristic), selAlloc),
			selInitChar,
			cbUUID(RxUUID),
			uintptr(cbCharacteristicPropertyWrite|cbCharacteristicPropertyWriteWithoutResponse),
			objc.ID(0),
			uintptr(cbAttributePermissionsWriteable),
		)

		chars := nsArray(infoChar, txChar, rxChar)
		p.mu.Lock()
		p.txChar = txChar
		p.mu.Unlock()
		objc.Send[uintptr](svc, selSetCharacteristics, chars)
		objc.Send[uintptr](mgr, selAddService, svc)
	case cbManagerStateUnauthorized:
		p.setState(StateUnauthorized, "Bluetooth permission unauthorized")
	case cbManagerStatePoweredOff:
		p.setState(StatePoweredOff, "Bluetooth powered off")
	default:
		p.setState(StateStarting, "")
	}
}

func startAdvertising(mgr objc.ID) {
	adv := nsDict(
		[]objc.ID{advKeyServiceUUIDs, advKeyLocalName},
		[]objc.ID{nsArray(cbUUID(ServiceUUID)), nsString("DaTap")},
	)
	objc.Send[uintptr](mgr, selStartAdvertising, adv)
}

func onDidAddService(mgr objc.ID, nsErr objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	if nsErr != 0 {
		p.setState(StateError, "didAddService: "+nsErrorString(nsErr))
		return
	}
	startAdvertising(mgr)
}

func onDidStartAdvertising(nsErr objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	if nsErr != 0 {
		p.setState(StateError, "didStartAdvertising: "+nsErrorString(nsErr))
		return
	}
	p.setState(StateAdvertising, "")
}

func onDidSubscribe(mgr, central, ch objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.stream != nil || p.txChar == 0 || ch != p.txChar {
		p.mu.Unlock()
		return
	}
	mtu := int(objc.Send[uintptr](central, selMaxUpdateValueLength))
	if mtu < 20 {
		mtu = 20
	}
	if mtu > 512 {
		mtu = 512
	}
	p.peer = central
	readyCh := make(chan struct{}, 1)
	p.readyCh = readyCh
	txChar := p.txChar
	onConn := p.onConnect
	stopCh := p.stopCh
	var stream *StreamConn
	stream = NewStreamConn(
		"ble-central",
		mtu,
		func(pkt []byte) error {
			data := nsData(pkt)
			centrals := nsArray(central)
			for i := 0; i < 40; i++ {
				if objc.Send[bool](mgr, selUpdateValueForChar, data, txChar, centrals) {
					return nil
				}
				select {
				case <-readyCh:
				case <-time.After(80 * time.Millisecond):
				case <-stopCh:
					return errors.New("peripheral stopped")
				}
			}
			return errors.New("BLE notify backpressure timeout")
		},
		func() {
			p.mu.Lock()
			if p.stream == stream {
				p.stream = nil
				p.peer = 0
			}
			curMgr := p.manager
			p.mu.Unlock()
			if curMgr != 0 && objc.Send[int64](curMgr, selState) == cbManagerStatePoweredOn {
				startAdvertising(curMgr)
			}
		},
	)
	p.stream = stream
	p.mu.Unlock()

	objc.Send[uintptr](mgr, selStopAdvertising)
	if onConn != nil {
		onConn(stream)
	}
}

func onDidUnsubscribe(central objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	p.mu.Lock()
	s := p.stream
	p.stream = nil
	p.peer = 0
	p.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func onReadyToUpdate() {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	p.mu.Lock()
	ch := p.readyCh
	p.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func onDidReceiveWrites(mgr, reqs objc.ID) {
	p := activePeripheral.Load()
	if p == nil {
		return
	}
	count := objc.Send[uintptr](reqs, selCount)
	if count == 0 {
		return
	}
	first := objc.Send[objc.ID](reqs, selObjectAtIndex, uintptr(0))
	p.mu.Lock()
	s := p.stream
	p.mu.Unlock()
	if s == nil {
		objc.Send[uintptr](mgr, selRespondToRequest, first, uintptr(3)) // CBATTErrorWriteNotPermitted
		return
	}
	for i := uintptr(0); i < count; i++ {
		req := objc.Send[objc.ID](reqs, selObjectAtIndex, i)
		val := objc.Send[objc.ID](req, selValue)
		if val == 0 {
			continue
		}
		n := objc.Send[uintptr](val, selLength)
		if n == 0 || n > 512 {
			continue
		}
		ptr := objc.Send[uintptr](val, selBytes)
		cp := make([]byte, n)
		copy(cp, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), n))
		_ = s.PushIncomingChunk(cp)
	}
	objc.Send[uintptr](mgr, selRespondToRequest, first, uintptr(0)) // CBATTErrorSuccess
}

// Peripheral manages a macOS CBPeripheralManager advertising DaTap v2 GATT service.
type Peripheral struct {
	mu        sync.Mutex
	state     atomic.Int32
	lastErr   string
	delegate  objc.ID
	manager   objc.ID
	txChar    objc.ID
	peer      objc.ID
	queue     uintptr
	stream    *StreamConn
	readyCh   chan struct{}
	stopCh    chan struct{}
	onChange  func(PeripheralState, string)
	onConnect func(*StreamConn)
}

// NewPeripheral creates a new macOS BLE peripheral controller.
func NewPeripheral(onChange func(PeripheralState, string)) *Peripheral {
	return &Peripheral{onChange: onChange, stopCh: make(chan struct{})}
}

// OnConnect registers a callback invoked when a Windows Central subscribes to TxUUID.
func (p *Peripheral) OnConnect(fn func(*StreamConn)) {
	p.mu.Lock()
	p.onConnect = fn
	p.mu.Unlock()
}

func (p *Peripheral) setState(st PeripheralState, errMsg string) {
	p.mu.Lock()
	p.state.Store(int32(st))
	p.lastErr = errMsg
	cb := p.onChange
	p.mu.Unlock()
	if cb != nil {
		cb(st, errMsg)
	}
}

// State returns the current peripheral state and last error message if any.
func (p *Peripheral) State() (PeripheralState, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PeripheralState(p.state.Load()), p.lastErr
}

// Start initializes CBPeripheralManager and begins advertising once Bluetooth is powered on.
func (p *Peripheral) Start() error {
	if err := initCoreBluetooth(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.manager != 0 {
		mgr := p.manager
		idle := p.stream == nil
		p.mu.Unlock()
		if idle && objc.Send[int64](mgr, selState) == cbManagerStatePoweredOn {
			startAdvertising(mgr)
		}
		return nil
	}
	if !activePeripheral.CompareAndSwap(nil, p) {
		p.mu.Unlock()
		return errors.New("another BLE peripheral is already active")
	}

	p.stopCh = make(chan struct{})
	p.state.Store(int32(StateStarting))
	p.lastErr = ""
	p.queue = dispatchQueueCreate("app.datap.gatt.v2", 0)
	p.delegate = objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsDelegate), selAlloc), selInit)
	p.manager = objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsCBPeripheralManager), selAlloc),
		selInitWithDelegateQueue,
		p.delegate,
		p.queue,
	)
	p.mu.Unlock()
	return nil
}

// Stop stops advertising and releases the CBPeripheralManager.
func (p *Peripheral) Stop() {
	p.mu.Lock()
	mgr := p.manager
	del := p.delegate
	s := p.stream
	stopCh := p.stopCh
	p.manager = 0
	p.delegate = 0
	p.txChar = 0
	p.peer = 0
	p.stream = nil
	p.stopCh = nil
	p.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if s != nil {
		_ = s.Close()
	}
	if mgr != 0 {
		objc.Send[uintptr](mgr, selSetDelegate, objc.ID(0))
		if objc.Send[int64](mgr, selState) == cbManagerStatePoweredOn {
			objc.Send[uintptr](mgr, selStopAdvertising)
			objc.Send[uintptr](mgr, selRemoveAllServices)
		}
		objc.Send[uintptr](mgr, selRelease)
	}
	if del != 0 {
		objc.Send[uintptr](del, selRelease)
	}
	activePeripheral.CompareAndSwap(p, nil)
	p.setState(StateStopped, "")
}
