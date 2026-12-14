use super::*;
use mdns_sd::{IfKind, ServiceDaemon, ServiceEvent, ServiceInfo};
use std::net::{Ipv4Addr, SocketAddrV4, TcpListener, TcpStream, UdpSocket};
const SERVICE: &str = "_datap._tcp.local.";
pub type Lan = Vec<(Ipv4Addr, Ipv4Addr)>;
pub fn interfaces() -> Lan {
    let mut ips: Lan = if_addrs::get_if_addrs()
        .unwrap_or_default()
        .into_iter()
        .filter_map(|a| {
            if let if_addrs::IfAddr::V4(v) = a.addr {
                if v.ip.is_private() || v.ip.is_link_local() {
                    return Some((v.ip, v.netmask));
                }
            }
            None
        })
        .collect();
    ips.sort();
    ips.dedup();
    ips
}
pub fn allows(lan: &Lan, ip: Ipv4Addr) -> bool {
    (ip.is_private() || ip.is_link_local())
        && !lan.iter().any(|(a, _)| *a == ip)
        && lan.iter().any(|(a, m)| {
            u32::from(*m) != 0 && (u32::from(*a) ^ u32::from(ip)) & u32::from(*m) == 0
        })
}
pub struct Discovery {
    daemon: Option<ServiceDaemon>,
    events: Option<mdns_sd::Receiver<ServiceEvent>>,
    udp: Option<UdpSocket>,
    id: String,
    name: String,
    last_broadcast: Instant,
    seen: std::collections::HashMap<String, (Peer, Instant)>,
    last_log: Instant,
    full: String,
}
impl Drop for Discovery {
    fn drop(&mut self) {
        if let Some(daemon) = &self.daemon {
            if !self.full.is_empty() {
                let _ = daemon.unregister(&self.full);
            }
            let _ = daemon.shutdown();
        }
    }
}
impl Discovery {
    pub fn start(lan: &Lan, name: &str, id: &str) -> Result<Self, String> {
        let udp = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, PORT))
            .and_then(|u| {
                u.set_nonblocking(true)?;
                u.set_broadcast(true)?;
                Ok(u)
            })
            .map_err(|e| eprintln!("DaTap UDP {PORT} 发现启动失败：{e}"))
            .ok();
        let mdns = ServiceDaemon::new().map_err(err).and_then(|daemon| {
            let result = (|| -> Result<_, String> {
                daemon.disable_interface(IfKind::All).map_err(err)?;
                let mut ips = vec![];
                for (ip, _) in lan {
                    daemon
                        .enable_interface(IfKind::Addr((*ip).into()))
                        .map_err(err)?;
                    ips.push(std::net::IpAddr::V4(*ip));
                }
                let props = [
                    ("v", "1"),
                    ("name", name),
                    ("os", OS),
                    ("app", env!("CARGO_PKG_VERSION")),
                    ("id", id),
                ];
                let service = ServiceInfo::new(
                    SERVICE,
                    id,
                    &format!("datap-{id}.local."),
                    &ips[..],
                    PORT,
                    &props[..],
                )
                .map_err(err)?;
                let full = service.get_fullname().to_owned();
                let events = daemon.browse(SERVICE).map_err(err)?;
                daemon.register(service).map_err(err)?;
                Ok((daemon.clone(), events, full))
            })();
            if result.is_err() {
                let _ = daemon.shutdown();
            }
            result
        });
        let (daemon, events, full) = match mdns {
            Ok((d, e, f)) => (Some(d), Some(e), f),
            Err(e) => {
                eprintln!("DaTap mDNS 不可用：{e}");
                (None, None, String::new())
            }
        };
        if udp.is_none() && daemon.is_none() {
            return Err(format!("mDNS 与 UDP {PORT} 发现均不可用"));
        }
        eprintln!(
            "DaTap LAN discovery started: UDP={}, interfaces={}, mDNS={}",
            udp.is_some(),
            lan.len(),
            daemon.is_some()
        );
        Ok(Self {
            daemon,
            events,
            udp,
            id: id.into(),
            name: name.into(),
            last_broadcast: Instant::now() - Duration::from_secs(5),
            seen: std::collections::HashMap::new(),
            last_log: Instant::now() - Duration::from_secs(5),
            full,
        })
    }
    pub fn poll(&mut self, lan: &Lan, state: &mut View) {
        let mut refresh = false;
        let mut bytes = [0u8; 512];
        for _ in 0..8 {
            let Some(udp) = &self.udp else { break };
            let Ok((n, std::net::SocketAddr::V4(src))) = udp.recv_from(&mut bytes) else {
                break;
            };
            if lan.iter().any(|(ip, _)| ip == src.ip()) {
                continue;
            }
            let ad =
                parse_ad(&bytes[..n]).filter(|(id, _, _)| id != &self.id && allows(lan, *src.ip()));
            let Some((id, name, os)) = ad else {
                self.log("忽略无效、本机或非同网段的 UDP 公告");
                continue;
            };
            if self.seen.len() < 64 || self.seen.contains_key(&id) {
                refresh = true;
                let peer = Peer {
                    id: id.clone(),
                    name,
                    os,
                    ip: *src.ip(),
                    full: String::new(),
                    compatible: true,
                };
                if self.seen.insert(id, (peer, Instant::now())).is_none() {
                    self.log("收到同网段 UDP 设备公告");
                }
            }
        }
        if self.last_broadcast.elapsed() >= Duration::from_secs(5) {
            refresh = true;
            let packet = format!("DATAP1|{}|{}|{}", self.id, OS, self.name);
            if let Some(udp) = &self.udp {
                for (ip, mask) in lan {
                    let prefix = u32::from(*mask).count_ones();
                    if prefix == 0 || prefix >= 31 {
                        continue;
                    }
                    let b = u32::from(*ip) | !u32::from(*mask);
                    let dst = Ipv4Addr::from(b);
                    if let Err(e) = udp.send_to(packet.as_bytes(), SocketAddrV4::new(dst, PORT)) {
                        if self.last_log.elapsed() >= Duration::from_secs(5) {
                            eprintln!("DaTap UDP 广播发送失败：{e}");
                            self.last_log = Instant::now();
                        }
                    }
                }
            }
            self.last_broadcast = Instant::now();
        }
        for _ in 0..32 {
            let Some(event) = self
                .events
                .as_ref()
                .and_then(|events| events.try_recv().ok())
            else {
                break;
            };
            refresh = true;
            match event {
                ServiceEvent::ServiceRemoved(_, full) => state.nearby.retain(|p| p.full != full),
                ServiceEvent::ServiceResolved(info) => {
                    let get = |k: &str| info.get_property_val_str(k).unwrap_or("").to_owned();
                    let id = get("id");
                    let name = get("name");
                    let os = get("os");
                    if id.len() != 32
                        || !id.bytes().all(|b| b.is_ascii_hexdigit())
                        || id == state.id
                        || !valid_name(&name)
                        || !matches!(os.as_str(), "macos" | "windows")
                    {
                        if id != state.id {
                            self.log("忽略无效的 mDNS 设备记录");
                        }
                        continue;
                    }
                    let Some(ip) = info
                        .get_addresses_v4()
                        .into_iter()
                        .find(|ip| allows(lan, *ip))
                    else {
                        self.log("mDNS 设备没有同网段地址");
                        continue;
                    };
                    self.log("已解析同网段 mDNS 设备");
                    state.nearby.retain(|p| p.id != id);
                    if state.nearby.len() < 64 {
                        state.nearby.push(Peer {
                            id,
                            name,
                            os,
                            ip,
                            full: info.get_fullname().into(),
                            compatible: get("v") == "1" && info.get_port() == PORT,
                        });
                    }
                }
                _ => {}
            }
        }
        if refresh {
            self.merge_udp(&mut state.nearby, Instant::now());
        }
    }

    fn log(&mut self, message: &str) {
        if self.last_log.elapsed() >= Duration::from_secs(5) {
            eprintln!("DaTap 发现服务 {message}");
            self.last_log = Instant::now();
        }
    }

    // Keep independent lifetimes. A live mDNS record takes precedence over UDP.
    fn merge_udp(&mut self, nearby: &mut Vec<Peer>, now: Instant) {
        self.seen
            .retain(|_, (_, t)| now.duration_since(*t) < Duration::from_secs(15));
        nearby.retain(|p| !p.full.is_empty() || self.seen.contains_key(&p.id));
        for (peer, _) in self.seen.values() {
            if let Some(old) = nearby.iter_mut().find(|p| p.id == peer.id) {
                if old.full.is_empty()
                    && (old.ip != peer.ip || old.name != peer.name || old.os != peer.os)
                {
                    *old = peer.clone();
                }
            } else if nearby.len() < 64 {
                nearby.push(peer.clone());
            }
        }
    }
}
fn parse_ad(b: &[u8]) -> Option<(String, String, String)> {
    let s = std::str::from_utf8(b).ok()?;
    let mut p = s.splitn(4, '|');
    if p.next()? != "DATAP1" {
        return None;
    }
    let id = p.next()?.to_owned();
    let os = p.next()?.to_owned();
    let name = p.next()?.to_owned();
    if id.len() != 32
        || !id.bytes().all(|b| b.is_ascii_hexdigit())
        || !valid_name(&name)
        || !matches!(os.as_str(), "macos" | "windows")
    {
        return None;
    }
    Some((id, name, os))
}
pub fn bind(lan: &Lan) -> Result<Vec<TcpListener>, String> {
    let mut result = vec![];
    for (ip, _) in lan {
        let listener = TcpListener::bind((*ip, PORT))
            .map_err(|e| format!("无法监听 {ip}:{PORT}，请检查端口占用或防火墙。{e}"))?;
        listener.set_nonblocking(true).map_err(err)?;
        result.push(listener)
    }
    Ok(result)
}
pub fn accept(listeners: &[TcpListener], lan: &Lan) -> Option<(TcpStream, Ipv4Addr)> {
    for l in listeners {
        if let Ok((stream, std::net::SocketAddr::V4(a))) = l.accept() {
            if allows(lan, *a.ip()) {
                return Some((stream, *a.ip()));
            }
        }
    }
    None
}
#[test]
fn only_direct_lan() {
    let lan = vec![(
        "192.168.1.8".parse().unwrap(),
        "255.255.255.0".parse().unwrap(),
    )];
    assert!(allows(&lan, "192.168.1.2".parse().unwrap()));
    for ip in ["192.168.1.8", "192.168.2.2", "127.0.0.1", "8.8.8.8"] {
        assert!(!allows(&lan, ip.parse().unwrap()));
    }
}
#[test]
fn udp_announcement_validation_and_name_delimiter() {
    let id = "a".repeat(32);
    let p = format!("DATAP1|{id}|macos|hello|world");
    let (got, name, os) = parse_ad(p.as_bytes()).unwrap();
    assert_eq!(got, id);
    assert_eq!(name, "hello|world");
    assert_eq!(os, "macos");
    assert!(parse_ad(b"DATAP1|bad|linux|x").is_none());
    assert!(parse_ad(b"other|bad|macos|x").is_none());
}

#[test]
fn udp_expiry_and_mdns_removal_are_independent() {
    let now = Instant::now();
    let mut d = Discovery {
        daemon: None,
        events: None,
        udp: None,
        id: String::new(),
        name: String::new(),
        last_broadcast: now,
        last_log: now,
        seen: Default::default(),
        full: String::new(),
    };
    let mut peer = Peer {
        id: "a".repeat(32),
        name: "test".into(),
        os: "windows".into(),
        ip: Ipv4Addr::new(192, 168, 1, 2),
        full: String::new(),
        compatible: true,
    };
    d.seen.insert(peer.id.clone(), (peer.clone(), now));
    peer.full = "test._datap._tcp.local.".into();
    let mut nearby = vec![peer.clone()];
    d.merge_udp(&mut nearby, now);
    assert_eq!(nearby.len(), 1);
    assert_eq!(nearby[0].full, peer.full);
    nearby.clear(); // mDNS goodbye while UDP is still live
    d.merge_udp(&mut nearby, now + Duration::from_secs(14));
    assert_eq!(nearby.len(), 1);
    assert!(nearby[0].full.is_empty());
    d.merge_udp(&mut nearby, now + Duration::from_secs(15));
    assert!(nearby.is_empty());
    d.seen.insert(
        peer.id.clone(),
        (
            Peer {
                full: String::new(),
                ..peer.clone()
            },
            now,
        ),
    );
    nearby.push(peer);
    d.merge_udp(&mut nearby, now + Duration::from_secs(16));
    assert_eq!(nearby.len(), 1);
    assert!(d.seen.is_empty());
}

#[test]
#[ignore = "requires multicast on the loopback interface"]
fn mdns_loopback() {
    let lan = vec![(Ipv4Addr::LOCALHOST, Ipv4Addr::new(255, 0, 0, 0))];
    let a = Discovery::start(&lan, "DaTap A", "11111111111111111111111111111111").unwrap();
    let b = Discovery::start(&lan, "DaTap B", "22222222222222222222222222222222").unwrap();
    let started = Instant::now();
    let (mut found_a, mut found_b) = (false, false);
    while started.elapsed() < Duration::from_secs(5) {
        for (d, expected, found) in [(&a, "DaTap B", &mut found_b), (&b, "DaTap A", &mut found_a)] {
            if let Ok(ServiceEvent::ServiceResolved(info)) = d
                .events
                .as_ref()
                .unwrap()
                .recv_timeout(Duration::from_millis(25))
            {
                if info.get_property_val_str("name") == Some(expected)
                    && info.get_port() == PORT
                    && info.get_addresses_v4().contains(&Ipv4Addr::LOCALHOST)
                {
                    *found = true;
                }
            }
        }
        if found_a && found_b {
            println!("loopback discovery took {:?}", started.elapsed());
            return;
        }
    }
    panic!("loopback discovery failed: {found_a}, {found_b}")
}
