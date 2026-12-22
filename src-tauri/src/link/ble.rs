use super::*;
use std::{
    io::{self, ErrorKind::*, Read, Write},
    sync::atomic::{AtomicBool, Ordering::*},
};
#[cfg(windows)]
mod central;
#[cfg(target_os = "macos")]
mod peripheral;

// One queue slot holds an entire length-prefixed Noise frame. A full queue
// closes the connection instead of skipping a nonce or blocking the hook.
pub struct Pipe {
    incoming: mpsc::Receiver<Vec<u8>>,
    outgoing: mpsc::SyncSender<Vec<u8>>,
    pending: std::collections::VecDeque<u8>,
    interactive: AtomicBool,
    alive: Arc<AtomicBool>,
}
impl Drop for Pipe {
    fn drop(&mut self) {
        self.alive.store(false, Release)
    }
}
impl transport::Wire for Pipe {
    fn prepare(&self) -> io::Result<()> {
        Ok(())
    }
    fn interactive(&self) -> io::Result<()> {
        self.interactive.store(true, Release);
        Ok(())
    }
    fn bluetooth(&self) -> bool {
        true
    }
}
impl Read for Pipe {
    fn read(&mut self, b: &mut [u8]) -> io::Result<usize> {
        if !self.alive.load(Acquire) {
            return Err(BrokenPipe.into());
        }
        if self.pending.is_empty() {
            let msg = if self.interactive.load(Acquire) {
                self.incoming.try_recv().map_err(|e| match e {
                    mpsc::TryRecvError::Empty => WouldBlock,
                    _ => BrokenPipe,
                })?
            } else {
                self.incoming
                    .recv_timeout(Duration::from_secs(3))
                    .map_err(|_| TimedOut)?
            };
            self.pending = msg.into();
        }
        self.pending.read(b)
    }
}
impl Write for Pipe {
    fn write(&mut self, b: &[u8]) -> io::Result<usize> {
        if !self.alive.load(Acquire) || self.outgoing.try_send(b.to_vec()).is_err() {
            self.alive.store(false, Release);
            return Err(BrokenPipe.into());
        }
        Ok(b.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}
// Packet header = wrapping frame number, byte offset. First payload
// includes the original two-byte big-endian length.
#[derive(Default)]
struct Assembly {
    seq: u8,
    data: Vec<u8>,
    start: Option<Instant>,
}
impl Assembly {
    fn check(&self) -> Result<(), String> {
        if self
            .start
            .is_some_and(|t| t.elapsed() >= Duration::from_secs(1))
        {
            Err("蓝牙分片超时".into())
        } else {
            Ok(())
        }
    }
    fn push(&mut self, p: &[u8]) -> Result<Option<Vec<u8>>, String> {
        self.check()?;
        if !(4..=512).contains(&p.len())
            || p[0] != self.seq
            || u16::from_be_bytes([p[1], p[2]]) as usize != self.data.len()
        {
            return Err("蓝牙分片乱序".into());
        }
        self.start.get_or_insert_with(Instant::now);
        self.data.extend_from_slice(&p[3..]);
        let n = self.data.get(..2).ok_or("缺少长度")?;
        let size = u16::from_be_bytes([n[0], n[1]]) as usize + 2;
        if !(18..=2050).contains(&size) || self.data.len() > size {
            return Err("蓝牙消息长度异常".into());
        }
        if self.data.len() != size {
            return Ok(None);
        }
        self.seq = self.seq.wrapping_add(1);
        self.start = None;
        Ok(Some(std::mem::take(&mut self.data)))
    }
}
struct Pump {
    alive: Arc<AtomicBool>,
    input: mpsc::SyncSender<Vec<u8>>,
    output: mpsc::Receiver<Vec<u8>>,
    rx: Assembly,
    seq: u8,
    frame: Vec<u8>,
    offset: usize,
}
fn pair() -> (Pipe, Pump) {
    let (input, incoming) = mpsc::sync_channel(64);
    let (outgoing, output) = mpsc::sync_channel(64);
    let alive = Arc::new(AtomicBool::new(true));
    (
        Pipe {
            incoming,
            outgoing,
            alive: alive.clone(),
            interactive: false.into(),
            pending: Default::default(),
        },
        Pump {
            alive,
            input,
            output,
            rx: Default::default(),
            seq: 0,
            frame: vec![],
            offset: 0,
        },
    )
}
impl Drop for Pump {
    fn drop(&mut self) {
        self.alive.store(false, Release)
    }
}
impl Pump {
    fn receive(&mut self, p: &[u8]) -> Result<(), String> {
        if let Some(f) = self.rx.push(p)? {
            self.input.try_send(f).map_err(|_| "蓝牙接收队列满")?
        }
        Ok(())
    }
    fn send(
        &mut self,
        mtu: usize,
        write: impl FnOnce(&[u8]) -> Result<bool, String>,
    ) -> Result<bool, String> {
        self.rx.check()?;
        if mtu < 20 {
            return Err("蓝牙 MTU 太小".into());
        }
        if self.frame.is_empty() {
            let Ok(f) = self.output.try_recv() else {
                return Ok(false);
            };
            self.frame = f;
        }
        let end = (self.offset + mtu.min(512) - 3).min(self.frame.len());
        let mut packet = vec![self.seq];
        packet.extend((self.offset as u16).to_be_bytes());
        packet.extend(&self.frame[self.offset..end]);
        if !write(&packet)? {
            return Ok(false);
        }
        self.offset = end;
        if end == self.frame.len() {
            self.frame.clear();
            self.offset = 0;
            self.seq = self.seq.wrapping_add(1)
        }
        Ok(true)
    }
}
#[derive(Default)]
pub struct Scan {
    pub candidates: Vec<String>,
    pub target: Option<String>,
}
pub struct Radio {
    pub scan: Arc<Mutex<Scan>>,
    stop: Arc<AtomicBool>,
    pub status: Arc<Mutex<String>>,
    pub ready: mpsc::Receiver<Pipe>,
}
impl Drop for Radio {
    fn drop(&mut self) {
        self.stop.store(true, Release)
    }
}
struct Worker {
    #[cfg(windows)]
    scan: Arc<Mutex<Scan>>,
    stop: Arc<AtomicBool>,
    status: Arc<Mutex<String>>,
    tx: mpsc::SyncSender<Pipe>,
}
impl Worker {
    fn status(&self, s: &str) {
        *self.status.lock().unwrap() = s.into()
    }
    fn open(&self) -> Result<Pump, String> {
        let (pipe, pump) = pair();
        self.tx.try_send(pipe).map_err(|_| "连接已取消")?;
        self.status("蓝牙已订阅");
        Ok(pump)
    }
}
pub fn start() -> Radio {
    let stop = Arc::new(AtomicBool::new(false));
    let status = Arc::new(Mutex::new("正在启动蓝牙".into()));
    let (tx, ready) = mpsc::sync_channel(1);
    let scan = Arc::new(Mutex::new(Scan::default()));
    let w = Worker {
        #[cfg(windows)]
        scan: scan.clone(),
        stop: stop.clone(),
        status: status.clone(),
        tx,
    };
    thread::spawn(move || {
        #[cfg(windows)]
        use central::run;
        #[cfg(target_os = "macos")]
        use peripheral::run;
        while !w.stop.load(Acquire) {
            if let Err(e) = run(&w) {
                w.status(&format!("蓝牙：{e}，请检查开关和权限"))
            }
            thread::sleep(Duration::from_secs(1));
        }
    });
    Radio {
        scan,
        stop,
        status,
        ready,
    }
}

#[cfg(test)]
pub(super) fn loopback() -> (Pipe, Pipe, thread::JoinHandle<()>) {
    let (a, mut left) = pair();
    let (b, mut right) = pair();
    let relay = thread::spawn(move || {
        while left.alive.load(Acquire) && right.alive.load(Acquire) {
            let sent = left
                .send(20, |p| {
                    right.receive(p)?;
                    Ok(true)
                })
                .unwrap();
            if !right
                .send(71, |p| {
                    left.receive(p)?;
                    Ok(true)
                })
                .unwrap()
                && !sent
            {
                thread::sleep(Duration::from_micros(250))
            }
        }
    });

    (a, b, relay)
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn paced_simulation() {
        let (a, b, relay) = loopback();
        let server = thread::spawn(move || {
            let mut ch = Channel::connect(a, &[1; 32], false).unwrap();
            for hz in [60, 90, 125, 250] {
                for i in 0..hz {
                    let m = ch.recv().unwrap();
                    assert_eq!(m, Msg::Frame(hz, i, Input::Move(1, -2)));
                    ch.send(&m).unwrap();
                }
            }
            assert_eq!(ch.recv().unwrap(), Msg::Disconnect)
        });
        let mut ch = Channel::connect(b, &[2; 32], true).unwrap();
        for hz in [60, 90, 125, 250] {
            let start = Instant::now();
            let mut rtt = vec![];
            for i in 0..hz {
                thread::sleep(
                    (start + Duration::from_secs_f64(i as f64 / hz as f64))
                        .saturating_duration_since(Instant::now()),
                );
                let msg = Msg::Frame(hz, i, Input::Move(1, -2));
                let sent = Instant::now();
                ch.send(&msg).unwrap();
                assert_eq!(ch.recv().unwrap(), msg);
                rtt.push(sent.elapsed().as_micros());
            }
            rtt.sort_unstable();
            println!(
                "simulated {hz}Hz, {hz} echoes, RTT us p50={} p95={} elapsed={:?}",
                rtt[rtt.len() / 2],
                rtt[rtt.len() * 95 / 100],
                start.elapsed()
            );
        }
        ch.send(&Msg::Disconnect).unwrap();
        server.join().unwrap();
        relay.join().unwrap();
    }
    #[test]
    fn fragmented_noise_both_directions() {
        let (a, b, relay) = loopback();
        let server = thread::spawn(move || {
            let mut ch = Channel::connect(a, &[1; 32], false).unwrap();
            for i in 0..300 {
                assert_eq!(ch.recv().unwrap(), Msg::Ping(i));
                ch.send(&Msg::Pong(i)).unwrap();
            }
            assert_eq!(ch.recv().unwrap(), Msg::Disconnect);
            ch.code
        });
        let mut ch = Channel::connect(b, &[2; 32], true).unwrap();
        for i in 0..300 {
            ch.send(&Msg::Ping(i)).unwrap();
            assert_eq!(ch.recv().unwrap(), Msg::Pong(i))
        }
        ch.send(&Msg::Disconnect).unwrap();
        assert_eq!(server.join().unwrap(), ch.code);
        relay.join().unwrap();
    }
    #[test]
    fn mtu_backpressure_and_limit() {
        let (mut pipe, mut pump) = pair();
        let mut f = vec![0; 2050];
        f[0] = 8;
        pipe.write_all(&f).unwrap();
        let mut a = Assembly::default();
        assert!(!pump.send(20, |_| Ok(false)).unwrap());
        let mut result = None;
        for size in [20, 31, 185, 256, 512].into_iter().cycle().take(20) {
            if !pump
                .send(size, |p| {
                    assert!(p.len() <= size);
                    result = a.push(p)?;
                    Ok(true)
                })
                .unwrap()
            {
                break;
            }
        }
        assert_eq!(result, Some(f));
        for _ in 0..64 {
            pipe.write_all(&[0; 18]).unwrap()
        }
        assert!(pipe.write_all(&[0; 18]).is_err());
        assert!(!pump.alive.load(Acquire))
    }
    #[test]
    fn reject_fragment_errors() {
        for p in [
            &[0, 0, 0, 8, 1][..],
            &[0, 0, 0, 0, 0],
            &[0, 0, 1, 0, 16],
            &[1, 0, 0, 0, 16],
            &[0, 0, 0],
        ] {
            assert!(Assembly::default().push(p).is_err())
        }
        let mut a = Assembly::default();
        assert!(a.push(&[0, 0, 0, 0, 16]).unwrap().is_none());
        assert!(a.push(&[0, 0, 0, 0, 16]).is_err());
        a.start = Some(Instant::now() - Duration::from_secs(2));
        assert!(a.check().is_err())
    }
    #[test]
    fn legacy_config_does_not_enable_ble() {
        let mut v = serde_json::to_value(Config::default()).unwrap();
        v.as_object_mut().unwrap().remove("route");
        v["enabled"] = true.into();
        let c: Config = serde_json::from_value(v).unwrap();
        assert!(c.enabled && c.route == Route::Lan)
    }
}
