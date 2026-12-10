mod updates;

use std::{
    collections::HashMap,
    fs,
    path::{Component, Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc::{self, RecvTimeoutError},
        Mutex,
    },
    time::{Duration, Instant},
};

use base64::{engine::general_purpose::STANDARD, Engine as _};
use rdev::{listen, Button, EventType, Key};
use serde::{Deserialize, Serialize};
use tauri::{
    menu::{CheckMenuItem, IsMenuItem, Menu, MenuItem, Submenu},
    tray::TrayIconBuilder,
    AppHandle, Emitter, LogicalSize, Manager, PhysicalPosition, WebviewUrl, WebviewWindowBuilder,
    Wry,
};
use tauri_plugin_autostart::{MacosLauncher, ManagerExt as AutostartExt};
use tauri_plugin_opener::OpenerExt;
use tauri_plugin_window_state::{StateFlags, WindowExt as WindowStateExt};

#[cfg(target_os = "macos")]
#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    fn CGPreflightListenEventAccess() -> bool;
}

#[tauri::command]
fn check_input_permission() -> bool {
    #[cfg(target_os = "macos")]
    {
        unsafe { CGPreflightListenEventAccess() }
    }
    #[cfg(not(target_os = "macos"))]
    {
        true
    }
}

#[tauri::command]
fn open_input_settings(app: AppHandle) {
    #[cfg(target_os = "macos")]
    {
        let _ = app.opener().open_url(
            "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
            None::<&str>,
        );
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = app;
    }
}

/// 内置宠物列表（保留 "__builtin__:" 前缀；用户目录里以 "__" 开头的文件夹会被忽略）
const BUILTIN_PETS: &[(&str, &str)] = &[
    ("__builtin__:default", "默认 · 小黑影猫"),
    ("__builtin__:ggbond", "默认 · 猪猪侠"),
];
const BASE_W: f64 = 420.0;
const BASE_H: f64 = 315.0;
const SIZE_PRESETS: &[(&str, &str, u32)] = &[
    ("size:50", "迷你 (50%)", 50),
    ("size:65", "小号 (65%)", 65),
    ("size:80", "中号 (80%)", 80),
    ("size:100", "标准 (100%)", 100),
    ("size:120", "大号 (120%)", 120),
];
const MAX_IMG: u64 = 4 * 1024 * 1024; // 单张上限
const MAX_TOTAL: u64 = 24 * 1024 * 1024; // 整个宠物包上限
const MAX_KEY_FRAMES: usize = 16;
const MOUSE_INTERVAL: Duration = Duration::from_millis(25); // ≈40Hz，顺滑追踪桌面鼠标

/// 托盘「跟随键鼠」
static LISTENING: AtomicBool = AtomicBool::new(true);
/// 窗口被隐藏
static HIDDEN: AtomicBool = AtomicBool::new(false);
/// 监听启动失败的原因（前端启动时查询，避免错过早期事件）
static LISTEN_ERROR: Mutex<Option<String>> = Mutex::new(None);

#[derive(Clone, Serialize)]
struct MousePayload {
    x: f64,
    y: f64,
    nx: f64,
    ny: f64,
}

#[derive(Clone, Serialize)]
struct MouseBtnPayload {
    button: &'static str,
    down: bool,
}

// ---------- 宠物 manifest（强类型解析 + 校验，兼容经典姿态包与桌面视角包） ----------
#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Manifest {
    name: Option<String>,
    mode: Option<String>,
    states: Option<States>,
    desk: Option<DeskAssets>,
    keyboard: Option<KeyboardQuad>,
    mouse: Option<MouseCfg>,
    key_hold_ms: Option<u32>,
    idle_to_sleep_sec: Option<u32>,
}

#[derive(Serialize, Deserialize)]
struct KeyboardQuad {
    esc: [f64; 2],
    backspace: [f64; 2],
    lctrl: [f64; 2],
}

#[derive(Serialize, Deserialize)]
struct States {
    idle: String,
    key: Vec<String>,
    mouse: String,
    sleep: Option<String>,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DeskAssets {
    body: String,
    tap_left: Option<String>,
    tap_right: Option<String>,
    mouse_left: Option<String>,
    mouse_right: Option<String>,
    sleep: Option<String>,
    mouse_paw: Option<String>,
    key_paw: Option<String>,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct MouseCfg {
    max_offset_px: Option<f64>,
    max_tilt_deg: Option<f64>,
}

impl Manifest {
    fn validate(&self) -> Result<(), String> {
        if self.mode.as_deref() == Some("desk") {
            if self.desk.is_none() {
                return Err("desk 模式缺少 desk 素材配置".into());
            }
            return Ok(());
        }
        let s = self
            .states
            .as_ref()
            .ok_or_else(|| "manifest 缺少 states 配置".to_string())?;
        let n = s.key.len();
        if n == 0 || n > MAX_KEY_FRAMES {
            return Err(format!("states.key 需要 1~{MAX_KEY_FRAMES} 张图"));
        }
        Ok(())
    }

    fn files(&self) -> Vec<&String> {
        let mut v = Vec::new();
        if let Some(d) = &self.desk {
            v.push(&d.body);
            if let Some(x) = &d.tap_left {
                v.push(x);
            }
            if let Some(x) = &d.tap_right {
                v.push(x);
            }
            if let Some(x) = &d.mouse_left {
                v.push(x);
            }
            if let Some(x) = &d.mouse_right {
                v.push(x);
            }
            if let Some(x) = &d.mouse_paw {
                v.push(x);
            }
            if let Some(x) = &d.key_paw {
                v.push(x);
            }
            if let Some(x) = &d.sleep {
                v.push(x);
            }
        }
        if let Some(s) = &self.states {
            v.push(&s.idle);
            v.push(&s.mouse);
            v.extend(s.key.iter());
            if let Some(x) = &s.sleep {
                v.push(x);
            }
        }
        v
    }
}

#[derive(Serialize)]
struct LoadedPet {
    manifest: Manifest,
    images: HashMap<String, String>,
}

// ---------- 全局键鼠监听 ----------
enum Input {
    KeyDown(&'static str),
    KeyUp(&'static str),
    Move(f64, f64),
    MouseBtn(&'static str, bool),
}

/// 将物理按键映射为前端小键盘的键位 ID（仅实时透传给本地窗口渲染按键动画，不存储不上传）
fn key_id(k: Key) -> &'static str {
    match k {
        Key::Escape => "Escape",
        Key::BackQuote => "BackQuote",
        Key::Num1 => "Num1",
        Key::Num2 => "Num2",
        Key::Num3 => "Num3",
        Key::Num4 => "Num4",
        Key::Num5 => "Num5",
        Key::Num6 => "Num6",
        Key::Num7 => "Num7",
        Key::Num8 => "Num8",
        Key::Num9 => "Num9",
        Key::Num0 => "Num0",
        Key::Minus => "Minus",
        Key::Equal => "Equal",
        Key::Backspace => "Backspace",
        Key::Tab => "Tab",
        Key::KeyQ => "KeyQ",
        Key::KeyW => "KeyW",
        Key::KeyE => "KeyE",
        Key::KeyR => "KeyR",
        Key::KeyT => "KeyT",
        Key::KeyY => "KeyY",
        Key::KeyU => "KeyU",
        Key::KeyI => "KeyI",
        Key::KeyO => "KeyO",
        Key::KeyP => "KeyP",
        Key::LeftBracket => "LeftBracket",
        Key::RightBracket => "RightBracket",
        Key::BackSlash => "BackSlash",
        Key::CapsLock => "CapsLock",
        Key::KeyA => "KeyA",
        Key::KeyS => "KeyS",
        Key::KeyD => "KeyD",
        Key::KeyF => "KeyF",
        Key::KeyG => "KeyG",
        Key::KeyH => "KeyH",
        Key::KeyJ => "KeyJ",
        Key::KeyK => "KeyK",
        Key::KeyL => "KeyL",
        Key::SemiColon => "SemiColon",
        Key::Quote => "Quote",
        Key::Return => "Return",
        Key::ShiftLeft => "ShiftLeft",
        Key::KeyZ => "KeyZ",
        Key::KeyX => "KeyX",
        Key::KeyC => "KeyC",
        Key::KeyV => "KeyV",
        Key::KeyB => "KeyB",
        Key::KeyN => "KeyN",
        Key::KeyM => "KeyM",
        Key::Comma => "Comma",
        Key::Dot => "Dot",
        Key::Slash => "Slash",
        Key::ShiftRight => "ShiftRight",
        Key::ControlLeft => "ControlLeft",
        Key::Alt => "AltLeft",
        Key::MetaLeft => "MetaLeft",
        Key::Space => "Space",
        Key::MetaRight => "MetaRight",
        Key::AltGr => "AltRight",
        Key::ControlRight => "ControlRight",
        Key::UpArrow => "UpArrow",
        Key::DownArrow => "DownArrow",
        Key::LeftArrow => "LeftArrow",
        Key::RightArrow => "RightArrow",
        _ => "Other",
    }
}

fn screen_bounds(app: &AppHandle) -> (f64, f64) {
    if let Some(win) = app.get_webview_window("pet") {
        if let Ok(Some(m)) = win.primary_monitor() {
            let size = m.size();
            #[cfg(target_os = "macos")]
            {
                let s = m.scale_factor();
                return ((size.width as f64 / s).max(1.0), (size.height as f64 / s).max(1.0));
            }
            #[cfg(not(target_os = "macos"))]
            {
                return ((size.width as f64).max(1.0), (size.height as f64).max(1.0));
            }
        }
    }
    (1440.0, 900.0)
}

fn set_listen_error(app: &AppHandle, msg: String) {
    eprintln!("input listener stopped: {msg}");
    if let Ok(mut g) = LISTEN_ERROR.lock() {
        *g = Some(msg.clone());
    }
    let _ = app.emit_to("pet", "pet://listen-error", msg);
}

fn start_input_listener(app: AppHandle) {
    let (tx, rx) = mpsc::channel::<Input>();
    let (screen_w, screen_h) = screen_bounds(&app);

    // 发送线程：鼠标限频到 ~40Hz，并在停止移动后补发最后一个位置
    let emit_app = app.clone();
    std::thread::spawn(move || {
        let mut last_emit: Option<Instant> = None;
        let mut pending: Option<(f64, f64)> = None;
        loop {
            let timeout = match (pending, last_emit) {
                (Some(_), Some(t)) => MOUSE_INTERVAL.saturating_sub(t.elapsed()),
                (Some(_), None) => Duration::ZERO,
                (None, _) => Duration::from_secs(3600),
            };
            match rx.recv_timeout(timeout) {
                Ok(Input::KeyDown(code)) => {
                    let _ = emit_app.emit_to("pet", "pet://key-down", code);
                    let _ = emit_app.emit_to("pet", "pet://key", ());
                }
                Ok(Input::KeyUp(code)) => {
                    let _ = emit_app.emit_to("pet", "pet://key-up", code);
                }
                Ok(Input::MouseBtn(button, down)) => {
                    let _ = emit_app.emit_to("pet", "pet://mouse-btn", MouseBtnPayload { button, down });
                }
                Ok(Input::Move(x, y)) => pending = Some((x, y)),
                Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => break,
            }
            if let Some((x, y)) = pending {
                if last_emit.map_or(true, |t| t.elapsed() >= MOUSE_INTERVAL) {
                    last_emit = Some(Instant::now());
                    pending = None;
                    let nx = (x / screen_w).clamp(0.0, 1.0);
                    let ny = (y / screen_h).clamp(0.0, 1.0);
                    let _ = emit_app.emit_to("pet", "pet://mouse", MousePayload { x, y, nx, ny });
                }
            }
        }
    });

    // 钩子线程：回调里只做判断和投递，不做序列化、不碰 WebView
    std::thread::spawn(move || {
        // 记录当前按下的键及其时间戳；超过 3 秒未收到松开事件则自动过期，避免漏发 KeyRelease 导致卡键
        let mut down: Vec<(Key, Instant)> = Vec::new();
        let result = listen(move |event| {
            let now = Instant::now();
            if let EventType::KeyRelease(k) = event.event_type {
                down.retain(|(d, _)| *d != k);
                if LISTENING.load(Ordering::Relaxed) && !HIDDEN.load(Ordering::Relaxed) {
                    let _ = tx.send(Input::KeyUp(key_id(k)));
                }
                return;
            }
            if !LISTENING.load(Ordering::Relaxed) || HIDDEN.load(Ordering::Relaxed) {
                return;
            }
            match event.event_type {
                EventType::KeyPress(k) => {
                    down.retain(|(d, t)| {
                        let keep = now.duration_since(*t) < Duration::from_secs(3);
                        if !keep {
                            let _ = tx.send(Input::KeyUp(key_id(*d)));
                        }
                        keep
                    });
                    if !down.iter().any(|(d, _)| *d == k) {
                        if down.len() >= 16 {
                            for (d, _) in down.drain(..) {
                                let _ = tx.send(Input::KeyUp(key_id(d)));
                            }
                        }
                        down.push((k, now));
                        let _ = tx.send(Input::KeyDown(key_id(k)));
                    }
                }
                EventType::MouseMove { x, y } => {
                    let _ = tx.send(Input::Move(x, y));
                }
                EventType::ButtonPress(b) => {
                    let btn = match b {
                        Button::Left => "left",
                        Button::Right => "right",
                        _ => "other",
                    };
                    let _ = tx.send(Input::MouseBtn(btn, true));
                }
                EventType::ButtonRelease(b) => {
                    let btn = match b {
                        Button::Left => "left",
                        Button::Right => "right",
                        _ => "other",
                    };
                    let _ = tx.send(Input::MouseBtn(btn, false));
                }
                _ => {}
            }
        });
        if let Err(e) = result {
            set_listen_error(&app, format!("{e:?}"));
        }
    });
}

#[tauri::command]
fn listener_error() -> Option<String> {
    LISTEN_ERROR.lock().ok().and_then(|g| g.clone())
}

// ---------- 宠物文件夹 ----------
fn pets_dir(app: &AppHandle) -> Result<PathBuf, String> {
    let dir = app
        .path()
        .app_data_dir()
        .map_err(|e| e.to_string())?
        .join("pets");
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    dir.canonicalize().map_err(|e| e.to_string())
}

fn valid_name(s: &str) -> bool {
    let mut c = Path::new(s).components();
    matches!((c.next(), c.next()), (Some(Component::Normal(_)), None))
        && !s.starts_with('.')
        && !s.chars().any(|ch| matches!(ch, '/' | '\\' | ':'))
}

fn safe_join(base: &Path, name: &str) -> Result<PathBuf, String> {
    if !valid_name(name) {
        return Err(format!("非法文件名：{name}"));
    }
    let p = base
        .join(name)
        .canonicalize()
        .map_err(|e| format!("{name}: {e}"))?;
    if !p.starts_with(base) {
        return Err(format!("路径越界：{name}"));
    }
    Ok(p)
}

fn scan_pets(app: &AppHandle) -> Vec<String> {
    let Ok(dir) = pets_dir(app) else { return vec![] };
    let Ok(rd) = fs::read_dir(&dir) else { return vec![] };
    let mut v: Vec<String> = rd
        .flatten()
        .filter(|e| e.path().join("manifest.json").is_file())
        .filter_map(|e| e.file_name().into_string().ok())
        .filter(|id| valid_name(id) && !id.starts_with("__"))
        .collect();
    v.sort();
    v
}

fn mime_of(f: &str) -> Result<&'static str, String> {
    let ext = f.rsplit('.').next().unwrap_or("").to_lowercase();
    match ext.as_str() {
        "png" => Ok("image/png"),
        "webp" => Ok("image/webp"),
        _ => Err(format!("只支持 png / webp：{f}")),
    }
}

#[tauri::command]
fn load_pet(app: AppHandle, id: String) -> Result<LoadedPet, String> {
    if !valid_name(&id) || id.starts_with("__") {
        return Err("invalid pet id".into());
    }
    let root = pets_dir(&app)?;
    let dir = safe_join(&root, &id)?;
    let text = fs::read_to_string(safe_join(&dir, "manifest.json")?).map_err(|e| e.to_string())?;
    let manifest: Manifest =
        serde_json::from_str(&text).map_err(|e| format!("manifest.json 格式错误：{e}"))?;
    manifest.validate()?;

    let mut images = HashMap::new();
    let mut total = 0u64;
    for f in manifest.files() {
        if images.contains_key(f) {
            continue;
        }
        let mime = mime_of(f)?;
        let path = safe_join(&dir, f)?;
        let len = fs::metadata(&path).map_err(|e| e.to_string())?.len();
        if len > MAX_IMG {
            return Err(format!("图片超过 4 MB：{f}"));
        }
        total += len;
        if total > MAX_TOTAL {
            return Err("宠物包图片合计超过 24 MB".into());
        }
        let bytes = fs::read(&path).map_err(|e| e.to_string())?;
        images.insert(
            f.clone(),
            format!("data:{mime};base64,{}", STANDARD.encode(bytes)),
        );
    }
    Ok(LoadedPet { manifest, images })
}

#[tauri::command]
fn save_pet_pack(
    app: AppHandle,
    id: String,
    manifest: Manifest,
    images: HashMap<String, String>,
) -> Result<(), String> {
    if !valid_name(&id) || id.starts_with("__") {
        return Err("宠物 ID 只能包含普通文件名字符，且不能以 . 或 __ 开头".into());
    }
    manifest.validate()?;

    let root = pets_dir(&app)?;
    let target_dir = root.join(&id);
    fs::create_dir_all(&target_dir).map_err(|e| e.to_string())?;
    let dir = target_dir.canonicalize().map_err(|e| e.to_string())?;
    if !dir.starts_with(&root) {
        return Err("路径越界".into());
    }

    let mut total = 0u64;
    for file in manifest.files() {
        if !valid_name(file) {
            return Err(format!("非法图片文件名：{file}"));
        }
        let _ = mime_of(file)?;
        let data_url = images
            .get(file)
            .ok_or_else(|| format!("缺少图片数据：{file}"))?;
        let b64 = data_url
            .split_once("base64,")
            .map(|(_, s)| s)
            .unwrap_or(data_url.as_str());
        let bytes = STANDARD
            .decode(b64)
            .map_err(|e| format!("图片解码失败 {file}: {e}"))?;
        let len = bytes.len() as u64;
        if len > MAX_IMG {
            return Err(format!("图片超过 4 MB：{file}"));
        }
        total += len;
        if total > MAX_TOTAL {
            return Err("宠物包图片合计超过 24 MB".into());
        }
        fs::write(dir.join(file), bytes).map_err(|e| format!("写入失败 {file}: {e}"))?;
    }

    let manifest_json =
        serde_json::to_string_pretty(&manifest).map_err(|e| format!("序列化 manifest 失败：{e}"))?;
    fs::write(dir.join("manifest.json"), manifest_json).map_err(|e| e.to_string())?;

    // 自动刷新托盘宠物列表并切换到新宠物
    if let (Some(tray), Ok(menu)) = (app.tray_by_id("main"), build_menu(&app)) {
        let _ = tray.set_menu(Some(menu));
    }
    let _ = app.emit_to("pet", "pet://switch", &id);
    Ok(())
}

#[tauri::command]
async fn confirm_wizard_close(
    window: tauri::WebviewWindow,
    app: AppHandle,
) -> Result<bool, String> {
    use tauri_plugin_dialog::{DialogExt, MessageDialogButtons};
    if window.label() != "wizard" {
        return Err("仅供向导使用".into());
    }
    Ok(app
        .dialog()
        .message("作品尚未保存，关闭后会丢失本次修改。确定放弃吗？")
        .title("DaTap · 未保存作品")
        .buttons(MessageDialogButtons::OkCancelCustom(
            "放弃并关闭".into(),
            "返回保存".into(),
        ))
        .blocking_show())
}

fn open_wizard_window(app: &AppHandle) {
    updates::with_wizard(app, || {
        if let Some(w) = app.get_webview_window("wizard") {
            let _ = w.show();
            let _ = w.set_focus();
            return;
        }
        let _ = WebviewWindowBuilder::new(app, "wizard", WebviewUrl::App("wizard.html".into()))
            .title("DaTap · 创建宠物向导")
            .inner_size(720.0, 660.0)
            .min_inner_size(640.0, 560.0)
            .resizable(true)
            .center()
            .build();
    });
}

// ---------- 托盘 ----------
fn build_menu(app: &AppHandle) -> tauri::Result<Menu<Wry>> {
    let toggle = MenuItem::with_id(app, "toggle", "显示 / 隐藏", true, None::<&str>)?;
    let listen_item = CheckMenuItem::with_id(
        app,
        "listen",
        "跟随键鼠",
        true,
        LISTENING.load(Ordering::Relaxed),
        None::<&str>,
    )?;

    let mut pet_items = Vec::new();
    for &(id, label) in BUILTIN_PETS {
        pet_items.push(MenuItem::with_id(
            app,
            format!("pet:{id}"),
            label,
            true,
            None::<&str>,
        )?);
    }
    for id in scan_pets(app) {
        pet_items.push(MenuItem::with_id(
            app,
            format!("pet:{id}"),
            &id,
            true,
            None::<&str>,
        )?);
    }
    let pet_refs: Vec<&dyn IsMenuItem<Wry>> =
        pet_items.iter().map(|i| i as &dyn IsMenuItem<Wry>).collect();
    let pets_menu = Submenu::with_items(app, "切换宠物", true, &pet_refs)?;

    let cur_pct = current_size_pct(app);
    let mut size_items = Vec::new();
    for &(id, label, pct) in SIZE_PRESETS {
        size_items.push(CheckMenuItem::with_id(
            app,
            id,
            label,
            true,
            cur_pct == pct,
            None::<&str>,
        )?);
    }
    let size_refs: Vec<&dyn IsMenuItem<Wry>> =
        size_items.iter().map(|i| i as &dyn IsMenuItem<Wry>).collect();
    let size_menu = Submenu::with_items(app, "宠物大小", true, &size_refs)?;

    let wizard = MenuItem::with_id(app, "wizard", "创建宠物向导…", true, None::<&str>)?;
    let updates_item =
        MenuItem::with_id(app, "updates", "关于 DaTap / 检查更新…", true, None::<&str>)?;
    let refresh = MenuItem::with_id(app, "refresh", "刷新宠物列表", true, None::<&str>)?;
    let folder = MenuItem::with_id(app, "folder", "打开宠物文件夹", true, None::<&str>)?;
    let autostart_on = app.autolaunch().is_enabled().unwrap_or(false);
    let autostart = CheckMenuItem::with_id(
        app,
        "autostart",
        "开机自启",
        true,
        autostart_on,
        None::<&str>,
    )?;
    #[cfg(target_os = "macos")]
    let perm = MenuItem::with_id(app, "perm", "输入监控授权指引…", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "退出", true, None::<&str>)?;

    let mut items: Vec<&dyn IsMenuItem<Wry>> = vec![
        &toggle,
        &listen_item,
        &size_menu,
        &pets_menu,
        &wizard,
        &updates_item,
        &refresh,
        &folder,
        &autostart,
    ];
    #[cfg(target_os = "macos")]
    items.push(&perm);
    items.push(&quit);
    Menu::with_items(app, &items)
}

fn on_menu(app: &AppHandle, id: &str) {
    match id {
        "quit" => {
            if app.get_webview_window("wizard").is_some() {
                open_wizard_window(app);
                let _ = app.emit_to("wizard", "wizard-exit-blocked", ());
            } else if !updates::installing(app) {
                app.exit(0);
            }
        }
        "updates" => {
            if updates::open(app).is_ok() {
                let app = app.clone();
                tauri::async_runtime::spawn(async move {
                    updates::check(app).await;
                });
            }
        }
        "toggle" => {
            if let Some(w) = app.get_webview_window("pet") {
                if w.is_visible().unwrap_or(false) {
                    HIDDEN.store(true, Ordering::Relaxed);
                    let _ = w.hide();
                } else {
                    HIDDEN.store(false, Ordering::Relaxed);
                    let _ = w.show();
                }
            }
        }
        "listen" => {
            let on = !LISTENING.load(Ordering::Relaxed);
            LISTENING.store(on, Ordering::Relaxed);
            let _ = app.emit_to("pet", "pet://listening", on);
        }
        "wizard" => {
            open_wizard_window(app);
        }
        "refresh" => {
            if let (Some(tray), Ok(menu)) = (app.tray_by_id("main"), build_menu(app)) {
                let _ = tray.set_menu(Some(menu));
            }
        }
        "folder" => {
            if let Ok(d) = pets_dir(app) {
                let _ = app.opener().open_path(d.to_string_lossy(), None::<&str>);
            }
        }
        "autostart" => {
            let mgr = app.autolaunch();
            let enabled = mgr.is_enabled().unwrap_or(false);
            let res = if enabled { mgr.disable() } else { mgr.enable() };
            if let Err(e) = res {
                eprintln!("autostart toggle failed: {e}");
                // 失败时重建菜单把勾选状态还原回去
                if let (Some(tray), Ok(menu)) = (app.tray_by_id("main"), build_menu(app)) {
                    let _ = tray.set_menu(Some(menu));
                }
            }
        }
        "perm" => {
            let _ = app.opener().open_url(
                "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
                None::<&str>,
            );
        }
        id if id.starts_with("size:") => {
            if let Ok(pct) = id[5..].parse::<u32>() {
                apply_pet_size(app, pct);
                if let (Some(tray), Ok(menu)) = (app.tray_by_id("main"), build_menu(app)) {
                    let _ = tray.set_menu(Some(menu));
                }
            }
        }
        id if id.starts_with("pet:") => {
            let _ = app.emit_to("pet", "pet://switch", &id[4..]);
        }
        _ => {}
    }
}

fn build_tray(app: &AppHandle) -> tauri::Result<()> {
    let menu = build_menu(app)?;
    #[cfg(target_os = "macos")]
    let builder = TrayIconBuilder::with_id("main")
        .menu(&menu)
        .on_menu_event(|app, event| on_menu(app, event.id.as_ref()))
        .icon_templated(tauri::include_image!("icons/tray.png"));
    #[cfg(not(target_os = "macos"))]
    let builder = {
        let mut b = TrayIconBuilder::with_id("main")
            .menu(&menu)
            .on_menu_event(|app, event| on_menu(app, event.id.as_ref()));
        if let Some(icon) = app.default_window_icon() {
            b = b.icon(icon.clone());
        }
        b
    };
    builder.build(app)?;
    Ok(())
}

/// 返回当前窗口最接近的尺寸预设百分比
fn current_size_pct(app: &AppHandle) -> u32 {
    if let Some(w) = app.get_webview_window("pet") {
        if let (Ok(size), Ok(scale)) = (w.inner_size(), w.scale_factor()) {
            let logical_w = size.width as f64 / scale;
            let pct = (logical_w / BASE_W * 100.0).round() as i32;
            return SIZE_PRESETS
                .iter()
                .min_by_key(|&&(_, _, p)| (p as i32 - pct).abs())
                .map(|&(_, _, p)| p)
                .unwrap_or(80);
        }
    }
    80
}

/// 调整宠物窗口尺寸（保持右下角锚定，避免缩放时跳出屏幕）
fn apply_pet_size(app: &AppHandle, pct: u32) {
    let Some(w) = app.get_webview_window("pet") else {
        return;
    };
    let ratio = (pct as f64 / 100.0).clamp(0.4, 1.5);
    let new_w = (BASE_W * ratio).round();
    let new_h = (BASE_H * ratio).round();

    if let (Ok(pos), Ok(old_size), Ok(scale)) = (w.outer_position(), w.outer_size(), w.scale_factor())
    {
        let new_pw = (new_w * scale).round() as i32;
        let new_ph = (new_h * scale).round() as i32;
        let nx = pos.x + old_size.width as i32 - new_pw;
        let ny = pos.y + old_size.height as i32 - new_ph;
        let _ = w.set_size(LogicalSize::new(new_w, new_h));
        let _ = w.set_position(PhysicalPosition::new(nx, ny));
    } else {
        let _ = w.set_size(LogicalSize::new(new_w, new_h));
    }
}

/// 首次启动放到主屏右下角
fn place_bottom_right(win: &tauri::WebviewWindow) {
    if let Ok(Some(m)) = win.primary_monitor() {
        let s = m.scale_factor();
        let (pos, size) = (m.position(), m.size());
        let w = (320.0 * s) as i32;
        let h = (240.0 * s) as i32;
        let x = pos.x + size.width as i32 - w - (24.0 * s) as i32;
        let y = pos.y + size.height as i32 - h - (80.0 * s) as i32;
        let _ = win.set_position(PhysicalPosition::new(x, y));
    }
}

pub fn run() {
    let state_flags = StateFlags::POSITION | StateFlags::SIZE;
    tauri::Builder::default()
        .plugin(tauri_plugin_updater::Builder::new().build())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_autostart::init(
            MacosLauncher::LaunchAgent,
            None,
        ))
        .plugin(
            tauri_plugin_window_state::Builder::default()
                .with_state_flags(state_flags)
                .build(),
        )
        .invoke_handler(tauri::generate_handler![
            load_pet,
            save_pet_pack,
            listener_error,
            check_input_permission,
            open_input_settings,
            confirm_wizard_close,
            updates::update_status,
            updates::check_updates,
            updates::download_update,
            updates::install_update
        ])
        .setup(move |app| {
            #[cfg(target_os = "macos")]
            app.set_activation_policy(tauri::ActivationPolicy::Accessory);

            let win = app.get_webview_window("pet").expect("pet window");
            let _ = win.set_visible_on_all_workspaces(true);
            let has_saved_state = app
                .path()
                .app_config_dir()
                .map(|d| d.join(".window-state.json").exists())
                .unwrap_or(false);
            if has_saved_state {
                let _ = win.restore_state(state_flags);
            } else {
                place_bottom_right(&win);
            }
            win.show()?;

            app.manage(updates::Updates::new(
                app.package_info().version.to_string(),
            ));
            let update_app = app.handle().clone();
            tauri::async_runtime::spawn(async move {
                updates::check(update_app).await;
            });
            build_tray(app.handle())?;
            start_input_listener(app.handle().clone());
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("error while running tauri application");
}
