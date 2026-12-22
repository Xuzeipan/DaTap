import { invoke } from '@tauri-apps/api/core';
import './style.css';

type Mode = 'Both' | 'Send' | 'Receive';
type Peer = { id: string; name: string; os: string; ip: string; compatible: boolean };
type Trusted = Peer & { auto: boolean; paused: boolean; mode: Mode };
type Options = {
  name: string;
  mode: Mode;
  switch: number;
  escape: number;
  speed: number;
  dwell: number;
  tips: boolean;
  edge: boolean;
  smart: boolean;
  reverse: boolean;
};
type View = {
  radio: string;
  candidates: string[];
  rate: number;
  gap_ms: number;
  config: { route: string; enabled: boolean; options: Options; trusted: Trusted[] };
  id: string;
  ips: string[];
  nearby: Peer[];
  peer: Peer | null;
  phase: string;
  status: string;
  error: string;
  code: string;
  token: string;
  remaining: number;
  confirmed: boolean;
  rtt: number;
  heartbeat_paused: boolean;
  side: string;
  remote: Mode;
  local: Mode;
  ready: boolean;
  remote_ready: boolean;
  verified: number;
  hook: string;
  role: string;
};
const $ = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T;
const field = (id: string) => $<HTMLInputElement>(id);
const text = (id: string, value: string) => {
  if ($(id).textContent !== value) $(id).textContent = value;
};
const show = (id: string, visible: boolean) => {
  $(id).hidden = !visible;
};
let previous: View | undefined,
  dirty = false,
  timer = 0,
  dragging = false;
const form = $<HTMLFormElement>('options');
const keys: Record<number, string> = {
  44: 'Space',
  58: 'F1',
  59: 'F2',
  41: 'Esc',
  68: 'F11',
  69: 'F12',
};
const chord = (k: number) => 'Ctrl + Alt + ' + keys[k];
const platform = (p: Peer) => (p.os === 'macos' ? 'macOS' : 'Windows');
const isMac = navigator.userAgent.includes('Macintosh');
show('input', isMac);
text('permission', isMac ? '辅助功能' : '网络防火墙');
function notify(message: string) {
  text('toast', message);
  show('toast', true);
  clearTimeout(timer);
  timer = window.setTimeout(() => show('toast', false), 2500);
}
async function send(action: string, data: object = {}) {
  try {
    await invoke('link_action', { request: { action, ...data } });
    return true;
  } catch (e) {
    notify(String(e));
    return false;
  }
}
function tab(name: string) {
  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-tab]')) {
    el.classList.toggle('active', el.dataset.tab === name);
    show(el.dataset.tab!, el.dataset.tab === name);
  }
}
document
  .querySelectorAll<HTMLButtonElement>('[data-tab]')
  .forEach((el) => (el.onclick = () => tab(el.dataset.tab!)));
$('enable').onclick = () => send('Enable', { on: true });
$('on').onchange = () => send('Enable', { on: field('on').checked });
$('route').onchange = () => send('Route', { route: field('route').value });
$('pairBluetooth').onclick = () => send('PairBluetooth', {id: ''});
$('refresh').onclick = () => send('Refresh');
$('retry').onclick = () => send('Retry');
$('input').onclick = () => invoke('open_input_settings').catch((e) => notify(String(e)));
$('permission').onclick = () => send('Permissions');
$('confirm').onclick = () => send('Confirm', { token: previous?.token, trust: field('trust').checked });
$('switch').onclick = () => send('Toggle');
document
  .querySelectorAll<HTMLButtonElement>('[data-disconnect]')
  .forEach((el) => (el.onclick = () => send('Disconnect')));
$('manual').onsubmit = (e) => {
  e.preventDefault();
  const ip = field('address').value.trim();
  if (!/^(\d{1,3}\.){3}\d{1,3}$/.test(ip) || ip.split('.').some((n) => Number(n) > 255))
    return notify('请输入有效的局域网 IPv4 地址');
  send('Connect', { ip, id: '' });
};
form.oninput = () => {
  dirty = true;
};
form.onsubmit = async (e) => {
  e.preventDefault();
  if (!previous) return;
  const options: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(previous.config.options)) {
    const el = form.elements.namedItem(key) as HTMLInputElement;
    options[key] =
      typeof value === 'boolean'
        ? el.checked
        : typeof value === 'number'
          ? Number(el.value)
          : el.value.trim();
  }
  if (await send('Set', { options })) {
    dirty = false;
    notify('设置已提交');
  }
};
$('side').onchange = () => send('Layout', { side: field('side').value });
const other = $('other');
function sideAt(e: PointerEvent) {
  const rect = $('board').getBoundingClientRect();
  const x = (e.clientX - rect.left) / rect.width - 0.5,
    y = (e.clientY - rect.top) / rect.height - 0.5;
  return Math.abs(x) > Math.abs(y) ? (x > 0 ? 'Right' : 'Left') : y > 0 ? 'Bottom' : 'Top';
}
other.onpointerdown = (e) => {
  other.setPointerCapture(e.pointerId);
  dragging = true;
};
other.onpointermove = (e) => {
  if (dragging) $('board').dataset.side = sideAt(e);
};
other.onpointerup = (e) => {
  if (dragging) send('Layout', { side: sideAt(e) });
  dragging = false;
};
other.onpointercancel = () => {
  dragging = false;
};
function button(label: string, fn: () => void) {
  const b = document.createElement('button');
  b.textContent = label;
  b.onclick = fn;
  return b;
}
function list(v: View, trusted: boolean) {
  const root = $(trusted ? 'records' : 'nearby');
  root.replaceChildren();
  const peers = trusted ? v.config.trusted : [...v.nearby];
  if (!trusted && v.phase === 'idle') {
    for (const id of v.candidates) peers.push({
      id, os: 'macos', ip: '0.0.0.0', compatible: true,
      name: '附近的 Mac · ' + id.slice(-4).toUpperCase(),
    });
  }
  if (!trusted && v.peer && !peers.some(p => p.id === v.peer?.id)) peers.push(v.peer);
  if (!peers.length) {
    const empty = document.createElement('p');
    empty.className = 'blank';
    empty.textContent = trusted ? '配对时勾选信任后，设备会显示在这里。' : v.config.route === 'Bluetooth' ? 'Mac 广播服务，Windows 发起连接。请在两端核对配对码。' : '正在查找附近设备…';
    root.append(empty);
  }
  for (const p of peers) {
    const row = document.createElement('article');
    row.className = 'row';
    const near = v.nearby.find((n) => n.id === p.id);
    const current = v.peer?.id === p.id;
    const info = document.createElement('div');
    info.className = 'grow';
    const title = document.createElement('strong');
    title.textContent = p.name;
    const meta = document.createElement('p');
    meta.textContent = [
      platform(p),
      (near?.ip ?? p.ip) === '0.0.0.0' ? '蓝牙' : '局域网 ' + (near?.ip ?? p.ip),
      current ? '当前设备' : p.id.startsWith('ble-') ? '待核对配对码' : near ? '在线' : '未发现',
    ].join(' · ');
    info.append(title, meta);
    row.append(info);
    const compatible = near?.compatible !== false;
    const connect = button(compatible ? '连接' : '协议不兼容', () => {
      tab('home');
      if (v.config.route === 'Bluetooth' || (near?.ip ?? p.ip) === '0.0.0.0') {
        if (v.config.route === 'Lan') notify('请先允许蓝牙，或在附近设备中选择局域网地址');
        else if (isMac) notify('请从 Windows 发起蓝牙连接');
        else send('PairBluetooth', {id: p.id});
        return;
      }
      send('Connect', { id: p.id, ip: near?.ip ?? p.ip });
    });
    connect.disabled = !compatible || !v.config.enabled || v.phase !== 'idle';
    if (trusted) {
      const t = p as Trusted;
      const select = (form.elements.namedItem('mode') as HTMLSelectElement).cloneNode(
        true,
      ) as HTMLSelectElement;
      select.value = t.mode;
      select.setAttribute('aria-label', '控制方向');
      const label = document.createElement('label');
      label.className = 'row';
      const check = document.createElement('input');
      check.type = 'checkbox';
      check.checked = t.auto && !t.paused;
      label.append(check, '自动重连');
      check.onchange = select.onchange = () =>
        send('Trust', { id: p.id, auto: check.checked, mode: select.value });
      if (t.paused) meta.textContent += ' · 已暂停';
      row.append(select, label);
      const forget = button('移除', () => {
        forget.textContent = '确认移除';
        forget.onclick = () => send('Forget', { id: p.id });
      });
      row.append(forget);
    }
    if (!current) row.append(connect);
    root.append(row);
  }
}
function render(v: View) {
  const { options: o, enabled } = v.config;
  if (!dirty && JSON.stringify(o) !== JSON.stringify(previous?.config.options)) {
    for (const [k, val] of Object.entries(o)) {
      const el = form.elements.namedItem(k) as HTMLInputElement;
      if (typeof val === 'boolean') el.checked = val;
      else el.value = String(val);
    }
  }
  field('on').checked = enabled;
  text('status', v.status);
  text('name', o.name);
  const route = v.config.route;
  if (document.activeElement !== $('route')) field('route').value = route;
  show('manual', route !== 'Bluetooth');
  show('lanHelp', route !== 'Bluetooth');
  show('pairBluetooth', !isMac && enabled && route !== 'Lan' && v.phase === 'idle');
  text('radio', route === 'Lan' ? '不使用蓝牙' : v.radio || '允许 Mac 广播、Windows 扫描');
  text('ip', route === 'Bluetooth' ? '局域网已停用' : v.ips.join(' · ') || '暂无局域网地址');
  document.body.classList.toggle('enabled', enabled);
  text('error', v.error || v.hook);
  show('alert', !!(v.error || v.hook));
  show('off', !enabled);
  show('discover', enabled && v.phase === 'idle');
  show('waiting', enabled && ['auth', 'connecting'].includes(v.phase));
  show('pair', v.phase === 'pair');
  show('connected', v.phase === 'connected');
  if (v.phase === 'pair' && v.token !== previous?.token) {
    tab('home');
    field('trust').checked = false;
  }
  const stamp = (s?: View) =>
    JSON.stringify([s?.config.route, s?.candidates, s?.nearby, s?.config.trusted, s?.phase, s?.config.enabled, s?.peer?.id]);
  if (stamp(v) !== stamp(previous)) {
    list(v, true);
    list(v, false);
  }
  if (v.peer) {
    const sendAllowed = v.local !== 'Receive' && v.remote !== 'Send';
    const receive = v.local !== 'Send' && v.remote !== 'Receive';
    const direction = sendAllowed
      ? receive
        ? '双向控制'
        : '仅控制对方'
      : receive
        ? '仅允许对方控制本机'
        : '双方权限不匹配';
    text('who', v.peer.name + ' · ' + platform(v.peer));
    text('direction', (v.peer.ip === '0.0.0.0' ? '蓝牙' : v.peer.ip) + '  /  ' + direction);
    text('code', v.code);
    text('time', '剩余 ' + v.remaining + ' 秒');
    field('confirm').disabled = field('trust').disabled = v.confirmed;
    text('confirm', v.confirmed ? '等待对方确认' : '数字一致，确认配对');
    text('security', '已加密  ·  ' + direction);
    text('latency', v.heartbeat_paused ? '等待心跳响应' : '往返 ' + v.rtt + ' ms' +
      (v.role === 'receiving' ? ' · 接收 ' + v.rate + ' 帧/秒 · 最大间隔 ' + v.gap_ms + ' ms' : ''));
    if (!dragging) $('board').dataset.side = v.side;
    field('side').value = v.side;
    text('other', v.peer.name);
    text('local', o.name + ' · 本机');
    const active = ['sending', 'receiving'].includes(v.role);
    field('switch').disabled = v.heartbeat_paused || (!active && (!v.ready || !v.remote_ready || !sendAllowed));
    text('switch', active ? '恢复本机' : '切换控制');
    text(
      'ready',
      v.hook
        ? '需要系统权限'
        : v.heartbeat_paused
          ? '网络恢复后可重新切换控制'
          : !v.ready
            ? '请在本机依次按下两个快捷键'
            : !v.remote_ready
              ? '等待对方验证快捷键'
              : v.status,
    );
    const mark = (n: number) => (v.verified & n ? '✓ ' : '');
    text('verify', mark(1) + '退出 ' + chord(o.escape) + '　' + mark(2) + '切换 ' + chord(o.switch));
    if (o.tips && previous?.role && v.role !== previous.role && v.role !== 'pending') notify(v.status);
  }
  previous = v;
}
async function poll() {
  try {
    render(await invoke<View>('link_status'));
  } catch (e) {
    text('error', String(e));
    show('alert', true);
  } finally {
    window.setTimeout(poll, 300);
  }
}
poll();
