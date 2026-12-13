//! Local-only P0 check. Never intercept physical input or generate clicks/keys.
use rdev::EventType;
#[cfg(any(windows, test))]
use rdev::Key;
use std::{
    sync::atomic::{AtomicBool, Ordering::Relaxed},
    thread,
    time::Duration,
};

const BLOCK: u32 = 0x44545001;
const PASS: u32 = 0x44545002;
static BLOCK_SEEN: AtomicBool = AtomicBool::new(false);
static LEAKED: AtomicBool = AtomicBool::new(false);
static PASS_SEEN: AtomicBool = AtomicBool::new(false);
static EXIT: AtomicBool = AtomicBool::new(false);
static BUTTON: AtomicBool = AtomicBool::new(false);
static HORIZONTAL: AtomicBool = AtomicBool::new(false);
static VERTICAL: AtomicBool = AtomicBool::new(false);

#[cfg(target_os = "macos")]
mod platform {
    use super::*;
    use core_graphics::{
        event::*,
        event_source::{CGEventSource, CGEventSourceStateID},
    };
    #[link(name = "CoreGraphics", kind = "framework")]
    extern "C" {
        fn CGPreflightListenEventAccess() -> bool;
        fn CGPreflightPostEventAccess() -> bool;
    }
    pub fn check() -> Result<(), &'static str> {
        let (listen, post) =
            unsafe { (CGPreflightListenEventAccess(), CGPreflightPostEventAccess()) };
        println!("输入监控={listen} 辅助功能（发送事件）={post}");
        if !listen || !post {
            return Err("请检查系统设置中的输入监控和辅助功能权限");
        }

        Ok(())
    }
    pub fn cursor() -> Option<(f64, f64)> {
        let source = CGEventSource::new(CGEventSourceStateID::CombinedSessionState).ok()?;
        let p = CGEvent::new(source).ok()?.location();
        Some((p.x, p.y))
    }
    pub fn listen(motion_only: bool) -> Result<(), ()> {
        use CGEventType::*;
        let mut types = vec![MouseMoved];
        if !motion_only {
            types.extend([KeyDown, LeftMouseDown, RightMouseDown, ScrollWheel]);
        }
        CGEventTap::with_enabled(
            CGEventTapLocation::HID,
            CGEventTapPlacement::HeadInsertEventTap,
            CGEventTapOptions::Default,
            types,
            |_, kind, event| {
                let field = |id| event.get_integer_value_field(id);
                match kind {
                    MouseMoved => match field(EventField::EVENT_SOURCE_USER_DATA) {
                        tag if tag == i64::from(BLOCK) => {
                            BLOCK_SEEN.store(true, Relaxed);
                            return CallbackResult::Drop;
                        }

                        _ => {}
                    },
                    KeyDown
                        if field(EventField::KEYBOARD_EVENT_KEYCODE)
                            == i64::from(KeyCode::ESCAPE)
                            && event.get_flags().contains(
                                CGEventFlags::CGEventFlagControl
                                    | CGEventFlags::CGEventFlagAlternate,
                            ) =>
                    {
                        EXIT.store(true, Relaxed)
                    }
                    LeftMouseDown | RightMouseDown => BUTTON.store(true, Relaxed),
                    ScrollWheel => {
                        if field(EventField::SCROLL_WHEEL_EVENT_POINT_DELTA_AXIS_1) != 0 {
                            VERTICAL.store(true, Relaxed);
                        }
                        if field(EventField::SCROLL_WHEEL_EVENT_POINT_DELTA_AXIS_2) != 0 {
                            HORIZONTAL.store(true, Relaxed);
                        }
                    }
                    _ => {}
                }
                CallbackResult::Keep
            },
            // 在会话层独立核对丢弃与放行。系统光标位置可能先于 HID 回调更新。
            || {
                CGEventTap::with_enabled(
                    CGEventTapLocation::Session,
                    CGEventTapPlacement::HeadInsertEventTap,
                    CGEventTapOptions::ListenOnly,
                    vec![MouseMoved],
                    |_, _, event| {
                        match event.get_integer_value_field(EventField::EVENT_SOURCE_USER_DATA) {
                            tag if tag == i64::from(BLOCK) => LEAKED.store(true, Relaxed),
                            tag if tag == i64::from(PASS) => PASS_SEEN.store(true, Relaxed),
                            _ => {}
                        }
                        CallbackResult::Keep
                    },
                    core_foundation::runloop::CFRunLoop::run_current,
                )
            },
        )?
    }
}

#[cfg(windows)]
mod platform {
    use super::*;
    pub fn listen(motion_only: bool) -> Result<(), ()> {
        let emergency = std::cell::RefCell::new(Emergency::default());
        rdev::grab(move |event| {
            match event.event_type {
                EventType::MouseMove { .. } if event.extra_data == BLOCK as _ => {
                    BLOCK_SEEN.store(true, Relaxed);
                    return None;
                }
                EventType::MouseMove { .. } if event.extra_data == PASS as _ => {
                    PASS_SEEN.store(true, Relaxed)
                }
                _ if motion_only => {}
                EventType::ButtonPress(_) => BUTTON.store(true, Relaxed),
                EventType::Wheel { delta_x, delta_y } => {
                    if delta_x != 0 {
                        HORIZONTAL.store(true, Relaxed);
                    }
                    if delta_y != 0 {
                        VERTICAL.store(true, Relaxed);
                    }
                }
                other if emergency.borrow_mut().update(other) => EXIT.store(true, Relaxed),
                _ => {}
            }
            Some(event)
        })
        .map_err(|_| ())
    }
    #[repr(C)]
    struct Point {
        x: i32,
        y: i32,
    }
    #[link(name = "user32")]
    extern "system" {
        fn GetCursorPos(point: *mut Point) -> i32;
        fn GetSystemMetrics(index: i32) -> i32;
        fn SetProcessDPIAware() -> i32;
    }
    pub fn check() -> Result<(), &'static str> {
        unsafe {
            SetProcessDPIAware();
            if GetSystemMetrics(80) != 1 {
                return Err("本次测试仅支持单显示器");
            }
        }
        rdev::set_get_key_unicode(false);
        Ok(())
    }
    pub fn cursor() -> Option<(f64, f64)> {
        let mut p = Point { x: 0, y: 0 };
        (unsafe { GetCursorPos(&mut p) } != 0).then_some((p.x as f64, p.y as f64))
    }
}

#[cfg(any(windows, test))]
#[derive(Default)]
struct Emergency {
    ctrl: [bool; 2],
    alt: [bool; 2],
}

#[cfg(any(windows, test))]
impl Emergency {
    fn update(&mut self, event: EventType) -> bool {
        let down = matches!(event, EventType::KeyPress(_));
        let (EventType::KeyPress(k) | EventType::KeyRelease(k)) = event else {
            return false;
        };
        match k {
            Key::ControlLeft => self.ctrl[0] = down,
            Key::ControlRight => self.ctrl[1] = down,
            Key::Alt => self.alt[0] = down,
            Key::AltGr => self.alt[1] = down,
            Key::Escape => return down && self.ctrl.contains(&true) && self.alt.contains(&true),
            _ => {}
        }
        false
    }
}

fn at(point: (f64, f64)) -> bool {
    platform::cursor().is_some_and(|(x, y)| (point.0 - x).abs() <= 1. && (point.1 - y).abs() <= 1.)
}

fn post((x, y): (f64, f64), tag: u32) -> Result<(), &'static str> {
    rdev::set_mouse_extra_info(tag as _);
    rdev::simulate(&EventType::MouseMove { x, y }).map_err(|_| "发送鼠标事件失败")?;
    thread::sleep(Duration::from_millis(100));
    Ok(())
}

fn probe() -> Result<(), &'static str> {
    let origin = platform::cursor().ok_or("无法读取光标")?;
    if origin.0 < 32. || origin.1 < 0. {
        return Err("请将鼠标放在主屏中央");
    }
    let target = (origin.0 - 16., origin.1);
    post(target, BLOCK)?;
    let blocked = BLOCK_SEEN.load(Relaxed);
    let stationary = at(origin);
    println!("过滤回调命中={blocked} 光标保持原位={stationary}");
    if !stationary && at(target) {
        #[cfg(target_os = "macos")]
        {
            use core_graphics::{display::CGDisplay, geometry::CGPoint};
            CGDisplay::warp_mouse_cursor_position(CGPoint::new(origin.0, origin.1))
                .map_err(|_| "光标复位失败")?;
        }
        #[cfg(windows)]
        post(origin, PASS)?;
    }
    if !blocked || !at(origin) || LEAKED.load(Relaxed) || (cfg!(windows) && !stationary) {
        return Err("拦截或复位未通过，请检查权限或保持鼠标静止");
    }
    if EXIT.load(Relaxed) {
        return Err("测试已中止");
    }
    post(target, PASS)?;
    let moved = at(target);
    let delivered = PASS_SEEN.load(Relaxed);
    println!("放行事件到达={delivered} 目标位置正确={moved}");
    if moved {
        post(origin, PASS)?;
    }
    if !moved || !delivered || LEAKED.load(Relaxed) || !at(origin) {
        return Err("未验证到移动及光标复位");
    }
    Ok(())
}

fn main() -> Result<(), &'static str> {
    let mode = std::env::args().nth(1);
    if mode.as_deref() == Some("--check") {
        platform::check()?;
        return platform::cursor()
            .map(|_| println!("可读取光标位置"))
            .ok_or("无法读取光标");
    }
    let motion_only = mode.as_deref() == Some("--motion");
    if !motion_only && mode.as_deref() != Some("--run") {
        println!("--check 只检查权限，--motion 测试移动，--run 完整测试。请将鼠标放在主屏中央并松开所有按键。");
        return Ok(());
    }
    platform::check()?;
    println!("请保持鼠标静止。测试将拦截自身的模拟移动，再移动 16 像素并复位。");
    thread::spawn(move || {
        thread::sleep(Duration::from_secs(2));
        if EXIT.load(Relaxed) {
            std::process::exit(1);
        }
        if let Err(e) = probe() {
            eprintln!("{e}");
            std::process::exit(1);
        }
        if motion_only {
            println!("移动、过滤和复位通过");
            std::process::exit(0);
        }
        println!("移动、过滤和复位通过。请在空白处点击、横向和纵向滚动，最后按 Ctrl+Alt+Esc。20 秒后自动结束。");
        for _ in 0..400 {
            if EXIT.load(Relaxed) {
                break;
            }
            thread::sleep(Duration::from_millis(50));
        }
        let (button, x, y, exit) = (
            BUTTON.load(Relaxed),
            HORIZONTAL.load(Relaxed),
            VERTICAL.load(Relaxed),
            EXIT.load(Relaxed),
        );
        println!("点击={button} 横滚={x} 竖滚={y} 紧急退出={exit}");
        std::process::exit(if button && x && y && exit { 0 } else { 1 });
    });
    platform::listen(motion_only).map_err(|_| "无法安装输入钩子，请检查权限")?;
    Err("输入钩子提前结束")
}

#[test]
fn emergency_requires_both_modifiers_and_escape_down() {
    use EventType::*;
    let mut chord = Emergency::default();
    assert!(!chord.update(KeyPress(Key::ControlLeft)));
    assert!(!chord.update(KeyPress(Key::Escape)));
    assert!(!chord.update(KeyPress(Key::AltGr)));
    assert!(!chord.update(KeyRelease(Key::Escape)));
    assert!(chord.update(KeyPress(Key::Escape)));
    assert!(!chord.update(KeyRelease(Key::ControlLeft)));
    assert!(!chord.update(KeyPress(Key::Escape)));
}
