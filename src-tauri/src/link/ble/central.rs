use super::*;
use ::windows::{
    core::{Result as WinResult, GUID},
    Devices::Bluetooth::{Advertisement::*, GenericAttributeProfile::*, *},
    Foundation::TypedEventHandler,
    Storage::Streams::*,
    Win32::System::WinRT::{RoInitialize, RoUninitialize, RO_INIT_MULTITHREADED},
};

fn uuid(i: u128) -> GUID {
    GUID::from_u128(0xd47a0000_6258_483d_9e1c_809e9fc00113 + (i << 96))
}
fn bytes(b: IBuffer) -> WinResult<Vec<u8>> {
    let n = b.Length()? as usize;
    if n > 512 {
        return Ok(vec![]);
    }
    let mut v = vec![0; n];
    DataReader::FromBuffer(&b)?.ReadBytes(&mut v)?;
    Ok(v)
}
fn scan(w: &Worker) -> WinResult<Option<(u64, BluetoothAddressType)>> {
    let watcher = BluetoothLEAdvertisementWatcher::new()?;
    watcher.SetScanningMode(BluetoothLEScanningMode::Active)?;
    let (tx, rx) = mpsc::sync_channel(1);
    let token = watcher.Received(&TypedEventHandler::<
        BluetoothLEAdvertisementWatcher,
        BluetoothLEAdvertisementReceivedEventArgs,
    >::new(move |_, args| {
        if let Some(a) = args.as_ref() {
            let ids = a.Advertisement()?.ServiceUuids()?;
            for j in 0..ids.Size()? {
                if ids.GetAt(j)? == uuid(0) {
                    let _ = tx.try_send((a.BluetoothAddress()?, a.BluetoothAddressType()?));
                    break;
                }
            }
        }
        Ok(())
    }))?;
    watcher.Start()?;
    w.status("正在扫描 Mac 蓝牙广播");
    let mut seen = Vec::new();
    let mut found = None;
    while !w.stop.load(Acquire)
        && watcher.Status()? == BluetoothLEAdvertisementWatcherStatus::Started
    {
        if let Ok(addr) = rx.recv_timeout(Duration::from_millis(100)) {
            if let Some((_, time)) = seen.iter_mut().find(|(a, _)| *a == addr) {
                *time = Instant::now()
            } else if seen.len() < 32 {
                seen.push((addr, Instant::now()))
            }
        }
        seen.retain(|(_, t)| t.elapsed() < Duration::from_secs(6));
        // Ephemeral scan handles are never used for authorization or persisted.
        let mut scan = w.scan.lock().unwrap();
        scan.candidates = seen
            .iter()
            .map(|((addr, _), _)| format!("ble-{addr:012x}"))
            .collect();
        if let Some(target) = &scan.target {
            if let Some(i) = scan
                .candidates
                .iter()
                .position(|c| target.is_empty() || c == target)
            {
                found = Some(seen[i].0);
                break;
            }
        }
    }
    w.scan.lock().unwrap().candidates.clear();
    watcher.RemoveReceived(token)?;
    watcher.Stop()?;
    Ok(found)
}
fn connect(w: &Worker) -> Result<(), String> {
    macro_rules! win {
        ($e:expr) => {
            $e.map_err(err)?
        };
    }
    let Some((addr, kind)) = win!(scan(w)) else {
        return Err("扫描停止".into());
    };
    w.status("已发现 Mac，正在连接 GATT");
    let deadline = Instant::now() + Duration::from_secs(5);
    // Observe cancellation even while WinRT is waiting on the Bluetooth stack.
    macro_rules! wait {
        ($op:expr,$until:expr,$cancel:expr) => {{
            let op = win!($op);
            let until = $until;
            while win!(op.Status()).0 == 0 {
                if $cancel || Instant::now() >= until {
                    let _ = op.Cancel();
                    return Err("GATT 操作取消或超时".into());
                }
                thread::sleep(Duration::from_millis(1));
            }
            win!(op.GetResults())
        }};
        ($op:expr) => {
            wait!($op, deadline, w.stop.load(Acquire))
        };
    }
    let dev =
        wait!(BluetoothLEDevice::FromBluetoothAddressWithBluetoothAddressTypeAsync(addr, kind));
    let result =
        wait!(dev.GetGattServicesForUuidWithCacheModeAsync(uuid(0), BluetoothCacheMode::Uncached));
    let service = win!(win!(result.Services()).GetAt(0));
    let characteristic = |i| -> Result<GattCharacteristic, String> {
        let list = wait!(service
            .GetCharacteristicsForUuidWithCacheModeAsync(uuid(i), BluetoothCacheMode::Uncached));
        Ok(win!(win!(list.Characteristics()).GetAt(0)))
    };
    let info = characteristic(1)?;
    let read = wait!(info.ReadValueWithCacheModeAsync(BluetoothCacheMode::Uncached));
    if win!(bytes(win!(read.Value()))) != b"DaTap/1" {
        return Err("蓝牙版本不兼容".into());
    }
    let tx = characteristic(2)?;
    let rx = characteristic(3)?;
    let session = win!(service.Session());
    let (notify, packets) = mpsc::sync_channel(256);
    let overflow = Arc::new(AtomicBool::new(false));
    let failed = overflow.clone();
    let token = win!(tx.ValueChanged(&TypedEventHandler::<
        GattCharacteristic,
        GattValueChangedEventArgs,
    >::new(move |_, a| {
        if let Some(a) = a.as_ref() {
            if notify.try_send(bytes(a.CharacteristicValue()?)?).is_err() {
                failed.store(true, Release)
            }
        }
        Ok(())
    })));
    let result = (|| {
        if w.stop.load(Acquire) {
            return Ok(());
        }
        if wait!(tx.WriteClientCharacteristicConfigurationDescriptorAsync(
            GattClientCharacteristicConfigurationDescriptorValue::Notify
        )) != GattCommunicationStatus::Success
        {
            return Err("通知订阅失败".into());
        }
        let mut pump = w.open()?;
        let alive = pump.alive.clone();
        while !w.stop.load(Acquire) && pump.alive.load(Acquire) {
            if overflow.load(Acquire)
                || win!(dev.ConnectionStatus()) != BluetoothConnectionStatus::Connected
            {
                return Err("连接中断或接收拥塞".into());
            }
            for _ in 0..32 {
                let Ok(p) = packets.try_recv() else { break };
                pump.receive(&p)?
            }
            let mtu = win!(session.MaxPduSize()).saturating_sub(3) as usize;
            if !pump.send(mtu, |packet| {
                let writer = win!(DataWriter::new());
                win!(writer.WriteBytes(packet));
                let option = if packet[0] < 5 {
                    GattWriteOption::WriteWithResponse
                } else {
                    GattWriteOption::WriteWithoutResponse
                };
                if wait!(
                    rx.WriteValueWithOptionAsync(&win!(writer.DetachBuffer()), option),
                    Instant::now() + Duration::from_secs(1),
                    w.stop.load(Acquire) || !alive.load(Acquire)
                ) != GattCommunicationStatus::Success
                {
                    return Err("写入失败".into());
                }
                Ok(true)
            })? {
                thread::sleep(Duration::from_millis(1))
            }
        }
        Ok(())
    })();
    let _ = tx.RemoveValueChanged(token);
    if let Ok(op) = tx.WriteClientCharacteristicConfigurationDescriptorAsync(
        GattClientCharacteristicConfigurationDescriptorValue::None,
    ) {
        let start = Instant::now();
        while op.Status().is_ok_and(|s| s.0 == 0) {
            if start.elapsed() >= Duration::from_millis(300) {
                let _ = op.Cancel();
                break;
            }
            thread::sleep(Duration::from_millis(5));
        }
    }
    let _ = service.Close();
    let _ = dev.Close();
    result
}
pub(super) fn run(w: &Worker) -> Result<(), String> {
    unsafe { RoInitialize(RO_INIT_MULTITHREADED) }.map_err(err)?;
    let result = connect(w);
    unsafe { RoUninitialize() };
    result
}
