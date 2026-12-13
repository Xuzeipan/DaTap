use super::*;
use mdns_sd::{IfKind, ServiceDaemon, ServiceEvent, ServiceInfo};
use std::net::{Ipv4Addr, TcpListener, TcpStream};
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
    daemon: ServiceDaemon,
    events: mdns_sd::Receiver<ServiceEvent>,
    full: String,
}
impl Drop for Discovery {
    fn drop(&mut self) {
        let _ = self.daemon.unregister(&self.full);
        let _ = self.daemon.shutdown();
    }
}
impl Discovery {
    pub fn start(lan: &Lan, name: &str, id: &str) -> Result<Self, String> {
        let daemon = ServiceDaemon::new().map_err(err)?;
        let result = (|| {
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
            Ok(Self {
                daemon: daemon.clone(),
                events,
                full,
            })
        })();
        if result.is_err() {
            let _ = daemon.shutdown();
        }
        result
    }
    pub fn poll(&self, lan: &Lan, state: &mut View) {
        for _ in 0..32 {
            let Ok(event) = self.events.try_recv() else {
                break;
            };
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
                        continue;
                    }
                    let Some(ip) = info
                        .get_addresses_v4()
                        .into_iter()
                        .find(|ip| allows(lan, *ip))
                    else {
                        continue;
                    };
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
    }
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
#[ignore = "requires multicast on the loopback interface"]
fn mdns_loopback() {
    let lan = vec![(Ipv4Addr::LOCALHOST, Ipv4Addr::new(255, 0, 0, 0))];
    let a = Discovery::start(&lan, "DaTap A", "11111111111111111111111111111111").unwrap();
    let b = Discovery::start(&lan, "DaTap B", "22222222222222222222222222222222").unwrap();
    let started = Instant::now();
    let (mut found_a, mut found_b) = (false, false);
    while started.elapsed() < Duration::from_secs(5) {
        for (d, expected, found) in [(&a, "DaTap B", &mut found_b), (&b, "DaTap A", &mut found_a)] {
            if let Ok(ServiceEvent::ServiceResolved(info)) =
                d.events.recv_timeout(Duration::from_millis(25))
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
