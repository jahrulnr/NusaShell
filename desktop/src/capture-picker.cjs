// capture-picker.cjs — the owner-facing chooser window shared by the
// screen/window picker, the wired-device pickers, and the permission
// prompt (#541). choosePickerItem shows the list, resolves the exact
// selected item object, and resolves null on Cancel, Escape, window
// close, load failure, picker error, or abort. chooseCaptureSource maps
// that item back to its Electron DesktopCapturerSource.
// choosePermissionPrompt shows the permission's plain-language ask and
// resolves true only on Allow. The window keeps the app's popup
// boundary: sandboxed, context-isolated, no Node in the page — the
// preload only forwards the chosen index, a boolean answer, or a
// cancellation.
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

// chooserStyle is the dark surface every owner-facing chooser window
// shares — the picker and the permission prompt render the same
// colours, fonts, and button styles.
const CHOOSER_STYLE = `
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  body { margin: 0; background: #121512; color: #e8e8e8;
    font: 13px/1.4 -apple-system, "Segoe UI", Roboto, sans-serif; }
  .picker, .prompt { display: flex; flex-direction: column; height: 100vh; }
  h1 { margin: 0; padding: 14px 16px 4px; font-size: 15px; font-weight: 600; }
  .origin { margin: 0; padding: 0 16px 10px; color: #9a9a92; overflow-wrap: anywhere; }
  .detail { margin: 0; padding: 0 16px 10px; overflow-wrap: anywhere; }
  .note { margin: 0; padding: 0 16px 10px; color: #9a9a92; font-size: 12px; overflow-wrap: anywhere; }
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
  .prompt .actions { margin-top: auto; }
  .action { padding: 7px 16px; border-radius: 6px; border: 1px solid #3a403a;
    background: #242a24; color: inherit; font: inherit; cursor: pointer; }
  .action:hover { background: #2d352d; }
  .action:disabled { opacity: 0.45; cursor: default; }
  .action.primary { background: #166f46; border-color: #166f46; color: #fff; }
  .action.primary:hover { background: #1b8354; }
  .action.primary:disabled { background: #0e4a2f; border-color: #0e4a2f; }
`;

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
<style>${CHOOSER_STYLE}</style></head>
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

// chooserWindow is the shell every owner-facing chooser window shares:
// one sandboxed, context-isolated BrowserWindow with new windows and
// navigation denied, the picker channel's payloads routed to decide,
// and a settle-exactly-once/always-close lifecycle. decide(payload,
// finish) answers a message payload by calling finish — or ignores it
// to keep waiting. dismissValue answers every non-answer end: Cancel,
// Escape, window close, load failure, and an aborted signal (which also
// closes the window).
function chooserWindow({ BrowserWindow, options, page, signal, decide, dismissValue }) {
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
    const onAbort = () => finish(dismissValue);
    if (signal?.aborted) { finish(dismissValue); return; }
    try { signal?.addEventListener('abort', onAbort); } catch { /* no signal support */ }
    try {
      win = new BrowserWindow({
        show: false,
        autoHideMenuBar: true,
        alwaysOnTop: true,
        backgroundColor: '#121512',
        ...options,
        webPreferences: {
          preload: PRELOAD,
          contextIsolation: true,
          nodeIntegration: false,
          sandbox: true,
          webSecurity: true,
        },
      });
    } catch {
      finish(dismissValue);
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
      decide(payload, finish);
    });
    contents.on('did-fail-load', () => finish(dismissValue));
    contents.on('render-process-gone', () => finish(dismissValue));
    win.on('closed', () => finish(dismissValue));
    win.once('ready-to-show', () => {
      try { win.show(); win.focus(); } catch { /* focus is best-effort */ }
    });
    try {
      win.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(page)}`)
        .catch(() => finish(dismissValue));
    } catch {
      finish(dismissValue);
    }
  });
}

// choosePickerItem shows the chooser for one request and resolves the
// exact selected item object — or null on Cancel, Escape, window close,
// load failure, picker error, or an aborted signal (which also closes
// the window). It settles exactly once and always closes its window.
async function choosePickerItem({ BrowserWindow, items, copy, signal }) {
  const list = Array.isArray(items) ? items : [];
  return chooserWindow({
    BrowserWindow,
    options: { width: 460, height: 540, minWidth: 380, minHeight: 300 },
    page: pickerPage(list, copy),
    signal,
    dismissValue: null,
    decide: (payload, finish) => {
      if (payload.cancel === true) { finish(null); return; }
      const index = Number.isInteger(payload.index) ? payload.index : -1;
      finish(index >= 0 && index < list.length ? list[index] : null);
    },
  });
}

// CROSS_SITE_COOKIES is the shared wording for the two storage-access
// permission names Chromium reports for the same ask.
const CROSS_SITE_COOKIES = {
  question: 'Allow this site to use cookies from other sites?',
  detail: 'Content embedded from other sites can use the cookies this profile already holds.',
};

// PERMISSION_COPY gives every permission Chromium can ask for a
// plain-language question and detail; a permission missing from the
// table falls back to naming the raw permission.
const PERMISSION_COPY = {
  geolocation: {
    question: 'Allow this site to know your location?',
    detail: 'The site can ask where you are while it is open in this tab.',
  },
  notifications: {
    question: 'Allow this site to send you notifications?',
    detail: 'The site can show desktop notifications while NusaShell is running.',
  },
  'clipboard-read': {
    question: 'Allow this site to see your clipboard?',
    detail: 'The site can read the text and images you copy.',
  },
  midi: {
    question: 'Allow this site to use your MIDI devices?',
    detail: 'The site can connect to musical instruments and controllers.',
  },
  midiSysex: {
    question: 'Allow this site to use your MIDI devices?',
    detail: 'The site can send and receive SysEx messages on them.',
  },
  pointerLock: {
    question: 'Allow this site to lock your pointer?',
    detail: 'The site can hide the cursor and follow your mouse movement.',
  },
  fullscreen: {
    question: 'Allow this site to fill the screen?',
    detail: 'The site can take over the whole display until you leave full screen.',
  },
  'idle-detection': {
    question: 'Allow this site to know when you are idle?',
    detail: 'The site can tell whether you are using the computer.',
  },
  'window-management': {
    question: 'Allow this site to manage your windows?',
    detail: 'The site can see your screens and place windows on them.',
  },
  'speaker-selection': {
    question: 'Allow this site to choose your speakers?',
    detail: 'The site can pick which output device plays its audio.',
  },
  mediaKeySystem: {
    question: 'Allow this site to play protected media?',
    detail: 'The site can play video or audio that uses DRM.',
  },
  'storage-access': CROSS_SITE_COOKIES,
  'top-level-storage-access': CROSS_SITE_COOKIES,
  fileSystem: {
    question: 'Allow this site to open the files you pick?',
    detail: 'The site can read and write only the files and folders you choose.',
  },
  openExternal: {
    question: 'Allow this site to open an application?',
    detail: 'The site can ask another program on this computer to open a link.',
  },
};

// permissionPromptCopy is the prompt's wording for one request: a media
// request names the devices its mediaTypes ask for — audio alone the
// microphone, video alone the camera, anything else both — every other
// permission looks its plain name up in PERMISSION_COPY, and an
// unlisted one falls back to the raw permission name.
function permissionPromptCopy(permission, mediaTypes) {
  if (permission === 'media') {
    const types = new Set(Array.isArray(mediaTypes) ? mediaTypes : []);
    const audio = types.has('audio');
    const video = types.has('video');
    if (audio !== video) {
      return audio
        ? {
          question: 'Allow this site to use your microphone?',
          detail: 'The site can record audio while this tab is open.',
        }
        : {
          question: 'Allow this site to use your camera?',
          detail: 'The site can record video while this tab is open.',
        };
    }
    return {
      question: 'Allow this site to use your camera and microphone?',
      detail: 'The site can record video and audio while this tab is open.',
    };
  }
  const copy = PERMISSION_COPY[permission];
  if (copy) return copy;
  return {
    question: `Allow this site to use the ${permission} permission?`,
    detail: 'The site asked for a permission NusaShell Desktop has no plain name for. Allow it only if you trust the site.',
  };
}

// PROMPT_SURFACE paints the permission prompt in the app's own surfaces
// instead of the chooser's #121512: the page is the owner's message bubble
// (--raised #242424, --line #2e2e2e) with --fg text, so the window reads as
// part of NusaShell and still stands off the app's #161616 background.
const PROMPT_SURFACE = `
  body { background: #242424; color: #e8e6e3; }
  .origin { color: #b8b5b0; }
  .note { color: #989692; }
  .actions { border-top-color: #2e2e2e; }
  .action { border-color: #2e2e2e; background: #2c2c2c; }
  .action:hover { background: #373737; }
`;

// permissionPage is the permission prompt's whole document: the app's
// message-bubble surface — the question as the heading, the requesting URL
// muted beneath it, the plain-language detail, the remembered-answer
// footnote, and Block/Allow as the only answers. Escape is Block, and
// Allow takes the default focus.
function permissionPage({ question, url, detail }) {
  return `<!doctype html>
<html><head><meta charset="utf-8"><title>${escapeHTML(question)}</title>
<style>${CHOOSER_STYLE}${PROMPT_SURFACE}</style></head>
<body>
<main class="prompt">
  <h1>${escapeHTML(question)}</h1>
  <p class="origin">${escapeHTML(url)}</p>
  <p class="detail">${escapeHTML(detail)}</p>
  <p class="note">Your answer is remembered until you quit NusaShell Desktop.</p>
  <footer class="actions">
    <button class="action" id="block" type="button">Block</button>
    <button class="action primary" id="allow" type="button">Allow</button>
  </footer>
</main>
<script>
(function () {
  var bridge = window.capturePicker || {};
  function choose(allow) { if (bridge.choose) bridge.choose(allow); }
  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape') { event.preventDefault(); choose(false); }
  });
  document.getElementById('block').addEventListener('click', function () { choose(false); });
  document.getElementById('allow').addEventListener('click', function () { choose(true); });
  document.getElementById('allow').focus();
})();
</script>
</body></html>`;
}

// choosePermissionPrompt shows the permission prompt for one request
// and resolves true only on Allow — Block, Escape, window close, load
// failure, or an aborted signal all resolve false (which also closes
// the window). It settles exactly once and always closes its window.
async function choosePermissionPrompt({ BrowserWindow, request, signal }) {
  const { question, detail } = permissionPromptCopy(request?.permission, request?.mediaTypes);
  return chooserWindow({
    BrowserWindow,
    options: { width: 420, height: 240, resizable: false, backgroundColor: '#242424' },
    page: permissionPage({ question, url: request?.url, detail }),
    signal,
    dismissValue: false,
    decide: (payload, finish) => {
      if (payload.choose === true) { finish(true); return; }
      if (payload.choose === false || payload.cancel === true) finish(false);
    },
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

module.exports = {
  chooseCaptureSource, choosePermissionPrompt, choosePickerItem, permissionPromptCopy, CAPTURE_PICKER_CHANNEL,
};
