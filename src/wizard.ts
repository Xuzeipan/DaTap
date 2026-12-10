import { invoke } from '@tauri-apps/api/core';
import { getCurrentWindow } from '@tauri-apps/api/window';
import { listen } from '@tauri-apps/api/event';

let dirty = false;
let editRevision = 0;
function markDirty() { dirty = true; editRevision += 1; }
let saving = false;
let closePending = false;
document.addEventListener('input', markDirty);
document.addEventListener('change', markDirty);
document.addEventListener('pointerdown', (event) => {
  if ((event.target as Element).closest('.cal-handle, .style-card, [data-style]')) markDirty();
});
void getCurrentWindow().onCloseRequested(async (event) => {
  event.preventDefault();
  if (saving || closePending) return;
  closePending = true;
  try {
    if (!dirty || await invoke<boolean>('confirm_wizard_close')) await getCurrentWindow().destroy();
  } finally { closePending = false; }
});
void listen('wizard-exit-blocked', () => setStatus('请先保存作品并关闭向导，再从托盘退出。', 'err'));

type BgMode = 'green' | 'magenta';

const POSE_SPECS = [
  { file: 'desk_idle.png', label: '待机 (Idle)', col: 0, row: 0 },
  { file: 'desk_tap_left.png', label: '敲左键区', col: 1, row: 0 },
  { file: 'desk_tap_right.png', label: '敲右键区', col: 2, row: 0 },
  { file: 'desk_mouse_left.png', label: '鼠标左摆', col: 0, row: 1 },
  { file: 'desk_mouse_right.png', label: '鼠标右摆', col: 1, row: 1 },
  { file: 'desk_sleep.png', label: '闭眼睡觉', col: 2, row: 1 },
] as const;

const petIdInput = document.getElementById('pet-id') as HTMLInputElement;
const petNameInput = document.getElementById('pet-name') as HTMLInputElement;
const charDescInput = document.getElementById('char-desc') as HTMLInputElement;
const promptOut = document.getElementById('prompt-out') as HTMLTextAreaElement;
const copyPromptBtn = document.getElementById('copy-prompt') as HTMLButtonElement;
const permBadge = document.getElementById('perm-badge') as HTMLButtonElement;

const dropZone = document.getElementById('drop-zone')!;
const fileInput = document.getElementById('file-input') as HTMLInputElement;
const controlsEl = document.getElementById('controls')!;
const previewGrid = document.getElementById('preview-grid')!;
const threshInput = document.getElementById('thresh') as HTMLInputElement;
const softInput = document.getElementById('soft') as HTMLInputElement;
const spillInput = document.getElementById('spill') as HTMLInputElement;
const threshVal = document.getElementById('thresh-val')!;
const softVal = document.getElementById('soft-val')!;
const spillVal = document.getElementById('spill-val')!;

const statusMsg = document.getElementById('status-msg')!;
const saveBtn = document.getElementById('save-btn') as HTMLButtonElement;

const kbCalBox = document.getElementById('kb-cal-box')!;
const kbEnableInput = document.getElementById('kb-enable') as HTMLInputElement;
const kbCalStage = document.getElementById('kb-cal-stage')!;
const kbCalImg = document.getElementById('kb-cal-img') as HTMLImageElement;
const kbCalSvg = document.getElementById('kb-cal-svg') as unknown as SVGSVGElement;
const kbCalPoly = document.getElementById('kb-cal-poly') as unknown as SVGPolygonElement;
const kbCalGrid = document.getElementById('kb-cal-grid') as unknown as SVGGElement;

type PtKey = 'esc' | 'backspace' | 'lctrl';
const kbPts: Record<PtKey, [number, number]> = {
  esc: [345, 198],
  backspace: [216, 224],
  lctrl: [318, 171],
};
let draggingPt: PtKey | null = null;
const SVG_NS = 'http://www.w3.org/2000/svg';

function renderCalibration() {
  const [ex, ey] = kbPts.esc;
  const [bx, by] = kbPts.backspace;
  const [cx, cy] = kbPts.lctrl;
  const rx = bx + (cx - ex);
  const ry = by + (cy - ey);

  kbCalPoly.setAttribute(
    'points',
    `${ex.toFixed(1)},${ey.toFixed(1)} ${bx.toFixed(1)},${by.toFixed(1)} ${rx.toFixed(1)},${ry.toFixed(1)} ${cx.toFixed(1)},${cy.toFixed(1)}`
  );

  // 绘制 5 行指示线帮助用户肉眼对齐实体键帽
  kbCalGrid.replaceChildren();
  for (let i = 1; i < 5; i++) {
    const t = i / 5;
    const x1 = ex + (cx - ex) * t;
    const y1 = ey + (cy - ey) * t;
    const x2 = bx + (rx - bx) * t;
    const y2 = by + (ry - by) * t;
    const line = document.createElementNS(SVG_NS, 'line');
    line.setAttribute('class', 'cal-grid-line');
    line.setAttribute('x1', x1.toFixed(1));
    line.setAttribute('y1', y1.toFixed(1));
    line.setAttribute('x2', x2.toFixed(1));
    line.setAttribute('y2', y2.toFixed(1));
    kbCalGrid.appendChild(line);
  }

  document.querySelectorAll<SVGGElement>('.cal-handle').forEach((g) => {
    const key = g.dataset.pt as PtKey;
    const [px, py] = kbPts[key];
    g.setAttribute('transform', `translate(${px.toFixed(1)}, ${py.toFixed(1)})`);
  });
}

let selectedStyle =
  '3D clay / blind-box vinyl toy style, velvety matte texture, warm studio rim lighting';
let bgMode: BgMode = 'green';
let sourceImg: HTMLImageElement | null = null;
let processedImages: Record<string, string> = {};

function setStatus(text: string, kind: '' | 'ok' | 'err' = '') {
  statusMsg.textContent = text;
  statusMsg.className = `status-msg ${kind}`.trim();
}

function buildPrompt(): string {
  const char = charDescInput.value.trim() || 'cute plump shadow cat';
  const bgDesc =
    bgMode === 'green'
      ? 'solid pure flat chroma-key green (#00FF00)'
      : 'solid pure flat chroma-key magenta (#FF00FF)';

  return (
    `A clean 3x2 sprite sheet grid (6 equal-sized panels, 3 columns by 2 rows) of a cute plump ${char} in ${selectedStyle}, sitting closely behind a compact floating desk, elevated top-down 3/4 BongoCat desk perspective. ` +
    `All 6 panels MUST have the EXACT same camera angle, framing, scale, lighting, and identical positioning of the character's head, floating cream-white rounded desk (angled slightly upward from left to right), soft slate-gray rounded mousepad on the left half, and chunky minimalist mini mechanical keyboard (blank rounded keycaps in 4-5 rows, oriented facing the character with the spacebar on the back edge) on the right half. ` +
    `BOTH paws are seamlessly attached to the character's body: the left paw (viewer's left) rests on a cute wireless mouse on the mousepad, and the right paw (viewer's right) rests at the keyboard. Only the paw positions, mouse position, and eyes differ across the 6 panels:\n` +
    `- Row 1, Col 1 (Idle): Left paw holding mouse in center of mousepad, right paw resting on back edge of keyboard, bright eyes looking forward.\n` +
    `- Row 1, Col 2 (Tap Left): Right paw pressing down onto the left-middle keys of the keyboard, left paw holding mouse in center, eyes looking down at keyboard.\n` +
    `- Row 1, Col 3 (Tap Right): Right paw pressing down onto the right-middle keys of the keyboard, left paw holding mouse in center, eyes looking down at keyboard.\n` +
    `- Row 2, Col 1 (Mouse Left): Left paw sliding the mouse clearly toward the LEFT edge of the mousepad, right paw resting on keyboard edge, eyes glancing toward mouse.\n` +
    `- Row 2, Col 2 (Mouse Right): Left paw sliding the mouse clearly toward the RIGHT edge of the mousepad, right paw resting on keyboard edge, eyes glancing toward mouse.\n` +
    `- Row 2, Col 3 (Sleep): Eyes gently closed in peaceful curved sleeping eyelids, left paw resting on mouse in center, right paw resting on keyboard edge, no "Zzz".\n` +
    `CRITICAL: ${bgDesc} background across the entire image, NO grid lines, NO borders, NO panel dividers, NO cast shadows on the background, NO text, NO labels, NO watermarks. 3:2 aspect ratio.`
  );
}

function refreshPrompt() {
  promptOut.value = buildPrompt();
}

function chromaKeyPanel(
  img: HTMLImageElement,
  sx: number,
  sy: number,
  sw: number,
  sh: number,
  low: number,
  softRange: number,
  spillFactor: number
): HTMLCanvasElement {
  const canvas = document.createElement('canvas');
  canvas.width = sw;
  canvas.height = sh;
  const ctx = canvas.getContext('2d', { willReadFrequently: true })!;
  ctx.drawImage(img, sx, sy, sw, sh, 0, 0, sw, sh);

  const imgData = ctx.getImageData(0, 0, sw, sh);
  const d = imgData.data;
  const high = low + softRange;

  for (let i = 0; i < d.length; i += 4) {
    const r = d[i];
    const g = d[i + 1];
    const b = d[i + 2];

    let excess = 0;
    if (bgMode === 'green') {
      const maxRB = r > b ? r : b;
      excess = g - maxRB;
      if (excess > 0) {
        d[i + 1] = Math.max(0, Math.round(g - excess * spillFactor));
      }
    } else {
      const minRB = r < b ? r : b;
      excess = minRB - g;
      if (excess > 0) {
        d[i] = Math.max(0, Math.round(r - excess * spillFactor));
        d[i + 2] = Math.max(0, Math.round(b - excess * spillFactor));
      }
    }

    let alpha = 1 - Math.max(0, Math.min(1, (excess - low) / (high - low)));
    if (alpha < 0.02) {
      alpha = 0;
      d[i] = d[i + 1] = d[i + 2] = 0;
    }
    d[i + 3] = Math.round(alpha * 255);
  }

  ctx.putImageData(imgData, 0, 0);
  return canvas;
}

function processSheet() {
  if (!sourceImg) return;
  const cw = Math.floor(sourceImg.naturalWidth / 3);
  const ch = Math.floor(sourceImg.naturalHeight / 2);
  if (cw < 32 || ch < 32) {
    setStatus('图片尺寸过小，请上传高分辨率 3×2 精灵图', 'err');
    return;
  }

  const low = Number(threshInput.value);
  const softRange = Number(softInput.value);
  const spillFactor = Number(spillInput.value) / 100;

  threshVal.textContent = String(low);
  softVal.textContent = String(softRange);
  spillVal.textContent = `${Math.round(spillFactor * 100)}%`;

  // 1) 切分并色键抠图 6 个姿态
  const keyedCanvases = POSE_SPECS.map((spec) =>
    chromaKeyPanel(
      sourceImg!,
      spec.col * cw,
      spec.row * ch,
      cw,
      ch,
      low,
      softRange,
      spillFactor
    )
  );

  // 2) 计算 6 个姿态的联合非透明包围盒，统一裁切到 4:3 (840×630)
  let minX = cw;
  let minY = ch;
  let maxX = 0;
  let maxY = 0;
  for (const c of keyedCanvases) {
    const data = c.getContext('2d')!.getImageData(0, 0, cw, ch).data;
    for (let y = 0; y < ch; y++) {
      for (let x = 0; x < cw; x++) {
        if (data[(y * cw + x) * 4 + 3] > 20) {
          if (x < minX) minX = x;
          if (x > maxX) maxX = x;
          if (y < minY) minY = y;
          if (y > maxY) maxY = y;
        }
      }
    }
  }
  if (minX >= maxX || minY >= maxY) {
    minX = 0;
    minY = 0;
    maxX = cw - 1;
    maxY = ch - 1;
  }

  const bw = maxX - minX + 1;
  const bh = maxY - minY + 1;
  const pad = Math.round(Math.max(bw, bh) * 0.04);
  const cx = (minX + maxX) / 2;
  const cy = (minY + maxY) / 2;
  let cropW = bw + pad * 2;
  let cropH = bh + pad * 2;
  if (cropW / cropH > 4 / 3) {
    cropH = Math.ceil((cropW * 3) / 4);
  } else {
    cropW = Math.ceil((cropH * 4) / 3);
  }
  const lx = Math.round(cx - cropW / 2);
  const ty = Math.round(cy - cropH / 2);

  // 3) 输出 840×630 PNG DataURL 并渲染预览
  processedImages = {};
  previewGrid.replaceChildren();

  POSE_SPECS.forEach((spec, idx) => {
    const out = document.createElement('canvas');
    out.width = 840;
    out.height = 630;
    const octx = out.getContext('2d')!;
    octx.imageSmoothingEnabled = true;
    octx.imageSmoothingQuality = 'high';
    octx.drawImage(keyedCanvases[idx], lx, ty, cropW, cropH, 0, 0, 840, 630);
    const dataUrl = out.toDataURL('image/png');
    processedImages[spec.file] = dataUrl;

    const card = document.createElement('div');
    card.className = 'preview-item';
    const checker = document.createElement('div');
    checker.className = 'checker';
    const previewImg = document.createElement('img');
    previewImg.src = dataUrl;
    previewImg.alt = spec.label;
    checker.appendChild(previewImg);

    const lbl = document.createElement('div');
    lbl.className = 'label';
    lbl.textContent = spec.label;
    card.append(checker, lbl);
    previewGrid.appendChild(card);
  });

  controlsEl.hidden = false;
  previewGrid.hidden = false;
  kbCalBox.hidden = false;
  kbCalImg.src = processedImages['desk_idle.png'];
  renderCalibration();
  saveBtn.disabled = false;
  setStatus('已自动切图并抠图完成！可拖动 3 个橙点对齐键盘，确认后点击保存。', 'ok');
}

function handleFile(file: File) {
  markDirty();
  const reader = new FileReader();
  reader.onload = () => {
    const img = new Image();
    img.onload = () => {
      markDirty();
      sourceImg = img;
      processSheet();
    };
    img.onerror = () => setStatus('无法解析该图片文件', 'err');
    img.src = String(reader.result);
  };
  reader.readAsDataURL(file);
}

// 事件绑定
charDescInput.addEventListener('input', refreshPrompt);

document.querySelectorAll<HTMLButtonElement>('#style-chips .chip').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('#style-chips .chip').forEach((b) => b.classList.remove('active'));
    btn.classList.add('active');
    selectedStyle = btn.dataset.style || selectedStyle;
    refreshPrompt();
  });
});

document.querySelectorAll<HTMLButtonElement>('.bg-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('.bg-btn').forEach((b) => b.classList.remove('active'));
    btn.classList.add('active');
    bgMode = btn.dataset.bg === 'magenta' ? 'magenta' : 'green';
    refreshPrompt();
    if (sourceImg) processSheet();
  });
});

copyPromptBtn.addEventListener('click', async () => {
  await navigator.clipboard.writeText(promptOut.value);
  copyPromptBtn.textContent = '已复制 ✓';
  window.setTimeout(() => {
    copyPromptBtn.textContent = '复制提示词';
  }, 1500);
});

dropZone.addEventListener('click', () => fileInput.click());
fileInput.addEventListener('change', () => {
  const f = fileInput.files?.[0];
  if (f) handleFile(f);
});
dropZone.addEventListener('dragover', (e) => {
  e.preventDefault();
  dropZone.classList.add('dragover');
});
dropZone.addEventListener('dragleave', () => dropZone.classList.remove('dragover'));
dropZone.addEventListener('drop', (e) => {
  e.preventDefault();
  dropZone.classList.remove('dragover');
  const f = e.dataTransfer?.files?.[0];
  if (f) handleFile(f);
});

[threshInput, softInput, spillInput].forEach((el) => {
  el.addEventListener('input', processSheet);
});

kbEnableInput.addEventListener('change', () => {
  kbCalStage.hidden = !kbEnableInput.checked;
});

document.querySelectorAll<SVGGElement>('.cal-handle').forEach((g) => {
  g.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    draggingPt = g.dataset.pt as PtKey;
    kbCalSvg.setPointerCapture(e.pointerId);
  });
});

kbCalSvg.addEventListener('pointermove', (e) => {
  if (!draggingPt) return;
  const rect = kbCalSvg.getBoundingClientRect();
  const x = Math.max(0, Math.min(420, ((e.clientX - rect.left) / rect.width) * 420));
  const y = Math.max(0, Math.min(315, ((e.clientY - rect.top) / rect.height) * 315));
  kbPts[draggingPt] = [Math.round(x), Math.round(y)];
  renderCalibration();
});

kbCalSvg.addEventListener('pointerup', () => {
  draggingPt = null;
});

kbCalSvg.addEventListener('pointercancel', () => {
  draggingPt = null;
});

saveBtn.addEventListener('click', async () => {
  if (saving) return;
  const id = petIdInput.value.trim();
  const name = petNameInput.value.trim() || id;
  if (!id || id.startsWith('.') || id.startsWith('__') || /[\\/:]/.test(id)) {
    setStatus('宠物 ID 非法：不能包含 / \\ : 且不能以 . 或 __ 开头', 'err');
    return;
  }
  const savedRevision = editRevision;
  saving = true;
  saveBtn.disabled = true;
  setStatus('正在保存宠物包并切换…');
  try {
    const keyboard = kbEnableInput.checked
      ? {
          esc: kbPts.esc,
          backspace: kbPts.backspace,
          lctrl: kbPts.lctrl,
        }
      : null;
    await invoke('save_pet_pack', {
      id,
      manifest: {
        name,
        mode: 'desk',
        desk: {
          body: 'desk_idle.png',
          tapLeft: 'desk_tap_left.png',
          tapRight: 'desk_tap_right.png',
          mouseLeft: 'desk_mouse_left.png',
          mouseRight: 'desk_mouse_right.png',
          sleep: 'desk_sleep.png',
        },
        keyboard,
        keyHoldMs: 110,
        idleToSleepSec: 60,
      },
      images: processedImages,
    });
    dirty = editRevision !== savedRevision;
    setStatus(`已保存「${name}」并切换为当前桌面宠物！`, 'ok');
  } catch (e) {
    setStatus(`保存失败：${String(e)}`, 'err');
  } finally {
    saving = false;
    saveBtn.disabled = false;
  }
});

async function initPermissionBadge() {
  if (!navigator.userAgent.includes('Mac')) return;
  const ok = await invoke<boolean>('check_input_permission').catch(() => true);
  permBadge.hidden = false;
  if (ok) {
    permBadge.textContent = '✓ 输入监控已授权';
    permBadge.className = 'perm-badge ok';
  } else {
    permBadge.textContent = '⚠ 未授予输入监控权限 · 去设置';
    permBadge.className = 'perm-badge warn';
    permBadge.addEventListener('click', () => {
      void invoke('open_input_settings');
    });
  }
}

refreshPrompt();
void initPermissionBadge();
