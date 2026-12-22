mod link;
mod input;
mod updates;

use std::{
    collections::HashMap,
    fs,
    path::{Component, Path, PathBuf},
    sync::atomic::{AtomicBool, Ordering},
};

use base64::{engine::general_purpose::STANDARD, Engine as _};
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

#[tauri::command]
fn check_input_permission() -> bool {
    input::has_permission()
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

/// 托盘「跟随键鼠」
static LISTENING: AtomicBool = AtomicBool::new(true);
/// 窗口被隐藏
static HIDDEN: AtomicBool = AtomicBool::new(false);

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

#[tauri::command]
fn listener_error() -> Option<String> {
    input::listener_error()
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

    let (enabled, status, can_switch, route) = app.state::<link::Link>().menu();
    let lan = CheckMenuItem::with_id(app,"route-lan","仅局域网",true,route==link::Route::Lan,None::<&str>)?;
    let auto = CheckMenuItem::with_id(app,"route-auto","自动选择（允许蓝牙）",true,route==link::Route::Auto,None::<&str>)?;
    let ble = CheckMenuItem::with_id(app,"route-ble","仅蓝牙（允许广播或扫描）",true,route==link::Route::Bluetooth,None::<&str>)?;
    let devices = MenuItem::with_id(app, "devices", "设备互联…", true, None::<&str>)?;
    let sharing = CheckMenuItem::with_id(app, "sharing", "键鼠共享", true, enabled, None::<&str>)?;
    let connection = MenuItem::with_id(app, "connection", status, true, None::<&str>)?;
    let switch = MenuItem::with_id(
        app, "switch-device", "切换控制设备", can_switch, None::<&str>,
    )?;
    let mut items: Vec<&dyn IsMenuItem<Wry>> = vec![
        &devices,
        &sharing,
        &auto, &lan, &ble,
        &connection,
        &switch,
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
        "devices" | "connection" => link::open(app),
        "route-auto" | "route-lan" | "route-ble" => {
            let route=match id {
                "route-auto"=>link::Route::Auto,
                "route-ble"=>link::Route::Bluetooth,
                _=>link::Route::Lan,
            };
            app.state::<link::Link>().send(link::Action::Route{route});
            link::open(app);
        }
        "sharing" => {
            let link = app.state::<link::Link>();
            let on = !link.menu().0;
            link.send(link::Action::Enable { on });
            if on {
                link::open(app);
            }
        }
        "switch-device" => app.state::<link::Link>().send(link::Action::Toggle),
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
            link::link_action,
            link::link_status,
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
            link::start(app.handle())?;
            build_tray(app.handle())?;
            input::start(app.handle().clone());
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error while running tauri application")
        .run(|app, event| {
            if matches!(event, tauri::RunEvent::Exit) {
                app.state::<link::Link>().shutdown();
            }
        });
}
