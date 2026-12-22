use super::*;
#[cfg(test)]
mod platform {
    use super::*;
    pub fn size() -> Point {
        (1920, 1080)
    }
    pub fn start(cap: Arc<Mutex<Capture>>, _: Arc<AtomicBool>) {
        cap.lock().unwrap().installed = true;
    }
    pub fn available() -> bool {
        true
    }
    pub fn hide() -> Result<(), String> {
        Ok(())
    }
    pub fn restore(_: Point) {}
    pub fn inject(input: Input, _: Point, _: &[u8], _: u8, _: i64) -> Result<(), String> {
        EVENTS.with(|events| events.borrow_mut().push(input));
        Ok(())
    }
    thread_local! {pub static EVENTS:std::cell::RefCell<Vec<Input>>=const{std::cell::RefCell::new(vec![])};}
}

use std::{
    collections::VecDeque,
    sync::atomic::{AtomicBool, Ordering},
};
pub type Point = (i32, i32);
#[cfg(not(test))]
pub const TAG: u32 = 0x44545031;
#[cfg(not(test))]
pub fn hid(key: rdev::Key) -> Option<u8> {
    if matches!(key, rdev::Key::Unknown(_)) {
        return None;
    }
    rdev::usb_hid_keycode_from_key(key)?.try_into().ok()
}
fn ratio(side: Side, p: Point, size: Point) -> u16 {
    let (n, d) = match side {
        Side::Left | Side::Right => (p.1, size.1),
        _ => (p.0, size.0),
    };
    (n as f64 / d.max(1) as f64 * 65535.).clamp(0., 65535.) as u16
}
fn entry(side: Side, r: u16, (w, h): Point) -> Point {
    let scale = |n: i32| ((n as f64 * r as f64 / 65535.).round() as i32).clamp(1, n - 2);
    match side {
        Side::Left => (2, scale(h)),
        Side::Right => (w - 3, scale(h)),
        Side::Top => (scale(w), 2),
        Side::Bottom => (scale(w), h - 3),
    }
}
fn outward(side: Side, (x, y): Point, (dx, dy): Point, (w, h): Point) -> bool {
    match side {
        Side::Left => x <= 1 && dx < 0,
        Side::Right => x >= w - 2 && dx > 0,
        Side::Top => y <= 1 && dy < 0,
        Side::Bottom => y >= h - 2 && dy > 0,
    }
}
pub struct Capture {
    options: Options,
    side: Side,
    size: Point,
    pub physical: Vec<u8>,
    buttons: u8,
    pub sending: bool,
    receiving: bool,
    armed: bool,
    verified: u8,
    edge: Option<Instant>,
    cool: Instant,
    toggle: Option<u16>,
    stop: bool,
    overflow: bool,
    queue: VecDeque<Input>,
    last: Instant,
    ignored: Option<u8>,
    pub error: String,
    pub installed: bool,
}
impl Capture {
    fn new(options: Options, side: Side, size: Point) -> Self {
        Self {
            options,
            side,
            size,
            physical: vec![],
            buttons: 0,
            sending: false,
            receiving: false,
            armed: false,
            verified: 0,
            edge: None,
            cool: Instant::now(),
            toggle: None,
            stop: false,
            overflow: false,
            queue: VecDeque::new(),
            last: Instant::now(),
            ignored: None,
            error: String::new(),
            installed: false,
        }
    }
    pub fn cancel(&mut self) {
        self.stop = true;
        self.sending = false;
        self.toggle = None;
        self.queue.clear();
    }
    pub fn capture(&mut self, input: Input, p: Point) -> bool {
        if self.last.elapsed() > Duration::from_millis(950) {
            self.cancel();
            return false;
        }
        let mut shortcut = false;
        match input {
            Input::Key(k, down) => {
                let held = self.physical.contains(&k);
                if down && !held {
                    self.physical.push(k)
                } else if !down {
                    self.physical.retain(|v| *v != k);
                }
                if self.ignored == Some(k) {
                    if !down {
                        self.ignored = None;
                    }
                    return true;
                }
                let ctrl = self.physical.iter().any(|k| matches!(k, 224 | 228));
                let alt = self.physical.iter().any(|k| matches!(k, 226 | 230));
                if ctrl && alt && down && (k == self.options.escape || k == self.options.switch) {
                    shortcut = true;
                    self.ignored = Some(k);
                    if k == self.options.escape {
                        self.verified |= 1;
                        self.cancel();
                    } else if self.verified & 2 == 0 {
                        self.verified |= 2;
                    } else if self.sending || self.receiving {
                        self.cancel();
                    } else if self.armed && !held {
                        self.toggle = Some(32768);
                    }
                }
            }
            Input::Button(b, d) => {
                if d {
                    self.buttons |= 1 << b
                } else {
                    self.buttons &= !(1 << b)
                }
            }
            _ => {}
        }
        if self.receiving {
            self.cancel();
            return shortcut;
        }
        if shortcut {
            return true;
        }
        if self.stop {
            return false;
        }
        if self.sending {
            if let (Input::Move(dx, dy), Some(Input::Move(x, y)))
            | (Input::Scroll(dx, dy), Some(Input::Scroll(x, y))) = (input, self.queue.back_mut())
            {
                *x = x.saturating_add(dx);
                *y = y.saturating_add(dy);
                return true;
            }
            if self.queue.len() >= 128 {
                self.cancel();
                self.overflow = true;
                return false;
            }
            self.queue.push_back(input);
            return true;
        }
        if let Input::Move(dx, dy) = input {
            if self.armed
                && self.options.edge
                && Instant::now() >= self.cool
                && self.physical.is_empty()
                && self.buttons == 0
                && outward(self.side, p, (dx, dy), self.size)
            {
                if self.edge.get_or_insert_with(Instant::now).elapsed()
                    >= Duration::from_millis(self.options.dwell as u64)
                {
                    self.toggle = Some(ratio(self.side, p, self.size));
                    self.edge = None;
                }
            } else {
                self.edge = None
            }
        } else {
            self.edge = None
        }
        false
    }
}
#[derive(Clone, Copy, PartialEq, Debug)]
enum Role {
    Local,
    Pending(u64),
    Sending(u64),
    Receiving(u64),
}
pub struct Control {
    cap: Arc<Mutex<Capture>>,
    stop: Arc<AtomicBool>,
    role: Role,
    changed: Instant,
    seq: u64,
    side: Side,
    size: Point,
    pos: Point,
    held: Vec<u8>,
    buttons: u8,
    remote_ready: bool,
    remote_mode: Mode,
    last_sent: Instant,
    sync_at: Instant,
    last_check: Instant,
    last_ready: Option<(Mode, bool)>,
    fraction: (f64, f64),
    click_count: i64,
    last_click: Option<(u8, Point, Instant)>,
    mapped: Vec<(u8, u8)>,
    smart: bool,
    serial: u64,
    last_request: u64,
}
impl Drop for Control {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Release);
        self.reset(None);
    }
}
impl Control {
    pub fn pause(&mut self) {
        let mut c = self.cap.lock().unwrap();
        c.armed = false;
        c.queue.clear();
        c.toggle = None;
    }
    pub fn new(v: &View) -> Self {
        let size = platform::size();
        let cap = Arc::new(Mutex::new(Capture::new(
            v.config.options.clone(),
            v.side,
            size,
        )));
        let stop = Arc::new(AtomicBool::new(false));
        platform::start(cap.clone(), stop.clone());
        Self {
            cap,
            stop,
            role: Role::Local,
            changed: Instant::now(),
            seq: 0,
            side: v.side,
            size,
            pos: (0, 0),
            held: vec![],
            buttons: 0,
            remote_ready: false,
            remote_mode: v.remote,
            last_sent: Instant::now(),
            sync_at: Instant::now(),
            last_check: Instant::now(),
            last_ready: None,
            fraction: (0., 0.),
            last_click: None,
            click_count: 1,
            mapped: vec![],
            smart: false,
            serial: 0,
            last_request: 0,
        }
    }
    #[cfg(test)]
    pub(super) fn simulate(&self, input: Input) -> bool {
        self.cap.lock().unwrap().capture(input, (500, 500))
    }
    #[cfg(test)]
    pub(super) fn recorded() -> Vec<Input> {
        platform::EVENTS.with(|events| std::mem::take(&mut *events.borrow_mut()))
    }
    pub fn counters(&self) -> (u64, u64) {
        (self.serial, self.last_request)
    }
    pub fn resume(&mut self, counters: (u64, u64)) {
        (self.serial, self.last_request) = counters;
    }
    pub fn toggle(&self) {
        let mut c = self.cap.lock().unwrap();
        if self.role == Role::Local && c.armed {
            c.toggle = Some(32768)
        } else {
            c.cancel()
        }
    }
    fn reset(&mut self, back: Option<u16>) {
        let local = {
            let mut c = self.cap.lock().unwrap();
            c.cancel();
            c.receiving = false;
            c.stop = false;
            c.edge = None;
            c.cool = Instant::now() + Duration::from_millis(450);
            c.physical.clone()
        };
        if matches!(self.role, Role::Sending(_)) {
            platform::restore(entry(self.side, back.unwrap_or(32768), self.size));
        }
        for k in std::mem::take(&mut self.held).into_iter().rev() {
            if !local.contains(&k) {
                let _ = platform::inject(Input::Key(k, false), self.pos, &[], 0, 1);
            }
        }
        for b in 0..3 {
            if self.buttons & (1 << b) != 0 && self.cap.lock().unwrap().buttons & (1 << b) == 0 {
                let _ = platform::inject(Input::Button(b, false), self.pos, &[], 0, 1);
            }
        }
        self.mapped.clear();
        self.buttons = 0;
        self.seq = 0;
        self.role = Role::Local;
        self.changed = Instant::now();
        self.last_click = None;
        self.click_count = 1;
        self.fraction = (0., 0.);
    }
    pub fn release(&mut self) -> Option<Msg> {
        let r = match self.role {
            Role::Local => None,
            Role::Pending(id) | Role::Sending(id) | Role::Receiving(id) => {
                Some(Msg::Release(id, ratio(self.side, self.pos, self.size)))
            }
        };
        self.reset(None);
        r
    }
    pub fn tick(
        &mut self,
        v: &mut View,
        out: &mut Vec<Msg>,
        may_switch: bool,
    ) -> Result<(), String> {
        let o = &v.config.options;
        if self.last_check.elapsed() >= Duration::from_millis(200) {
            self.last_check = Instant::now();
            let size = platform::size();
            if size != self.size || !platform::available() {
                if let Some(m) = self.release() {
                    out.push(m)
                }
                self.size = size;
                let mut c = self.cap.lock().unwrap();
                c.size = size;
                c.verified = 0;
                if !platform::available() {
                    c.error = "桌面已锁定或输入权限不可用，恢复后请重试".into();
                }
            }
        }
        let mut c = self.cap.lock().unwrap();
        if c.last.elapsed() > Duration::from_secs(1) {
            return Err("系统暂停，已停止控制".into());
        }
        c.last = Instant::now();
        if c.options.switch != o.switch || c.options.escape != o.escape {
            c.verified = 0;
        }
        if c.options != *o {
            c.options = o.clone();
        }
        c.side = v.side;
        v.verified = c.verified;
        v.hook = c.error.clone();
        v.ready = c.installed && c.error.is_empty() && c.verified == 3;
        v.remote_ready = self.remote_ready;
        v.remote = self.remote_mode;
        if self.last_ready != Some((v.local, v.ready)) {
            out.push(Msg::Settings(v.local, v.ready));
            self.last_ready = Some((v.local, v.ready));
        }
        let both = v.ready && self.remote_ready;
        let allowed = both && v.local.allows(v.remote);
        c.armed = may_switch && allowed && self.role == Role::Local;
        if c.overflow {
            return Err("输入队列拥塞，已恢复本地控制".into());
        }
        if c.stop
            || self.side != v.side
            || match self.role {
                Role::Local => false,
                Role::Pending(_) => !allowed || self.changed.elapsed() > Duration::from_millis(600),
                Role::Sending(_) => !allowed,
                Role::Receiving(_) => !both || !v.remote.allows(v.local),
            }
        {
            drop(c);
            if let Some(msg) = self.release() {
                out.push(msg)
            }
            self.side = v.side;
        } else if may_switch
            && self.role == Role::Local
            && allowed
            && c.physical.is_empty()
            && c.buttons == 0
        {
            if let Some(r) = c.toggle.take() {
                self.serial += 1;
                let id = self.serial * 2 + u64::from(v.id < v.peer.as_ref().unwrap().id);
                self.changed = Instant::now();
                self.role = Role::Pending(id);
                out.push(Msg::Request(id, self.side, r, o.smart));
            }
        } else if let Role::Sending(id) = self.role {
            if self.last_sent.elapsed() >= Duration::from_millis(8)
                || c.queue.len() > 1
                || !matches!(c.queue.front(), Some(Input::Move(..)))
            {
                while let Some(mut input) = c.queue.pop_front() {
                    match &mut input {
                        Input::Move(x, y) => {
                            let scale = o.speed as f64 / 100.;
                            self.fraction.0 += *x as f64 * scale;
                            self.fraction.1 += *y as f64 * scale;
                            *x = self.fraction.0 as i32;
                            *y = self.fraction.1 as i32;
                            self.fraction.0 -= *x as f64;
                            self.fraction.1 -= *y as f64;
                            self.last_sent = Instant::now();
                        }
                        Input::Scroll(x, y) if o.reverse => {
                            *x = x.saturating_neg();
                            *y = y.saturating_neg();
                        }
                        _ => {}
                    }
                    self.seq += 1;
                    out.push(Msg::Frame(id, self.seq, input));
                }
            }
            if self.sync_at.elapsed() >= Duration::from_millis(250) && c.queue.is_empty() && !c.stop
            {
                self.sync_at = Instant::now();
                out.push(Msg::State(
                    id,
                    self.seq,
                    bitmap(c.physical.iter().copied()),
                    c.buttons,
                ));
            }
        }
        v.role = match self.role {
            Role::Local => "local",
            Role::Pending(_) => "pending",
            Role::Sending(_) => "sending",
            Role::Receiving(_) => "receiving",
        }
        .into();
        Ok(())
    }
    pub fn handle(&mut self, msg: Msg, v: &mut View, out: &mut Vec<Msg>) -> Result<(), String> {
        match msg {
            Msg::Settings(mode, ready) => {
                self.remote_mode = mode;
                self.remote_ready = ready;
                if !ready || mode != v.remote {
                    if let Some(m) = self.release() {
                        out.push(m)
                    }
                }
            }
            Msg::Request(id, side, r, smart) => {
                let local_wins = v.id < v.peer.as_ref().unwrap().id;
                let eligible = matches!(self.role, Role::Local)
                    || matches!(self.role,Role::Pending(_) if !local_wins);
                let mut c = self.cap.lock().unwrap();
                if id <= self.last_request
                    || id % 2 == u64::from(local_wins)
                    || !eligible
                    || !self.remote_ready
                    || !v.ready
                    || !self.remote_mode.allows(v.local)
                    || c.stop
                    || !c.physical.is_empty()
                    || c.buttons != 0
                    || side.flip() != v.side
                    || !platform::available()
                {
                    out.push(Msg::Release(id, r));
                    return Ok(());
                }
                self.last_request = id;
                c.receiving = true;
                c.armed = false;
                c.toggle = None;
                drop(c);
                self.role = Role::Receiving(id);
                self.changed = Instant::now();
                self.smart = smart && v.peer.as_ref().unwrap().os != OS;
                self.pos = entry(self.side, r, self.size);
                platform::inject(Input::Move(0, 0), self.pos, &[], 0, 1)?;
                out.push(Msg::Accept(id));
            }
            Msg::Accept(id) if self.role == Role::Pending(id) => {
                let mut c = self.cap.lock().unwrap();
                if c.stop
                    || !v.ready
                    || !self.remote_ready
                    || !v.local.allows(self.remote_mode)
                    || self.changed.elapsed() > Duration::from_millis(600)
                    || !c.physical.is_empty()
                    || c.buttons != 0
                {
                    drop(c);
                    if let Some(m) = self.release() {
                        out.push(m)
                    }
                    return Ok(());
                }
                c.sending = true;
                c.armed = false;
                drop(c);
                self.role = Role::Sending(id);
                self.changed = Instant::now();
                platform::hide()?;
            }
            Msg::Release(id, r) => {
                if matches!(self.role, Role::Pending(i)|Role::Sending(i)|Role::Receiving(i) if i==id)
                {
                    self.reset(Some(r))
                }
            }
            Msg::Frame(id, seq, input) if self.role == Role::Receiving(id) => {
                if self.cap.lock().unwrap().stop {
                    return Ok(());
                }
                if seq != self.seq + 1
                    || !self.remote_mode.allows(v.local)
                    || !self.remote_ready
                    || !v.ready
                {
                    return Err("输入序号或权限异常".into());
                }
                self.seq = seq;
                if self.apply(input)? {
                    if let Some(m) = self.release() {
                        out.push(m)
                    }
                }
            }
            Msg::State(id, seq, keys, buttons) if self.role == Role::Receiving(id) => {
                if seq != self.seq
                    || buttons != self.buttons
                    || keys != bitmap(self.mapped.iter().map(|(key, _)| *key))
                {
                    if let Some(m) = self.release() {
                        out.push(m)
                    }
                }
            }
            Msg::Frame(..) | Msg::State(..) | Msg::Accept(_) => {}
            _ => return Err("控制协议消息错误".into()),
        }
        Ok(())
    }
    fn key(&mut self, k: u8, down: bool) -> Result<(), String> {
        if down {
            if !self.held.contains(&k) {
                self.held.push(k)
            }
        } else {
            self.held.retain(|v| *v != k);
        }
        let result = platform::inject(Input::Key(k, down), self.pos, &self.held, self.buttons, 1);
        // Keep failed releases on the recovery list for one final attempt on teardown.
        if result.is_err() && !down {
            self.held.push(k);
        }
        result
    }
    fn apply(&mut self, input: Input) -> Result<bool, String> {
        let mut count = 1;
        match input {
            Input::Move(x, y) if x.unsigned_abs() <= 32768 && y.unsigned_abs() <= 32768 => {
                if self.buttons == 0
                    && self.held.is_empty()
                    && self.changed.elapsed() > Duration::from_millis(350)
                    && outward(self.side, self.pos, (x, y), self.size)
                {
                    return Ok(true);
                }
                self.pos = (
                    (self.pos.0 + x).clamp(0, self.size.0 - 1),
                    (self.pos.1 + y).clamp(0, self.size.1 - 1),
                );
            }
            Input::Button(b, d) if b < 3 => {
                if d {
                    self.buttons |= 1 << b;
                    if self.last_click.is_some_and(|(prev, p, t)| {
                        prev == b
                            && t.elapsed() < Duration::from_millis(450)
                            && (p.0 - self.pos.0).abs() < 5
                            && (p.1 - self.pos.1).abs() < 5
                    }) {
                        count = 2;
                        self.last_click = None
                    } else {
                        self.last_click = Some((b, self.pos, Instant::now()))
                    }
                } else {
                    count = self.click_count;
                    if self.buttons & (1 << b) == 0 {
                        return Ok(false);
                    }
                    self.buttons &= !(1 << b);
                }
            }
            Input::Key(k, d)
                if matches!(k,4..=115|224..=231)
                    && !matches!(rdev::usb_hid_key_from_code(k.into()), rdev::Key::Unknown(_)) =>
            {
                if d {
                    if self.smart && k == 43 {
                        let (old, new) = if cfg!(windows) {
                            (224, 226)
                        } else {
                            (226, 227)
                        };
                        if let Some(i) = self.mapped.iter().position(|(physical, target)| {
                            *target == old
                                && if cfg!(windows) {
                                    matches!(*physical, 227 | 231)
                                } else {
                                    matches!(*physical, 226 | 230)
                                }
                        }) {
                            self.key(old, false)?;
                            self.mapped[i].1 = new;
                            self.key(new, true)?;
                        }
                    }
                    let target =
                        if let Some((_, to)) = self.mapped.iter().find(|(src, _)| *src == k) {
                            *to
                        } else {
                            let to = map_key(k, self.smart, cfg!(windows));
                            self.mapped.push((k, to));
                            to
                        };
                    self.key(target, true)?;
                } else if let Some(i) = self.mapped.iter().position(|(src, _)| *src == k) {
                    let (_, target) = self.mapped.remove(i);
                    if !self.mapped.iter().any(|(_, to)| *to == target) {
                        self.key(target, false)?;
                    }
                }
                return Ok(false);
            }
            Input::Scroll(x, y) if x.unsigned_abs() <= 32768 && y.unsigned_abs() <= 32768 => {}
            _ => return Err("输入超出允许范围".into()),
        }
        if matches!(input, Input::Button(_, true)) {
            self.click_count = count;
        }
        if let Err(e) = platform::inject(input, self.pos, &self.held, self.buttons, count) {
            if let Input::Button(b, false) = input {
                self.buttons |= 1 << b;
            }
            return Err(e);
        }
        Ok(false)
    }
}
fn bitmap(keys: impl Iterator<Item = u8>) -> [u8; 32] {
    let mut bits = [0; 32];
    for k in keys {
        bits[k as usize / 8] |= 1 << (k % 8);
    }
    bits
}
fn map_key(k: u8, smart: bool, win: bool) -> u8 {
    match (k, smart, win) {
        (227 | 231, true, true) => 224,
        (224 | 228, true, false) => 227,
        _ => k,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn layouts() {
        for s in [Side::Left, Side::Right, Side::Top, Side::Bottom] {
            assert_eq!(s.flip().flip(), s);
            let p = entry(s, 32768, (2560, 1440));
            assert!(ratio(s, p, (2560, 1440)).abs_diff(32768) < 2)
        }
    }
    #[test]
    fn emergency_is_local() {
        let mut c = Capture::new(Options::default(), Side::Right, (800, 600));
        c.sending = true;
        for k in [224, 226, 41] {
            assert!(c.capture(Input::Key(k, true), (0, 0)))
        }
        assert!(c.stop && !c.sending && c.queue.is_empty())
    }
    #[test]
    fn preserve_order() {
        let mut c = Capture::new(Options::default(), Side::Right, (800, 600));
        c.sending = true;
        for i in [
            Input::Move(1, 2),
            Input::Move(2, 4),
            Input::Button(0, true),
            Input::Move(1, 1),
            Input::Scroll(2, 3),
            Input::Scroll(0, -1),
            Input::Key(4, true),
            Input::Scroll(0, 1),
        ] {
            c.capture(i, (0, 0));
        }
        assert_eq!(
            c.queue,
            vec![
                Input::Move(3, 6),
                Input::Button(0, true),
                Input::Move(1, 1),
                Input::Scroll(2, 2),
                Input::Key(4, true),
                Input::Scroll(0, 1)
            ]
        );
    }
    #[test]
    fn local_reclaims() {
        let mut c = Capture::new(Options::default(), Side::Left, (100, 100));
        c.receiving = true;
        assert!(!c.capture(Input::Button(0, true), (0, 0)));
        assert!(c.stop)
    }
    #[test]
    fn shortcuts() {
        assert_eq!(map_key(227, true, true), 224);
        assert_eq!(map_key(224, true, false), 227);
        assert_eq!(map_key(227, false, true), 227);
    }

    #[test]
    fn edge_requires_outward_motion_without_held_input() {
        for (side, p, d) in [
            (Side::Left, (0, 60), (-3, 0)),
            (Side::Right, (199, 60), (3, 0)),
            (Side::Top, (100, 0), (0, -3)),
            (Side::Bottom, (100, 119), (0, 3)),
        ] {
            let options = Options {
                dwell: 0,
                ..Options::default()
            };
            let mut c = Capture::new(options, side, (200, 120));
            c.armed = true;
            c.capture(Input::Move(-d.0, -d.1), p);
            assert!(c.toggle.is_none());
            c.capture(Input::Button(0, true), p);
            c.capture(Input::Move(d.0, d.1), p);
            assert!(c.toggle.is_none());
            c.capture(Input::Button(0, false), p);
            c.capture(Input::Move(d.0, d.1), p);
            assert!(c.toggle.is_some());
        }
    }
    #[test]
    fn queue_limit_and_stalled_manager_fail_open() {
        let mut c = Capture::new(Options::default(), Side::Top, (200, 120));
        c.sending = true;
        for i in 0..128 {
            assert!(c.capture(Input::Key(4, i % 2 == 0), (0, 0)))
        }
        assert!(!c.capture(Input::Scroll(0, 1), (0, 0)));
        assert!(c.overflow && c.queue.is_empty() && !c.sending);
        c.sending = true;
        c.last -= Duration::from_secs(1);
        assert!(!c.capture(Input::Key(4, true), (0, 0)));
        assert!(!c.sending);
    }
}
