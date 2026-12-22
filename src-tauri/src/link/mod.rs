mod ble;
mod control;
mod discovery;
#[cfg(all(target_os = "macos", not(test)))]
mod macos;
mod manager;
mod protocol;
mod transport;
#[cfg(all(target_os = "macos", not(test)))]
use macos as platform;
#[cfg(all(windows, not(test)))]
mod windows;
use protocol::*;
use serde::{Deserialize, Serialize};
use std::{
    net::Ipv4Addr,
    path::PathBuf,
    sync::{mpsc, Arc, Mutex},
    thread,
    time::{Duration, Instant},
};
use tauri::{AppHandle, Manager, WebviewUrl, WebviewWindowBuilder};
use tauri_plugin_opener::OpenerExt;
#[cfg(all(windows, not(test)))]
use windows as platform;
const OS: &str = std::env::consts::OS;
fn err(e: impl std::fmt::Display) -> String {
    e.to_string()
}
fn valid_name(s: &str) -> bool {
    !s.trim().is_empty()
        && s.len() <= 96
        && !s
            .chars()
            .any(|c| c.is_control() || matches!(c,'\u{202a}'..='\u{202e}'|'\u{2066}'..='\u{2069}'))
}
#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Default)]
pub(crate) enum Side {
    Left,
    #[default]
    Right,
    Top,
    Bottom,
}
impl Side {
    fn flip(self) -> Self {
        match self {
            Self::Left => Self::Right,
            Self::Right => Self::Left,
            Self::Top => Self::Bottom,
            Self::Bottom => Self::Top,
        }
    }
}
#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Default)]
pub(crate) enum Mode {
    #[default]
    Both,
    Send,
    Receive,
}
impl Mode {
    fn allows(self, other: Self) -> bool {
        self != Self::Receive && other != Self::Send
    }
}
#[derive(Clone, Serialize, Deserialize, PartialEq)]
pub(crate) struct Options {
    name: String,
    mode: Mode,
    edge: bool,
    dwell: u16,
    speed: u16,
    reverse: bool,
    smart: bool,
    switch: u8,
    escape: u8,
    tips: bool,
}
impl Default for Options {
    fn default() -> Self {
        let name = hostname::get()
            .unwrap_or_default()
            .to_string_lossy()
            .into_owned();
        Self {
            name: if valid_name(&name) { name } else { OS.into() },
            mode: Mode::Both,
            edge: true,
            dwell: 100,
            speed: 100,
            reverse: false,
            smart: true,
            switch: 44,
            escape: 41,
            tips: true,
        }
    }
}
#[derive(Clone, Serialize, Deserialize)]
struct Trust {
    public: Key,
    paused: bool,
    id: String,
    name: String,
    os: String,
    auto: bool,
    mode: Mode,
    side: Side,
    ip: Ipv4Addr,
}
#[derive(Default, Clone, Copy, Serialize, Deserialize, PartialEq)]
pub(crate) enum Route {
    #[default]
    Lan,
    Auto,
    Bluetooth,
}
#[derive(Default, Clone, Serialize, Deserialize)]
struct Config {
    #[serde(default)]
    route: Route,
    enabled: bool,
    options: Options,
    trusted: Vec<Trust>,
}
impl Config {
    fn trust(&self, id: &str) -> Option<&Trust> {
        self.trusted.iter().find(|t| t.id == id)
    }
    fn mode(&self, id: &str) -> Mode {
        self.trust(id).map(|t| t.mode).unwrap_or(self.options.mode)
    }
    fn save(&self, path: &PathBuf) -> Result<(), String> {
        let tmp = path.with_extension("tmp");
        std::fs::write(&tmp, serde_json::to_vec_pretty(self).map_err(err)?).map_err(err)?;
        std::fs::rename(tmp, path).map_err(err)
    }
}
#[derive(Clone, Serialize)]
struct Peer {
    id: String,
    name: String,
    os: String,
    #[serde(skip)]
    full: String,
    ip: Ipv4Addr,
    compatible: bool,
}
#[derive(Clone, Default, Serialize)]
pub(crate) struct View {
    config: Config,
    id: String,
    radio: String,
    candidates: Vec<String>,
    rate: u32,
    gap_ms: u128,
    ips: Vec<Ipv4Addr>,
    nearby: Vec<Peer>,
    peer: Option<Peer>,
    phase: String,
    status: String,
    error: String,
    code: String,
    token: String,
    remaining: u64,
    confirmed: bool,
    rtt: u64,
    side: Side,
    remote: Mode,
    local: Mode,
    ready: bool,
    remote_ready: bool,
    heartbeat_paused: bool,
    verified: u8,
    hook: String,
    role: String,
}
#[derive(Deserialize)]
#[serde(tag = "action")]
pub(crate) enum Action {
    Enable { on: bool },
    Route { route: Route },
    PairBluetooth { id: String },
    Refresh,
    Connect { ip: Ipv4Addr, id: String },
    Confirm { token: String, trust: bool },
    Disconnect,
    Forget { id: String },
    Trust { id: String, auto: bool, mode: Mode },
    Set { options: Options },
    Layout { side: Side },
    Toggle,
    Permissions,
    Retry,
    Stop,
}
pub(crate) struct Link {
    tx: mpsc::Sender<Action>,
    done: Mutex<mpsc::Receiver<()>>,
    view: Arc<Mutex<View>>,
}
impl Link {
    pub fn shutdown(&self) {
        self.send(Action::Stop);
        let _ = self
            .done
            .lock()
            .unwrap()
            .recv_timeout(Duration::from_millis(900));
    }
    pub fn menu(&self) -> (bool, String, bool, Route) {
        let v = self.view.lock().unwrap();
        (
            v.config.enabled,
            v.status.clone(),
            !v.heartbeat_paused
                && v.ready
                && v.remote_ready
                && v.phase == "connected"
                && (v.local.allows(v.remote) || v.role == "receiving"),
            v.config.route,
        )
    }
    pub fn send(&self, a: Action) {
        let _ = self.tx.send(a);
    }
}
pub(crate) fn open(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("link") {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
        return;
    }
    let _ = WebviewWindowBuilder::new(app, "link", WebviewUrl::App("link.html".into()))
        .title("DaTap · 设备互联")
        .inner_size(760., 620.)
        .min_inner_size(660., 540.)
        .center()
        .build();
}
pub(crate) fn start(app: &AppHandle) -> Result<(), String> {
    let dir = app.path().app_config_dir().map_err(err)?;
    std::fs::create_dir_all(&dir).map_err(err)?;
    let path = dir.join("link.json");
    let mut state = View::default();
    if path.exists() {
        match std::fs::read(&path)
            .map_err(err)
            .and_then(|s| serde_json::from_slice(&s).map_err(err))
        {
            Ok(c) => state.config = c,
            Err(e) => state.error = format!("无法读取互联设置，已停用。{e}"),
        }
    }
    state.status = "键鼠共享已关闭".into();
    let view = Arc::new(Mutex::new(state.clone()));
    let (tx, rx) = mpsc::channel();
    let (finished, done) = mpsc::channel();
    app.manage(Link {
        done: Mutex::new(done),
        tx,
        view: view.clone(),
    });
    let app = app.clone();
    thread::spawn(move || {
        manager::run(app, state, path, rx, view);
        let _ = finished.send(());
    });
    Ok(())
}
#[tauri::command]
pub(crate) fn link_status(
    window: tauri::WebviewWindow,
    link: tauri::State<Link>,
) -> Result<View, String> {
    if window.label() != "link" {
        return Err("仅设备互联窗口可访问".into());
    }
    Ok(link.view.lock().unwrap().clone())
}
#[tauri::command]
pub(crate) fn link_action(
    window: tauri::WebviewWindow,
    link: tauri::State<Link>,
    request: Action,
) -> Result<(), String> {
    if window.label() != "link" {
        return Err("禁止访问".into());
    }
    if let Action::Set { options: o } = &request {
        if !valid_name(&o.name)
            || o.dwell > 500
            || !(50..=200).contains(&o.speed)
            || !matches!(o.switch, 44 | 58 | 59)
            || !matches!(o.escape, 41 | 68 | 69)
        {
            return Err("请检查设备名、快捷键和设置范围".into());
        }
    }
    if matches!(request, Action::Stop) {
        return Err("禁止操作".into());
    }
    if matches!(request, Action::Permissions) {
        #[cfg(target_os = "macos")]
        let url = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility";
        #[cfg(windows)]
        let url = "windowsdefender://network/";
        return window
            .app_handle()
            .opener()
            .open_url(url, None::<&str>)
            .map_err(err);
    }
    link.tx.send(request).map_err(err)
}
