import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';
import './updates.css';

type Status = { current: string; latest: string | null; notes: string; phase: string; downloaded: number; total: number | null; error: string | null };
const el = (id: string) => document.getElementById(id)!;
const check = el('check') as HTMLButtonElement;
const action = el('action') as HTMLButtonElement;
const progress = el('progress') as HTMLProgressElement;
let state: Status | undefined;
let pending = false;
const labels: Record<string, string> = { idle: '准备检查更新', checking: '正在检查更新…', available: '有新版本可用', current: '已是最新版本', downloading: '正在下载并验证签名…', ready: '已验证签名，可以安装', installing: '正在安装，即将重启…', error: '暂时无法检查更新' };
const mb = (bytes: number) => `${(bytes / 1048576).toFixed(1)} MB`;
function render(s: Status) {
  state = s;
  el('current').textContent = s.current;
  el('latest').textContent = s.latest ?? (s.phase === 'current' ? s.current : '尚未获取');
  el('status').textContent = labels[s.phase] ?? s.phase;
  el('notes').textContent = s.notes || '暂无新版本说明。';
  el('error').hidden = !s.error;
  el('error').textContent = s.error;
  const downloading = s.phase === 'downloading';
  progress.hidden = !downloading;
  if (s.total) { progress.max = s.total; progress.value = s.downloaded; }
  else progress.removeAttribute('value');
  el('size').hidden = !downloading;
  el('size').textContent = s.total ? `${mb(s.downloaded)} / ${mb(s.total)}` : `已下载 ${mb(s.downloaded)}`;
  const busy = pending || ['checking', 'downloading', 'installing'].includes(s.phase);
  check.disabled = busy || s.phase === 'ready';
  action.hidden = !['available', 'ready', 'downloading', 'installing'].includes(s.phase);
  action.disabled = busy;
  action.textContent = s.phase === 'ready' ? '安装并重启' : s.phase === 'downloading' ? '下载中…' : s.phase === 'installing' ? '安装中…' : '下载更新';
}
async function run(command: string) {
  if (pending) return;
  pending = true;
  if (state) render(state);
  let commandError: string | undefined;
  try { await invoke(command); }
  catch (error) { commandError = String(error); }
  finally {
    pending = false;
    try { render(await invoke<Status>('update_status')); }
    catch { check.disabled = false; action.disabled = false; }
    if (commandError) { el('error').textContent = commandError; el('error').hidden = false; }
  }
}
check.addEventListener('click', () => void run('check_updates'));
action.addEventListener('click', () => void run(state?.phase === 'ready' ? 'install_update' : 'download_update'));
async function init() {
  await listen<Status>('update-status', ({ payload }) => render(payload));
  render(await invoke<Status>('update_status'));
  if (state?.phase === 'idle') await run('check_updates');
}
void init().catch((error) => { el('error').hidden = false; el('error').textContent = `无法连接桌面更新服务：${String(error)}`; });
