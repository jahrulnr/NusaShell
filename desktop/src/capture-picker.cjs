// capture-picker.cjs — the owner-facing chooser window shared by the
// screen/window picker and the wired-device pickers (#541).
// choosePickerItem shows the list, resolves the exact selected item
// object, and resolves null on Cancel, Escape, window close, load
// failure, picker error, or abort. chooseCaptureSource maps that item
// back to its Electron DesktopCapturerSource. The window keeps the
// app's popup boundary: sandboxed, context-isolated, no Node in the
// page — the preload only forwards the chosen index or a cancellation.
const path = require('node:path');

const CAPTURE_PICKER_CHANNEL = 'nusashell:capture-picker';
const PRELOAD = path.join(__dirname, 'capture-picker-preload.cjs');

// thumbnailDataURL renders a source thumbnail for the list; JPEG keeps
// the picker page small. Anything that is not a usable image stays empty
// and the page shows its placeholder.
function thumbnailDataURL(source) {
  const thumb = source?.thumbnail;
  try {
    if (thumb && typeof thumb.toJPEG === 'function') {
      const jpeg = thumb.toJPEG(70);
      if (jpeg?.length) return `data:image/jpeg;base64,${jpeg.toString('base64')}`;
    }
    if (thumb && typeof thumb.toDataURL === 'function') {
      const url = thumb.toDataURL();
      return typeof url === 'string' && url.startsWith('data:image/') ? url : '';
    }
  } catch { /* a broken thumbnail must not break the picker */ }
  return '';
}

const escapeHTML = (value) => String(value ?? '')
  .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
  .replace(/"/g, '&quot;').replace(/'/g, '&#39;');

// pickerPage is the chooser's whole document: the copy arrives as data
// and is escaped into the markup, the rows are data — names go through
// textContent and thumbnails through img.src, and the JSON embed
// escapes '<' so a row name can never break out of the script tag. A
// row without a thumb key renders no thumbnail at all — wired devices
// have no image and no placeholder.
function pickerPage(items, copy) {
  const c = {
    title: 'Share your screen',
    heading: 'Choose what to share',
    explanation: '',
    empty: 'No screens or windows available.',
    action: 'Share',
    ...(copy || {}),
  };
  const data = JSON.stringify({ explanation: c.explanation, items })
    .replace(/</g, '\\u003c');
  return `<!doctype html>
<html><head><meta charset="utf-8"><title>${escapeHTML(c.title)}</title>
<style>
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  body { margin: 0; background: #121512; color: #e8e8e8;
    font: 13px/1.4 -apple-system, "Segoe UI", Roboto, sans-serif; }
  .picker { display: flex; flex-direction: column; height: 100vh; }
  h1 { margin: 0; padding: 14px 16px 4px; font-size: 15px; font-weight: 600; }
  .origin { margin: 0; padding: 0 16px 10px; color: #9a9a92; overflow-wrap: anywhere; }
  .sources { flex: 1; overflow-y: auto; list-style: none; margin: 0; padding: 4px 8px 8px; }
  .item { display: flex; align-items: center; gap: 10px; width: 100%;
    padding: 7px 8px; border: 1px solid transparent; border-radius: 8px;
    background: transparent; color: inherit; font: inherit; text-align: left; cursor: pointer; }
  .item:hover { background: #1d241d; }
  .item.selected, .item[aria-pressed="true"] { border-color: #4f8cff; background: #1a2333; }
  .item:focus-visible { outline: 2px solid #4f8cff; outline-offset: -2px; }
  .thumb, .thumb-empty { width: 120px; height: 68px; border-radius: 4px; background: #000; flex: none; }
  .thumb { object-fit: cover; }
  .name { flex: 1; min-width: 0; overflow-wrap: anywhere; }
  .empty { padding: 24px 16px; color: #9a9a92; overflow-wrap: anywhere; }
  .actions { display: flex; justify-content: flex-end; gap: 8px;
    padding: 12px 16px; border-top: 1px solid #2a2f2a; }
  .action { padding: 7px 16px; border-radius: 6px; border: 1px solid #3a403a;
    background: #242a24; color: inherit; font: inherit; cursor: pointer; }
  .action:hover { background: #2d352d; }
  .action:disabled { opacity: 0.45; cursor: default; }
  .action.primary { background: #2f6fed; border-color: #2f6fed; color: #fff; }
  .action.primary:hover { background: #3d7bff; }
  .action.primary:disabled { background: #24457e; border-color: #24457e; }
</style></head>
<body>
<main class="picker">
  <h1>${escapeHTML(c.heading)}</h1>
  <p class="origin" id="origin-line"></p>
  <ul class="sources" id="sources"></ul>
  <p class="empty" id="empty" hidden>${escapeHTML(c.empty)}</p>
  <footer class="actions">
    <button class="action" id="cancel" type="button">Cancel</button>
    <button class="action primary" id="share" type="button" disabled>${escapeHTML(c.action)}</button>
  </footer>
</main>
<script>window.__CAPTURE_PICKER_DATA__ = ${data};</script>
<script>
(function () {
  var data = window.__CAPTURE_PICKER_DATA__ || { explanation: '', items: [] };
  var bridge = window.capturePicker || {};
  var sourcesEl = document.getElementById('sources');
  var emptyEl = document.getElementById('empty');
  var shareBtn = document.getElementById('share');
  document.getElementById('origin-line').textContent = data.explanation;
  var buttons = [];
  var selected = -1;
  data.items.forEach(function (item, i) {
    var li = document.createElement('li');
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'item';
    btn.setAttribute('aria-pressed', 'false');
    if (Object.prototype.hasOwnProperty.call(item, 'thumb')) {
      if (item.thumb) {
        var img = document.createElement('img');
        img.className = 'thumb';
        img.src = item.thumb;
        img.alt = '';
        btn.appendChild(img);
      } else {
        var blank = document.createElement('span');
        blank.className = 'thumb-empty';
        btn.appendChild(blank);
      }
    }
    var name = document.createElement('span');
    name.className = 'name';
    name.textContent = item.name;
    btn.appendChild(name);
    btn.addEventListener('click', function () { select(i, false); });
    li.appendChild(btn);
    sourcesEl.appendChild(li);
    buttons.push(btn);
  });
  if (!data.items.length) emptyEl.hidden = false;
  function select(i, focus) {
    if (i < 0 || i >= buttons.length) return;
    selected = i;
    buttons.forEach(function (b, j) {
      var on = j === i;
      b.classList.toggle('selected', on);
      b.setAttribute('aria-pressed', String(on));
    });
    shareBtn.disabled = false;
    if (focus) buttons[i].focus();
  }
  function move(delta) {
    if (!buttons.length) return;
    var next = selected < 0
      ? (delta > 0 ? 0 : buttons.length - 1)
      : Math.min(buttons.length - 1, Math.max(0, selected + delta));
    select(next, true);
  }
  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape') { event.preventDefault(); if (bridge.cancel) bridge.cancel(); return; }
    if (event.key === 'ArrowDown') { event.preventDefault(); move(1); }
    else if (event.key === 'ArrowUp') { event.preventDefault(); move(-1); }
    else if (event.key === 'Home') { event.preventDefault(); if (buttons.length) select(0, true); }
    else if (event.key === 'End') { event.preventDefault(); if (buttons.length) select(buttons.length - 1, true); }
  });
  document.getElementById('cancel').addEventListener('click', function () {
    if (bridge.cancel) bridge.cancel();
  });
  shareBtn.addEventListener('click', function () {
    if (selected >= 0 && bridge.share) bridge.share(selected);
  });
})();
</script>
</body></html>`;
}

// choosePickerItem shows the chooser for one request and resolves the
// exact selected item object — or null on Cancel, Escape, window close,
// load failure, picker error, or an aborted signal (which also closes
// the window). It settles exactly once and always closes its window.
async function choosePickerItem({ BrowserWindow, items, copy, signal }) {
  const list = Array.isArray(items) ? items : [];
  if (signal?.aborted) return null;
  return new Promise((resolve) => {
    let win = null;
    let settled = false;
    const finish = (value) => {
      if (settled) return;
      settled = true;
      try { signal?.removeEventListener('abort', onAbort); } catch { /* signal already gone */ }
      resolve(value);
      try { if (win && !win.isDestroyed()) win.close(); } catch { /* window already gone */ }
    };
    const onAbort = () => finish(null);
    try { signal?.addEventListener('abort', onAbort); } catch { /* no signal support */ }
    try {
      win = new BrowserWindow({
        width: 460,
        height: 540,
        minWidth: 380,
        minHeight: 300,
        show: false,
        autoHideMenuBar: true,
        alwaysOnTop: true,
        backgroundColor: '#121512',
        webPreferences: {
          preload: PRELOAD,
          contextIsolation: true,
          nodeIntegration: false,
          sandbox: true,
          webSecurity: true,
        },
      });
    } catch {
      finish(null);
      return;
    }
    const contents = win.webContents;
    // The chooser is a consent surface, not a browser: no new windows,
    // no navigation away from its own document.
    try { contents.setWindowOpenHandler?.(() => ({ action: 'deny' })); } catch { /* fake contents */ }
    contents.on('will-navigate', (event) => {
      try { event.preventDefault(); } catch { /* already handled */ }
    });
    contents.on('ipc-message', (_event, channel, payload) => {
      if (channel !== CAPTURE_PICKER_CHANNEL || !payload || typeof payload !== 'object') return;
      if (payload.cancel === true) { finish(null); return; }
      const index = Number.isInteger(payload.index) ? payload.index : -1;
      finish(index >= 0 && index < list.length ? list[index] : null);
    });
    contents.on('did-fail-load', () => finish(null));
    contents.on('render-process-gone', () => finish(null));
    win.on('closed', () => finish(null));
    win.once('ready-to-show', () => {
      try { win.show(); win.focus(); } catch { /* focus is best-effort */ }
    });
    try {
      win.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(pickerPage(list, copy))}`)
        .catch(() => finish(null));
    } catch {
      finish(null);
    }
  });
}

// chooseCaptureSource shows the picker for one display-media request and
// resolves the selected source object — or null on Cancel, Escape,
// window close, load failure, picker error, or abort. It settles exactly
// once and always closes its window.
async function chooseCaptureSource({ BrowserWindow, sources, origin }) {
  const list = Array.isArray(sources) ? sources : [];
  const items = list.map((source, index) => ({
    index,
    name: String(source?.name || `Source ${index + 1}`),
    thumb: thumbnailDataURL(source),
  }));
  const picked = await choosePickerItem({
    BrowserWindow,
    items,
    copy: {
      title: 'Share your screen',
      heading: 'Choose what to share',
      explanation: `${origin || ''} wants to share your screen or a window.`,
      empty: 'No screens or windows available.',
      action: 'Share',
    },
  });
  if (!picked) return null;
  const index = items.indexOf(picked);
  return index >= 0 ? list[index] : null;
}

module.exports = { chooseCaptureSource, choosePickerItem, CAPTURE_PICKER_CHANNEL };
