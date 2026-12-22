use super::{control::Control, discovery::*, *};
use std::net::{Shutdown, TcpListener, TcpStream};
fn identity() -> Result<Key, String> {
    let entry = keyring::Entry::new("com.datap.app.link", "noise-identity-v1").map_err(err)?;
    match entry.get_secret() {
        Ok(bytes) => bytes
            .try_into()
            .map_err(|_| "系统凭据中的设备密钥已损坏".into()),
        Err(keyring::Error::NoEntry) => {
            let private = random()?;
            entry.set_secret(&private).map_err(err)?;
            Ok(private)
        }
        Err(e) => Err(format!("无法读取系统凭据。{e}")),
    }
}
struct Established {
    channel: Channel,
    peer: Peer,
    mode: Mode,
    auto: bool,
    outgoing: bool,
}
fn handshake(
    stream: impl transport::Wire + 'static,
    private: Key,
    ip: Ipv4Addr,
    outgoing: bool,
    expected: String,
    auto: bool,
    config: Config,
) -> Result<Established, String> {
    let mut channel = Channel::connect(stream, &private, outgoing)?;
    let peer_id = id(&channel.peer);
    if !expected.is_empty() && expected != peer_id {
        return Err("对方身份已变化，请核实设备后重新配对".into());
    }
    let pinned = config.trust(&peer_id);
    if pinned.is_some_and(|t| t.public != channel.peer) {
        return Err("可信身份不匹配，请重新配对".into());
    }
    let trusted = pinned.is_some_and(|t| (t.auto && !t.paused) || outgoing && !auto);
    channel.send(&Msg::Hello {
        name: config.options.name.clone(),
        mac: cfg!(target_os = "macos"),
        trusted,
        auto,
        mode: pinned.map_or(config.options.mode, |t| t.mode),
    })?;
    let Msg::Hello {
        name,
        mac,
        mode,
        trusted: remote,
        auto: remote_auto,
    } = channel.recv()?
    else {
        return Err("协议版本不匹配".into());
    };
    if !valid_name(&name) {
        return Err("设备名称无效".into());
    }
    let resume = trusted && remote;
    if (auto || remote_auto) && !resume {
        return Err("自动重连未获双方授权".into());
    }
    Ok(Established {
        channel,
        peer: Peer {
            id: peer_id,
            name,
            os: if mac { "macos" } else { "windows" }.into(),
            ip,
            compatible: true,
            full: String::new(),
        },
        mode,
        auto: resume,
        outgoing,
    })
}
const PING_INTERVAL: Duration = Duration::from_millis(250);
const RELEASE_AFTER: Duration = Duration::from_secs(1);
const DISCONNECT_AFTER: Duration = Duration::from_secs(3);

struct Session {
    ch: Channel,
    started: Instant,
    last: Instant,
    ping: Instant,
    probes: std::collections::VecDeque<(u64, Instant)>,
    local: bool,
    remote: bool,
    remember: bool,
    control: Option<Control>,
    outgoing: bool,
    ready_sent: bool,
    frames: u32,
    sample: Instant,
    previous_frame: Option<Instant>,
    gap: Duration,
    remote_lan: bool,
    offered_lan: bool,
}
impl Session {
    fn new(e: Established, v: &mut View) -> Result<Self, String> {
        e.channel.stream.interactive().map_err(err)?;
        v.side = v
            .config
            .trust(&e.peer.id)
            .map_or(if e.outgoing { Side::Right } else { Side::Left }, |t| {
                t.side
            });
        v.local = v.config.mode(&e.peer.id);
        v.remote = e.mode;
        v.peer = Some(e.peer);
        v.phase = if e.auto { "auth" } else { "pair" }.into();
        v.remaining = 60;
        v.error.clear();
        if !e.auto {
            v.code = e.channel.code.clone();
            v.token = id(&random()?);
        }
        Ok(Self {
            ch: e.channel,
            started: Instant::now(),
            last: Instant::now(),
            ping: Instant::now(),
            probes: std::collections::VecDeque::new(),
            local: e.auto,
            remote: e.auto,
            remember: false,
            control: None,
            outgoing: e.outgoing,
            ready_sent: false,
            frames: 0,
            sample: Instant::now(),
            previous_frame: None,
            gap: Duration::ZERO,
            remote_lan: false,
            offered_lan: false,
        })
    }
    fn close(&mut self) {
        self.control.take();
        let _ = self.ch.send(&Msg::Disconnect);
    }
    fn confirm(&mut self, v: &mut View, token: String, trust: bool) -> Result<(), String> {
        if v.phase != "pair"
            || token != v.token
            || self.local
            || self.started.elapsed() >= Duration::from_secs(60)
        {
            return Err("本次配对已失效".into());
        }
        self.ch.send(&Msg::Confirm)?;
        self.remember = trust;
        self.local = true;
        v.confirmed = true;
        Ok(())
    }
    fn layout(&mut self, v: &mut View, path: &PathBuf, side: Side) -> Result<(), String> {
        if let Some(c) = self.control.as_mut() {
            if let Some(m) = c.release() {
                self.ch.send(&m)?;
            }
            v.side = side;
            if let Some(t) = v
                .config
                .trusted
                .iter_mut()
                .find(|t| t.id == v.peer.as_ref().unwrap().id)
            {
                if t.side != side {
                    t.side = side;
                    v.config.save(path)?;
                }
            }
        }
        Ok(())
    }
    fn acknowledge(&mut self, id: u64, now: Instant) -> Option<u64> {
        let pos = self.probes.iter().position(|(n, _)| *n == id)?;
        let age = now.duration_since(self.probes[pos].1);
        if age >= DISCONNECT_AFTER {
            return None;
        }
        // Retire earlier probes too, so stale replies cannot extend the session.
        self.probes.drain(..=pos);
        self.last = now;
        Some(age.as_millis() as u64)
    }
    fn tick(&mut self, v: &mut View, path: &PathBuf) -> Result<(), String> {
        let elapsed = self.started.elapsed();
        if self.control.is_none() {
            v.remaining = 60u64.saturating_sub(elapsed.as_secs());
            if v.remaining == 0 {
                return Err("配对已超时".into());
            }
        }
        let silence = self.last.elapsed();
        if silence >= DISCONNECT_AFTER {
            return Err("心跳超时，已恢复本机控制".into());
        }
        let mut out = vec![];
        let was_paused = v.heartbeat_paused;
        let pause_input = silence >= RELEASE_AFTER;
        v.heartbeat_paused = pause_input;
        if v.heartbeat_paused && !was_paused {
            if let Some(c) = self.control.as_mut() {
                if let Some(m) = c.release() {
                    out.push(m)
                }
                c.pause();
            }
        }
        if self.ping.elapsed() >= PING_INTERVAL {
            self.ping = Instant::now();
            let id = elapsed.as_millis() as u64;
            self.probes.push_back((id, self.ping));
            while self.probes.len() > 16 {
                self.probes.pop_front();
            }
            out.push(Msg::Ping(id));
        }
        if self.local && self.remote && !self.ready_sent {
            self.ready_sent = true;
            out.push(Msg::Ready);
        }
        for _ in 0..64 {
            let Some(msg) = self.ch.poll()? else { break };
            if matches!(msg, Msg::Frame(..)) && self.control.is_some() && !pause_input {
                let now = Instant::now();
                if let Some(t) = self.previous_frame.replace(now) {
                    self.gap = self.gap.max(now.duration_since(t))
                }
                self.frames += 1;
            }
            match msg {
                Msg::LanAvailable(on) if self.ch.stream.bluetooth() && self.control.is_some() => {
                    self.remote_lan = on
                }
                Msg::Disconnect => return Err("对方已断开".into()),
                Msg::Ping(n) => out.push(Msg::Pong(n)),
                Msg::Pong(n) => {
                    if let Some(rtt) = self.acknowledge(n, Instant::now()) {
                        v.heartbeat_paused = false;
                        v.rtt = rtt;
                    }
                }
                Msg::Confirm if !self.remote && self.control.is_none() => {
                    self.remote = true;
                    if self.local && !self.ready_sent {
                        out.push(Msg::Ready);
                        self.ready_sent = true;
                    }
                }
                Msg::Ready if self.local && self.remote && self.control.is_none() => {
                    if !self.ready_sent {
                        out.push(Msg::Ready);
                        self.ready_sent = true;
                    }
                    let peer = v.peer.as_ref().unwrap();
                    if self.remember && v.config.trust(&peer.id).is_none() {
                        v.config.trusted.push(Trust {
                            id: peer.id.clone(),
                            public: self.ch.peer,
                            paused: false,
                            name: peer.name.clone(),
                            os: peer.os.clone(),
                            auto: true,
                            mode: v.local,
                            side: v.side,
                            ip: peer.ip,
                        });
                        v.config.save(path)?;
                    }
                    if let Some(t) = v.config.trusted.iter_mut().find(|t| t.id == peer.id) {
                        if (!peer.ip.is_unspecified() && t.ip != peer.ip)
                            || t.paused
                            || t.name != peer.name
                        {
                            if !peer.ip.is_unspecified() {
                                t.ip = peer.ip;
                            }
                            t.paused = false;
                            t.name = peer.name.clone();
                            v.config.save(path)?;
                        }
                    }
                    v.phase = "connected".into();
                    v.code.clear();
                    v.token.clear();
                    self.control = Some(Control::new(v));
                    if self.outgoing {
                        out.push(Msg::Layout(v.side.flip()));
                    }
                }
                Msg::Layout(side) if self.control.is_some() => self.layout(v, path, side)?,
                // Do not accept a queued request in the batch that restored the heartbeat.
                Msg::Request(id, _, ratio, _) if pause_input => out.push(Msg::Release(id, ratio)),
                Msg::Frame(..) | Msg::State(..) | Msg::Accept(_) if pause_input => {}
                other => self
                    .control
                    .as_mut()
                    .ok_or("未授权的控制请求")?
                    .handle(other, v, &mut out)?,
            }
        }
        if let Some(c) = &mut self.control {
            c.tick(v, &mut out, !v.heartbeat_paused)?;
        }
        if self.sample.elapsed() >= Duration::from_secs(1) {
            v.rate = (self.frames as f64 / self.sample.elapsed().as_secs_f64()).round() as u32;
            v.gap_ms = self.gap.as_millis();
            self.frames = 0;
            self.sample = Instant::now();
            self.gap = Duration::ZERO;
            self.previous_frame = None;
        }
        for msg in out {
            self.ch.send(&msg)?;
        }
        Ok(())
    }
}
struct Attempt {
    rx: mpsc::Receiver<Result<Established, String>>,
    socket: Arc<Mutex<AttemptSocket>>,
    started: Instant,
    auto: bool,
}
impl Drop for Attempt {
    fn drop(&mut self) {
        self.socket.lock().unwrap().cancel();
    }
}
impl Attempt {
    fn expired(&self, now: Instant) -> bool {
        now.duration_since(self.started) >= Duration::from_secs(5)
    }
}
#[derive(Default)]
struct AttemptSocket {
    cancelled: bool,
    stream: Option<TcpStream>,
}
impl AttemptSocket {
    fn register(&mut self, stream: TcpStream) -> Result<(), String> {
        if self.cancelled {
            let _ = stream.shutdown(Shutdown::Both);
            return Err("已取消".into());
        }
        self.stream = Some(stream);
        Ok(())
    }
    fn cancel(&mut self) {
        self.cancelled = true;
        if let Some(stream) = self.stream.take() {
            let _ = stream.shutdown(Shutdown::Both);
        }
    }
    fn handoff(&mut self) {
        self.stream.take();
    }
}
struct ManagerState {
    v: View,
    path: PathBuf,
    lan: Lan,
    discovery: Option<Discovery>,
    listeners: Vec<TcpListener>,
    private: Option<Key>,
    attempt: Option<Attempt>,
    session: Option<Session>,
    retry: Instant,
    failures: usize,
    radio: Option<ble::Radio>,
    manual_id: String,
    manual_until: Option<Instant>,
    radio_after: Instant,
    idle_since: Instant,
    next_check: Instant,
}
impl ManagerState {
    fn clear(&mut self) {
        self.session.take();
        self.attempt.take();
        let v = &mut self.v;
        v.peer = None;
        v.phase = "idle".into();
        v.code.clear();
        v.token.clear();
        v.confirmed = false;
        v.role.clear();
        v.ready = false;
        v.remote_ready = false;
        v.heartbeat_paused = false;
        v.verified = 0;
        v.hook.clear();
        v.rtt = 0;
        v.rate = 0;
        v.gap_ms = 0;
    }
    fn close(&mut self, pause: bool) {
        if let Some(s) = self.session.as_mut() {
            s.close();
        }
        if pause {
            if let Some(p) = &self.v.peer {
                if let Some(t) = self.v.config.trusted.iter_mut().find(|t| t.id == p.id) {
                    t.paused = true;
                }
            }
        }
        self.clear();
    }
    fn network(&mut self) -> Result<(), String> {
        self.close(false);
        self.radio = None;
        self.v.radio.clear();
        self.v.candidates.clear();
        self.manual_until = None;
        self.radio_after = Instant::now();
        self.discovery.take();
        self.listeners.clear();
        self.v.nearby.clear();
        self.v.error.clear();
        self.lan = if self.v.config.route == Route::Bluetooth {
            vec![]
        } else {
            interfaces()
        };
        self.v.ips = self.lan.iter().map(|i| i.0).collect();
        self.retry = Instant::now();
        self.failures = 0;
        if !self.v.config.enabled {
            self.private = None;
            return Ok(());
        }
        if self.lan.is_empty() && self.v.config.route == Route::Lan {
            return Err("未找到局域网 IPv4 地址，请检查 Wi-Fi 或网线".into());
        }
        if self.private.is_none() {
            let k = identity()?;
            self.v.id = id(&public(k));
            self.private = Some(k);
        }
        self.rebind()
    }
    fn rebind(&mut self) -> Result<(), String> {
        self.discovery = None;
        self.listeners.clear();
        self.v.nearby.clear();
        self.v.ips = self.lan.iter().map(|i| i.0).collect();
        if self.lan.is_empty() {
            return Ok(());
        }
        self.listeners = bind(&self.lan)?;
        self.radio_after = Instant::now() + Duration::from_secs(2);
        self.advertise()
    }
    fn advertise(&mut self) -> Result<(), String> {
        self.discovery.take();
        self.v.nearby.clear();
        if !self.listeners.is_empty() {
            self.discovery = Some(
                Discovery::start(&self.lan, &self.v.config.options.name, &self.v.id)
                    .map_err(|e| format!("自动发现不可用，可使用手动 IP。{e}"))?,
            );
        }
        Ok(())
    }
    fn begin(
        &mut self,
        ip: Ipv4Addr,
        stream: Option<TcpStream>,
        expected: String,
        auto: bool,
    ) -> Result<(), String> {
        if !self.v.config.enabled || self.listeners.is_empty() || !allows(&self.lan, ip) {
            return Err("只能连接同一局域网内的其他设备，请检查共享开关与 IP".into());
        }
        if self.attempt.is_some() || self.session.is_some() {
            return Err("已有连接或请求，请先断开".into());
        }
        self.manual_until = None;
        self.radio = None;
        self.v.radio.clear();
        self.v.candidates.clear();
        let private = self.private.ok_or("本机身份不可用")?;
        let config = self.v.config.clone();
        let socket = Arc::new(Mutex::new(AttemptSocket::default()));
        let handle = socket.clone();
        let (tx, rx) = mpsc::channel();
        self.attempt = Some(Attempt {
            rx,
            socket,
            started: Instant::now(),
            auto,
        });
        self.v.phase = "connecting".into();
        thread::spawn(move || {
            let result = (|| {
                let outgoing = stream.is_none();
                let stream = match stream {
                    Some(s) => s,
                    None => TcpStream::connect_timeout(&(ip, PORT).into(), Duration::from_secs(2))
                        .map_err(|e| format!("无法连接 {ip}，{}", transport_err(e)))?,
                };
                let registered = stream.try_clone().map_err(err)?;
                handle.lock().unwrap().register(registered)?;
                handshake(stream, private, ip, outgoing, expected, auto, config)
            })();
            let _ = tx.send(result);
        });
        Ok(())
    }
    fn action(&mut self, a: Action) -> Result<(), String> {
        self.v.error.clear();
        match a {
            Action::Route { route } => {
                let mut config = self.v.config.clone();
                config.route = route;
                config.save(&self.path)?;
                self.v.config = config;
                return self.network();
            }
            Action::Enable { on } => {
                self.v.config.enabled = on;
                self.v.config.save(&self.path).inspect_err(|_| {
                    self.v.config.enabled = false;
                    let _ = self.network();
                })?;
                return self.network();
            }
            Action::PairBluetooth { id }
                if cfg!(windows)
                    && self.v.config.enabled
                    && self.v.config.route != Route::Lan
                    && self.v.phase == "idle" =>
            {
                self.manual_id = id;
                self.manual_until = Some(Instant::now() + Duration::from_secs(30));
                self.radio_after = Instant::now();
                return Ok(());
            }
            Action::Refresh => {
                return if self.session.is_none() {
                    self.network()
                } else {
                    self.advertise()
                }
            }
            Action::Connect { ip, id } => return self.begin(ip, None, id, false),
            Action::Confirm { token, trust } => {
                return self.session.as_mut().ok_or("配对已过期")?.confirm(
                    &mut self.v,
                    token,
                    trust,
                )
            }
            Action::Disconnect => {
                self.close(true);
                self.radio = None;
                self.radio_after = Instant::now() + Duration::from_secs(3);
                self.v.radio.clear();
                self.v.candidates.clear();
            }
            Action::Forget { id } => {
                if self.attempt.is_some() || self.v.peer.as_ref().is_some_and(|p| p.id == id) {
                    self.close(false)
                }
                self.v.config.trusted.retain(|t| t.id != id)
            }
            Action::Trust { id, auto, mode } => {
                if let Some(t) = self.v.config.trusted.iter_mut().find(|t| t.id == id) {
                    t.auto = auto;
                    if auto {
                        t.paused = false;
                    }
                    t.mode = mode;
                }
                if self.v.peer.as_ref().is_some_and(|p| p.id == id) {
                    self.v.local = mode;
                }
                if self.attempt.is_some() {
                    self.clear();
                }
            }
            Action::Set { options } => {
                let rename = options.name != self.v.config.options.name;
                self.v.config.options = options;
                self.v.config.save(&self.path)?;
                if let Some(p) = &self.v.peer {
                    self.v.local = self.v.config.mode(&p.id);
                }
                if rename {
                    self.advertise()?
                }
                return Ok(());
            }
            Action::Layout { side } => {
                if let Some(s) = self.session.as_mut() {
                    if s.control.is_some() {
                        s.layout(&mut self.v, &self.path, side)?;
                        s.ch.send(&Msg::Layout(side.flip()))?;
                    }
                }
            }
            Action::Toggle => {
                if let Some(c) = self.session.as_ref().and_then(|s| s.control.as_ref()) {
                    c.toggle()
                }
                return Ok(());
            }
            Action::Retry => {
                if let Some(s) = self.session.as_mut() {
                    if let Some(mut c) = s.control.take() {
                        let counters = c.counters();
                        if let Some(m) = c.release() {
                            s.ch.send(&m)?;
                        }
                        drop(c);
                        let mut next = Control::new(&self.v);
                        next.resume(counters);
                        s.control = Some(next);
                    }
                } else {
                    return self.network();
                }
            }
            _ => {}
        }
        self.v.config.save(&self.path)
    }
    fn poll_radio(&mut self) -> Result<bool, String> {
        if self.v.config.route == Route::Lan
            || self.private.is_none()
            || Instant::now() < self.radio_after
        {
            return Ok(false);
        }
        let manual = self.manual_until.is_some_and(|t| Instant::now() < t);
        let radio = self.radio.get_or_insert_with(ble::start);
        let selected = manual && self.manual_id.starts_with("ble-");
        {
            let mut scan = radio.scan.lock().unwrap();
            self.v.candidates = scan.candidates.clone();
            scan.target = if selected {
                Some(self.manual_id.clone())
            } else if manual || self.v.config.trusted.iter().any(|t| t.auto && !t.paused) {
                Some(String::new())
            } else {
                None
            };
        }
        let Ok(pipe) = radio.ready.try_recv() else {
            return Ok(false);
        };
        radio.scan.lock().unwrap().target = None;
        self.manual_until = None;
        self.v.candidates.clear();
        let expected = if manual && !selected {
            std::mem::take(&mut self.manual_id)
        } else {
            String::new()
        };
        let auto = cfg!(windows) && !manual;
        let private = self.private.unwrap();
        let config = self.v.config.clone();
        let (tx, rx) = mpsc::channel();
        let socket = Arc::new(Mutex::new(AttemptSocket::default()));
        self.attempt = Some(Attempt {
            rx,
            socket,
            started: Instant::now(),
            auto: false,
        });
        self.v.phase = "connecting".into();
        thread::spawn(move || {
            let _ = tx.send(handshake(
                pipe,
                private,
                Ipv4Addr::UNSPECIFIED,
                cfg!(windows),
                expected,
                auto,
                config,
            ));
        });
        Ok(true)
    }
    fn backoff(&mut self) {
        self.retry = Instant::now() + Duration::from_secs([1, 2, 5, 10, 30][self.failures.min(4)]);
        if self.v.config.route == Route::Auto {
            self.retry = self.retry.max(Instant::now() + Duration::from_secs(5));
        }
        self.failures += 1;
    }
    fn poll(&mut self) -> Result<(), String> {
        if !self.v.config.enabled {
            return Ok(());
        }
        if self.v.config.route != Route::Bluetooth && Instant::now() >= self.next_check {
            self.next_check = Instant::now() + Duration::from_secs(3);
            if interfaces() != self.lan {
                if self
                    .session
                    .as_ref()
                    .is_some_and(|s| s.ch.stream.bluetooth())
                {
                    self.lan = interfaces();
                    return self.rebind();
                }
                return self.network();
            }
        }
        if let Some(d) = &mut self.discovery {
            let old = self.v.nearby.len();
            d.poll(&self.lan, &mut self.v);
            if self.v.nearby.len() > old
                && self.v.nearby.iter().any(|p| {
                    self.v.id < p.id
                        && self
                            .v
                            .config
                            .trust(&p.id)
                            .is_some_and(|t| t.auto && !t.paused)
                })
            {
                self.retry = Instant::now();
            }
        }
        if let Some(r) = &self.radio {
            self.v.radio = r.status.lock().unwrap().clone()
        }
        if let Some(s) = &mut self.session {
            if let Err(e) = s.tick(&mut self.v, &self.path) {
                let deliberate = e == "对方已断开";
                let second = self.v.peer.as_ref().is_some_and(|p| self.v.id > p.id);
                self.clear();
                self.failures = 0;
                self.backoff();
                if second {
                    self.retry += Duration::from_millis(800);
                }
                if deliberate {
                    self.retry = Instant::now() + Duration::from_secs(30);
                }
                return Err(e);
            }
            if self.v.phase == "connected" {
                self.failures = 0;
                if self.v.role != "local" || self.v.heartbeat_paused {
                    self.idle_since = Instant::now()
                }
                let offer = s.ch.stream.bluetooth()
                    && self.v.config.route == Route::Auto
                    && self.idle_since.elapsed() >= Duration::from_secs(5)
                    && s.started.elapsed() >= Duration::from_secs(30)
                    && self.v.peer.as_ref().is_some_and(|p| {
                        self.v
                            .config
                            .trust(&p.id)
                            .is_some_and(|t| t.auto && !t.paused)
                            && self.v.nearby.iter().any(|n| n.compatible && n.id == p.id)
                    });
                if offer != s.offered_lan {
                    s.ch.send(&Msg::LanAvailable(offer))?;
                    s.offered_lan = offer;
                }
                if offer && s.remote_lan && cfg!(windows) {
                    self.clear();
                    self.radio = None;
                    self.v.radio.clear();
                    self.retry = Instant::now();
                    self.radio_after = self.retry + Duration::from_secs(4);
                }
            } else {
                self.idle_since = Instant::now()
            }
        } else if let Some(a) = &self.attempt {
            let outcome = match a.rx.try_recv() {
                Ok(r) => r,
                Err(mpsc::TryRecvError::Empty) if !a.expired(Instant::now()) => return Ok(()),
                _ => Err("握手超时".into()),
            };
            let auto = a.auto;
            match outcome {
                Ok(e) => match Session::new(e, &mut self.v) {
                    Ok(session) => {
                        // The session now owns the handshake stream. Disarm cancellation only
                        // after all fallible session initialization has completed.
                        a.socket.lock().unwrap().handoff();
                        self.attempt.take();
                        self.session = Some(session);
                    }
                    Err(e) => {
                        self.clear();
                        self.backoff();
                        return Err(e);
                    }
                },
                Err(e) => {
                    self.attempt.take();
                    self.v.phase = "idle".into();
                    self.backoff();
                    if !auto || e.contains("身份") {
                        return Err(e);
                    }
                }
            }
        } else if self.poll_radio()? {
            return Ok(());
        } else if let Some((stream, ip)) = accept(&self.listeners, &self.lan) {
            self.begin(ip, Some(stream), String::new(), false)?;
        } else if Instant::now() >= self.retry
            && !self.listeners.is_empty()
            && !self.manual_until.is_some_and(|t| Instant::now() < t)
        {
            let list: Vec<_> = self
                .v
                .config
                .trusted
                .iter()
                .filter(|t| t.auto && !t.paused)
                .collect();
            // Give the lower identity the first dial, then alternate fallback attempts.
            if !list.is_empty() {
                let t = list[self.failures % list.len()];
                if t.id < self.v.id && self.failures == 0 {
                    self.failures = 1;
                    self.retry = Instant::now() + Duration::from_millis(1800);
                    return Ok(());
                }
                let ip = self
                    .v
                    .nearby
                    .iter()
                    .find(|p| p.id == t.id && p.compatible)
                    .map_or(t.ip, |p| p.ip);
                if allows(&self.lan, ip) {
                    self.begin(ip, None, t.id.clone(), true)?;
                } else {
                    self.backoff();
                }
            }
        }
        Ok(())
    }
}
fn entering_pair(was_pairing: bool, phase: &str) -> bool {
    !was_pairing && phase == "pair"
}

pub fn run(
    app: AppHandle,
    v: View,
    path: PathBuf,
    rx: mpsc::Receiver<Action>,
    view: Arc<Mutex<View>>,
) {
    let mut m = ManagerState {
        v,
        path,
        lan: vec![],
        discovery: None,
        listeners: vec![],
        private: None,
        attempt: None,
        session: None,
        retry: Instant::now(),
        failures: 0,
        radio: None,
        manual_id: String::new(),
        manual_until: None,
        radio_after: Instant::now(),
        idle_since: Instant::now(),
        next_check: Instant::now(),
    };
    let read_error = std::mem::take(&mut m.v.error);
    if let Err(e) = m.network() {
        m.v.error = e;
    }
    if !read_error.is_empty() {
        m.v.error = read_error;
    }
    let mut last = Instant::now() - Duration::from_secs(1);
    let mut prev = String::new();
    let mut was_pairing = false;
    let mut can_switch = false;
    let mut route = m.v.config.route;
    loop {
        let interval = if m.session.is_some() {
            2
        } else if m.v.config.enabled {
            40
        } else {
            1000
        };
        match rx.recv_timeout(Duration::from_millis(interval)) {
            Ok(Action::Stop) | Err(mpsc::RecvTimeoutError::Disconnected) => {
                m.close(false);
                break;
            }
            Ok(a) => {
                if let Err(e) = m.action(a) {
                    m.v.error = e
                }
            }
            _ => {}
        }
        if let Err(e) = m.poll() {
            m.v.error = e;
        }
        let v = &mut m.v;
        let name = v.peer.as_ref().map(|p| p.name.as_str()).unwrap_or("");
        let status = match (v.config.enabled, v.phase.as_str(), v.role.as_str()) {
            (_, _, _) if v.heartbeat_paused => "心跳延迟，已恢复本机控制".into(),
            (false, _, _) => "键鼠共享已关闭".into(),
            (_, "connecting" | "auth", _) => "正在建立加密连接".into(),
            (_, "pair", _) => format!("等待与 {name} 配对"),
            (_, "connected", "sending") => format!("正在控制 {name}"),
            (_, "connected", "receiving") => format!("正在被 {name} 控制"),
            (_, "connected", "pending") => "等待对方接受控制".into(),
            (_, "connected", _) => format!("已连接 {name} · 本机控制"),
            _ if v.config.route != Route::Lan => "正在查找附近设备".into(),
            _ if m.listeners.is_empty() => "服务不可用".into(),
            _ => "正在查找附近设备".into(),
        };
        let status = match &v.peer {
            Some(p) => format!(
                "{} · {status}",
                if p.ip.is_unspecified() {
                    "蓝牙"
                } else {
                    "局域网"
                }
            ),
            None if v.config.enabled && !v.radio.is_empty() => format!("{status} · {}", v.radio),
            _ => status,
        };
        let enabled = !v.heartbeat_paused
            && v.ready
            && v.remote_ready
            && (v.local.allows(v.remote) || v.role == "receiving");
        let show = entering_pair(was_pairing, &v.phase);
        was_pairing = v.phase == "pair";
        let changed = route != v.config.route || show || prev != status || enabled != can_switch;
        route = v.config.route;
        can_switch = enabled;
        if changed || last.elapsed() >= Duration::from_millis(100) {
            v.status = status.clone();
            *view.lock().unwrap() = v.clone();
            last = Instant::now();
            if changed {
                prev = status.clone();
                let handle = app.clone();
                let _ = app.run_on_main_thread(move || {
                    if show {
                        open(&handle);
                    }
                    if let Some(tray) = handle.tray_by_id("main") {
                        if let Ok(menu) = crate::build_menu(&handle) {
                            let _ = tray.set_menu(Some(menu));
                        }
                        let _ = tray.set_tooltip(Some(status));
                    }
                });
            }
        }
    }
}

#[cfg(test)]
mod attempt_tests {
    use super::*;
    use std::io::Read;

    fn socket_pair() -> (TcpStream, TcpStream) {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
        let client = TcpStream::connect(listener.local_addr().unwrap()).unwrap();
        let (server, _) = listener.accept().unwrap();
        (client, server)
    }

    fn attempt(socket: Arc<Mutex<AttemptSocket>>, started: Instant) -> Attempt {
        let (_tx, rx) = mpsc::channel();
        Attempt {
            rx,
            socket,
            started,
            auto: false,
        }
    }

    #[test]
    fn cancellation_before_registration_rejects_socket() {
        let (stream, mut peer) = socket_pair();
        let shared = Arc::new(Mutex::new(AttemptSocket::default()));
        let barrier = Arc::new(std::sync::Barrier::new(2));
        let worker_shared = shared.clone();
        let worker_barrier = barrier.clone();
        let worker = thread::spawn(move || {
            worker_barrier.wait();
            worker_barrier.wait();
            worker_shared.lock().unwrap().register(stream).is_err()
        });
        barrier.wait();
        drop(attempt(shared, Instant::now()));
        barrier.wait();
        assert!(worker.join().unwrap());
        peer.set_read_timeout(Some(Duration::from_secs(1))).unwrap();
        let mut byte = [0];
        assert_eq!(peer.read(&mut byte).unwrap(), 0);
    }

    #[test]
    fn cancellation_after_registration_interrupts_worker() {
        let (stream, mut peer) = socket_pair();
        let shared = Arc::new(Mutex::new(AttemptSocket::default()));
        shared.lock().unwrap().register(stream).unwrap();
        let mut worker_stream = shared
            .lock()
            .unwrap()
            .stream
            .as_ref()
            .unwrap()
            .try_clone()
            .unwrap();
        worker_stream
            .set_read_timeout(Some(Duration::from_secs(1)))
            .unwrap();
        let worker = thread::spawn(move || {
            let mut byte = [0];
            worker_stream.read(&mut byte).unwrap()
        });
        drop(attempt(shared, Instant::now()));
        assert_eq!(worker.join().unwrap(), 0);
        peer.set_read_timeout(Some(Duration::from_secs(1))).unwrap();
        let mut byte = [0];
        assert_eq!(peer.read(&mut byte).unwrap(), 0);
    }

    fn manager() -> ManagerState {
        let mut v = View::default();
        v.config.enabled = true;
        ManagerState {
            v,
            path: PathBuf::new(),
            lan: vec![(
                "192.168.1.1".parse().unwrap(),
                "255.255.255.0".parse().unwrap(),
            )],
            discovery: None,
            listeners: vec![TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap()],
            private: Some([7; 32]),
            attempt: None,
            session: None,
            retry: Instant::now(),
            failures: 0,
            radio: None,
            manual_id: String::new(),
            manual_until: None,
            radio_after: Instant::now(),
            idle_since: Instant::now(),
            next_check: Instant::now() + Duration::from_secs(60),
        }
    }

    fn incoming(m: &mut ManagerState) -> TcpStream {
        let (stream, peer) = socket_pair();
        // Simulate an accepted LAN address. All actual traffic stays on loopback.
        m.begin(
            "192.168.1.2".parse().unwrap(),
            Some(stream),
            String::new(),
            false,
        )
        .unwrap();
        peer.set_read_timeout(Some(Duration::from_secs(1))).unwrap();
        peer
    }

    #[test]
    fn timeout_drops_attempt_and_closes_socket() {
        let mut m = manager();
        for _ in 0..8 {
            let mut peer = incoming(&mut m);
            let a = m.attempt.as_mut().unwrap();
            let worker = Arc::downgrade(&a.socket);
            let deadline = Instant::now() + Duration::from_secs(1);
            while a.socket.lock().unwrap().stream.is_none() {
                assert!(Instant::now() < deadline);
                thread::sleep(Duration::from_millis(1));
            }
            a.started -= Duration::from_secs(6);
            assert_eq!(m.poll().unwrap_err(), "握手超时");
            assert!(m.attempt.is_none() && m.session.is_none());
            assert_eq!(m.v.phase, "idle");
            assert_eq!(peer.read(&mut [0]).unwrap(), 0);
            // The worker is the only remaining owner until the blocking handshake exits.
            while worker.upgrade().is_some() {
                assert!(Instant::now() < deadline);
                thread::sleep(Duration::from_millis(1));
            }
        }
    }

    #[test]
    fn successful_handoff_preserves_connection_and_allows_new_attempt() {
        let mut m = manager();
        let mut first = incoming(&mut m);
        m.close(false);
        assert_eq!(first.read(&mut [0]).unwrap(), 0);
        let peer = incoming(&mut m);
        let mut client = handshake(
            peer,
            [1; 32],
            Ipv4Addr::LOCALHOST,
            true,
            String::new(),
            false,
            Config::default(),
        )
        .unwrap();
        let deadline = Instant::now() + Duration::from_secs(1);
        while m.session.is_none() {
            m.poll().unwrap();
            assert!(Instant::now() < deadline);
            thread::sleep(Duration::from_millis(1));
        }
        assert!(m.attempt.is_none());
        client.channel.send(&Msg::Ping(42)).unwrap();
        loop {
            if let Some(msg) = m.session.as_mut().unwrap().ch.poll().unwrap() {
                assert_eq!(msg, Msg::Ping(42));
                break;
            }
            assert!(Instant::now() < deadline);
            thread::sleep(Duration::from_millis(1));
        }
        m.session.as_mut().unwrap().ch.send(&Msg::Pong(42)).unwrap();
        assert_eq!(client.channel.recv().unwrap(), Msg::Pong(42));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    struct Node(Session, View, PathBuf);
    impl Node {
        fn confirm(&mut self, remember: bool) {
            let token = self.1.token.clone();
            self.0.confirm(&mut self.1, token, remember).unwrap()
        }
        fn tick(&mut self) -> Result<(), String> {
            self.0.tick(&mut self.1, &self.2)
        }
        fn input(&self, i: Input) -> bool {
            self.0.control.as_ref().unwrap().simulate(i)
        }
        fn verify(&self) {
            for k in [41, 44] {
                for key in [224, 226, k] {
                    self.input(Input::Key(key, true));
                }
                for key in [k, 226, 224] {
                    self.input(Input::Key(key, false));
                }
            }
        }
        fn toggle(&self) {
            self.0.control.as_ref().unwrap().toggle()
        }
    }
    impl Drop for Node {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(&self.2);
        }
    }
    fn setup(a: Config, b: Config, auto: bool, expected: String) -> Result<(Node, Node), String> {
        let listener = TcpListener::bind("127.0.0.1:0").map_err(err)?;
        let addr = listener.local_addr().unwrap();
        let cfg = b.clone();
        let job = thread::spawn(move || {
            handshake(
                listener.accept().unwrap().0,
                [7; 32],
                Ipv4Addr::LOCALHOST,
                false,
                String::new(),
                false,
                cfg,
            )
        });
        let left = handshake(
            TcpStream::connect(addr).unwrap(),
            [1; 32],
            Ipv4Addr::LOCALHOST,
            true,
            expected,
            auto,
            a.clone(),
        );
        let right = job.join().unwrap();
        let node = |e: Established, config: Config, key: Key| -> Result<Node, String> {
            let mut v = View {
                id: id(&public(key)),
                config,
                ..View::default()
            };
            let path = std::env::temp_dir().join(format!("datap-test-{}.json", id(&random()?)));
            Ok(Node(Session::new(e, &mut v)?, v, path))
        };
        Ok((node(left?, a, [1; 32])?, node(right?, b, [7; 32])?))
    }
    fn pair() -> (Node, Node) {
        setup(Config::default(), Config::default(), false, String::new()).unwrap()
    }
    fn pump(a: &mut Node, b: &mut Node) {
        for _ in 0..12 {
            a.tick().unwrap();
            b.tick().unwrap();
            thread::sleep(Duration::from_millis(2));
        }
    }
    fn connected() -> (Node, Node) {
        let (mut a, mut b) = pair();
        assert_eq!(a.1.code, b.1.code);
        a.confirm(true);
        pump(&mut a, &mut b);
        assert!(a.0.control.is_none() && b.0.control.is_none());
        b.confirm(true);
        pump(&mut a, &mut b);
        assert_eq!(a.1.phase, "connected");
        assert_eq!(b.1.phase, "connected");
        assert_eq!(a.1.side.flip(), b.1.side);
        a.verify();
        b.verify();
        pump(&mut a, &mut b);
        assert!(a.1.ready && b.1.ready && a.1.remote_ready && b.1.remote_ready);
        (a, b)
    }
    #[test]
    fn trusted_lan_to_ble_reauthenticates_without_reclaiming() {
        let (a, b) = connected();
        let (client, server, relay) = ble::loopback();
        let cfg = b.1.config.clone();
        let job = thread::spawn(move || {
            handshake(
                server,
                [7; 32],
                Ipv4Addr::UNSPECIFIED,
                false,
                String::new(),
                false,
                cfg,
            )
        });
        let left = handshake(
            client,
            [1; 32],
            Ipv4Addr::UNSPECIFIED,
            true,
            b.1.id.clone(),
            true,
            a.1.config.clone(),
        )
        .unwrap();
        let right = job.join().unwrap().unwrap();
        assert!(left.auto && right.auto);
        let mut va = a.1.clone();
        let mut vb = b.1.clone();
        va.ready = false;
        vb.ready = false;
        let mut x = Node(Session::new(left, &mut va).unwrap(), va, a.2.clone());
        let mut y = Node(Session::new(right, &mut vb).unwrap(), vb, b.2.clone());
        pump(&mut x, &mut y);
        assert_eq!(x.1.phase, "connected");
        assert_eq!(x.1.role, "local");
        assert!(!x.1.ready && !y.1.ready);
        assert_eq!(x.1.config.trusted.len(), 1);
        assert_eq!(x.1.config.trusted[0].ip, Ipv4Addr::LOCALHOST);
        x.verify();
        y.verify();
        pump(&mut x, &mut y);
        x.toggle();
        pump(&mut x, &mut y);
        assert_eq!(x.1.role, "sending");
        x.toggle();
        pump(&mut x, &mut y);
        y.toggle();
        pump(&mut x, &mut y);
        assert_eq!(y.1.role, "sending");
        drop(x);
        drop(y);
        relay.join().unwrap();
    }
    #[test]
    fn trust_and_revoke() {
        let (a, b) = connected();
        let ca = a.1.config.clone();
        let cb = b.1.config.clone();
        let expected = b.1.id.clone();
        let (mut c, mut d) = setup(ca.clone(), cb.clone(), true, expected.clone()).unwrap();
        pump(&mut c, &mut d);
        assert_eq!(c.1.phase, "connected");
        assert!(!c.1.ready);
        assert!(setup(ca.clone(), Config::default(), true, expected).is_err());
        assert!(setup(ca, cb, true, "wrong".into()).is_err());
    }
    #[test]
    fn reject_and_expire() {
        let (mut a, mut b) = pair();
        assert!(a.0.confirm(&mut a.1, "stale".into(), true).is_err());
        a.0.started -= Duration::from_secs(61);
        assert!(a.tick().is_err());
        assert!(a.1.config.trusted.is_empty());
        a.0.close();
        assert!((0..50).any(|_| {
            thread::sleep(Duration::from_millis(2));
            b.tick().is_err()
        }));
        assert!(b.1.config.trusted.is_empty());
    }
    #[test]
    fn no_input_while_pairing() {
        let (mut a, mut b) = pair();
        a.0.ch.send(&Msg::Frame(1, 1, Input::Key(4, true))).unwrap();
        thread::sleep(Duration::from_millis(15));
        assert!(b.tick().is_err());
        assert!(Control::recorded().is_empty());
    }
    #[test]
    fn both_directions_and_recovery() {
        let (mut a, mut b) = connected();
        a.toggle();
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "sending");
        assert_eq!(b.1.role, "receiving");
        for input in [
            Input::Move(25, 12),
            Input::Scroll(2, -4),
            Input::Key(225, true),
            Input::Button(0, true),
        ] {
            assert!(a.input(input))
        }
        pump(&mut a, &mut b);
        assert!(!b.input(Input::Move(1, 0)));
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "local");
        assert_eq!(b.1.role, "local");
        let log = Control::recorded();
        assert!(log.ends_with(&[Input::Key(225, false), Input::Button(0, false)]));
        b.toggle();
        pump(&mut a, &mut b);
        assert_eq!(b.1.role, "local", "原控制端仍有物理按键按下，必须拒绝");
        a.input(Input::Key(225, false));
        a.input(Input::Button(0, false));
        b.toggle();
        pump(&mut a, &mut b);
        assert_eq!(b.1.role, "sending");
        b.input(Input::Key(4, true));
        pump(&mut a, &mut b);
        // Simulate silence without a pending Pong from the last pump restoring the link.
        a.0.probes.clear();
        a.0.last = Instant::now() - Duration::from_secs(2);
        assert!(a.tick().is_ok());
        assert!(a.1.heartbeat_paused);
        assert_eq!(a.1.role, "local");
        assert!(Control::recorded().contains(&Input::Key(4, false)));
    }
    #[test]
    fn simultaneous_requests() {
        let (mut a, mut b) = connected();
        a.toggle();
        b.toggle();
        pump(&mut a, &mut b);
        assert_ne!(a.1.role, b.1.role);
        assert!(matches!(
            (a.1.role.as_str(), b.1.role.as_str()),
            ("receiving", "sending") | ("sending", "receiving")
        ));
    }
    #[test]
    fn permissions_and_sequences() {
        let (mut a, mut b) = connected();
        b.1.local = Mode::Send;
        pump(&mut a, &mut b);
        a.toggle();
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "local");
        b.toggle();
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "receiving");
        let sid = 2 + u64::from(b.1.id < a.1.id);
        b.0.ch
            .send(&Msg::Frame(sid + 2, 1, Input::Key(4, true)))
            .unwrap();
        pump(&mut a, &mut b);
        assert!(!Control::recorded().contains(&Input::Key(4, true)));
        b.0.ch
            .send(&Msg::Frame(sid, 2, Input::Key(4, true)))
            .unwrap();
        thread::sleep(Duration::from_millis(15));
        assert!(a.tick().is_err());
    }

    #[test]
    fn heartbeat_and_layout() {
        let (mut a, mut b) = connected();
        a.0.layout(&mut a.1, &a.2, Side::Bottom).unwrap();
        a.0.ch.send(&Msg::Layout(Side::Top)).unwrap();
        let start = Instant::now();
        while start.elapsed() < Duration::from_millis(1300) {
            pump(&mut a, &mut b);
        }
        assert_eq!(b.1.side, Side::Top);
        assert_eq!(b.1.config.trusted[0].side, Side::Top);
        assert!(a.0.last.elapsed() < Duration::from_millis(500));
        assert!(b.0.last.elapsed() < Duration::from_millis(500));
    }

    #[test]
    fn heartbeat_matches_delayed_replies_once() {
        let (mut a, _b) = connected();
        let now = Instant::now();
        a.0.probes = std::collections::VecDeque::from([
            (1, now - DISCONNECT_AFTER),
            (2, now - Duration::from_millis(700)),
            (3, now - Duration::from_millis(400)),
            (4, now - Duration::from_millis(150)),
        ]);
        assert_eq!(a.0.acknowledge(1, now), None);
        assert_eq!(a.0.acknowledge(3, now), Some(400));
        for id in [2, 3, 5] {
            assert_eq!(a.0.acknowledge(id, now + PING_INTERVAL), None);
        }
        assert_eq!(a.0.last, now);
        assert_eq!(a.0.acknowledge(4, now + PING_INTERVAL), Some(400));
    }

    #[test]
    fn heartbeat_pause_recovers_without_reverification() {
        let (mut a, mut b) = connected();
        a.0.last = Instant::now() - RELEASE_AFTER;
        a.0.ping = Instant::now() - PING_INTERVAL;
        a.tick().unwrap();
        assert!(a.1.heartbeat_paused);
        a.toggle();
        a.tick().unwrap();
        assert_eq!(a.1.role, "local");
        // B receives a real probe and returns its encrypted Pong on loopback.
        pump(&mut a, &mut b);
        assert!(!a.1.heartbeat_paused);
        assert_eq!(a.1.role, "local");
        assert_eq!(a.1.verified, 3);
        assert!(a.1.ready && a.1.remote_ready);
        a.toggle();
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "sending");
        a.0.last = Instant::now() - DISCONNECT_AFTER;
        assert_eq!(a.tick().unwrap_err(), "心跳超时，已恢复本机控制");
    }

    #[test]
    fn only_new_pairing_prompts_open_the_window() {
        for phase in ["idle", "connecting", "auth", "connected"] {
            assert!(!entering_pair(false, phase));
        }
        assert!(entering_pair(false, "pair"));
        assert!(!entering_pair(true, "pair"));
    }
    #[test]
    fn ephemeral_and_state_mismatch() {
        let (mut a, mut b) = pair();
        a.confirm(false);
        b.confirm(false);
        pump(&mut a, &mut b);
        assert!(a.1.config.trusted.is_empty() && !a.2.exists());
        a.verify();
        b.verify();
        pump(&mut a, &mut b);
        a.toggle();
        pump(&mut a, &mut b);
        let sid = 2 + u64::from(a.1.id < b.1.id);
        a.0.ch.send(&Msg::State(sid, 0, [0; 32], 1)).unwrap();
        pump(&mut a, &mut b);
        assert_eq!(a.1.role, "local");
        assert_eq!(b.1.role, "local");
    }
}
