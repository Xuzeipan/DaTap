use super::{control::*, *};
use core_foundation::{
    base::TCFType,
    runloop::{kCFRunLoopDefaultMode, CFRunLoop},
    string::CFString,
};
use core_graphics::{
    display::CGDisplay,
    event::*,
    event_source::{CGEventSource, CGEventSourceStateID},
    geometry::CGPoint,
};
use std::{
    ffi::c_void,
    sync::atomic::{AtomicBool, Ordering},
};
#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    fn CGPreflightPostEventAccess() -> bool;
    fn CGSessionCopyCurrentDictionary() -> *const c_void;
    fn CFDictionaryGetValue(d: *const c_void, k: *const c_void) -> *const c_void;
    fn CFRelease(v: *const c_void);
    static kCFBooleanTrue: *const c_void;
}
pub fn available() -> bool {
    if !crate::input::has_permission() || !unsafe { CGPreflightPostEventAccess() } {
        return false;
    }
    unsafe {
        let d = CGSessionCopyCurrentDictionary();
        if d.is_null() {
            return false;
        }
        let flag = |name: &str| {
            CFDictionaryGetValue(d, CFString::new(name).as_concrete_TypeRef().cast())
                == kCFBooleanTrue
        };
        let ok = flag("kCGSSessionOnConsoleKey") && !flag("CGSSessionScreenIsLocked");
        CFRelease(d);
        ok
    }
}
pub fn size() -> Point {
    let s = CGDisplay::main().bounds().size;
    ((s.width as i32).max(8), (s.height as i32).max(8))
}
pub fn hide() -> Result<(), String> {
    CGDisplay::main()
        .hide_cursor()
        .map_err(|_| "无法隐藏光标")?;
    CGDisplay::associate_mouse_and_mouse_cursor_position(false).map_err(|_| "无法分离光标".into())
}
pub fn restore(p: Point) {
    let _ = CGDisplay::associate_mouse_and_mouse_cursor_position(true);
    let _ = CGDisplay::warp_mouse_cursor_position(CGPoint::new(p.0 as f64, p.1 as f64));
    let _ = CGDisplay::main().show_cursor();
}
pub fn start(cap: Arc<Mutex<Capture>>, stop: Arc<AtomicBool>) {
    use CGEventType::*;
    thread::spawn(move || {
        if !available() {
            cap.lock().unwrap().error = "请解锁桌面并允许输入监控和辅助功能".into();
            return;
        }
        let result = CGEventTap::with_enabled(
            CGEventTapLocation::HID,
            CGEventTapPlacement::HeadInsertEventTap,
            CGEventTapOptions::Default,
            vec![
                MouseMoved,
                LeftMouseDragged,
                RightMouseDragged,
                OtherMouseDragged,
                LeftMouseDown,
                LeftMouseUp,
                RightMouseDown,
                RightMouseUp,
                OtherMouseDown,
                OtherMouseUp,
                ScrollWheel,
                KeyDown,
                KeyUp,
                FlagsChanged,
            ],
            |_, kind, event| {
                let field = |f| event.get_integer_value_field(f);
                if field(EventField::EVENT_SOURCE_USER_DATA) == TAG as i64
                    || stop.load(Ordering::Acquire)
                {
                    return CallbackResult::Keep;
                }
                let p = event.location();
                let mut c = cap.lock().unwrap();
                let input = match kind {
                    TapDisabledByTimeout | TapDisabledByUserInput => {
                        c.cancel();
                        c.error = "系统停用了输入监听，请重试".into();
                        return CallbackResult::Keep;
                    }
                    MouseMoved | LeftMouseDragged | RightMouseDragged | OtherMouseDragged => {
                        Input::Move(
                            field(EventField::MOUSE_EVENT_DELTA_X) as i32,
                            field(EventField::MOUSE_EVENT_DELTA_Y) as i32,
                        )
                    }
                    LeftMouseDown | LeftMouseUp => Input::Button(0, matches!(kind, LeftMouseDown)),
                    RightMouseDown | RightMouseUp => {
                        Input::Button(1, matches!(kind, RightMouseDown))
                    }
                    OtherMouseDown | OtherMouseUp
                        if field(EventField::MOUSE_EVENT_BUTTON_NUMBER) == 2 =>
                    {
                        Input::Button(2, matches!(kind, OtherMouseDown))
                    }
                    ScrollWheel => Input::Scroll(
                        field(EventField::SCROLL_WHEEL_EVENT_POINT_DELTA_AXIS_2) as i32,
                        field(EventField::SCROLL_WHEEL_EVENT_POINT_DELTA_AXIS_1) as i32,
                    ),
                    KeyDown | KeyUp | FlagsChanged => {
                        let key = rdev::macos_key_from_code(field(
                            EventField::KEYBOARD_EVENT_KEYCODE,
                        ) as _);
                        let Some(k) = hid(key) else {
                            c.cancel();
                            return CallbackResult::Keep;
                        };
                        let down = if matches!(kind, FlagsChanged) {
                            !c.physical.contains(&k)
                        } else {
                            matches!(kind, KeyDown)
                        };
                        Input::Key(k, down)
                    }
                    _ => return CallbackResult::Keep,
                };
                if c.capture(input, (p.x as i32, p.y as i32)) {
                    CallbackResult::Drop
                } else {
                    CallbackResult::Keep
                }
            },
            || {
                cap.lock().unwrap().installed = true;
                while !stop.load(Ordering::Acquire) {
                    CFRunLoop::run_in_mode(
                        unsafe { kCFRunLoopDefaultMode },
                        Duration::from_millis(50),
                        false,
                    );
                }
            },
        );
        if result.is_err() {
            cap.lock().unwrap().error = "无法启用输入过滤，请检查辅助功能权限".into();
        }
    });
}
pub fn inject(input: Input, p: Point, held: &[u8], buttons: u8, count: i64) -> Result<(), String> {
    use CGEventType::*;
    let source = CGEventSource::new(CGEventSourceStateID::Private).map_err(|_| "无法建立输入源")?;
    let event = match input {
        Input::Key(k, d) => {
            let code = rdev::macos_keycode_from_key(rdev::usb_hid_key_from_code(k.into()))
                .ok_or("不支持的按键")?;
            CGEvent::new_keyboard_event(source, code, d)
        }
        Input::Scroll(x, y) => {
            CGEvent::new_scroll_event(source, ScrollEventUnit::PIXEL, 2, y, x, 0)
        }
        _ => {
            let (kind, button) = match input {
                Input::Button(0, d) => (
                    if d { LeftMouseDown } else { LeftMouseUp },
                    CGMouseButton::Left,
                ),
                Input::Button(1, d) => (
                    if d { RightMouseDown } else { RightMouseUp },
                    CGMouseButton::Right,
                ),
                Input::Button(_, d) => (
                    if d { OtherMouseDown } else { OtherMouseUp },
                    CGMouseButton::Center,
                ),
                _ if buttons & 1 != 0 => (LeftMouseDragged, CGMouseButton::Left),
                _ if buttons & 2 != 0 => (RightMouseDragged, CGMouseButton::Right),
                _ if buttons & 4 != 0 => (OtherMouseDragged, CGMouseButton::Center),
                _ => (MouseMoved, CGMouseButton::Left),
            };
            CGEvent::new_mouse_event(source, kind, CGPoint::new(p.0 as f64, p.1 as f64), button)
        }
    }
    .map_err(|_| "创建输入事件失败")?;
    let mut flags = CGEventFlags::empty();
    for k in held {
        flags |= match k {
            224 | 228 => CGEventFlags::CGEventFlagControl,
            225 | 229 => CGEventFlags::CGEventFlagShift,
            226 | 230 => CGEventFlags::CGEventFlagAlternate,
            227 | 231 => CGEventFlags::CGEventFlagCommand,
            _ => continue,
        }
    }
    event.set_flags(flags);
    if matches!(input, Input::Button(..)) {
        event.set_integer_value_field(EventField::MOUSE_EVENT_CLICK_STATE, count);
    }
    event.set_integer_value_field(EventField::EVENT_SOURCE_USER_DATA, TAG.into());
    event.post(CGEventTapLocation::HID);
    Ok(())
}
