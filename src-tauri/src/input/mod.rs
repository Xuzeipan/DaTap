mod events;
use super::{HIDDEN, LISTENING};
use events::PetFilter;
use rdev::{listen, Key};
use serde::Serialize;
use std::{
    sync::{
        atomic::Ordering,
        mpsc::{self, RecvTimeoutError},
        Mutex,
    },
    time::{Duration, Instant},
};
use tauri::{AppHandle, Emitter, Manager};

#[cfg(target_os = "macos")]
#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    fn CGPreflightListenEventAccess() -> bool;
}

pub(super) fn has_permission() -> bool {
    #[cfg(target_os = "macos")]
    {
        unsafe { CGPreflightListenEventAccess() }
    }
    #[cfg(not(target_os = "macos"))]
    {
        true
    }
}
const MOUSE_INTERVAL: Duration = Duration::from_millis(25); // ≈40Hz，顺滑追踪桌面鼠标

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
                return (
                    (size.width as f64 / s).max(1.0),
                    (size.height as f64 / s).max(1.0),
                );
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

fn pet_channel(app: &AppHandle) -> mpsc::Sender<Input> {
    let (tx, rx) = mpsc::channel::<Input>();
    let (screen_w, screen_h) = screen_bounds(app);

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
                    let _ = emit_app.emit_to(
                        "pet",
                        "pet://mouse-btn",
                        MouseBtnPayload { button, down },
                    );
                }
                Ok(Input::Move(x, y)) => pending = Some((x, y)),
                Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => break,
            }
            if let Some((x, y)) = pending {
                if last_emit.is_none_or(|t| t.elapsed() >= MOUSE_INTERVAL) {
                    last_emit = Some(Instant::now());
                    pending = None;
                    let nx = (x / screen_w).clamp(0.0, 1.0);
                    let ny = (y / screen_h).clamp(0.0, 1.0);
                    let _ = emit_app.emit_to("pet", "pet://mouse", MousePayload { x, y, nx, ny });
                }
            }
        }
    });

    tx
}

pub(super) fn listener_error() -> Option<String> {
    LISTEN_ERROR.lock().ok().and_then(|g| g.clone())
}

// 被动监听只负责宠物动画。互联模块在配对成功后单独安装可过滤事件的原生钩子，
// 避免从两个系统回调重复转发同一输入。
pub(super) fn start(app: AppHandle) {
    let tx = pet_channel(&app);
    std::thread::spawn(move || {
        let mut filter = PetFilter::default();
        let result = listen(move |event| {
            let active = LISTENING.load(Ordering::Relaxed) && !HIDDEN.load(Ordering::Relaxed);
            filter.route(event.event_type, active, Instant::now(), |input| {
                let _ = tx.send(input);
            });
        });
        if let Err(e) = result {
            set_listen_error(&app, format!("{e:?}"));
        }
    });
}
