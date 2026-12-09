# 桌面宠物（Tauri 2）完整方案

> 适用：Windows + macOS。目标：自定义宠物、跟随键鼠、占用最小。 说明：以下代码按 Tauri 2 的 API 编写，**未经实际编译运行**；依赖版本以最新为准，编译报错时按提示微调。

## 1. 总体方案

- **框架**：Tauri 2（Rust 内核 + 系统 WebView），前端用 TypeScript + 原生 DOM（也可换 Vue/React）。
- **键鼠监听**：Rust 钩子线程用 rdev 全局监听，回调里只往 channel 投递信号；另一个线程负责限频（30Hz，带末尾补发）并发给前端。**只发「有输入」这一事实，绝不存储或上传按键内容。**
- **渲染**：透明小窗（300×300）+ 多张透明 PNG/WebP 静态姿态图，事件驱动切换，空闲时不跑任何动画循环。
- **自定义宠物**：一个文件夹 = `manifest.json` + 若干图片，放进应用数据目录的 `pets/`，托盘菜单刷新、切换。
- **可参考的现成项目**：BongoCat（github.com/ayangweb/BongoCat）、WindowPet（github.com/SeakMengs/WindowPet）。

```
全局键鼠 ──▶ 钩子线程(rdev，只投递) ──channel──▶ 发送线程(限频 30Hz + 末尾补发) ──emit──▶ WebView(状态机) ──▶ 切换姿态图
托盘菜单 ──▶ Rust(显示/隐藏、暂停跟随、切换/刷新宠物、打开宠物文件夹、授权指引)
```

## 2. 创建项目

```bash
npm create tauri-app@latest desk-pet
# 选择：TypeScript / npm（或 pnpm）/ Vanilla / TypeScript
cd desk-pet
npm install
```

会改动的文件：

```
desk-pet/
├── index.html
├── public/pets/default/        # 内置默认宠物：manifest.json + 各图片
├── src/main.ts、src/style.css
└── src-tauri/
    ├── Cargo.toml、tauri.conf.json
    ├── capabilities/default.json
    └── src/lib.rs               # main.rs 保持模板里的调用 xxx_lib::run() 即可
```

## 3. 配置

### 3.1 src-tauri/Cargo.toml（\[dependencies\] 部分）

```toml
[dependencies]
tauri = { version = "2", features = ["tray-icon", "macos-private-api"] }
tauri-plugin-opener = "2"
serde = { version = "1", features = ["derive"] }
serde_json = "1"
base64 = "0.22"
# rdev：建议用维护中的分支（带 macOS 事件 tap 自动恢复、修过主线程崩溃）。
# 包名与版本请先到 crates.io / GitHub 核实；也可改用 git 依赖：
# rdev = { git = "https://github.com/rustdesk-org/rdev" }
rdev = { package = "openloaf-rdev", version = "0.5.1" }
```

> [!WARNING]
> 原版 rdev 在每个按键事件里都会计算按键名：Windows 上调用 `ToUnicodeEx`（有干扰死键 / 输入法的报告），macOS 上调用 TIS 函数（新系统上非主线程调用会崩溃）。本项目不需要按键名，选分支时优先选能关掉这一步或已修复这些问题的版本，并在每个目标系统上实测。

### 3.2 src-tauri/tauri.conf.json

`bundle` 部分保持模板默认，其余如下：

```json
{
  "$schema": "https://schema.tauri.app/config/2",
  "productName": "DeskPet",
  "version": "0.1.0",
  "identifier": "com.example.deskpet",
  "build": {
    "beforeDevCommand": "npm run dev",
    "devUrl": "http://localhost:1420",
    "beforeBuildCommand": "npm run build",
    "frontendDist": "../dist"
  },
  "app": {
    "macOSPrivateApi": true,
    "windows": [
      {
        "label": "pet",
        "title": "DeskPet",
        "width": 300,
        "height": 300,
        "transparent": true,
        "decorations": false,
        "alwaysOnTop": true,
        "skipTaskbar": true,
        "resizable": false,
        "maximizable": false,
        "shadow": false,
        "visible": false,
        "focus": false
      }
    ],
    "security": { "csp": null }
  }
}
```

要点：

- `macOSPrivateApi` 是 macOS 透明窗口所需（会导致无法上架 Mac App Store，直接分发 dmg 不受影响）。
- `visible: false` 配合 Rust 里定位后再 `show()`，避免启动闪白和跳位置。
- `maximizable: false` 防止拖动区域双击最大化。
- 正式发布前把 `csp` 收紧为下面这串。**`connect-src` 必须带上 IPC 地址**，否则前端调用 Rust 会被拦；开发时如果 Vite HMR 被拦，临时加上 `ws://localhost:1421`：

```
default-src 'self'; img-src 'self' data:; connect-src ipc: http://ipc.localhost
```

### 3.3 src-tauri/capabilities/default.json

```json
{
  "$schema": "../gen/schemas/desktop-schema.json",
  "identifier": "default",
  "description": "pet window",
  "windows": ["pet"],
  "permissions": [
    "core:default",
    "core:window:allow-start-dragging",
    "core:window:allow-set-ignore-cursor-events",
    "core:window:allow-outer-position",
    "core:window:allow-scale-factor"
  ]
}
```

自定义命令（`load_pet`、`listener_error`）在没有 app manifest 时默认允许，无需额外声明。

## 4. Rust：src-tauri/src/lib.rs（完整）

```rust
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
use rdev::{listen, EventType, Key};
use serde::{Deserialize, Serialize};
use tauri::{
    menu::{CheckMenuItem, IsMenuItem, Menu, MenuItem, Submenu},
    tray::TrayIconBuilder,
    AppHandle, Emitter, Manager, PhysicalPosition, Wry,
};
use tauri_plugin_opener::OpenerExt;

/// 内置宠物的保留 id；用户目录里以 "__" 开头的文件夹会被忽略
const BUILTIN: &str = "__builtin__";
const MAX_IMG: u64 = 4 * 1024 * 1024; // 单张上限
const MAX_TOTAL: u64 = 24 * 1024 * 1024; // 整个宠物包上限
const MAX_KEY_FRAMES: usize = 16;
const MOUSE_INTERVAL: Duration = Duration::from_millis(33); // ≈30Hz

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
}

// ---------- 宠物 manifest（强类型解析 + 校验） ----------
#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Manifest {
    name: Option<String>,
    states: States,
    mouse: Option<MouseCfg>,
    key_hold_ms: Option<u32>,
    idle_to_sleep_sec: Option<u32>,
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
struct MouseCfg {
    max_offset_px: Option<f64>,
    max_tilt_deg: Option<f64>,
}

impl Manifest {
    fn validate(&self) -> Result<(), String> {
        let n = self.states.key.len();
        if n == 0 || n > MAX_KEY_FRAMES {
            return Err(format!("states.key 需要 1~{MAX_KEY_FRAMES} 张图"));
        }
        Ok(())
    }

    fn files(&self) -> Vec<&String> {
        let s = &self.states;
        let mut v = vec![&s.idle, &s.mouse];
        v.extend(s.key.iter());
        if let Some(x) = &s.sleep {
            v.push(x);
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
    Key,
    Move(f64, f64),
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

    // 发送线程：鼠标限频到 30Hz，并在停止移动后补发最后一个位置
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
                Ok(Input::Key) => {
                    let _ = emit_app.emit_to("pet", "pet://key", ());
                }
                Ok(Input::Move(x, y)) => pending = Some((x, y)),
                Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => break,
            }
            if let Some((x, y)) = pending {
                if last_emit.map_or(true, |t| t.elapsed() >= MOUSE_INTERVAL) {
                    last_emit = Some(Instant::now());
                    pending = None;
                    let _ = emit_app.emit_to("pet", "pet://mouse", MousePayload { x, y });
                }
            }
        }
    });

    // 钩子线程：回调里只做判断和投递，不做序列化、不碰 WebView
    // （Windows 低级钩子回调超时会被系统静默卸载）
    std::thread::spawn(move || {
        // 仅用于过滤按住时的系统自动重复；只在内存中、松开即删除，不存储不上传
        let mut down: Vec<Key> = Vec::new();
        let result = listen(move |event| {
            if let EventType::KeyRelease(k) = event.event_type {
                down.retain(|d| *d != k);
                return;
            }
            if !LISTENING.load(Ordering::Relaxed) || HIDDEN.load(Ordering::Relaxed) {
                return;
            }
            match event.event_type {
                EventType::KeyPress(k) => {
                    if !down.contains(&k) {
                        if down.len() >= 16 {
                            down.clear(); // 防止漏掉松开事件后无限增长
                        }
                        down.push(k);
                        let _ = tx.send(Input::Key);
                    }
                }
                EventType::MouseMove { x, y } => {
                    let _ = tx.send(Input::Move(x, y));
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
/// 返回规范化（canonical）后的 pets 目录，便于做前缀比较
fn pets_dir(app: &AppHandle) -> Result<PathBuf, String> {
    let dir = app
        .path()
        .app_data_dir()
        .map_err(|e| e.to_string())?
        .join("pets");
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    dir.canonicalize().map_err(|e| e.to_string())
}

/// 只允许单层普通文件名：不能有路径分隔符、`..`、盘符（`C:`）、开头的点
fn valid_name(s: &str) -> bool {
    let mut c = Path::new(s).components();
    matches!((c.next(), c.next()), (Some(Component::Normal(_)), None))
        && !s.starts_with('.')
        && !s.chars().any(|ch| matches!(ch, '/' | '\\' | ':'))
}

/// 拼接并规范化路径，确认结果仍在 base 内（挡住软链接逃逸）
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
        images.insert(f.clone(), format!("data:{mime};base64,{}", STANDARD.encode(bytes)));
    }
    Ok(LoadedPet { manifest, images })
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

    let mut pet_items =
        vec![MenuItem::with_id(app, format!("pet:{BUILTIN}"), "默认宠物", true, None::<&str>)?];
    for id in scan_pets(app) {
        pet_items.push(MenuItem::with_id(app, format!("pet:{id}"), &id, true, None::<&str>)?);
    }
    let pet_refs: Vec<&dyn IsMenuItem<Wry>> =
        pet_items.iter().map(|i| i as &dyn IsMenuItem<Wry>).collect();
    let pets_menu = Submenu::with_items(app, "切换宠物", true, &pet_refs)?;

    let refresh = MenuItem::with_id(app, "refresh", "刷新宠物列表", true, None::<&str>)?;
    let folder = MenuItem::with_id(app, "folder", "打开宠物文件夹", true, None::<&str>)?;
    #[cfg(target_os = "macos")]
    let perm = MenuItem::with_id(app, "perm", "输入监控授权指引…", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "退出", true, None::<&str>)?;

    let mut items: Vec<&dyn IsMenuItem<Wry>> =
        vec![&toggle, &listen_item, &pets_menu, &refresh, &folder];
    #[cfg(target_os = "macos")]
    items.push(&perm);
    items.push(&quit);
    Menu::with_items(app, &items)
}

fn on_menu(app: &AppHandle, id: &str) {
    match id {
        "quit" => app.exit(0),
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
            // CheckMenuItem 点击后会自动切换勾选，这里只同步状态
            let on = !LISTENING.load(Ordering::Relaxed);
            LISTENING.store(on, Ordering::Relaxed);
            let _ = app.emit_to("pet", "pet://listening", on);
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
        "perm" => {
            let _ = app.opener().open_url(
                "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
                None::<&str>,
            );
        }
        id if id.starts_with("pet:") => {
            let _ = app.emit_to("pet", "pet://switch", &id[4..]);
        }
        _ => {}
    }
}

fn build_tray(app: &AppHandle) -> tauri::Result<()> {
    let menu = build_menu(app)?;
    // macOS 建议换成单色图标并加 .icon_as_template(true)，深浅色菜单栏都清晰
    TrayIconBuilder::with_id("main")
        .icon(app.default_window_icon().unwrap().clone())
        .menu(&menu)
        .on_menu_event(|app, event| on_menu(app, event.id.as_ref()))
        .build(app)?;
    Ok(())
}

/// 首次启动放到主屏右下角（记住位置见里程碑 4：tauri-plugin-window-state）
fn place_bottom_right(win: &tauri::WebviewWindow) {
    if let Ok(Some(m)) = win.primary_monitor() {
        let s = m.scale_factor();
        let (pos, size) = (m.position(), m.size());
        let side = (300.0 * s) as i32;
        let x = pos.x + size.width as i32 - side - (24.0 * s) as i32;
        let y = pos.y + size.height as i32 - side - (80.0 * s) as i32; // 避开任务栏 / Dock
        let _ = win.set_position(PhysicalPosition::new(x, y));
    }
}

pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![load_pet, listener_error])
        .setup(|app| {
            // macOS：不在 Dock 显示图标
            #[cfg(target_os = "macos")]
            app.set_activation_policy(tauri::ActivationPolicy::Accessory);

            let win = app.get_webview_window("pet").expect("pet window");
            let _ = win.set_visible_on_all_workspaces(true);
            place_bottom_right(&win);
            win.show()?;

            build_tray(app.handle())?;
            start_input_listener(app.handle().clone());
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("error while running tauri application");
}
```

## 5. 前端

### 5.1 index.html

```html
<!doctype html>
<html>
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <link rel="stylesheet" href="/src/style.css" />
  </head>
  <body>
    <div id="drag" data-tauri-drag-region><div id="stage"></div></div>
    <div id="hint" hidden></div>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>
```

### 5.2 src/style.css

```css
html, body {
  margin: 0; width: 100%; height: 100%;
  background: transparent; overflow: hidden;
  user-select: none; -webkit-user-select: none;
}
#drag { position: fixed; inset: 0; }
#stage {
  position: absolute; inset: 0; pointer-events: none;
  transition: transform 0.12s ease-out; will-change: transform;
}
#stage img {
  position: absolute; inset: 0; width: 100%; height: 100%;
  display: none; pointer-events: none; -webkit-user-drag: none;
}
#stage img.on { display: block; }
#hint {
  position: fixed; left: 8px; right: 8px; bottom: 8px; padding: 6px 8px;
  border-radius: 8px; background: rgba(0, 0, 0, 0.72); color: #fff;
  font: 12px/1.4 system-ui, sans-serif; pointer-events: none;
}
#hint[hidden] { display: none; }
/* 像素风宠物可加：#stage img { image-rendering: pixelated; } */
```

### 5.3 src/main.ts（状态机，完整）

```ts
import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';

type Manifest = {
  name?: string | null;
  states: { idle: string; key: string[]; mouse: string; sleep?: string | null };
  mouse?: { maxOffsetPx?: number | null; maxTiltDeg?: number | null } | null;
  keyHoldMs?: number | null;
  idleToSleepSec?: number | null;
};
type Pet = { manifest: Manifest; images: Record<string, string> };

const BUILTIN = '__builtin__';
const isMac = navigator.userAgent.includes('Mac');
const stage = document.getElementById('stage')!;
const hint = document.getElementById('hint')!;
const els = new Map<string, HTMLImageElement>();
let cur: HTMLImageElement | null = null;
let pet: Pet | null = null;
let loadSeq = 0;
let following = true;

let keyIdx = 0, lastKeyAt = 0, mouseActive = false;
let lastX: number | null = null, lastY: number | null = null;
let releaseTimer = 0, mouseTimer = 0, sleepTimer = 0, lastTouch = 0;
// 当前位移/倾斜，第 7 节命中检测要用
let offX = 0, offY = 0, tilt = 0;

function validate(m: Manifest) {
  const s = m?.states;
  if (!s || typeof s.idle !== 'string' || typeof s.mouse !== 'string'
      || !Array.isArray(s.key) || s.key.length === 0) {
    throw new Error('manifest 缺少 idle / key / mouse');
  }
}

function stateFiles(m: Manifest): string[] {
  const s = m.states;
  return [s.idle, s.mouse, ...s.key, ...(s.sleep ? [s.sleep] : [])];
}

async function fetchPet(id: string): Promise<Pet> {
  if (id === BUILTIN) {
    const base = '/pets/default/';
    const manifest: Manifest = await (await fetch(base + 'manifest.json')).json();
    validate(manifest);
    const images: Record<string, string> = {};
    for (const f of new Set(stateFiles(manifest))) images[f] = base + f;
    return { manifest, images };
  }
  const p = await invoke<Pet>('load_pet', { id });
  validate(p.manifest);
  return p;
}

function show(file?: string | null) {
  const el = file ? els.get(file) : undefined;
  if (!el || el === cur) return;
  cur?.classList.remove('on');
  el.classList.add('on');
  cur = el;
}

function setOffset(x: number, y: number, deg: number) {
  offX = x; offY = y; tilt = deg;
  stage.style.transform = x || y || deg ? `translate(${x}px, ${y}px) rotate(${deg}deg)` : '';
}

function showHint(msg: string) {
  console.error(msg);
  hint.textContent = isMac
    ? '收不到键鼠事件：托盘 →「输入监控授权指引」，授权后重启应用。'
    : '键鼠监听启动失败，请重启应用或查看日志。';
  hint.hidden = false;
}

async function applyPet(id: string) {
  const seq = ++loadSeq;
  let next: Pet;
  try {
    next = await fetchPet(id);
  } catch (e) {
    console.error(`load pet "${id}" failed`, e);
    if (id === BUILTIN) return; // 内置包也坏了：保持现状
    id = BUILTIN;
    try {
      next = await fetchPet(id);
    } catch (e2) {
      console.error('builtin pet failed', e2);
      return;
    }
  }
  // 先在内存里解码完，再一次性替换，避免切换中途闪空
  const loaded = await Promise.all(
    Object.entries(next.images).map(async ([file, src]) => {
      const img = new Image();
      img.draggable = false;
      img.src = src;
      await img.decode().catch(() => {});
      return [file, img] as const;
    })
  );
  if (seq !== loadSeq) return; // 加载期间又切换了别的宠物
  pet = next;
  els.clear();
  cur = null;
  keyIdx = 0;
  loaded.forEach(([file, img]) => els.set(file, img));
  stage.replaceChildren(...loaded.map(([, img]) => img));
  show(pet.manifest.states.idle);
  localStorage.setItem('pet', id);
  armSleep();
}

function armSleep() {
  if (!pet) return;
  clearTimeout(sleepTimer);
  const ms = (pet.manifest.idleToSleepSec ?? 60) * 1000;
  sleepTimer = window.setTimeout(() => {
    if (pet) show(pet.manifest.states.sleep ?? pet.manifest.states.idle);
  }, ms);
}

function touch() {
  const now = performance.now();
  if (now - lastTouch > 500) {
    lastTouch = now;
    armSleep();
  }
}

function restPose() {
  if (pet) show(mouseActive ? pet.manifest.states.mouse : pet.manifest.states.idle);
}

function onKey() {
  if (!pet || !following) return;
  touch();
  const keys = pet.manifest.states.key;
  keyIdx = (keyIdx + 1) % keys.length;
  show(keys[keyIdx]);
  lastKeyAt = performance.now();
  clearTimeout(releaseTimer);
  releaseTimer = window.setTimeout(restPose, pet.manifest.keyHoldMs ?? 120);
}

function onMouse(x: number, y: number) {
  if (!pet || !following) return;
  touch();
  const m = pet.manifest.mouse ?? {};
  if (lastX !== null && lastY !== null) {
    const maxOff = m.maxOffsetPx ?? 12;
    const maxTilt = m.maxTiltDeg ?? 4;
    const nx = Math.max(-1, Math.min(1, (x - lastX) / 20));
    const ny = Math.max(-1, Math.min(1, (y - lastY) / 20));
    setOffset(nx * maxOff, ny * maxOff, nx * maxTilt);
  }
  lastX = x;
  lastY = y;
  mouseActive = true;
  const hold = pet.manifest.keyHoldMs ?? 120;
  if (performance.now() - lastKeyAt > hold) show(pet.manifest.states.mouse);

  clearTimeout(mouseTimer);
  mouseTimer = window.setTimeout(() => {
    mouseActive = false;
    lastX = lastY = null;
    setOffset(0, 0, 0);
    if (pet && performance.now() - lastKeyAt > hold) show(pet.manifest.states.idle);
  }, 400);
}

/** 托盘「跟随键鼠」开关 */
function setFollowing(on: boolean) {
  following = on;
  if (on) return;
  clearTimeout(mouseTimer);
  clearTimeout(releaseTimer);
  mouseActive = false;
  lastX = lastY = null;
  setOffset(0, 0, 0);
  if (pet) show(pet.manifest.states.idle);
}

async function main() {
  // 先加载宠物再注册监听；各处理函数也都有 !pet 保护
  await applyPet(localStorage.getItem('pet') ?? BUILTIN);
  await listen('pet://key', onKey);
  await listen<{ x: number; y: number }>('pet://mouse', (e) => onMouse(e.payload.x, e.payload.y));
  await listen<string>('pet://switch', (e) => applyPet(e.payload));
  await listen<boolean>('pet://listening', (e) => setFollowing(e.payload));
  await listen<string>('pet://listen-error', (e) => showHint(e.payload));
  const err = await invoke<string | null>('listener_error');
  if (err) showHint(err);
}
main();
```

### 5.4 内置默认宠物

把一套符合第 6 节规格的图放进 `public/pets/default/`（含 `manifest.json`），开发和打包后路径都是 `/pets/default/xxx.png`。前端里它的 id 是保留值 `__builtin__`，不会和用户目录里的文件夹重名。

## 6. 自定义宠物包规格

```
my-pet/
├── manifest.json
├── idle.png        # 待机（必需）
├── key_left.png    # 左爪按下（必需）
├── key_right.png   # 右爪按下（必需）
├── mouse.png       # 握着鼠标的姿态（必需）
└── sleep.png       # 睡觉（可选）
```

```json
{
  "name": "My Pet",
  "states": {
    "idle": "idle.png",
    "key": ["key_left.png", "key_right.png"],
    "mouse": "mouse.png",
    "sleep": "sleep.png"
  },
  "mouse": { "maxOffsetPx": 12, "maxTiltDeg": 4 },
  "keyHoldMs": 120,
  "idleToSleepSec": 60
}
```

- 使用方式：托盘 →「打开宠物文件夹」→ 把整个 `my-pet/` 文件夹拖进去 → 托盘「刷新宠物列表」→「切换宠物」里出现。
- 文件夹名：不能以 `.` 或 `__` 开头（`__` 留给内置宠物）。
- 图片要求：**同尺寸的正方形**（512 或 1024）、角色位置完全一致、透明背景的**静态** PNG/WebP（动图会一直循环播放，违背「空闲不跑动画」）。单张不超过 4 MB，整包不超过 24 MB。
- `states.key` 需要 1~16 张；缺必填字段、文件名非法、超限都会加载失败并自动回到默认宠物，不会崩溃。
- 鼠标移动不需要额外素材：显示 `mouse.png`，再由代码按移动方向做小幅平移和倾斜。

## 7. 进阶：只有宠物身体能挡住点击（透明处穿透）

窗口很小时，MVP 阶段可以不做。要做的话，利用 Rust 已经发来的全局鼠标坐标，在前端判断光标下的像素是否不透明，再切换 `setIgnoreCursorEvents`。

把下面代码加进 `main.ts`，然后：

- 在 `show()` 末尾调用 `repaintProbe()`（`applyPet()` 最后也会走 `show()`）；
- 在 `onMouse()` **第一行**（在 `!pet` 判断之前）调用 `hitTest(x, y)`；
- 在 `setFollowing()` 的 `if (on) return;` 之后调用 `releaseCursor()`：暂停跟随后 Rust 不再发鼠标事件，必须先恢复成可点击，否则窗口会一直穿透、无法拖动。

```ts
import { getCurrentWindow } from '@tauri-apps/api/window';

const win = getCurrentWindow();
let wx = 0, wy = 0, scale = 1;
let ignoring = false, wantIgnore = false, applying = false;

async function syncWin() {
  const p = await win.outerPosition();
  wx = p.x; wy = p.y;
  scale = await win.scaleFactor();
}
syncWin();
win.onMoved(syncWin);
win.onScaleChanged(syncWin);

const probe = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;

function repaintProbe() {
  const w = stage.clientWidth, h = stage.clientHeight;
  probe.canvas.width = w;
  probe.canvas.height = h;
  if (cur) probe.drawImage(cur, 0, 0, w, h);
}

function hitTest(gx: number, gy: number) {
  // rdev 的坐标：macOS 为逻辑点，Windows 为物理像素（需在两个平台各验证一次）
  const px = isMac ? gx - wx / scale : (gx - wx) / scale;
  const py = isMac ? gy - wy / scale : (gy - wy) / scale;
  // 抵消 #stage 的平移和旋转（transform-origin 为中心）
  const w = probe.canvas.width, h = probe.canvas.height;
  const r = (-tilt * Math.PI) / 180;
  const dx = px - w / 2 - offX, dy = py - h / 2 - offY;
  const lx = dx * Math.cos(r) - dy * Math.sin(r) + w / 2;
  const ly = dx * Math.sin(r) + dy * Math.cos(r) + h / 2;

  let hit = false;
  if (lx >= 0 && ly >= 0 && lx < w && ly < h) {
    hit = probe.getImageData(lx | 0, ly | 0, 1, 1).data[3] > 16;
  }
  setIgnore(!hit);
}

/** 串行化 setIgnoreCursorEvents，只应用最新的期望状态 */
async function setIgnore(v: boolean) {
  wantIgnore = v;
  if (applying) return;
  applying = true;
  try {
    while (ignoring !== wantIgnore) {
      const target = wantIgnore;
      await win.setIgnoreCursorEvents(target);
      ignoring = target;
    }
  } finally {
    applying = false;
  }
}

function releaseCursor() {
  setIgnore(false);
}
```

注意：

- 只有当宠物图是正方形且窗口也是正方形时，探测画布与显示才一一对应；多显示器、混合 DPI 下坐标换算要实测。
- `#stage` 有 0.12s 的过渡动画，命中检测用的是目标位移，过渡期间边缘会有几个像素的误差，可接受。
- 穿透状态下全局鼠标事件仍会从 Rust 发来（Rust 端有末尾补发，光标停住时的最终位置一定会送达），所以光标回到宠物身上时能切回可交互。

## 8. 给用户的生图提示词

建议 App 里做个「创建宠物向导」：用户填角色和风格，App 自动把下面模板填好，每个姿态一键复制，并提供导入、抠图、尺寸校验、预览。

### 第 1 步：基础图（idle）

```
A cute [CHARACTER, e.g. orange tabby cat], [STYLE, e.g. chibi sticker style,
flat colors, thick clean outline], front-facing upper body, both paws resting
on the bottom edge of the frame as if on a desk, relaxed neutral expression,
character centered, 1:1 square composition, solid pure green (#00FF00)
background, no shadow, no text, no watermark, no extra objects,
high resolution, clean edges
```

可替换的风格词：`pixel art, 64x64 style, limited palette` / `watercolor storybook style` / `3D clay render` / `minimal line art`。

> [!TIP]
> 角色本身是绿色（青蛙、恐龙等）时，把背景换成纯品红 `#FF00FF`，抠图时同步换色。

### 第 2 步：其余姿态（必须用「参考图 / 图像编辑」功能，上传第 1 步的图）

通用前缀：

```
Using the attached image as the reference, keep the character, art style,
colors, proportions, framing, canvas size and the solid green background
EXACTLY identical. Change ONLY the following:
```

接在前缀后面（每个姿态单独生成一张）：

- **key\_left**：`The character's left paw (viewer's left) is pressed down tapping on the desk, the right paw stays resting, eyes looking slightly downward.`
- **key\_right**：`The character's right paw (viewer's right) is pressed down tapping on the desk, the left paw stays resting, eyes looking slightly downward.`
- **mouse**：`The right paw (viewer's right) grips a small computer mouse placed at the bottom-right of the frame, the left paw rests on the desk, eyes looking toward the mouse.`
- **sleep**：`Eyes closed, head tilted slightly down, relaxed sleepy expression, no text or letters.`

结尾统一追加：`Do not change anything else. No text, no watermark.`

### 第 3 步：去背景

多数生图模型无法输出真正的透明通道，所以提示词里用纯色底。导入时做色键抠图（或用 rembg 等工具），并统一缩放到同一尺寸，检查各姿态里角色位置是否对齐。

## 9. 平台权限与常见问题

| 现象 | 原因 / 处理 |
| --- | --- |
| macOS 窗口不透明或黑底 | 需要 `macOSPrivateApi: true` 和 Cargo 特性 `macos-private-api`，且页面 `body` 背景为 transparent |
| macOS 没有键鼠事件 | 在「系统设置 → 隐私与安全性」里给应用授予「输入监控」，授权后重启应用；`tauri dev` 时被授权的是运行它的终端或 IDE。没有权限时 rdev 的 `listen` 会返回错误：本方案会记录原因、在宠物窗口底部显示提示，托盘「输入监控授权指引」直接打开设置页。可选增强：启动时用 `CGPreflightListenEventAccess` 预检 |
| macOS 升级到新版本后监听失效或崩溃 | 原版 rdev 计算按键名时调用 TIS 函数，新系统上有主线程崩溃的报告；选用已修复的分支，并在你支持的每个 macOS 版本上实测；备选是键盘用 keytap，鼠标用低频轮询 |
| Windows 某些键盘布局的死键 / 输入法异常 | 原版 rdev 在钩子里调用 `ToUnicodeEx` 有此类报告；选用已修复的分支，并用法语、德语等带死键的布局实测 |
| Windows 对管理员权限窗口无事件 | 低权限进程的钩子收不到高权限窗口的输入（UIPI），属于系统限制 |
| Windows 监听用着用着就停了 | 低级钩子回调超时会被系统静默卸载；本方案回调里只投递 channel，不做耗时操作 |
| Windows 透明窗口有黑边或白边 | 确认 `decorations: false`、`shadow: false`、`transparent: true`，页面背景为 transparent |
| 拖动时双击窗口被最大化 | 配置里 `maximizable: false` |
| 启动时闪一下白 | `visible: false`，在 Rust `setup` 里定位后再 `show()` |
| 开了 CSP 后宠物不动、切换失败 | CSP 缺少 `connect-src ipc: http://ipc.localhost`，见 3.2 |
| 被杀软或反作弊误报 | 全局钩子的天然风险：官网和 README 写清楚「只检测有输入，不记录内容」，正式发布做代码签名 |

分发：macOS 需要签名和公证，否则用户会遇到 Gatekeeper 拦截，且输入监控授权与签名身份绑定（开发期每次重新签名都可能要重新授权）；Windows 建议代码签名以减少 SmartScreen 警告。WebView2：Win11 自带，绝大多数 Win10 也已通过系统更新安装；Tauri 安装器默认会在缺失时自动下载引导程序，离线环境可改用离线安装模式。

## 10. 性能清单与实测

- 窗口只开宠物那么大（300×300），不要铺满全屏的透明窗口。
- **事件驱动，不用 `requestAnimationFrame` 空转**；静态图切换只改 class，不重新设置 `src`；不支持 GIF 等动图。
- 所有图片加载时一次性 `decode()`，运行时只切换显示。
- 钩子回调只做原子变量判断和 channel 投递；序列化和 emit 在单独线程里做（Windows 低级钩子回调慢会拖慢全系统输入，超时还会被卸载）。
- 鼠标事件限频到 30Hz 并补发最后一个位置；按住按键的自动重复被过滤；窗口隐藏或暂停跟随时（托盘「跟随键鼠」取消勾选）回调直接返回。
- 事件用 `emit_to("pet", …)` 只发给宠物窗口。
- 自定义图片目前以 base64 走 IPC（实现简单，且画布命中检测不会遇到跨域污染），因此限制了单张 4 MB、整包 24 MB。以后需要更大素材时，可改为自定义 URI scheme（`register_uri_scheme_protocol`）按需读取文件，注意同样做 `safe_join` 校验并返回 CORS 头。
- 先用 PNG/WebP 精灵图，不上 Live2D/WebGL（它们会常驻占用 GPU）。
- 空闲一段时间进入「睡觉」姿态；后续可加「检测到全屏游戏或应用时自动隐藏」。
- **怎么测**：Windows 在任务管理器里把应用本体和 `msedgewebview2.exe` 子进程合起来看；macOS 在活动监视器里看应用本体加 WebKit 相关进程。建议的目标：完全空闲时 CPU 接近 0%，持续打字和移动鼠标时仍很低。这是目标值，不是实测数据，请以你的实测为准。

## 11. 里程碑

1. **MVP**：透明置顶窗口 + 默认宠物 + 键盘切换姿态。验收：Win 和 Mac 都能显示、拖动、响应按键；按住一个键不会连续抽动。
2. 鼠标跟随（平移和倾斜）、睡眠、托盘菜单（显示/隐藏、暂停、退出）、首次启动定位到右下角。验收：空闲 CPU 接近 0%；隐藏或暂停后不再收到事件。
3. 自定义宠物：打开宠物文件夹、刷新列表、切换、坏包不崩溃（缺字段、空 key、缺图、超大图、非法文件名、软链接越界、`C:` 开头的文件名）。
4. 点击穿透（第 7 节，含暂停跟随时恢复可点击）、记住窗口位置（tauri-plugin-window-state）、开机自启（tauri-plugin-autostart）。
5. 创建宠物向导（提示词生成、色键抠图、预览）、macOS 授权引导页（含权限预检）。
6. 签名、公证、打包发布、收紧 CSP。后续可选：鼠标点击姿态、多宠物、全屏自动隐藏、自定义 URI scheme 加载大图。

## 12. 隐私与安全

- 只把「有输入」这一事件发给前端，不存储、不上传按键内容和键码；应用不联网。为过滤按住时的自动重复，Rust 端在内存里临时记住「当前按下的键」，松开即删除。
- 导入的宠物包来自第三方，Rust 端已限制：
  - 用强类型解析 manifest，只读取其中列出的文件；
  - 文件名只能是单层普通名字（禁止路径分隔符、`..`、盘符 `:`、开头的点）；
  - 读取前 `canonicalize` 并确认仍在宠物目录内，挡住软链接逃逸；
  - 只允许静态 png/webp，单张 ≤ 4 MB，整包 ≤ 24 MB，key 帧 1~16 张。
- 发布时收紧 CSP（见 3.2）；窗口只授予用到的权限（见 3.3）。

## 13. 参考

- BongoCat：github.com/ayangweb/BongoCat（Tauri，键鼠同步，支持自定义模型）
- WindowPet：github.com/SeakMengs/WindowPet（Tauri + React，自定义宠物与点击穿透）
- rdev 分支：github.com/rustdesk-org/rdev、github.com/OpenLoaf/rdev
- keytap（仅键盘，macOS 有权限检测）：docs.rs/crate/keytap
- tauri-plugin-polygon（按多边形区域点击穿透）：docs.rs/crate/tauri-plugin-polygon
- tauri-plugin-window-state（记住窗口位置）、tauri-plugin-autostart（开机自启）
