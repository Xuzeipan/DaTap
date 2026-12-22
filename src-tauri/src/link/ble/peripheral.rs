use super::*;
use std::ffi::c_void;
extern "C" {
    fn dt_start() -> *mut c_void;
    fn dt_stop(p: *mut c_void);
    fn dt_poll(p: *mut c_void, b: *mut u8, n: *mut i32) -> i32;
    fn dt_write(p: *mut c_void, b: *const u8, n: i32) -> bool;
}
struct Handle(*mut c_void);
impl Drop for Handle {
    fn drop(&mut self) {
        unsafe { dt_stop(self.0) }
    }
}
pub(super) fn run(w: &Worker) -> Result<(), String> {
    let h = Handle(unsafe { dt_start() });
    let mut pump: Option<Pump> = None;
    let mut prev = 0;
    while !w.stop.load(Acquire) {
        let mut buf = [0; 512];
        let mut n = 0;
        // dt_poll copies at most one validated ATT value on the delegate queue.
        let state = unsafe { dt_poll(h.0, buf.as_mut_ptr(), &mut n) };
        match state {
            -2 => return Err("请在系统设置 → 隐私与安全性 → 蓝牙允许 DaTap".into()),
            -4 => return Ok(()),
            -3 => return Err("广播启动失败".into()),
            ..=-1 => return Err("服务已停止".into()),
            1 if prev != 1 => w.status("正在广播，等待 Windows 连接"),
            20.. => {
                if pump.is_none() {
                    pump = Some(w.open()?)
                }
                let p = pump.as_mut().unwrap();
                if !p.alive.load(Acquire) {
                    return Ok(());
                }
                if n > 0 {
                    p.receive(&buf[..n as usize])?
                }
                if p.send(state as usize, |b| {
                    Ok(unsafe { dt_write(h.0, b.as_ptr(), b.len() as i32) })
                })? || n > 0
                {
                    continue;
                }
            }
            _ => {}
        }
        prev = state;
        thread::sleep(Duration::from_millis(if state >= 20 { 1 } else { 40 }));
    }
    Ok(())
}
