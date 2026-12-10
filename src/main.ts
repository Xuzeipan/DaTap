import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';
import { getCurrentWindow } from '@tauri-apps/api/window';

type States = { idle: string; key: string[]; mouse: string; sleep?: string | null };
type DeskAssets = {
  body: string;
  tapLeft?: string | null;
  tapRight?: string | null;
  mouseLeft?: string | null;
  mouseRight?: string | null;
  sleep?: string | null;
};
type KeyboardQuad = {
  esc: [number, number];
  backspace: [number, number];
  lctrl: [number, number];
};
type Manifest = {
  name?: string | null;
  mode?: 'desk' | 'classic' | string | null;
  states?: States | null;
  desk?: DeskAssets | null;
  keyboard?: KeyboardQuad | null;
  mouse?: { maxOffsetPx?: number | null; maxTiltDeg?: number | null } | null;
  keyHoldMs?: number | null;
  idleToSleepSec?: number | null;
};
type Pet = { manifest: Manifest; images: Record<string, string> };
type MousePayload = { x: number; y: number; nx: number; ny: number };
type MouseBtnPayload = { button: string; down: boolean };

const BUILTIN_DEFAULT = '__builtin__:default';
const BUILTIN_PREFIX = '__builtin__:';
const isMac = navigator.userAgent.includes('Mac');
const SVG_NS = 'http://www.w3.org/2000/svg';

// DOM 引用
const stage = document.getElementById('stage')!;
const deskRig = document.getElementById('desk-rig')!;
const deskIdleEl = document.getElementById('desk-idle') as HTMLImageElement;
const deskTapLeftEl = document.getElementById('desk-tap-left') as HTMLImageElement;
const deskTapRightEl = document.getElementById('desk-tap-right') as HTMLImageElement;
const deskMouseLeftEl = document.getElementById('desk-mouse-left') as HTMLImageElement;
const deskMouseRightEl = document.getElementById('desk-mouse-right') as HTMLImageElement;
const deskSleepEl = document.getElementById('desk-sleep') as HTMLImageElement;
const kbLayer = document.getElementById('kb-layer')!;
const hint = document.getElementById('hint')!;

// 状态
const els = new Map<string, HTMLImageElement>();
let cur: HTMLImageElement | null = null;
let pet: Pet | null = null;
let isDeskMode = false;
let loadSeq = 0;
let following = true;

// 经典模式状态
let keyIdx = 0;
let lastKeyAt = 0;
let mouseActive = false;
let lastX: number | null = null;
let lastY: number | null = null;
let offX = 0;
let offY = 0;
let tilt = 0;
let releaseTimer = 0;
let mouseTimer = 0;
let sleepTimer = 0;
let lastTouch = 0;

// 透明区域点击穿透状态
const win = getCurrentWindow();
const probe = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
let wx = 0;
let wy = 0;
let scale = 1;
let probeReady = false;
let ignoring = false;
let wantIgnore = false;
let applying = false;

async function syncWin() {
  try {
    const p = await win.outerPosition();
    wx = p.x;
    wy = p.y;
    scale = await win.scaleFactor();
  } catch {
    // 忽略窗口未就绪时的瞬时错误
  }
}

function repaintProbe(img: HTMLImageElement | null) {
  if (!img || !img.complete || img.naturalWidth === 0) return;
  const w = window.innerWidth || 420;
  const h = window.innerHeight || 315;
  if (probe.canvas.width !== w || probe.canvas.height !== h) {
    probe.canvas.width = w;
    probe.canvas.height = h;
  } else {
    probe.clearRect(0, 0, w, h);
  }
  probe.drawImage(img, 0, 0, w, h);
  probeReady = true;
}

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
  void setIgnore(false);
}

function hitTest(gx: number, gy: number) {
  if (!probeReady) return;
  const px = isMac ? gx - wx / scale : (gx - wx) / scale;
  const py = isMac ? gy - wy / scale : (gy - wy) / scale;
  const w = probe.canvas.width;
  const h = probe.canvas.height;

  let lx = px;
  let ly = py;
  if (!isDeskMode && (offX || offY || tilt)) {
    const r = (-tilt * Math.PI) / 180;
    const dx = px - w / 2 - offX;
    const dy = py - h / 2 - offY;
    lx = dx * Math.cos(r) - dy * Math.sin(r) + w / 2;
    ly = dx * Math.sin(r) + dy * Math.cos(r) + h / 2;
  }

  let hit = false;
  if (lx >= 0 && ly >= 0 && lx < w && ly < h) {
    hit = probe.getImageData(lx | 0, ly | 0, 1, 1).data[3] > 16;
  }
  void setIgnore(!hit);
}

type KeySpec = { id: string; w?: number; side: 'left' | 'right' };
// 旋转 180° 后：猫咪左手侧 Q/A/Z 在画面偏右，右手侧 P/L/Enter 在画面偏左
const KB_ROWS: KeySpec[][] = [
  [
    { id: 'Escape', w: 1.1, side: 'right' },
    { id: 'Num1', side: 'right' },
    { id: 'Num2', side: 'right' },
    { id: 'Num3', side: 'right' },
    { id: 'Num4', side: 'right' },
    { id: 'Num5', side: 'right' },
    { id: 'Num6', side: 'right' },
    { id: 'Num7', side: 'left' },
    { id: 'Num8', side: 'left' },
    { id: 'Num9', side: 'left' },
    { id: 'Num0', side: 'left' },
    { id: 'Minus', side: 'left' },
    { id: 'Equal', side: 'left' },
    { id: 'Backspace', w: 1.5, side: 'left' },
  ],
  [
    { id: 'Tab', w: 1.4, side: 'right' },
    { id: 'KeyQ', side: 'right' },
    { id: 'KeyW', side: 'right' },
    { id: 'KeyE', side: 'right' },
    { id: 'KeyR', side: 'right' },
    { id: 'KeyT', side: 'right' },
    { id: 'KeyY', side: 'left' },
    { id: 'KeyU', side: 'left' },
    { id: 'KeyI', side: 'left' },
    { id: 'KeyO', side: 'left' },
    { id: 'KeyP', side: 'left' },
    { id: 'LeftBracket', side: 'left' },
    { id: 'RightBracket', side: 'left' },
    { id: 'BackSlash', w: 1.2, side: 'left' },
  ],
  [
    { id: 'CapsLock', w: 1.7, side: 'right' },
    { id: 'KeyA', side: 'right' },
    { id: 'KeyS', side: 'right' },
    { id: 'KeyD', side: 'right' },
    { id: 'KeyF', side: 'right' },
    { id: 'KeyG', side: 'right' },
    { id: 'KeyH', side: 'left' },
    { id: 'KeyJ', side: 'left' },
    { id: 'KeyK', side: 'left' },
    { id: 'KeyL', side: 'left' },
    { id: 'SemiColon', side: 'left' },
    { id: 'Quote', side: 'left' },
    { id: 'Return', w: 1.9, side: 'left' },
  ],
  [
    { id: 'ShiftLeft', w: 2.2, side: 'right' },
    { id: 'KeyZ', side: 'right' },
    { id: 'KeyX', side: 'right' },
    { id: 'KeyC', side: 'right' },
    { id: 'KeyV', side: 'right' },
    { id: 'KeyB', side: 'right' },
    { id: 'KeyN', side: 'left' },
    { id: 'KeyM', side: 'left' },
    { id: 'Comma', side: 'left' },
    { id: 'Dot', side: 'left' },
    { id: 'Slash', side: 'left' },
    { id: 'ShiftRight', w: 2.4, side: 'left' },
  ],
  [
    { id: 'ControlLeft', w: 1.4, side: 'right' },
    { id: 'AltLeft', w: 1.3, side: 'right' },
    { id: 'MetaLeft', w: 1.4, side: 'right' },
    { id: 'Space', w: 6.2, side: 'left' },
    { id: 'MetaRight', w: 1.3, side: 'left' },
    { id: 'AltRight', w: 1.3, side: 'left' },
    { id: 'ControlRight', w: 1.7, side: 'left' },
  ],
];

const keyEls = new Map<string, SVGRectElement>();
const keySides = new Map<string, 'left' | 'right'>();
const keyReleaseTimers = new Map<string, number>();
const pressedKeys = new Set<string>();
let deskCurEl: HTMLImageElement = deskIdleEl;
let deskTapTimer = 0;
let deskMouseTimer = 0;
let deskMouseDir: 'left' | 'right' | null = null;
let tapToggle = false;

function svgEl<K extends keyof SVGElementTagNameMap>(
  tag: K,
  attrs: Record<string, string | number>
): SVGElementTagNameMap[K] {
  const el = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, String(v));
  return el;
}

function clearPressedKeys() {
  keyReleaseTimers.forEach((t) => clearTimeout(t));
  keyReleaseTimers.clear();
  pressedKeys.forEach((c) => keyEls.get(c)?.classList.remove('down'));
  pressedKeys.clear();
}

function buildBacklitKeyboard(quad?: KeyboardQuad | null) {
  clearPressedKeys();
  kbLayer.replaceChildren();
  keyEls.clear();
  keySides.clear();

  // 始终保留左右键区映射，即使不显示背光色块也能正确切换左右敲键姿态
  for (const row of KB_ROWS) {
    for (const key of row) keySides.set(key.id, key.side);
  }
  if (!quad) return;

  const [ex, ey] = quad.esc;
  const [bx, by] = quad.backspace;
  const [cx0, cy0] = quad.lctrl;
  const a = (bx - ex) / 140;
  const b = (by - ey) / 140;
  const c = (cx0 - ex) / 52;
  const d = (cy0 - ey) / 52;

  const root = svgEl('g', {
    transform: `matrix(${a.toFixed(4)} ${b.toFixed(4)} ${c.toFixed(4)} ${d.toFixed(4)} ${ex.toFixed(2)} ${ey.toFixed(2)})`,
  });

  const gap = 1.6;
  const rowH = (52 - gap * (KB_ROWS.length - 1)) / KB_ROWS.length;

  KB_ROWS.forEach((row, rIdx) => {
    const totalUnits = row.reduce((sum, k) => sum + (k.w ?? 1), 0);
    const unitW = (140 - gap * (row.length - 1)) / totalUnits;
    let cx = 0;
    const cy = rIdx * (rowH + gap);

    for (const key of row) {
      const kw = unitW * (key.w ?? 1);
      const rect = svgEl('rect', {
        class: 'key-glow',
        x: cx.toFixed(2),
        y: cy.toFixed(2),
        width: kw.toFixed(2),
        height: rowH.toFixed(2),
        rx: 2,
      });
      root.appendChild(rect);
      keyEls.set(key.id, rect);
      cx += kw + gap;
    }
  });

  kbLayer.appendChild(root);
}

function showDeskPose(target: HTMLImageElement) {
  if (!target.src) return;
  if (target !== deskCurEl) {
    deskCurEl.classList.remove('on');
    target.classList.add('on');
    deskCurEl = target;
  }
  repaintProbe(target);
}

function restDeskPose() {
  if (deskMouseDir === 'left') {
    showDeskPose(deskMouseLeftEl);
  } else if (deskMouseDir === 'right') {
    showDeskPose(deskMouseRightEl);
  } else {
    showDeskPose(deskIdleEl);
  }
}

// ---------- 通用宠物加载 ----------
function validate(m: Manifest) {
  if (m?.mode === 'desk') {
    const d = m.desk;
    if (!d || typeof d.body !== 'string') {
      throw new Error('desk manifest 缺少 body');
    }
    return;
  }
  const s = m?.states;
  if (
    !s ||
    typeof s.idle !== 'string' ||
    typeof s.mouse !== 'string' ||
    !Array.isArray(s.key) ||
    s.key.length === 0
  ) {
    throw new Error('manifest 缺少 idle / key / mouse');
  }
}

function manifestFiles(m: Manifest): string[] {
  const files: string[] = [];
  if (m.desk) {
    files.push(m.desk.body);
    if (m.desk.tapLeft) files.push(m.desk.tapLeft);
    if (m.desk.tapRight) files.push(m.desk.tapRight);
    if (m.desk.mouseLeft) files.push(m.desk.mouseLeft);
    if (m.desk.mouseRight) files.push(m.desk.mouseRight);
    if (m.desk.sleep) files.push(m.desk.sleep);
  }
  if (m.states) {
    files.push(m.states.idle, m.states.mouse, ...m.states.key);
    if (m.states.sleep) files.push(m.states.sleep);
  }
  return files;
}

function builtinSlug(id: string): string | null {
  if (id === '__builtin__') return 'default';
  if (id.startsWith(BUILTIN_PREFIX)) {
    const slug = id.slice(BUILTIN_PREFIX.length);
    if (/^[a-z0-9_-]+$/i.test(slug)) return slug;
  }
  return null;
}

async function fetchPet(id: string): Promise<Pet> {
  const slug = builtinSlug(id);
  if (slug) {
    const base = `/pets/${slug}/`;
    const manifest: Manifest = await (await fetch(base + 'manifest.json')).json();
    validate(manifest);
    const images: Record<string, string> = {};
    for (const f of new Set(manifestFiles(manifest))) images[f] = base + f;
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
  repaintProbe(el);
}

function setOffset(x: number, y: number, deg: number) {
  offX = x;
  offY = y;
  tilt = deg;
  stage.style.transform =
    x || y || deg ? `translate(${x}px, ${y}px) rotate(${deg}deg)` : '';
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
    if (id === BUILTIN_DEFAULT) {
      hint.textContent = `内置宠物加载失败：${String(e)}`;
      hint.hidden = false;
      return;
    }
    id = BUILTIN_DEFAULT;
    try {
      next = await fetchPet(id);
    } catch (e2) {
      console.error('builtin pet failed', e2);
      hint.textContent = `内置宠物加载失败：${String(e2)}`;
      hint.hidden = false;
      return;
    }
  }

  const loaded = await Promise.all(
    Object.entries(next.images).map(async ([file, src]) => {
      const img = new Image();
      img.draggable = false;
      img.src = src;
      await img.decode().catch(() => {});
      return [file, img] as const;
    })
  );
  if (seq !== loadSeq) return;

  pet = next;
  isDeskMode = pet.manifest.mode === 'desk' && !!pet.manifest.desk;

  if (isDeskMode && pet.manifest.desk) {
    stage.hidden = true;
    deskRig.hidden = false;
    const d = pet.manifest.desk;
    deskIdleEl.src = pet.images[d.body];
    deskTapLeftEl.src = d.tapLeft ? pet.images[d.tapLeft] : pet.images[d.body];
    deskTapRightEl.src = d.tapRight ? pet.images[d.tapRight] : pet.images[d.body];
    deskMouseLeftEl.src = d.mouseLeft ? pet.images[d.mouseLeft] : pet.images[d.body];
    deskMouseRightEl.src = d.mouseRight ? pet.images[d.mouseRight] : pet.images[d.body];
    deskSleepEl.src = d.sleep ? pet.images[d.sleep] : pet.images[d.body];
    await deskIdleEl.decode().catch(() => {});
    showDeskPose(deskIdleEl);
    buildBacklitKeyboard(pet.manifest.keyboard);
  } else if (pet.manifest.states) {
    deskRig.hidden = true;
    stage.hidden = false;
    els.clear();
    cur = null;
    keyIdx = 0;
    loaded.forEach(([file, img]) => els.set(file, img));
    stage.replaceChildren(...loaded.map(([, img]) => img));
    show(pet.manifest.states.idle);
  }

  localStorage.setItem('pet', id);
  armSleep();
}

function armSleep() {
  if (!pet) return;
  clearTimeout(sleepTimer);
  const ms = (pet.manifest.idleToSleepSec ?? 60) * 1000;
  sleepTimer = window.setTimeout(() => {
    if (!pet) return;
    if (isDeskMode) {
      deskMouseDir = null;
      showDeskPose(deskSleepEl);
    } else if (pet.manifest.states) {
      show(pet.manifest.states.sleep ?? pet.manifest.states.idle);
    }
  }, ms);
}

function touch() {
  if (isDeskMode && deskCurEl === deskSleepEl) showDeskPose(deskIdleEl);
  const now = performance.now();
  if (now - lastTouch > 500) {
    lastTouch = now;
    armSleep();
  }
}

function restPose() {
  if (pet?.manifest.states) {
    show(mouseActive ? pet.manifest.states.mouse : pet.manifest.states.idle);
  }
}

function releaseKeyVisual(code: string) {
  const t = keyReleaseTimers.get(code);
  if (t !== undefined) {
    clearTimeout(t);
    keyReleaseTimers.delete(code);
  }
  keyEls.get(code)?.classList.remove('down');
  pressedKeys.delete(code);
}

// ---------- 事件处理 ----------
function onKeyDown(code: string) {
  if (!pet || !following) return;
  touch();
  lastKeyAt = performance.now();

  if (isDeskMode) {
    const keyEl = keyEls.get(code);
    if (keyEl) keyEl.classList.add('down');
    pressedKeys.add(code);

    // 单键防卡死兜底：若系统快捷键/切窗导致漏发 KeyUp，600ms 后自动熄灭该键背光
    const prevTimer = keyReleaseTimers.get(code);
    if (prevTimer !== undefined) clearTimeout(prevTimer);
    keyReleaseTimers.set(
      code,
      window.setTimeout(() => releaseKeyVisual(code), 600)
    );

    const side = keySides.get(code);
    if (side === 'left') {
      showDeskPose(deskTapLeftEl);
    } else if (side === 'right') {
      showDeskPose(deskTapRightEl);
    } else {
      tapToggle = !tapToggle;
      showDeskPose(tapToggle ? deskTapLeftEl : deskTapRightEl);
    }

    clearTimeout(deskTapTimer);
    deskTapTimer = window.setTimeout(() => {
      restDeskPose();
    }, pet.manifest.keyHoldMs ?? 110);
    return;
  }

  if (pet.manifest.states) {
    const keys = pet.manifest.states.key;
    keyIdx = (keyIdx + 1) % keys.length;
    show(keys[keyIdx]);
    clearTimeout(releaseTimer);
    releaseTimer = window.setTimeout(restPose, pet.manifest.keyHoldMs ?? 120);
  }
}

function onKeyUp(code: string) {
  if (!isDeskMode) return;
  releaseKeyVisual(code);
  if (pressedKeys.size === 0) {
    restDeskPose();
  }
}

function onMouse(payload: MousePayload) {
  hitTest(payload.x, payload.y);
  if (!pet || !following) return;
  touch();

  if (isDeskMode) {
    if (lastX !== null) {
      const dx = payload.x - lastX;
      if (dx < -1.5) {
        deskMouseDir = 'left';
      } else if (dx > 1.5) {
        deskMouseDir = 'right';
      }
    }
    lastX = payload.x;
    lastY = payload.y;

    const hold = pet.manifest.keyHoldMs ?? 110;
    if (performance.now() - lastKeyAt > hold && deskMouseDir) {
      showDeskPose(deskMouseDir === 'left' ? deskMouseLeftEl : deskMouseRightEl);
    }

    clearTimeout(deskMouseTimer);
    deskMouseTimer = window.setTimeout(() => {
      deskMouseDir = null;
      lastX = lastY = null;
      if (performance.now() - lastKeyAt > hold) {
        showDeskPose(deskIdleEl);
      }
    }, 350);
    return;
  }

  if (!pet.manifest.states) return;
  const m = pet.manifest.mouse ?? {};
  if (lastX !== null && lastY !== null) {
    const maxOff = m.maxOffsetPx ?? 12;
    const maxTilt = m.maxTiltDeg ?? 4;
    const nx = Math.max(-1, Math.min(1, (payload.x - lastX) / 20));
    const ny = Math.max(-1, Math.min(1, (payload.y - lastY) / 20));
    setOffset(nx * maxOff, ny * maxOff, nx * maxTilt);
  }
  lastX = payload.x;
  lastY = payload.y;
  mouseActive = true;
  const hold = pet.manifest.keyHoldMs ?? 120;
  if (performance.now() - lastKeyAt > hold) show(pet.manifest.states.mouse);

  clearTimeout(mouseTimer);
  mouseTimer = window.setTimeout(() => {
    mouseActive = false;
    lastX = lastY = null;
    setOffset(0, 0, 0);
    if (pet?.manifest.states && performance.now() - lastKeyAt > hold) {
      show(pet.manifest.states.idle);
    }
  }, 400);
}

function onMouseBtn(payload: MouseBtnPayload) {
  if (!pet || !following || !isDeskMode || !payload.down) return;
  touch();
  const hold = pet.manifest.keyHoldMs ?? 110;
  if (performance.now() - lastKeyAt > hold) {
    const dir = payload.button === 'right' ? 'right' : 'left';
    deskMouseDir = dir;
    showDeskPose(dir === 'left' ? deskMouseLeftEl : deskMouseRightEl);
    clearTimeout(deskMouseTimer);
    deskMouseTimer = window.setTimeout(() => {
      deskMouseDir = null;
      if (performance.now() - lastKeyAt > hold) showDeskPose(deskIdleEl);
    }, 220);
  }
}

function setFollowing(on: boolean) {
  following = on;
  if (on) return;
  releaseCursor();
  clearTimeout(mouseTimer);
  clearTimeout(releaseTimer);
  clearTimeout(deskTapTimer);
  clearTimeout(deskMouseTimer);
  mouseActive = false;
  deskMouseDir = null;
  lastX = lastY = null;
  setOffset(0, 0, 0);
  if (isDeskMode) {
    clearPressedKeys();
    showDeskPose(deskIdleEl);
  } else if (pet?.manifest.states) {
    show(pet.manifest.states.idle);
  }
}

async function main() {
  await syncWin();
  await win.onMoved(syncWin);
  await win.onScaleChanged(syncWin);
  await win.onResized(() => {
    void syncWin();
    repaintProbe(isDeskMode ? deskCurEl : cur);
  });
  window.addEventListener('resize', () => {
    repaintProbe(isDeskMode ? deskCurEl : cur);
  });
  await applyPet(localStorage.getItem('pet') ?? BUILTIN_DEFAULT);
  await listen<string>('pet://key-down', (e) => onKeyDown(e.payload));
  await listen<string>('pet://key-up', (e) => onKeyUp(e.payload));
  await listen<MousePayload>('pet://mouse', (e) => onMouse(e.payload));
  await listen<MouseBtnPayload>('pet://mouse-btn', (e) => onMouseBtn(e.payload));
  await listen<string>('pet://switch', (e) => applyPet(e.payload));
  await listen<boolean>('pet://listening', (e) => setFollowing(e.payload));
  await listen<string>('pet://listen-error', (e) => showHint(e.payload));
  const err = await invoke<string | null>('listener_error');
  if (err) {
    showHint(err);
  } else if (isMac) {
    const granted = await invoke<boolean>('check_input_permission').catch(() => true);
    if (!granted) showHint('macOS Input Monitoring permission not granted');
  }
}

main();
