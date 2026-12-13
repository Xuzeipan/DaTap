use super::{control::*, *};
use std::{
    cell::RefCell,
    ptr::null_mut,
    sync::atomic::{AtomicBool, Ordering},
};
use windows_sys::Win32::{
    Foundation::POINT,
    System::{LibraryLoader::GetModuleHandleW, StationsAndDesktops::*},
    UI::{Input::KeyboardAndMouse::*, WindowsAndMessaging::*},
};
thread_local! {static LOCAL:RefCell<Option<Arc<Mutex<Capture>>>>=const{RefCell::new(None)};}
pub fn size() -> Point {
    unsafe {
        (
            GetSystemMetrics(SM_CXSCREEN).max(8),
            GetSystemMetrics(SM_CYSCREEN).max(8),
        )
    }
}
pub fn available() -> bool {
    unsafe {
        let d = OpenInputDesktop(0, 0, DESKTOP_SWITCHDESKTOP);
        if d.is_null() {
            return false;
        }
        CloseDesktop(d);
        true
    }
}
pub fn hide() -> Result<(), String> {
    let (w, h) = size();
    unsafe {
        ShowCursor(0);
    }
    inject(Input::Move(0, 0), (w / 2, h / 2), &[], 0, 1)
}
pub fn restore(p: Point) {
    unsafe {
        ShowCursor(1);
        SetCursorPos(p.0, p.1);
    }
}
fn capture(input: Input, p: Point) -> bool {
    LOCAL.with(|state| {
        state
            .borrow()
            .as_ref()
            .is_some_and(|cap| cap.lock().unwrap().capture(input, p))
    })
}
unsafe extern "system" fn keyboard(n: i32, w: usize, l: isize) -> isize {
    if n == 0 {
        let data = &*(l as *const KBDLLHOOKSTRUCT);
        if data.dwExtraInfo != TAG as usize && data.flags & LLKHF_INJECTED == 0 {
            let scan = data.scanCode
                | if data.flags & LLKHF_EXTENDED != 0 {
                    0xe000
                } else {
                    0
                };
            if let Some(k) = hid(rdev::get_win_key(data.vkCode, scan)) {
                if capture(Input::Key(k, data.flags & LLKHF_UP == 0), (0, 0)) {
                    return 1;
                }
            } else {
                LOCAL.with(|s| {
                    if let Some(c) = s.borrow().as_ref() {
                        c.lock().unwrap().cancel()
                    }
                });
            }
        }
    }
    CallNextHookEx(null_mut(), n, w, l)
}
unsafe extern "system" fn mouse(n: i32, w: usize, l: isize) -> isize {
    if n == 0 {
        let data = &*(l as *const MSLLHOOKSTRUCT);
        if data.dwExtraInfo != TAG as usize && data.flags & LLMHF_INJECTED == 0 {
            let p = (data.pt.x, data.pt.y);
            let delta = (data.mouseData >> 16) as i16 as i32;
            let msg = w as u32;
            let input = match msg {
                WM_MOUSEMOVE => {
                    let mut prev = POINT::default();
                    GetCursorPos(&mut prev);
                    Some(Input::Move(p.0 - prev.x, p.1 - prev.y))
                }
                WM_LBUTTONDOWN | WM_LBUTTONUP => Some(Input::Button(0, msg == WM_LBUTTONDOWN)),
                WM_RBUTTONDOWN | WM_RBUTTONUP => Some(Input::Button(1, msg == WM_RBUTTONDOWN)),
                WM_MBUTTONDOWN | WM_MBUTTONUP => Some(Input::Button(2, msg == WM_MBUTTONDOWN)),
                WM_MOUSEWHEEL => Some(Input::Scroll(0, delta)),
                WM_MOUSEHWHEEL => Some(Input::Scroll(delta, 0)),
                _ => None,
            };
            if input.is_some_and(|i| capture(i, p)) {
                return 1;
            }
        }
    }
    CallNextHookEx(null_mut(), n, w, l)
}
pub fn start(cap: Arc<Mutex<Capture>>, stop: Arc<AtomicBool>) {
    thread::spawn(move || unsafe {
        LOCAL.with(|s| *s.borrow_mut() = Some(cap.clone()));
        let module = GetModuleHandleW(std::ptr::null());
        let k = SetWindowsHookExW(WH_KEYBOARD_LL, Some(keyboard), module, 0);
        let m = SetWindowsHookExW(WH_MOUSE_LL, Some(mouse), module, 0);
        if k.is_null() || m.is_null() {
            cap.lock().unwrap().error = "无法安装键鼠钩子，请在普通桌面重试".into();
        } else {
            cap.lock().unwrap().installed = true;
            let mut msg = MSG::default();
            while !stop.load(Ordering::Acquire) {
                while PeekMessageW(&mut msg, null_mut(), 0, 0, PM_REMOVE) != 0 {
                    TranslateMessage(&msg);
                    DispatchMessageW(&msg);
                }
                MsgWaitForMultipleObjects(0, std::ptr::null(), 0, 30, QS_ALLINPUT);
            }
        }
        if !k.is_null() {
            UnhookWindowsHookEx(k);
        }
        if !m.is_null() {
            UnhookWindowsHookEx(m);
        }
    });
}
fn send(event: INPUT) -> Result<(), String> {
    if unsafe { SendInput(1, &event, std::mem::size_of::<INPUT>() as i32) } == 1 {
        Ok(())
    } else {
        Err("Windows 拒绝输入，请检查目标窗口权限".into())
    }
}
pub fn inject(input: Input, p: Point, _: &[u8], _: u8, _: i64) -> Result<(), String> {
    let mouse = |flags, x, y, data| {
        send(INPUT {
            r#type: INPUT_MOUSE,
            Anonymous: INPUT_0 {
                mi: MOUSEINPUT {
                    dx: x,
                    dy: y,
                    dwFlags: flags,
                    mouseData: data,
                    dwExtraInfo: TAG as usize,
                    time: 0,
                },
            },
        })
    };
    match input {
        Input::Move(..) => {
            let (w, h) = size();
            mouse(
                MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
                (p.0 * 65536 + 32768) / w,
                (p.1 * 65536 + 32768) / h,
                0,
            )
        }
        Input::Button(b, d) => mouse(
            match (b, d) {
                (0, true) => MOUSEEVENTF_LEFTDOWN,
                (0, false) => MOUSEEVENTF_LEFTUP,
                (1, true) => MOUSEEVENTF_RIGHTDOWN,
                (1, false) => MOUSEEVENTF_RIGHTUP,
                (_, true) => MOUSEEVENTF_MIDDLEDOWN,
                _ => MOUSEEVENTF_MIDDLEUP,
            },
            0,
            0,
            0,
        ),
        Input::Scroll(x, y) => {
            if x != 0 {
                mouse(MOUSEEVENTF_HWHEEL, 0, 0, x as u32)?
            }
            if y != 0 {
                mouse(MOUSEEVENTF_WHEEL, 0, 0, y as u32)?
            }
            Ok(())
        }
        Input::Key(k, d) => {
            let scan = rdev::win_scancode_from_key(rdev::usb_hid_key_from_code(k.into()))
                .ok_or("不支持的键位")?;
            let mut flags = KEYEVENTF_SCANCODE;
            if scan > 255 {
                flags |= KEYEVENTF_EXTENDEDKEY
            }
            if !d {
                flags |= KEYEVENTF_KEYUP
            }
            send(INPUT {
                r#type: INPUT_KEYBOARD,
                Anonymous: INPUT_0 {
                    ki: KEYBDINPUT {
                        wVk: 0,
                        wScan: (scan & 255) as u16,
                        dwFlags: flags,
                        time: 0,
                        dwExtraInfo: TAG as usize,
                    },
                },
            })
        }
    }
}
