'use strict';

const { createHash, randomBytes, randomUUID } = require('node:crypto');
const { existsSync, mkdirSync, readFileSync, renameSync, statSync, writeFileSync } = require('node:fs');
const { dirname, isAbsolute, join } = require('node:path');
const { BaseWindow, BrowserWindow, View, WebContentsView, app, clipboard, desktopCapturer, dialog, session, systemPreferences, webContents, Notification } = require('electron');
const { BrowserToolError } = require('./browser-mcp.cjs');
const { installWiredDevicePickers } = require('./browser-devices.cjs');
const { chooseCaptureSource, choosePermissionPrompt } = require('./capture-picker.cjs');
const { buildPageMenuTemplate } = require('./context-menu.cjs');

const MAX_TABS = 12;
const MAX_PROFILES = 32;
// POPUP_ACTIVATION_MS is how long a click or key press lets a page open a
// tab — Chrome's own window. Electron does not block a page that opens one
// by itself, so the tab does.
const POPUP_ACTIVATION_MS = 5000;
const MAX_PNG_BYTES = 4 * 1024 * 1024;
// The profile name rule the bridge re-checks on open: the partition name
// is built from it, so it stays inside the validator's own character set.
const PROFILE_NAME = /^[A-Za-z0-9_-]{1,64}$/;
// OPERATION_TIMEOUT_MS bounds one native browser operation — a page load,
// history move, script run, or page command. It matches the Core's
// 4-minute tool-call ceiling, so a slow page or one waiting on a sign-in
// prompt is not cut off early.
const OPERATION_TIMEOUT_MS = 240000;
// The sign-in prompt's safety timer: an unanswered HTTP auth challenge
// is cancelled after four minutes and Chromium shows the server's 401.
const AUTH_PROMPT_TIMEOUT_MS = 240000;
// STILL_TIMEOUT_MS bounds each half of covering a tab — the capture and
// the paint. Past it the view hides with whatever the slot shows, so an
// overlay is never held under the page by a slow renderer.
const STILL_TIMEOUT_MS = 400;
// A tab the Browser panel has never shown gets the size Core assumes for
// a new room (nativeDefaultDevice).
const STASH_SIZE = { width: 1280, height: 800 };
// A stashed page may have no frame yet: one attempt that does not answer
// is given up after STASH_ATTEMPT_MS, the whole capture after
// STASH_CAPTURE_MS.
const STASH_ATTEMPT_MS = 2000;
const STASH_CAPTURE_MS = 15000;
// BLANK_SETTLE_MS bounds how long open waits for the about:blank
// commit's loading flag to clear before it gives the tab up.
const BLANK_SETTLE_MS = 10000;
// FRAMES_DRAWN answers once the page has drawn its current state: two
// frames, then a moment for the second one to reach the capture surface.
const FRAMES_DRAWN = `new Promise((done) => requestAnimationFrame(
  () => requestAnimationFrame(() => setTimeout(done, 50))))`;
// Per-profile certificate trust documents live under the shell's
// userData directory: <userData>/browser-trust/<profile>.json.
const TRUST_DIR = 'browser-trust';
// PROBE is the whole program the main window runs every 100 ms while a
// native tab exists: it reads the Browser panel slot the web UI draws for
// the active tab — element [data-native-browser-slot] with
// data-conversation-id and data-tab-id — and reports the slot's
// viewport-clipped rectangle plus whether DOM content covers it. Nothing
// else from the page is trusted: the returned id pair is matched against
// the tab table before a view is shown. An open overlay (select list,
// popover, dialog, listbox, menu) whose box meets the slot also covers
// it. No interpolation; the string is the program executeJavaScript
// evaluates.
const PROBE = `(() => {
  const slot = document.querySelector('[data-native-browser-slot]');
  if (!slot) return null;
  const rect = slot.getBoundingClientRect();
  const x = Math.max(0, rect.left);
  const y = Math.max(0, rect.top);
  const width = Math.min(window.innerWidth, rect.right) - x;
  const height = Math.min(window.innerHeight, rect.bottom) - y;
  const points = [
    [x + width / 2, y + height / 2],
    [x + 4, y + 4],
    [x + width - 4, y + 4],
    [x + 4, y + height - 4],
    [x + width - 4, y + height - 4],
  ];
  let covered = false;
  for (const [px, py] of points) {
    const hit = document.elementFromPoint(px, py);
    if (hit && !slot.contains(hit)) {
      covered = true;
      break;
    }
  }
  // A menu or dialog can cover part of the slot between the samples (the
  // Device list sits 4 px inside the top-right sample), so an open overlay
  // whose box meets the slot's box covers it too. Tooltips are not overlays.
  if (!covered) {
    const overlays = document.querySelectorAll('.ss-content.ss-open, [popover]:popover-open, dialog[open], [role="dialog"], [role="listbox"], [role="menu"]');
    for (const el of overlays) {
      if (slot.contains(el) || el.contains(slot)) continue;
      const r = el.getBoundingClientRect();
      if (r.width > 0 && r.height > 0 && r.left < x + width && r.right > x && r.top < y + height && r.bottom > y) {
        covered = true;
        break;
      }
    }
  }
  return {
    conversationId: slot.dataset.conversationId ?? null,
    tabId: slot.dataset.tabId ?? null,
    x,
    y,
    width,
    height,
    covered,
  };
})()`;

// stillPaint is the program that puts a picture of the page behind a
// covered slot, at the place the view had. It resolves after the paint,
// so the view can hide without a blank frame, and does nothing when the
// slot has moved on to another tab. The values are JSON-encoded.
const stillPaint = (still) => `(async () => {
  const still = ${JSON.stringify(still)};
  const img = new Image();
  img.src = still.url;
  await img.decode();
  const slot = document.querySelector('[data-native-browser-slot]');
  if (!slot || slot.dataset.tabId !== still.tabId) return false;
  slot.style.background = 'url("' + still.url + '") ' + still.x + 'px ' + still.y + 'px / '
    + still.width + 'px ' + still.height + 'px no-repeat';
  await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
  return true;
})()`;

// STILL_CLEAR takes the picture off again.
const STILL_CLEAR = `(() => {
  const slot = document.querySelector('[data-native-browser-slot]');
  if (slot) slot.style.background = '';
  return true;
})()`;

function pageURL(value) {
  try {
    const url = new URL(value);
    if ((url.protocol === 'http:' || url.protocol === 'https:') && !url.username && !url.password) return url;
  } catch {
    // Treat parse errors and unsupported URLs identically.
  }
  return null;
}

// browserWebPreferences keeps opened and adopted pages on one Electron
// security boundary and one persistent profile session.
function browserWebPreferences(browsingSession) {
  return {
    session: browsingSession, sandbox: true, contextIsolation: true, nodeIntegration: false,
    webSecurity: true, webviewTag: false, disableDialogs: true,
  };
}

function deadline(promise, ms, onTimeout) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => {
      reject(new BrowserToolError('page_timeout: Native browser operation timed out'));
      onTimeout?.();
    }, ms);
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// operationGate is the admission rule every tab call shares. Live
// operations — the reads and load controls that must answer while a
// page loads (state, show, close, reload, stop) — never wait on a busy
// or loading tab and never mark it busy, so they also run while a
// navigate holds the tab. Every other call refuses a busy or loading
// tab and marks it busy for the run's duration — except while the
// tab's sign-in prompt is open: that load is parked on the credential
// challenge, not rendering, so the loading check lifts and the ops the
// prompt flow needs (the navigate screenshot) run against the page the
// prompt paused.
function operationGate(tab, live) {
  if (live) return { blocked: false, mark: false };
  if (tab.busy || (tab.contents.isLoadingMainFrame() && !tab.authPrompt)) return { blocked: true };
  return { blocked: false, mark: true };
}

// inputGate is the hidden-tab rule for the pointer and keyboard ops:
// a view the Browser panel does not show swallows dispatched input —
// press, release, key, and text ack the debugger but never reach the
// page, while mouseMoved and mouseWheel stall until the send deadline.
// Refuse all four with tab_hidden before any CDP call; reads, navigate,
// screenshot, and evaluate keep working on hidden tabs. A stashed view
// is visible only to the compositor, so it cannot take input either.
function inputGate(tab) {
  if (tab.stashed || !tab.view.getVisible()) {
    return new BrowserToolError('tab_hidden: The native tab is not shown in the Browser panel');
  }
  return null;
}

function scaledPoint(tab, x, y) {
  const scale = tab.appliedScale ?? 1;
  return { x: x * scale, y: y * scale };
}

// listGate is the tab list's admission rule: the list is a live read,
// so a busy or loading tab still lists — a pending navigate must never
// blind the room's tabs.
function listGate(_tabs) {
  return { blocked: false };
}

// The network ring mirrors the chromedp session's log at the wire level:
// requestWillBeSent, responseReceived, loadingFailed, and
// loadingFinished land as normalized events with a per-tab sequence.
// 4000 entries bound the ring — far above the Core's 300-entry log cap,
// so a lazy drain loses nothing the Core could still report.
const NET_RING_CAP = 4000;

// The navigation ring (P3b1) records main-frame commits and in-page
// moves for the Core's address history — 1000 entries per tab, the same
// cursor contract as the network ring.
const NAV_RING_CAP = 1000;

// A site icon: the Core shows none larger, and reads its type from the
// bytes. Chromium names every icon a page offers; the first few are tried.
const MAX_ICON_BYTES = 256 * 1024;
const MAX_ICON_CANDIDATES = 4;
const ICON_TIMEOUT_MS = 15000;

// Chromium's ERR_ABORTED: a load that was stopped or replaced.
const LOAD_ABORTED = -3;

// The Fetch pause queue (P2b2): Electron pauses requests through the
// debugger's Fetch domain and holds each pause until the Core answers
// it. At most FETCH_QUEUE_CAP pauses wait per tab — a pause past the cap
// is continued unchanged at once. A pause the Core has not answered
// within FETCH_PAUSE_TIMEOUT_MS is continued unchanged on its own timer,
// the chromedp always-answer rule: a dead Core can never hang a page.
const FETCH_QUEUE_CAP = 256;
const FETCH_PAUSE_TIMEOUT_MS = 10000;
const FETCH_SEND_MS = 5000;

// Chromium fails the requests it has just released when Fetch.disable or
// another Fetch.enable follows. So a tab is armed once, at both stages, and
// stays armed until it closes: fetchEnable and fetchDisable only choose which
// pauses the Core sees, and fetchPause continues the rest at once.
const FETCH_PATTERNS = [
  { urlPattern: '*', requestStage: 'Request' },
  { urlPattern: '*', requestStage: 'Response' },
];

const netText = (value, cap) => String(value ?? '').slice(0, cap);

// ringPush/ringDrain are the per-tab event rings' shared bookkeeping:
// the net and nav rings both assign per-tab sequences, cap the ring,
// and answer a cursor drain with the same last/dropped rules.
function ringPush(ring, ev, cap) {
  ring.seq += 1;
  ev.seq = ring.seq;
  ring.events.push(ev);
  if (ring.events.length > cap) {
    ring.events.splice(0, ring.events.length - cap);
  }
}

function ringDrain(ring, after, limit) {
  const events = [];
  for (const ev of ring.events) {
    if (ev.seq > after) events.push(ev);
    if (events.length >= limit) break;
  }
  const last = events.length ? events[events.length - 1].seq : after;
  const evictedUpto = Math.max(0, ring.seq - ring.events.length);
  return { events, last, dropped: Math.max(0, evictedUpto - after) };
}

function netPush(tab, ev) {
  ringPush(tab.net, ev, NET_RING_CAP);
}

// netEvent folds one Network domain event into the tab's ring. Fields a
// kind does not carry are absent, never null; canceled marks a load the
// page itself stopped, which the Core's log skips like chromedp does.
function netEvent(tab, method, params) {
  const p = params || {};
  const requestId = netText(p.requestId, 128);
  if (!requestId) return;
  const time = Date.now();
  switch (method) {
    case 'Network.requestWillBeSent': {
      const req = p.request || {};
      netPush(tab, {
        kind: 'request', requestId, time,
        url: netText(req.url, 4096), method: netText(req.method, 16),
        resourceType: netText(p.type, 32),
      });
      return;
    }
    case 'Network.responseReceived': {
      const res = p.response || {};
      const headers = {};
      let count = 0;
      for (const [key, value] of Object.entries(res.headers || {})) {
        if (count >= 64) break;
        headers[key] = netText(value, 1024);
        count += 1;
      }
      netPush(tab, {
        kind: 'response', requestId, time,
        url: netText(res.url, 4096), resourceType: netText(p.type, 32),
        status: Number.isInteger(res.status) ? res.status : 0,
        statusText: netText(res.statusText, 256),
        mimeType: netText(res.mimeType, 256), headers,
      });
      return;
    }
    case 'Network.loadingFailed': {
      const ev = {
        kind: 'failed', requestId, time,
        errorText: netText(p.errorText, 256),
      };
      if (p.canceled === true) ev.canceled = true;
      netPush(tab, ev);
      return;
    }
    case 'Network.loadingFinished': {
      netPush(tab, { kind: 'finished', requestId, time });
    }
  }
}

// navEvent records one main-frame navigation into the tab's nav ring —
// a commit or an in-page move as 'navigate', a finished load as
// 'loaded'. url and title take the page shape's caps; title is absent
// until the document has one (did-finish-load always has it parsed).
function navEvent(tab, kind = 'navigate') {
  const contents = tab.contents;
  if (contents.isDestroyed()) return;
  const ev = { kind, url: netText(contents.getURL(), 4096), time: Date.now() };
  const title = netText(contents.getTitle(), 512);
  if (title) ev.title = title;
  ringPush(tab.nav, ev, NAV_RING_CAP);
}

// navListeners wires the main-frame navigation signals into the tab's
// nav ring: commits and in-page moves record 'navigate', a finished
// main-frame load records 'loaded'. Subframes never reach these
// listeners — did-finish-load and did-navigate-in-page's main-frame flag
// already scope them. A load that ends on the browser's error page emits
// did-fail-load in place of did-navigate, and did-finish-load after it: it
// sets tab.loadError, which stays until another page commits, and is no
// visit. An aborted load (-3) commits nothing and leaves the page as it was.
// A committed page navigation also retires the
// previous page's pending security state: the untrusted certificate
// belonged to the load that failed, and an open sign-in prompt to a
// challenge this navigation replaces. Only a real page URL counts — an
// error page's chrome-error:// commit must not clear the certificate
// that explains the failure.
// While tab.blank the tab still shows its setup document: the about:blank
// commit and its finish are no visits, so the ring's first entry is the
// first real page. The first real commit — a page URL's did-navigate or a
// non-aborted did-fail-load — ends blank and clears the navigation
// history, so Back can never lead to about:blank, not even when the
// first load ended on the error page. An aborted first load commits
// nothing and the tab stays blank.
function navListeners(contents, tab, refreshRequested) {
  contents.on('did-navigate', (_event, url) => {
    refreshRequested?.();
    tab.loadError = null;
    if (pageURL(url)?.origin !== tab.iconOrigin) dropIcon(tab);
    const blankCommit = tab.blank && url === 'about:blank';
    if (!blankCommit) navEvent(tab);
    if (!pageURL(url)) return;
    if (tab.blank) {
      tab.blank = false;
      contents.navigationHistory.clear();
    }
    tab.certificate = null;
    tab.certificateFingerprint = null;
    settleAuthPrompt(tab);
  });
  contents.on('did-navigate-in-page', (_event, _url, isMainFrame) => {
    if (!isMainFrame) return;
    navEvent(tab);
    refreshRequested?.();
  });
  contents.on('did-fail-load', (_event, code, description, url, isMainFrame) => {
    if (isMainFrame === false || code === LOAD_ABORTED) return;
    if (tab.blank) {
      tab.blank = false;
      contents.navigationHistory.clear();
    }
    tab.loadError = { url: netText(url, 4096), code: netText(description, 128) };
    dropIcon(tab);
  });
  contents.on('did-finish-load', () => {
    if (tab.loadError) return;
    if (tab.blank && contents.getURL() === 'about:blank') return;
    navEvent(tab, 'loaded');
  });
}

function dropIcon(tab) {
  tab.icon = null;
  tab.iconOrigin = null;
  tab.iconSeq = (tab.iconSeq ?? 0) + 1;
}

// iconListener keeps tab.icon on the icon of the site the tab shows,
// loaded through the tab's own profile session.
function iconListener(contents, tab) {
  contents.on('page-favicon-updated', async (_event, links) => {
    const origin = pageURL(contents.getURL())?.origin ?? null;
    tab.iconSeq = (tab.iconSeq ?? 0) + 1;
    const seq = tab.iconSeq;
    for (const link of links.slice(0, MAX_ICON_CANDIDATES)) {
      const data = await loadIcon(tab.session, link).catch(() => null);
      if (seq !== tab.iconSeq) return;
      if (!data?.length) continue;
      tab.icon = { id: createHash('sha256').update(data).digest('hex').slice(0, 16), data };
      tab.iconOrigin = origin;
      return;
    }
    tab.icon = null;
  });
}

// loadIcon reads one icon address, null when it does not answer an image
// the Core would show. session.fetch takes no data: address; Node's does.
async function loadIcon(browsingSession, link) {
  const options = { signal: AbortSignal.timeout(ICON_TIMEOUT_MS) };
  let response;
  if (/^data:/i.test(link)) response = await fetch(link, options);
  else if (/^https?:/i.test(link)) response = await browsingSession.fetch(link, { ...options, credentials: 'include' });
  if (!response?.ok || !response.body) return null;
  const parts = [];
  let size = 0;
  for await (const part of response.body) {
    size += part.length;
    if (size > MAX_ICON_BYTES) return null;
    parts.push(part);
  }
  return Buffer.concat(parts);
}

// fetchHeadersList is the answer direction: the contract's header object
// becomes the CDP HeaderEntry array Fetch.fulfillRequest and
// Fetch.continueRequest take. Nothing is cut — a truncated Cookie breaks
// the site's sign-in.
function fetchHeadersList(obj) {
  return Object.entries(obj || {}).map(([name, value]) => ({ name, value: String(value) }));
}

// fetchSend is the safety continue's transport: fire-and-forget with a
// bound, because the entry is already out of the queue and a hung send
// must not pile up promises.
function fetchSend(tab, method, params) {
  return deadline(tab.contents.debugger.sendCommand(method, params), FETCH_SEND_MS).catch(() => {});
}

// fetchContinueUnchanged answers a pause with no rule applied: a plain
// continue at request stage, or a bare continueResponse at response
// stage — a response continued without code and headers goes on as it
// came.
function fetchContinueUnchanged(tab, entry) {
  if (entry.stage === 'response') {
    return fetchSend(tab, 'Fetch.continueResponse', { requestId: entry.cdpId });
  }
  return fetchSend(tab, 'Fetch.continueRequest', { requestId: entry.cdpId });
}

// fetchExpire is the per-pause timer: a pause the Core never answered
// continues unchanged and leaves the queue.
function fetchExpire(tab, entry) {
  const queue = tab.fetch?.queue;
  const index = queue ? queue.indexOf(entry) : -1;
  if (index === -1) return;
  queue.splice(index, 1);
  void fetchContinueUnchanged(tab, entry);
}

// fetchContinueAll drains every queued pause unchanged — disable, tab
// close, and main-frame navigation teardown all share it so no request
// hangs on a pause nobody will answer.
function fetchContinueAll(tab) {
  const queue = tab.fetch?.queue;
  if (!queue?.length) return;
  for (const entry of queue.splice(0)) {
    clearTimeout(entry.timer);
    void fetchContinueUnchanged(tab, entry);
  }
}

// fetchPublic is the wire shape fetch_wait answers: the bridge's opaque
// requestId plus the pause's metadata, response fields only at response
// stage.
function fetchPublic(entry) {
  const request = {
    requestId: entry.requestId,
    stage: entry.stage,
    url: entry.url,
    method: entry.method,
    resourceType: entry.resourceType,
    headers: entry.headers,
  };
  if (entry.stage === 'response') {
    request.responseStatus = entry.responseStatus;
    request.responseHeaders = entry.responseHeaders;
  }
  return request;
}

// fetchPause folds one Fetch.requestPaused event into the tab's queue.
// The bridge requestId is a per-tab counter plus the CDP id, so a CDP id
// Chromium reuses can never match a stale answer. Stage detection mirrors
// chromedp: a nonzero responseStatusCode or a responseErrorReason means
// the response stage. A pause the Core did not ask for is continued at
// once and never queued.
function fetchPause(tab, params) {
  const state = tab.fetch;
  if (!state) return;
  const p = params || {};
  const cdpId = netText(p.requestId, 128);
  if (!cdpId) return;
  const responseStage = (p.responseStatusCode ?? 0) !== 0 || (p.responseErrorReason ?? '') !== '';
  if (!state.enabled || (responseStage && !state.responseStage)) {
    void fetchContinueUnchanged(tab, { cdpId, stage: responseStage ? 'response' : 'request' });
    return;
  }
  const entry = {
    requestId: '',
    cdpId,
    stage: responseStage ? 'response' : 'request',
    url: netText(p.request?.url, 4096),
    method: netText(p.request?.method, 16),
    resourceType: netText(p.resourceType, 32),
    headers: { ...p.request?.headers },
    delivered: false,
    timer: null,
  };
  if (responseStage) {
    entry.responseStatus = Number.isInteger(p.responseStatusCode) ? p.responseStatusCode : 0;
    entry.responseHeaders = p.responseHeaders ?? [];
  }
  state.seq += 1;
  entry.requestId = `f${state.seq}-${cdpId}`.slice(0, 128);
  if (state.queue.length >= FETCH_QUEUE_CAP) {
    void fetchContinueUnchanged(tab, entry);
    return;
  }
  entry.timer = setTimeout(() => fetchExpire(tab, entry), state.pauseMs);
  entry.timer.unref?.();
  state.queue.push(entry);
  const waiter = state.waiter;
  if (!waiter) return;
  state.waiter = null;
  clearTimeout(waiter.timer);
  const next = state.queue.find((queued) => !queued.delivered);
  if (next) {
    next.delivered = true;
    waiter.resolve({ request: fetchPublic(next) });
  } else {
    waiter.resolve({ request: null });
  }
}

// fetchWait is the long-poll: the oldest pause not yet handed to a
// waiter, or a wait of up to timeoutMs for the next one. It never gates
// on tab.busy or isLoadingMainFrame — pauses arrive precisely while a
// navigation loads — and it never marks busy, so it cannot serialize the
// tab's other operations. One waiter per tab; a second concurrent call
// is tab_busy.
function fetchWait(tab, timeoutMs) {
  const state = tab.fetch;
  const queued = state?.queue.find((entry) => !entry.delivered);
  if (queued) {
    queued.delivered = true;
    return Promise.resolve({ request: fetchPublic(queued) });
  }
  if (timeoutMs === 0 || !state) return Promise.resolve({ request: null });
  if (state.waiter) {
    return Promise.reject(new BrowserToolError('tab_busy: A fetch_wait is already pending on this tab'));
  }
  return new Promise((resolve) => {
    const waiter = { resolve, timer: null };
    waiter.timer = setTimeout(() => {
      if (state.waiter === waiter) state.waiter = null;
      resolve({ request: null });
    }, timeoutMs);
    waiter.timer.unref?.();
    state.waiter = waiter;
  });
}

// fetchTakeAnswer pulls a queued pause out by its bridge requestId and
// clears its safety timer; an unknown or already-resolved id answers
// null, which fetchAnswer reports as {answered:false} rather than an
// error — the pause is simply gone.
function fetchTakeAnswer(tab, requestId) {
  const queue = tab.fetch?.queue;
  const index = queue ? queue.findIndex((entry) => entry.requestId === requestId) : -1;
  if (index === -1) return null;
  const [entry] = queue.splice(index, 1);
  clearTimeout(entry.timer);
  return entry;
}

// fetchAnswerPlan turns an answer into the CDP call, enforcing the stage
// rules before any command is sent: continueResponse answers only a
// response-stage pause, continue and fulfill only a request-stage one,
// and fail either. It is pure so the rules are unit tested without
// Electron.
function fetchAnswerPlan(entry, args) {
  const responseStage = entry.stage === 'response';
  if (args.action === 'continueResponse' && !responseStage) {
    throw new BrowserToolError('invalid_arguments: continueResponse needs a response-stage requestId');
  }
  if ((args.action === 'continue' || args.action === 'fulfill') && responseStage) {
    throw new BrowserToolError(`invalid_arguments: ${args.action} needs a request-stage requestId`);
  }
  switch (args.action) {
    case 'fulfill':
      return {
        method: 'Fetch.fulfillRequest',
        params: {
          requestId: entry.cdpId,
          responseCode: args.status ?? 200,
          ...(args.headers ? { responseHeaders: fetchHeadersList(args.headers) } : {}),
          ...(args.bodyBase64 !== undefined ? { body: args.bodyBase64 } : {}),
        },
      };
    case 'fail':
      return { method: 'Fetch.failRequest', params: { requestId: entry.cdpId, errorReason: args.errorReason ?? 'Failed' } };
    case 'continue':
      return {
        method: 'Fetch.continueRequest',
        params: {
          requestId: entry.cdpId,
          ...(args.url !== undefined ? { url: args.url } : {}),
          ...(args.headers ? { headers: fetchHeadersList(args.headers) } : {}),
        },
      };
    case 'continueResponse':
      return {
        method: 'Fetch.continueResponse',
        params: args.responseHeaders !== undefined
          ? {
            requestId: entry.cdpId,
            responseCode: entry.responseStatus,
            responseHeaders: args.responseHeaders,
          }
          : { requestId: entry.cdpId },
      };
    default:
      throw new BrowserToolError(`invalid_arguments: unknown fetch action "${args.action}"`);
  }
}

// layoutMetrics is the viewport a tab's page lays out on when its picture
// is size: a zoomed page gets fewer, larger px. Placing it draws them at
// zoom times the scale, so the picture keeps its size.
function layoutMetrics(device, size) {
  const zoom = device.zoom ?? 1;
  const base = device.responsive ? size : device;
  return {
    width: Math.round(base.width / zoom),
    height: Math.round(base.height / zoom),
    deviceScaleFactor: device.responsive ? 0 : device.dpr * zoom,
    mobile: device.mobile,
  };
}

// FIND_SHORTCUT tells the Browser panel that the reader pressed Ctrl/Cmd+F
// while the page had the keyboard.
const FIND_SHORTCUT = `window.dispatchEvent(new CustomEvent('nusashell:browser-find'))`;

// placeNativeView decides which native tab view, if any, belongs over the
// probed slot: responsive tabs fill it; device tabs are centered and fit
// at their device size. Pure — the probe result and tab table are the only
// inputs, so the rule is unit tested without Electron.
// Returns { tabId, bounds, scale, covered } or null to hide everything —
// scale is the page's visual scale for a device tab (window zoom times
// fit) times its page zoom, null for a responsive tab at 100% that needs no
// metrics override. A
// covered probe still gets its placement, with covered set, so place()
// can cover the slot with the page's own still instead of a black hide.
function placeNativeView({ probe, tabs, zoomFactor }) {
  if (!probe) return null;
  const tab = tabs.find((t) => t.roomId === probe.conversationId && t.id === probe.tabId);
  if (!tab) return null;
  const { x, y, width, height } = probe;
  if (![x, y, width, height].every(Number.isFinite) || width <= 0 || height <= 0) return null;
  const covered = Boolean(probe.covered);
  const pageZoom = tab.device.zoom ?? 1;
  const windowZoom = Number.isFinite(zoomFactor) && zoomFactor > 0 ? zoomFactor : 1;
  if (tab.device.responsive) {
    return {
      tabId: tab.id,
      bounds: {
        x: Math.round(x * windowZoom),
        y: Math.round(y * windowZoom),
        width: Math.round(width * windowZoom),
        height: Math.round(height * windowZoom),
      },
      scale: pageZoom === 1 ? null : pageZoom,
      covered,
    };
  }
  const sx = Math.round(x * windowZoom);
  const sy = Math.round(y * windowZoom);
  const sw = Math.round(width * windowZoom);
  const sh = Math.round(height * windowZoom);
  const dw = tab.device.width * windowZoom;
  const dh = tab.device.height * windowZoom;
  const fit = Math.min(1, sw / dw, sh / dh);
  const boundsWidth = Math.round(dw * fit);
  const boundsHeight = Math.round(dh * fit);
  return {
    tabId: tab.id,
    bounds: {
      x: sx + Math.floor((sw - boundsWidth) / 2),
      y: sy + Math.floor((sh - boundsHeight) / 2),
      width: boundsWidth,
      height: boundsHeight,
    },
    scale: windowZoom * fit * pageZoom,
    covered,
  };
}

// validProfileName is the open handler's second check of the profile
// name rule — the validator already enforced it, but the partition name
// is built from the value so the handler never trusts the schema alone.
function validProfileName(name) {
  return typeof name === 'string' && PROFILE_NAME.test(name);
}

// grantKey is an approved permission's identity inside one profile
// entry: the requesting origin, the permission, and the media type for
// media grants — microphone and camera consent stay separate (#541).
// Grants live only in the entry's Set for the process lifetime; nothing
// reaches disk.
function grantKey(origin, permission, mediaType) {
  return mediaType === undefined ? `${origin}|${permission}` : `${origin}|${permission}|${mediaType}`;
}

// pageOrigin reduces a URL or origin string to the grant key's origin,
// null for anything that is not a real http(s) origin — opaque origins
// (file:, about:) never hold grants.
function pageOrigin(value) {
  return pageURL(value)?.origin ?? null;
}

// mediaTypesOf is a media request's distinct requested types, exactly
// as sent — an absent or empty list stays empty; nothing is inferred
// (#541).
function mediaTypesOf(details) {
  const list = Array.isArray(details.mediaTypes) ? details.mediaTypes : [];
  return [...new Set(list)];
}

// mediaRequestTypes is the only media request shape the permission
// flow accepts: a non-empty list whose every entry is exactly 'audio'
// or 'video'. This runtime surfaces screen capture as media with an
// empty list and cannot tell it apart from a device request before the
// gate, so missing, empty, malformed, or unknown types are refused
// outright — never a dialog, OS consent, or grant (#541).
function mediaRequestTypes(details) {
  const list = details.mediaTypes;
  if (!Array.isArray(list) || list.length === 0) return null;
  const types = mediaTypesOf(details);
  return types.every((type) => type === 'audio' || type === 'video') ? types : null;
}

// neededGrants lists the grant keys a request must already hold to skip
// the dialog: one per permission, one per media type for media.
function neededGrants(origin, permission, details) {
  if (permission === 'media') {
    return mediaTypesOf(details).map((type) => grantKey(origin, 'media', type));
  }
  return [grantKey(origin, permission)];
}

// permissionCheck is the session's synchronous permission answer:
// sanitized clipboard writes pass outright; wired-device permissions
// pass only for a real HTTP(S) requester so Chromium reaches the
// device chooser — serial additionally requires the main frame, and
// none of them ever hold grants; every other permission reflects the
// entry's in-memory grants. A media check honors details.mediaType —
// audio and video are separate grants, and a missing or unknown type
// requires both. Origins that do not parse never have grants.
function permissionCheck(grants) {
  return (_contents, permission, requestingOrigin, details = {}) => {
    if (permission === 'clipboard-sanitized-write') return true;
    // persistent-storage asks the browser to keep this origin's data instead
    // of evicting it under storage pressure; it grants no access to anything.
    // A profile partition exists to keep a site's logins and data, so the
    // check answers true and the request never takes a dialog.
    if (permission === 'persistent-storage') return true;
    if (permission === 'usb' || permission === 'hid') {
      return pageOrigin(details.securityOrigin || requestingOrigin) !== null;
    }
    if (permission === 'serial') {
      return details.isMainFrame === true
        && pageOrigin(details.securityOrigin || requestingOrigin) !== null;
    }
    const origin = pageOrigin(permission === 'media'
      ? details.securityOrigin || requestingOrigin
      : requestingOrigin);
    if (!origin) return false;
    if (permission === 'media') {
      if (details.mediaType === 'audio' || details.mediaType === 'video') {
        return grants.has(grantKey(origin, 'media', details.mediaType));
      }
      return grants.has(grantKey(origin, 'media', 'audio'))
        && grants.has(grantKey(origin, 'media', 'video'));
    }
    return grants.has(grantKey(origin, permission));
  };
}

// ProfileSessions caches one persistent Electron session per profile
// name for the life of the process — persist:nusashell-profile-<name>,
// shared by every room that opens with it (the per-room ephemeral
// session is retired). Each entry keeps the extension paths already
// loaded so profile_apply stays idempotent. The cap bounds allocations
// the way MAX_ROOMS bounded room sessions.
class ProfileSessions {
  #entries = new Map();
  #fromPartition;
  #limit;
  #app;
  #dialog;
  #platform;
  #systemPreferences;
  #BrowserWindow;
  #desktopCapturer;
  #chooseCaptureSource;
  #choosePermissionPrompt;

  constructor(fromPartition = (partition) => session.fromPartition(partition), limit = MAX_PROFILES, ui = {}) {
    this.#fromPartition = fromPartition;
    this.#limit = limit;
    this.#app = ui.app ?? app;
    this.#dialog = ui.dialog ?? dialog;
    this.#platform = ui.platform ?? process.platform;
    this.#systemPreferences = ui.systemPreferences ?? systemPreferences;
    this.#BrowserWindow = ui.BrowserWindow ?? BrowserWindow;
    this.#desktopCapturer = ui.desktopCapturer ?? desktopCapturer;
    this.#chooseCaptureSource = ui.chooseCaptureSource ?? chooseCaptureSource;
    this.#choosePermissionPrompt = ui.choosePermissionPrompt ?? choosePermissionPrompt;
  }

  entry(name) {
    let entry = this.#entries.get(name);
    if (entry) return entry;
    if (this.#entries.size >= this.#limit) {
      throw new BrowserToolError('profile_limit: Restart Desktop before opening another native browser profile');
    }
    const ses = this.#fromPartition(`persist:nusashell-profile-${name}`);
    // A persistent partition keeps the deny-everything security posture
    // the ephemeral sessions had, with two exceptions: the sanitized
    // clipboard write a copy button needs (#541) and persistent-storage,
    // which only asks that the origin's data not be evicted, are granted
    // outright.
    // display-capture and media requests without explicit device types
    // are refused outright; every other permission asks the owner
    // through the app's permission prompt, and an approval is remembered
    // in this entry's memory — keyed by origin, permission, and media
    // type — so checks and repeat requests reflect it until Desktop
    // restarts.
    const grants = new Set();
    ses.setPermissionCheckHandler(permissionCheck(grants));
    ses.setPermissionRequestHandler((contents, permission, reply, details) => {
      // Sanitized clipboard writes and persistent storage need no approval.
      // display-capture
      // is refused outright on this runtime: a screen-capture request
      // cannot be told apart before the permission gate, so until
      // source selection is guaranteed no approval — dialog or grant —
      // stands in for it (#541).
      if (permission === 'clipboard-sanitized-write' || permission === 'persistent-storage') {
        reply(true);
        return;
      }
      if (permission === 'display-capture') {
        reply(false);
        return;
      }
      // Wired-device permissions never take the generic dialog or the
      // grant Set — their consent is the per-request chooser installed
      // below, not an approval stored in memory (#541).
      if (permission === 'usb' || permission === 'hid' || permission === 'serial') {
        reply(false);
        return;
      }
      // A media request is a device request only when its types are
      // explicit — this runtime surfaces screen capture as media with
      // an empty list, so absent, empty, malformed, or unknown types
      // are refused before any grant lookup, dialog, or OS consent.
      if (permission === 'media' && mediaRequestTypes(details ?? {}) === null) {
        reply(false);
        return;
      }
      void this.#answerPermission(grants, contents, permission, reply, details ?? {});
    });
    // WebUSB, WebHID, and Web Serial get the same owner chooser (#541):
    // the session's device-chooser events open the shared picker for
    // the requesting frame's origin, and Electron's own in-memory
    // device grants remember the pick — leaving
    // setDevicePermissionHandler unset keeps that grant and revocation.
    installWiredDevicePickers({
      session: ses,
      BrowserWindow: this.#BrowserWindow,
      fromFrame: (frame) => webContents?.fromFrame?.(frame),
      toOrigin: pageOrigin,
    });
    // getDisplayMedia gets its own per-request picker (#541): macOS 15+
    // may hand selection to the OS picker, everywhere else the fallback
    // enumerates screens and windows for the owner to choose — no source
    // is ever picked automatically.
    ses.setDisplayMediaRequestHandler(
      (request, callback) => { void this.#answerCapture(request, callback); },
      { useSystemPicker: true },
    );
    // Downloads stay refused unless the owner picked the address in a
    // tab's context menu: run.save adds it to ownerSaves first. The one
    // allowed download still gets Chromium's Save dialog — never a
    // silent path — and a transfer that fails says so.
    const ownerSaves = new Set();
    ses.on('will-download', (event, item) => {
      if (!ownerSaves.delete(item.getURLChain()[0])) {
        event.preventDefault();
        return;
      }
      item.setSaveDialogOptions({
        defaultPath: join(this.#app.getPath('downloads'), item.getFilename()),
      });
      // A resumable failure arrives as 'updated' interrupted, not 'done';
      // report it once and cancel the item. 'done' interrupted covers the
      // rest — the flag keeps one download to one box.
      let reported = false;
      const report = () => {
        if (reported) return;
        reported = true;
        this.#dialog.showMessageBox({
          type: 'error', message: 'Download failed', detail: item.getFilename(),
        }).catch(() => {});
      };
      item.on('updated', (_updated, state) => {
        if (state !== 'interrupted') return;
        report();
        item.cancel();
      });
      item.once('done', (_done, state) => {
        if (state !== 'interrupted') return;
        report();
      });
    });
    entry = { session: ses, extensions: new Set(), ownerSaves, grants };
    this.#entries.set(name, entry);
    return entry;
  }

  // #answerPermission is the permission prompt every request that
  // survives the router's refusals gets (#541): display-capture and
  // media requests without explicit audio/video types never reach it.
  // The prompt names the requesting URL and describes the permission in
  // plain language; a dismissal or failure denies, and nothing is
  // stored for it. A request whose grants all exist already answers
  // true without another prompt; an approval stores the request's
  // grants in the entry's memory — keyed by origin, permission, and
  // media type — so checks and repeat requests reflect the consent for
  // this process's lifetime.
  async #answerPermission(grants, contents, permission, reply, details) {
    const requestURL = (() => {
      try { return details.requestingUrl || contents.getURL(); } catch { return ''; }
    })();
    const origin = pageOrigin(requestURL);
    const needed = origin === null ? null : neededGrants(origin, permission, details);
    if (needed && needed.every((key) => grants.has(key))) {
      reply(true);
      return;
    }
    let approved = false;
    try {
      approved = await this.#choosePermissionPrompt({
        BrowserWindow: this.#BrowserWindow,
        request: {
          permission,
          url: requestURL,
          mediaTypes: permission === 'media'
            ? (mediaRequestTypes(details) ?? undefined)
            : undefined,
        },
      });
    } catch {
      approved = false;
    }
    if (!approved) {
      reply(false);
      return;
    }
    let granted = false;
    try {
      granted = await this.#storeGrants(grants, origin, permission, details);
    } catch {
      granted = false;
    }
    reply(granted);
  }

  // #storeGrants settles an approved request: every non-media
  // permission records its grant outright. A media request is atomic —
  // each type not already granted needs its OS consent on macOS, and
  // the request's new grants are stored together only after every
  // required consent succeeds. A refusal, failure, or ungrantable type
  // stores none of them; grants from earlier requests remain, and an
  // origin that does not parse is never cached.
  async #storeGrants(grants, origin, permission, details) {
    if (permission !== 'media') {
      if (origin !== null) grants.add(grantKey(origin, permission));
      return true;
    }
    const pending = [];
    for (const type of mediaTypesOf(details)) {
      if (type !== 'audio' && type !== 'video') return false;
      const key = grantKey(origin, 'media', type);
      if (!grants.has(key)) pending.push({ type, key });
    }
    for (const { type } of pending) {
      if (!await this.#osMediaAccess(type)) return false;
    }
    if (origin !== null) for (const { key } of pending) grants.add(key);
    return true;
  }

  // #osMediaAccess is the macOS half of an approved media request: the
  // type's OS consent — audio is the microphone, video the camera.
  // Other platforms need no OS call; a refusal or failure denies.
  async #osMediaAccess(mediaType) {
    if (this.#platform !== 'darwin') return true;
    try {
      return await this.#systemPreferences.askForMediaAccess(
        mediaType === 'audio' ? 'microphone' : 'camera');
    } catch {
      return false;
    }
  }

  // #answerCapture is the fallback half of getDisplayMedia (#541): it
  // enumerates every screen and window, lets the owner pick one in the
  // capture picker, and answers the callback exactly once — { video:
  // source } on a selection, plus system loopback audio on Windows when
  // requested, null on cancel, empty sources, or any failure. Electron
  // owns selection itself on macOS 15+ through useSystemPicker, where
  // this handler never runs.
  async #answerCapture(request, callback) {
    const answer = (streams) => {
      try { callback(streams); } catch { /* a dead request must not throw */ }
    };
    let sources;
    try {
      sources = await this.#desktopCapturer.getSources({
        types: ['screen', 'window'],
        thumbnailSize: { width: 240, height: 135 },
      });
    } catch {
      answer(null);
      return;
    }
    if (!Array.isArray(sources) || sources.length === 0) {
      answer(null);
      return;
    }
    let selected = null;
    try {
      selected = await this.#chooseCaptureSource({
        BrowserWindow: this.#BrowserWindow,
        sources,
        origin: request?.securityOrigin,
      });
    } catch {
      selected = null;
    }
    if (!selected) {
      answer(null);
      return;
    }
    const streams = { video: selected };
    if (request?.audioRequested && this.#platform === 'win32') streams.audio = 'loopback';
    answer(streams);
  }
}

// identityCommands is the pure half of identity: the CDP calls that set
// the tab's user agent, locale, and timezone overrides. The user agent
// goes as received: "" clears the override, which also restores the
// browser's client hints — substituting the tab's real UA would keep
// them emptied. Empty locale sends no param (optional — clears the
// override); timezoneId is a required param whose empty string is the
// documented clear.
function identityCommands({ userAgent, locale, timezone }) {
  return [
    { method: 'Emulation.setUserAgentOverride', params: { userAgent } },
    { method: 'Emulation.setLocaleOverride', params: locale === '' ? {} : { locale } },
    { method: 'Emulation.setTimezoneOverride', params: { timezoneId: timezone } },
  ];
}

// unpackedExtension reports whether path names an absolute directory
// holding a manifest.json — the only extension shape Electron loads.
// isDir and hasManifest are injected so the rule is unit tested without
// the filesystem.
function unpackedExtension(path, probes) {
  return isAbsolute(path) && probes.isDir(path) && probes.hasManifest(path);
}

// profileApplyPlan is the pure half of profileApply: the proxy config
// and the extension split. A path loads only when it is an unpacked
// extension directory; everything else lands in notApplied, never
// dropped silently.
function profileApplyPlan({ proxy, extensions }, probes) {
  const loads = [];
  const skips = [];
  for (const path of extensions) {
    (unpackedExtension(path, probes) ? loads : skips).push(path);
  }
  return {
    proxy: proxy === '' ? { mode: 'direct' } : { proxyRules: proxy },
    loads,
    skips,
  };
}

// The fs probes profileApplyPlan runs against the real filesystem.
const extensionProbes = {
  isDir: (path) => {
    try {
      return statSync(path).isDirectory();
    } catch {
      return false;
    }
  },
  hasManifest: (path) => existsSync(join(path, 'manifest.json')),
};

// urlHost/urlOrigin pull the comparable pieces out of an event URL —
// the certificate-error url, the login details url — with '' when the
// value does not parse.
function urlHost(value) {
  try {
    return new URL(value).hostname;
  } catch {
    return '';
  }
}

function urlOrigin(value) {
  try {
    return new URL(value).origin;
  } catch {
    return '';
  }
}

// trustRead loads one profile's certificate trust list — a JSON array
// of {host, fingerprint} pairs. A missing file is simply an empty
// list; an unreadable or unparseable one warns to the app log and also
// reads as empty: a corrupt store must fail closed, never open.
function trustRead(file, log) {
  let raw;
  try {
    raw = readFileSync(file, 'utf8');
  } catch (error) {
    if (error?.code !== 'ENOENT') {
      log?.(`[nusashell] could not read certificate trust file ${file}: ${error?.message ?? error}`);
    }
    return [];
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch {
    parsed = null;
  }
  if (!Array.isArray(parsed)) {
    log?.(`[nusashell] certificate trust file ${file} is not a JSON array; treating it as empty`);
    return [];
  }
  return parsed.filter(
    (entry) => entry && typeof entry.host === 'string' && typeof entry.fingerprint === 'string',
  );
}

// trustMatch reports whether the trust list holds this exact
// host+fingerprint pair. Hostnames compare case-insensitively; the
// fingerprint is the certificate's own SHA-256 string, compared the
// same way so a differently-cased write still matches. An empty
// fingerprint never matches — a certificate that carries none cannot
// be pinned.
function trustMatch(entries, host, fingerprint) {
  if (!host || !fingerprint) return false;
  const wantedHost = host.toLowerCase();
  const wantedFingerprint = fingerprint.toLowerCase();
  return entries.some(
    (entry) => entry.host.toLowerCase() === wantedHost && entry.fingerprint.toLowerCase() === wantedFingerprint,
  );
}

// trustWrite records one {host, fingerprint} pair in the profile's
// trust file, atomically: the whole list goes to a sibling temp file
// that is renamed over the target, so a crash never leaves a
// half-written store. An identical existing entry is not duplicated.
function trustWrite(file, host, fingerprint, log) {
  const entries = trustRead(file, log).filter(
    (entry) => !(entry.host.toLowerCase() === host.toLowerCase() &&
      entry.fingerprint.toLowerCase() === fingerprint.toLowerCase()),
  );
  entries.push({ host, fingerprint });
  mkdirSync(dirname(file), { recursive: true });
  const temp = `${file}.${process.pid}.${randomUUID()}.tmp`;
  writeFileSync(temp, `${JSON.stringify(entries, null, 2)}\n`);
  renameSync(temp, file);
}

// settleAuthPrompt closes a tab's open sign-in prompt: the safety timer
// stops, the prompt leaves the tab's state surface, and Chromium's login
// callback runs — bare, which Chromium answers with the server's own
// 401 page, or with the supplied credentials.
function settleAuthPrompt(tab, username, password) {
  const prompt = tab.authPrompt;
  if (!prompt) return;
  tab.authPrompt = null;
  clearTimeout(prompt.timer);
  if (username === undefined) prompt.callback();
  else prompt.callback(username, password);
}

// Desktop notifications in flight: kept alive until their close or click
// event so the OS does not drop them and the click handler survives.
const pendingNotifications = new Set();

class NativeBrowser {
  #profiles;
  #tabs = new Map();
  #host = null;
  #shown = null;
  // #covering is the cover run in flight — { tabId }, compared by
  // identity so an abandoned run never hides a newer placement; #still
  // is the tab id whose captured frame still sits on the slot.
  #covering = null;
  #still = null;
  #lastProbe;
  #lastZoom;
  #stopped = false;
  #fetchPauseMs;
  #viewFactory;
  #stashFactory;
  #stashWindow = null;
  #stashAttemptMs;
  #stashCaptureMs;
  #blankSettleMs;
  #spacerFactory;
  #userDataPath;
  #log;
  #Notification;
  #onNotificationClick;
  #popupMenu;
  #dialog;
  #clipboard;
  #app;

  // NUSASHELL_ELECTRON_FETCH_PAUSE_TIMEOUT_MS shortens the per-pause
  // safety timer for the smoke test; production keeps the 10 s default.
  // The options are test seams: the view factory, the stash window
  // factory and its capture limits, the empty view place() uses to make
  // Chromium notice a returned tab, the profile session source, the
  // userData directory the trust store lives under, and the warning
  // sink a corrupt trust file reports to.
  constructor(options = {}) {
    const ms = Number(process.env.NUSASHELL_ELECTRON_FETCH_PAUSE_TIMEOUT_MS);
    this.#fetchPauseMs = Number.isFinite(ms) && ms > 0 ? ms : FETCH_PAUSE_TIMEOUT_MS;
    this.#profiles = options.profiles ?? new ProfileSessions();
    this.#viewFactory = options.viewFactory ?? ((prefs) => new WebContentsView(prefs));
    this.#stashFactory = options.stashFactory ?? (() => new BaseWindow({
      show: false, ...STASH_SIZE, frame: false, skipTaskbar: true, focusable: false,
    }));
    this.#stashAttemptMs = options.stashAttemptMs ?? STASH_ATTEMPT_MS;
    this.#stashCaptureMs = options.stashCaptureMs ?? STASH_CAPTURE_MS;
    this.#blankSettleMs = options.blankSettleMs ?? BLANK_SETTLE_MS;
    this.#spacerFactory = options.spacerFactory ?? (() => new View());
    this.#userDataPath = options.userDataDir ?? null;
    this.#log = options.log ?? ((message) => console.warn(message));
    this.#Notification = options.Notification ?? Notification;
    this.#onNotificationClick = options.onNotificationClick ?? (() => {});
    this.#popupMenu = options.popupMenu ?? (() => {});
    this.#dialog = dialog;
    this.#clipboard = options.clipboard ?? clipboard;
    this.#app = app;
  }

  // attach names the desktop main window the tab views live inside. open
  // refuses until it runs. The host's close ends every tab and the stash:
  // a hidden stash window would otherwise keep 'window-all-closed' from
  // ever firing and the app could not quit.
  attach(window) {
    this.#host = window;
    window.once('closed', () => {
      if (this.#host !== window) return;
      this.#host = null;
      for (const tab of [...this.#tabs.values()]) this.#drop(tab);
      this.#destroyStash();
    });
  }

  get tabCount() {
    return this.#tabs.size;
  }

  async open({ roomId, profile }) {
    if (!validProfileName(profile)) {
      throw new BrowserToolError('invalid_arguments: profile must be 1-64 characters of A-Z, a-z, 0-9, _ or -');
    }
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    const host = this.#host;
    if (!host || host.isDestroyed()) {
      throw new BrowserToolError('browser_unavailable: The desktop window is not attached');
    }
    if (this.#tabs.size >= MAX_TABS) throw new BrowserToolError('tab_limit: Close a native browser tab and try again');
    const browsingSession = this.#profiles.entry(profile).session;
    const view = this.#viewFactory({ webPreferences: browserWebPreferences(browsingSession) });
    const tab = this.#setupTab(view, roomId, profile, browsingSession, null);
    try {
      await this.#stash(tab);
      // The tab opens on about:blank: the profile's settings and the
      // room's scripts land while this blank document is committed —
      // a first page parked on a sign-in prompt answers no script
      // install and no page capture. Navigate loads the first real
      // page.
      await this.#load(tab, () => tab.contents.loadURL('about:blank'));
      // loadURL can answer while isLoadingMainFrame still reads true for a
      // beat; the next bridge call would meet tab_busy, so the blank commit
      // settles before open resolves — and a commit that never settles drops
      // the tab rather than answer tab_busy.
      const blankBy = Date.now() + this.#blankSettleMs;
      while (tab.contents.isLoadingMainFrame() && Date.now() < blankBy) {
        await sleep(20);
      }
      if (tab.contents.isLoadingMainFrame()) {
        throw new BrowserToolError('page_timeout: Native browser operation timed out');
      }
      return { tabId: tab.id, ...(await this.#pageResult(tab)) };
    } catch (error) {
      // Every failure drops the tab: open only ever commits about:blank,
      // so there is no pending decision to preserve.
      this.#drop(tab);
      throw error;
    }
  }

  // #setupTab is the one tab setup shared by Core-opened and page-adopted
  // views: register the record before listeners or debugger commands, then
  // wire its full lifetime and attach CDP before a popup can make a request.
  #setupTab(view, roomId, profile, browsingSession, openerId) {
    const contents = view.webContents;
    const tab = {
      id: randomUUID(), roomId, profile, session: browsingSession, openerId,
      activatedAt: 0, emulation: new Map(), scripts: new Map(),
      device: { responsive: true, width: 0, height: 0, dpr: 1, mobile: false },
      appliedScale: null, appliedSize: '', stashed: false, paneSize: null,
      view, contents, busy: false, sendingMouse: false, agentPress: false, blank: true,
      net: { seq: 0, events: [] }, nav: { seq: 0, events: [] },
      fetch: { queue: [], waiter: null, seq: 0, pauseMs: this.#fetchPauseMs, armed: false, enabled: false, responseStage: false },
      certificate: null, certificateFingerprint: null, authPrompt: null, navTarget: null, loadError: null,
      icon: null, iconOrigin: null, iconSeq: 0,
    };
    this.#tabs.set(tab.id, tab);
    try {
      contents.once('destroyed', () => this.#drop(tab));
      contents.once('render-process-gone', () => this.#drop(tab));
      contents.setWindowOpenHandler((details) => {
        const target = pageURL(details.url);
        const blank = details.url === '' || details.url === 'about:blank';
        const activated = tab.activatedAt > 0 && Date.now() - tab.activatedAt <= POPUP_ACTIVATION_MS;
        if (this.#stopped || this.#tabs.get(tab.id) !== tab || contents.isDestroyed() ||
          (!target && !blank) || !activated) return { action: 'deny' };
        tab.activatedAt = 0;
        if (this.#tabs.size >= MAX_TABS) {
          if (tab.id === this.#shown && target) this.#dispatchBrowserOpen(target.href);
          return { action: 'deny' };
        }
        return {
          action: 'allow',
          overrideBrowserWindowOptions: { webPreferences: browserWebPreferences(browsingSession) },
          createWindow: (options = {}) => this.#createPopup(tab, details, options),
        };
      });
      contents.on('will-navigate', (event) => { if (!pageURL(event.url)) event.preventDefault(); });
      contents.on('will-redirect', (event) => { if (event.isMainFrame && !pageURL(event.url)) event.preventDefault(); });
      // A main-frame navigation tears down the document a queued pause may
      // belong to: continue them all unchanged rather than let a stale
      // pause wait out its timer. The same start retires the previous
      // page's pending security state — the certificate and sign-in
      // prompt describe the load that raised them, and this navigation
      // replaces it before it begins.
      contents.on('did-start-navigation', (_event, url, isInPlace, isMainFrame) => {
        if (!isMainFrame || isInPlace) return;
        fetchContinueAll(tab);
        if (!pageURL(url)) return;
        tab.navTarget = url;
        tab.certificate = null;
        tab.certificateFingerprint = null;
        settleAuthPrompt(tab);
      });
      // The nav ring feeds nav_drain: commits and main-frame in-page
      // moves as 'navigate', finished loads as 'loaded' — subframe
      // navigations are not page navigations.
      navListeners(contents, tab, () => this.#refreshRequested(tab));
      // A navigation can bring a new renderer, which starts throttled again.
      contents.on('did-navigate', () => {
        if (tab.stashed) contents.setBackgroundThrottling(false);
      });
      iconListener(contents, tab);
      // A press or key lets the page open one tab; Escape does not.
      // An agent's own keys arrive during an operation and stay in the page.
      contents.on('before-input-event', (event, input) => {
        if (input.type === 'keyDown' && input.key !== 'Escape') tab.activatedAt = Date.now();
        if (input.type !== 'keyDown' || !(input.control || input.meta) || input.alt || input.shift) return;
        if (input.key.toLowerCase() !== 'f' || tab.busy || tab.id !== this.#shown) return;
        event.preventDefault();
        this.#host.webContents.focus();
        this.#hostJS(FIND_SHORTCUT);
      });
      // Nor does an agent's right-click open a menu on the owner's screen.
      // The menu event arrives after the operation has ended, so the press
      // behind it says whose it is: an agent's arrives while mouse() sends it.
      contents.on('before-mouse-event', (_event, mouse) => {
        if (mouse.type !== 'mouseDown') return;
        tab.activatedAt = Date.now();
        tab.agentPress = tab.sendingMouse;
      });
      contents.on('context-menu', (_event, params) => {
        if (tab.agentPress || tab.id !== this.#shown) return;
        this.#popupMenu(this.#pageMenu(tab, params), this.#host);
      });
      // One CDP attachment per tab, held for the tab's lifetime: every
      // primitive below goes through it. A tab something else already
      // attached is refused rather than shared.
      if (contents.debugger.isAttached()) {
        throw new BrowserToolError('tab_busy: The native tab already has a debugger attached');
      }
      contents.debugger.attach('1.3');
      contents.debugger.on('message', (_event, method, params) => {
        netEvent(tab, method, params);
        if (method === 'Fetch.requestPaused') fetchPause(tab, params);
        if (method === 'Page.javascriptDialogOpening') {
          contents.debugger.sendCommand('Page.handleJavaScriptDialog', { accept: params?.type === 'beforeunload' })
            .catch(() => {});
        }
      });
      // CDP commands only answer once the page has a loaded document, so
      // the enables cannot be awaited before #load — and Network events
      // flow on attach regardless. Fire-and-forget keeps the blank
      // document's requests in the ring.
      contents.debugger.sendCommand('Page.enable').catch(() => {});
      contents.debugger.sendCommand('Network.enable').catch(() => {});
      return tab;
    } catch (error) {
      this.#drop(tab);
      throw error;
    }
  }

  #dispatchBrowserOpen(url) {
    return this.#hostJS(`window.dispatchEvent(new CustomEvent('nusashell:browser-open', { detail: { url: ${JSON.stringify(url)} } }))`);
  }

  // #dispatchTabsChanged has the Browser panel read the tab list now.
  #dispatchTabsChanged() {
    this.#hostJS("window.dispatchEvent(new CustomEvent('nusashell:browser-tabs'))");
  }

  #popupTask(promise, what) {
    Promise.resolve(promise).catch((error) => this.#log(`native browser popup: ${what}: ${error?.message ?? error}`));
  }

  // #createPopup makes the page a tab's page just opened a tab of the same
  // room and profile. Chromium created the page and loads it, which keeps
  // window.opener and a form's data; a Ctrl or middle click only names an
  // address, so that page is made and loaded here. The opener's identity,
  // device, and scripts are sent before the page's first request; a script
  // can still miss the first document and then runs in it late. Core finds
  // the tab, its openerId, and the scripts' identifiers through list().
  #createPopup(opener, details, options) {
    const guest = options.webContents;
    const view = this.#viewFactory(guest
      ? { webContents: guest }
      : { webPreferences: browserWebPreferences(opener.session) });
    const contents = view.webContents;
    let tab;
    try {
      tab = this.#setupTab(view, opener.roomId, opener.profile, opener.session, opener.id);
      const target = pageURL(details.url);
      if (target) tab.navTarget = target.href;
      tab.device = { ...opener.device };
      tab.paneSize = opener.paneSize ? { ...opener.paneSize } : null;
      for (const [method, params] of opener.emulation) {
        const copied = { ...params };
        const command = this.#send(tab, method, copied);
        tab.emulation.set(method, copied);
        this.#popupTask(command, method);
      }
      for (const [identifier, script] of opener.scripts) {
        const cdpId = this.#send(tab, 'Page.addScriptToEvaluateOnNewDocument', {
          source: script.source, runImmediately: true,
        }).then((response) => {
          if (typeof response?.identifier !== 'string' || !response.identifier) {
            throw new BrowserToolError('browser_failed: The browser did not return an init script identifier');
          }
          return response.identifier;
        });
        tab.scripts.set(identifier, { source: script.source, cdpId });
        this.#popupTask(cdpId, `copy init script ${identifier}`);
      }
      const stashing = this.#stash(tab).then(async () => {
        if (tab.stashed && !tab.device.responsive && (tab.device.zoom ?? 1) === 1) {
          await this.#setMetrics(tab, tab.device, tab.view.getBounds(), null);
        }
      });
      this.#popupTask(stashing, 'stash');
      if (!guest) {
        const address = target?.href ?? 'about:blank';
        // did-fail-load records a failed load.
        contents.loadURL(address, { httpReferrer: details.referrer }).catch(() => {});
      }
      if (opener.id === this.#shown) this.#dispatchTabsChanged();
      return contents;
    } catch (error) {
      this.#log(`native browser popup: setup: ${error?.message ?? error}`);
      if (tab) this.#drop(tab);
      return contents;
    }
  }

  // #pageMenu builds a shown tab's right-click template: Chrome's items
  // and order over the tab's own webContents. live() is the one
  // destroyed-tab check every click passes through — a menu can outlive
  // the tab it was opened on, so a late click does nothing instead of
  // throwing inside the callback.
  #pageMenu(tab, params) {
    const contents = tab.contents;
    const live = () => !contents.isDestroyed() && this.#tabs.get(tab.id) === tab;
    const act = (fn) => (...args) => { if (live()) return fn(...args); };
    const entry = () => this.#profiles.entry(tab.profile);
    // The menu event and inspectElement count in the view's pixels; copying
    // an image or a frame counts in the page's, which zoom and device
    // presets scale.
    const pagePoint = () => [params.x, params.y].map((v) => Math.round(v / (tab.appliedScale ?? 1)));
    const run = {
      openTab: act((url) => this.#dispatchBrowserOpen(url)),
      save: act((url) => {
        entry().ownerSaves.add(url);
        contents.downloadURL(url);
      }),
      copyText: act((text) => {
        Promise.resolve().then(() => this.#clipboard.writeText(text)).catch(() => {});
      }),
      copyImage: act(() => contents.copyImageAt(...pagePoint())),
      copyVideoFrame: act(() => contents.copyVideoFrameAt(...pagePoint())),
      saveVideoFrame: act(() => contents.saveVideoFrameAs(...pagePoint())),
      replaceMisspelling: act((word) => contents.replaceMisspelling(word)),
      learnWord: act((word) => { entry().session.addWordToSpellCheckerDictionary(word); }),
      undo: act(() => contents.undo()),
      redo: act(() => contents.redo()),
      cut: act(() => contents.cut()),
      copy: act(() => contents.copy()),
      paste: act(() => contents.paste()),
      pastePlain: act(() => contents.pasteAndMatchStyle()),
      selectAll: act(() => contents.selectAll()),
      print: act(() => {
        Promise.resolve().then(() => contents.print({})).catch(() => {});
      }),
      back: act(() => { this.history({ roomId: tab.roomId, tabId: tab.id, delta: -1 }).catch(() => {}); }),
      forward: act(() => { this.history({ roomId: tab.roomId, tabId: tab.id, delta: 1 }).catch(() => {}); }),
      reload: act(() => { this.reload({ roomId: tab.roomId, tabId: tab.id, hard: false, wait: false }).catch(() => {}); }),
      savePage: act(async () => {
        const name = (contents.getTitle() || '').replace(/[\\/:*?"<>|\x00-\x1f\x7f]/g, '_').slice(0, 100) || 'page';
        const { canceled, filePath } = await this.#dialog.showSaveDialog(this.#host, {
          defaultPath: join(this.#app.getPath('downloads'), `${name}.html`),
        });
        if (canceled || !filePath || !live()) return;
        try {
          await contents.savePage(filePath, 'HTMLComplete');
        } catch {
          await this.#dialog.showMessageBox({
            type: 'error', message: 'Could not save the page', detail: filePath,
          }).catch(() => {});
        }
      }),
      inspect: act(() => {
        contents.openDevTools({ mode: 'detach' });
        contents.inspectElement(params.x, params.y);
      }),
    };
    return buildPageMenuTemplate(params, {
      canGoBack: contents.navigationHistory.canGoBack(),
      canGoForward: contents.navigationHistory.canGoForward(),
      canOpen: (url) => Boolean(pageURL(url)),
      run,
    });
  }

  async list({ roomId }) {
    const tabs = [...this.#tabs.values()].filter((tab) => tab.roomId === roomId && !tab.contents.isDestroyed());
    const gate = listGate(tabs);
    if (gate.blocked) {
      throw new BrowserToolError('tab_busy: Wait for the native tab to finish');
    }
    return {
      tabs: await Promise.all(tabs.map(async (tab) => ({
        tabId: tab.id, ...(tab.openerId && { openerId: tab.openerId }),
        ...(tab.icon && { icon: tab.icon.id }), ...(await this.#pageResult(tab)),
      }))),
    };
  }

  async icon({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return tab.icon ? { data: tab.icon.data.toString('base64') } : {};
  }

  async show({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      if (tab.id === this.#shown) tab.contents.focus();
      return this.#pageResult(tab);
    }, { live: true });
  }

  async close({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => {
      this.#drop(tab);
      return { closed: true };
    }, { live: true });
  }

  async state({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => deadline(this.#pageResult(tab), 2000), { live: true });
  }

  async navigate({ roomId, tabId, url, wait }) {
    const tab = this.#tab(roomId, tabId);
    const target = pageURL(url);
    if (!target) throw new BrowserToolError('unsupported_url: An HTTP(S) URL without credentials is required');
    if (!wait) {
      // A load that is only started is a live operation like reload's:
      // it never waits on a busy or loading tab and never marks it
      // busy, so a second link opens while the first still loads.
      return this.#operation(tab, async () => {
        const wasBlank = tab.blank;
        tab.navTarget = target.href;
        let settled = false;
        const loading = tab.contents.loadURL(target.href);
        loading.then(() => { settled = true; }, () => { settled = true; });
        // A tab's first real load takes the focus open used to give the
        // page it loaded — at start, so a slow page cannot hold it.
        if (wasBlank && tab.id === this.#shown) tab.contents.focus();
        // isLoadingMainFrame can lag the loadURL call by a beat; the
        // answer's page.loading gets a bounded moment to read true.
        const loadingBy = Date.now() + 500;
        while (!settled && !tab.contents.isLoadingMainFrame() && Date.now() < loadingBy) {
          await sleep(10);
        }
        return this.#pageResult(tab);
      }, { live: true });
    }
    return this.#operation(tab, async () => {
      const wasBlank = tab.blank;
      tab.navTarget = target.href;
      await this.#load(tab, () => tab.contents.loadURL(target.href));
      // A tab's first real load takes the focus open used to give the
      // page it loaded.
      if (wasBlank && tab.id === this.#shown) tab.contents.focus();
      return this.#pageResult(tab);
    });
  }

  // #load waits out one load the way navigate and a waiting reload
  // share: start begins the load and returns its promise — loadURL's
  // own, or reload's settle-on-did-stop-loading — and the same deadline
  // stops the page, the same prompt race ends the wait early, and the
  // same errors map the failure. A page that failed to load resolves too:
  // it is the page's state, which #page reports as its error.
  async #load(tab, start) {
    const before = tab.loadError;
    // login() resolves the wait the moment the tab's sign-in prompt
    // opens: the load keeps running underneath — the answer resumes
    // it — and its late rejection is swallowed here so nothing floats
    // unhandled once the race has moved on.
    const prompted = new Promise((resolve) => { tab.authPromptNotify = resolve; });
    try {
      const loading = start();
      loading.catch(() => {});
      await deadline(Promise.race([loading, prompted]), OPERATION_TIMEOUT_MS, () => {
        if (!tab.contents.isDestroyed()) tab.contents.stop();
      });
    } catch (error) {
      if (error instanceof BrowserToolError) throw error;
      if (tab.certificate) {
        throw new BrowserToolError(
          `certificate_untrusted: ${tab.certificate.host} presented a certificate that is not trusted (${tab.certificate.code})`,
        );
      }
      if (tab.loadError && tab.loadError !== before) return;
      throw new BrowserToolError('navigation_failed: The native browser could not load the page');
    } finally {
      tab.authPromptNotify = null;
    }
  }

  async history({ roomId, tabId, delta }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const history = tab.contents.navigationHistory;
      const canMove = delta < 0 ? history.canGoBack() : history.canGoForward();
      if (!canMove) {
        throw new BrowserToolError('no_history_entry: The native tab has no history entry in that direction');
      }
      const navigated = this.#waitNav(tab);
      if (delta < 0) history.goBack(); else history.goForward();
      await deadline(navigated, OPERATION_TIMEOUT_MS, () => {
        if (!tab.contents.isDestroyed()) tab.contents.stop();
      });
      return this.#pageResult(tab);
    });
  }

  // #waitNav resolves when the main frame commits a navigation, moves
  // within its document (an entry pushState made), or ends on the error
  // page, and rejects on an aborted load; the caller's deadline bounds the
  // wait.
  #waitNav(tab) {
    const contents = tab.contents;
    return new Promise((resolve, reject) => {
      const finish = (settle, value) => {
        contents.removeListener('did-navigate', onNavigate);
        contents.removeListener('did-navigate-in-page', onInPage);
        contents.removeListener('did-fail-load', onFailLoad);
        settle(value);
      };
      const onNavigate = () => finish(resolve);
      const onFailLoad = (_event, code, description, _url, isMainFrame) => {
        if (isMainFrame === false) return;
        if (code !== LOAD_ABORTED) { finish(resolve); return; }
        finish(reject, new BrowserToolError(`navigation_failed: ${description || 'the load was canceled'}`));
      };
      const onInPage = (_event, _url, isMainFrame) => { if (isMainFrame) finish(resolve); };
      contents.once('did-navigate', onNavigate);
      contents.on('did-navigate-in-page', onInPage);
      contents.on('did-fail-load', onFailLoad);
    });
  }

  async reload({ roomId, tabId, hard, wait }) {
    const tab = this.#tab(roomId, tabId);
    // A tab that never committed its target still shows about:blank —
    // reloading would only reload the blank page, so the pending target
    // is what gets loaded instead, for a hard reload too.
    const target = tab.blank && tab.navTarget ? tab.navTarget : null;
    if (!wait) {
      return this.#operation(tab, async () => {
        if (target) {
          tab.contents.loadURL(target).catch(() => {});
        } else if (hard) tab.contents.reloadIgnoringCache(); else tab.contents.reload();
        return this.#pageResult(tab);
      }, { live: true });
    }
    return this.#operation(tab, async () => {
      const contents = tab.contents;
      // The reload's promise settles on the main frame's did-stop-loading:
      // a main-frame did-fail-load with a real error code that lands first
      // rejects it — -3 is the aborted load the reload itself replaces.
      // The listeners arm before the reload call, inside start, so no
      // settle event can be missed.
      await this.#load(tab, () => target
        ? contents.loadURL(target)
        : new Promise((resolve, reject) => {
          const finish = (settle, value) => {
            contents.removeListener('did-stop-loading', onStop);
            contents.removeListener('did-fail-load', onFailLoad);
            settle(value);
          };
          const onStop = () => finish(resolve);
          // A plain error, not BrowserToolError: #load maps it like a
          // failed loadURL, so a pending certificate answers
          // certificate_untrusted before the generic navigation_failed.
          const onFailLoad = (_event, code, description, _url, isMainFrame) => {
            if (isMainFrame === false || code === LOAD_ABORTED) return;
            finish(reject, new Error(description || String(code)));
          };
          contents.once('did-stop-loading', onStop);
          contents.on('did-fail-load', onFailLoad);
          if (hard) contents.reloadIgnoringCache(); else contents.reload();
        }));
      return this.#pageResult(tab);
    });
  }

  async stop({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      // Stop first, then decline the prompt: the other order lets the
      // 401 page start committing before the load is halted.
      tab.contents.stop();
      settleAuthPrompt(tab);
      return this.#pageResult(tab);
    }, { live: true });
  }

  // evaluate's live flag picks the gate class: live reads and read-only
  // probes skip the busy/loading gates like state/stop/reload; live:false
  // keeps the loader gate unchanged.
  async evaluate({ roomId, tabId, expression, awaitPromise, live }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const response = await deadline(tab.contents.debugger.sendCommand('Runtime.evaluate', {
        expression, awaitPromise, returnByValue: true, userGesture: false,
      }), OPERATION_TIMEOUT_MS);
      const exception = response?.exceptionDetails;
      if (exception) {
        const text = String(exception.exception?.description ?? exception.text ?? 'evaluation failed')
          .split('\n')[0].slice(0, 160);
        throw new BrowserToolError(`js_exception: ${text}`);
      }
      const evaluated = response?.result;
      if (evaluated && evaluated.unserializableValue !== undefined) {
        throw new BrowserToolError('js_exception: The evaluation result is not JSON-serializable');
      }
      return { value: evaluated?.value };
    }, { live });
  }

  async addInitScript({ roomId, tabId, source, runImmediately }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      await deadline(tab.contents.debugger.sendCommand('Page.enable'), OPERATION_TIMEOUT_MS);
      const response = await deadline(tab.contents.debugger.sendCommand('Page.addScriptToEvaluateOnNewDocument', { source }), OPERATION_TIMEOUT_MS);
      const identifier = response?.identifier;
      if (typeof identifier !== 'string' || identifier.length === 0) {
        throw new BrowserToolError('browser_failed: The browser did not return an init script identifier');
      }
      tab.scripts.set(identifier, { source, cdpId: identifier });
      if (runImmediately) {
        const evaluated = await deadline(tab.contents.debugger.sendCommand('Runtime.evaluate', {
          expression: source, awaitPromise: false, returnByValue: false, userGesture: false,
        }), OPERATION_TIMEOUT_MS);
        const exception = evaluated?.exceptionDetails;
        if (exception) {
          const text = String(exception.exception?.description ?? exception.text ?? 'evaluation failed')
            .split('\n')[0].slice(0, 160);
          throw new BrowserToolError(`js_exception: ${text}`);
        }
      }
      return { identifier };
    });
  }

  // netDrain is a live read like list/state: it answers the ring's
  // events with seq > after, oldest first, at most limit. `last` is the
  // last returned seq (or after when none), `dropped` the count of
  // seq > after the ring evicted before this call.
  async netDrain({ roomId, tabId, after, limit }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => ringDrain(tab.net, after, limit), { live: true });
  }

  // navDrain is netDrain's twin over the navigation ring — main-frame
  // commits and in-page moves, same cursor contract, same live gate.
  async navDrain({ roomId, tabId, after, limit }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => ringDrain(tab.nav, after, limit), { live: true });
  }

  async removeInitScript({ roomId, tabId, identifier }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const script = tab.scripts.get(identifier);
      if (!script) return { removed: false };
      const cdpId = await deadline(Promise.resolve(script.cdpId), OPERATION_TIMEOUT_MS);
      await deadline(tab.contents.debugger.sendCommand('Page.removeScriptToEvaluateOnNewDocument', { identifier: cdpId }), OPERATION_TIMEOUT_MS);
      tab.scripts.delete(identifier);
      return { removed: true };
    });
  }

  async mouse({ roomId, tabId, type, x, y, button, clickCount }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const hidden = inputGate(tab);
      if (hidden) throw hidden;
      const point = scaledPoint(tab, x, y);
      const params = { type: { move: 'mouseMoved', press: 'mousePressed', release: 'mouseReleased' }[type], ...point };
      if (type !== 'move') {
        params.button = button;
        params.clickCount = clickCount;
      }
      tab.sendingMouse = true;
      try {
        await this.#send(tab, 'Input.dispatchMouseEvent', params);
      } finally {
        tab.sendingMouse = false;
      }
      return this.#pageResult(tab);
    });
  }

  async wheel({ roomId, tabId, x, y, deltaX, deltaY }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const hidden = inputGate(tab);
      if (hidden) throw hidden;
      const point = scaledPoint(tab, x, y);
      await this.#send(tab, 'Input.dispatchMouseEvent', { type: 'mouseWheel', ...point, deltaX, deltaY, pointerType: 'mouse' });
      return this.#pageResult(tab);
    });
  }

  async keyEvent({ roomId, tabId, type, key, code, text, windowsVirtualKeyCode, modifiers }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const hidden = inputGate(tab);
      if (hidden) throw hidden;
      await this.#send(tab, 'Input.dispatchKeyEvent', {
        type, key, code, text, windowsVirtualKeyCode, modifiers,
      });
      return this.#pageResult(tab);
    });
  }

  async insertText({ roomId, tabId, text }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const hidden = inputGate(tab);
      if (hidden) throw hidden;
      await this.#send(tab, 'Input.insertText', { text });
      return this.#pageResult(tab);
    });
  }

  async device({ roomId, tabId, width, height, dpr, mobile, touch, userAgent, responsive, zoom }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const device = { responsive, width, height, dpr, mobile, zoom: zoom / 100 };
      const previous = tab.device;
      tab.device = device;
      try {
        if (responsive && zoom === 100) {
          await this.#send(tab, 'Emulation.clearDeviceMetricsOverride', {});
          tab.appliedScale = null;
        } else {
          await this.#setMetrics(tab, device, tab.view.getBounds(), zoom === 100 ? null : device.zoom);
        }
        const touchParams = { enabled: touch };
        await this.#send(tab, 'Emulation.setTouchEmulationEnabled', touchParams);
        tab.emulation.set('Emulation.setTouchEmulationEnabled', touchParams);
        // An empty userAgent clears the override, which also restores the
        // browser's client hints: "" is sent as received, not substituted.
        const uaParams = { userAgent };
        await this.#send(tab, 'Emulation.setUserAgentOverride', uaParams);
        tab.emulation.set('Emulation.setUserAgentOverride', uaParams);
      } catch (error) {
        tab.device = previous;
        throw error;
      }
      // A stashed tab takes the new device's size at once instead of
      // waiting for the panel to place it again.
      if (tab.stashed) await this.#stash(tab);
      // The device changed under the last known slot: re-place now so the
      // new bounds and visual scale apply without waiting for the probe.
      if (this.#lastProbe !== undefined) this.place(this.#lastProbe, this.#lastZoom);
      return this.#pageResult(tab);
    });
  }

  // profileApply configures the tab's partition session: proxy through
  // session.setProxy ("" means direct) and unpacked extension directories
  // through ses.extensions.loadExtension. Non-directory and manifest-less
  // entries are reported in notApplied; a load failure for a valid
  // directory is extension_failed. Idempotent — the profile entry tracks
  // the paths already loaded.
  async profileApply({ roomId, tabId, proxy, extensions }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const ses = tab.session;
      const plan = profileApplyPlan({ proxy, extensions }, extensionProbes);
      try {
        await ses.setProxy(plan.proxy);
      } catch {
        throw new BrowserToolError('proxy_failed: The session rejected the proxy configuration');
      }
      const applied = ['proxy'];
      const notApplied = [...plan.skips];
      const entry = this.#profiles.entry(tab.profile);
      for (const path of plan.loads) {
        if (entry.extensions.has(path)) {
          applied.push(path);
          continue;
        }
        try {
          await ses.extensions.loadExtension(path);
        } catch {
          throw new BrowserToolError(`extension_failed: The extension at ${path} could not be loaded`);
        }
        entry.extensions.add(path);
        applied.push(path);
      }
      return { applied, notApplied };
    });
  }

  // identity sets the tab's user agent, locale, and timezone overrides
  // through CDP Emulation. "" clears the user agent override — which
  // also restores the browser's client hints — and clears the
  // locale/timezone overrides. When device and identity both set a user
  // agent, the last call wins; Core decides precedence, Electron does
  // not.
  async identity({ roomId, tabId, userAgent, locale, timezone }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      for (const { method, params } of identityCommands({ userAgent, locale, timezone })) {
        await this.#send(tab, method, params);
        tab.emulation.set(method, params);
      }
      return this.#pageResult(tab);
    });
  }

  // notify is native_desktop_notify: a notification the Desktop shell
  // itself posts, so macOS shows the NusaShell name and icon instead of
  // the sender's. A click raises the main window.
  async notify({ title, body }) {
    if (!this.#Notification.isSupported()) {
      throw new BrowserToolError('desktop notifications are not supported here');
    }
    const note = new this.#Notification({ title, body });
    pendingNotifications.add(note);
    note.once('click', () => {
      pendingNotifications.delete(note);
      this.#onNotificationClick();
    });
    note.once('close', () => pendingNotifications.delete(note));
    note.show();
    return { shown: true };
  }

  // profileClear wipes a profile partition's session storage — cookies,
  // local storage, IndexedDB, cache — for every tab sharing it, open or
  // not: the profile's session is created on demand exactly like open's,
  // so clearing a profile nobody has open still works. The partition
  // folder itself stays on disk: Electron cannot delete a live
  // partition, so the next open starts from empty storage, not a removed
  // directory.
  async profileClear({ profile }) {
    if (!validProfileName(profile)) {
      throw new BrowserToolError('invalid_arguments: profile must be 1-64 characters of A-Z, a-z, 0-9, _ or -');
    }
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    const ses = this.#profiles.entry(profile).session;
    await ses.clearStorageData();
    await ses.clearCache();
    ses.flushStorageData();
    return { cleared: true };
  }

  // trustCertificate is native_browser_trust_certificate: the pending
  // untrusted certificate on this tab — same host — becomes a durable
  // {host, fingerprint} entry in the profile's trust file. It reloads
  // nothing; the Core decides when the page tries again. Live like
  // state: the certificate it answers was raised by a load still in
  // flight, so the busy gate must not refuse it.
  async trustCertificate({ roomId, tabId, host }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => {
      if (!tab.certificate || tab.certificate.host.toLowerCase() !== host.toLowerCase()) {
        throw new BrowserToolError('invalid_arguments: no untrusted certificate for that host is pending on this tab');
      }
      trustWrite(this.#trustFile(tab.profile), tab.certificate.host, tab.certificateFingerprint, this.#log);
      return { trusted: true };
    }, { live: true });
  }

  // authAnswer is native_browser_auth_answer: the id must match the
  // tab's open sign-in prompt — a stale or absent one is no_auth_prompt
  // and the login callback is never invoked twice for one challenge.
  // Live like state: the challenge it answers arrives mid-load.
  async authAnswer({ roomId, tabId, id, cancel, username, password }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, () => {
      const prompt = tab.authPrompt;
      if (!prompt || prompt.id !== id) {
        throw new BrowserToolError('no_auth_prompt: The sign-in prompt is no longer open');
      }
      if (!cancel && (username === undefined || password === undefined)) {
        throw new BrowserToolError('invalid_arguments: username and password are required unless cancel is true');
      }
      if (cancel) settleAuthPrompt(tab);
      else settleAuthPrompt(tab, username, password);
      return { answered: true };
    }, { live: true });
  }

  // fetchEnable starts handing the tab's pauses to the Core. The first call
  // arms the Fetch domain; later calls only change the stages.
  async fetchEnable({ roomId, tabId, responseStage }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const state = tab.fetch;
      state.enabled = true;
      state.responseStage = responseStage === true;
      if (!state.armed) {
        try {
          await this.#send(tab, 'Fetch.enable', { patterns: FETCH_PATTERNS });
          state.armed = true;
        } catch (error) {
          state.enabled = false;
          fetchContinueAll(tab);
          throw error;
        }
      }
      return { enabled: true };
    }, { live: true });
  }

  // fetchDisable stops handing pauses to the Core and continues the queued
  // ones unchanged. The Fetch domain stays armed (see FETCH_PATTERNS).
  async fetchDisable({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      tab.fetch.enabled = false;
      fetchContinueAll(tab);
      return { enabled: false };
    }, { live: true });
  }

  // fetchWait is the long-poll half of the pause-and-answer loop. It is
  // never a live read: it has its own admission — no busy or loading
  // gate, no busy mark — because it must run while a navigation loads and
  // must not serialize the tab.
  async fetchWait({ roomId, tabId, timeoutMs }) {
    const tab = this.#tab(roomId, tabId);
    return fetchWait(tab, timeoutMs);
  }

  // fetchAnswer dispatches one queued pause's disposition. A stale or
  // already-answered requestId answers {answered:false}, not an error —
  // the request is simply gone, the same place chromedp's fallback
  // continue leaves it.
  async fetchAnswer({ roomId, tabId, requestId, action, url, headers, status, responseHeaders, bodyBase64, errorReason }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const entry = fetchTakeAnswer(tab, requestId);
      if (!entry) return { answered: false };
      const plan = fetchAnswerPlan(entry, { action, url, headers, status, responseHeaders, bodyBase64, errorReason });
      try {
        await this.#send(tab, plan.method, plan.params);
      } catch (error) {
        // The disposition failed: fall back to the unchanged continue so
        // the request never hangs, then report the failure.
        void fetchContinueUnchanged(tab, entry);
        throw error;
      }
      return { answered: true };
    }, { live: true });
  }

  async screenshot({ roomId, tabId, format }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      // An on-screen tab keeps the single bounded capture; any other
      // tab is captured inside the stash, which gives the page a real
      // size and a frame Chromium will paint.
      const data = this.#onScreen(tab)
        ? await this.#frame(tab, format, 75, OPERATION_TIMEOUT_MS)
        : await this.#captureStashed(tab, format);
      if (!data) throw new BrowserToolError('capture_failed: The native tab has no frame to capture');
      if (data.length > MAX_PNG_BYTES) throw new BrowserToolError('capture_too_large: Resize the tab and try again');
      return { data, mimeType: format === 'jpeg' ? 'image/jpeg' : 'image/png' };
    });
  }

  // #frame encodes the tab's current picture, or resolves null when it has
  // none. capturePage sizes its image to the page's viewport but copies the
  // pixels as they are drawn, so a page drawn at a scale comes out shrunk
  // into a corner or cut off, and a point read off the image misses its
  // target. DevTools draws the page at its own size for the shot. That
  // shows in the pane for a frame or two, so an unscaled page keeps
  // capturePage.
  async #frame(tab, format, quality, ms) {
    if ((tab.appliedScale ?? 1) === 1) {
      const image = await deadline(tab.contents.capturePage(), ms);
      if (image.isEmpty()) return null;
      return format === 'jpeg' ? image.toJPEG(quality) : image.toPNG();
    }
    const shot = await this.#send(tab, 'Page.captureScreenshot',
      format === 'jpeg' ? { format, quality } : { format }, ms);
    return shot?.data ? Buffer.from(shot.data, 'base64') : null;
  }

  // #captureStashed captures a tab that is not on screen. The view sits
  // in the never-shown stash window at a real page size. Each attempt
  // first waits until the page has drawn, so the image is never an older
  // state of the page; an attempt a navigation cuts short is retried
  // until the whole-capture limit. A tab parked on a sign-in prompt runs
  // no script and draws nothing new, so its last frame is taken as it
  // is.
  async #captureStashed(tab, format) {
    const end = Date.now() + this.#stashCaptureMs;
    for (;;) {
      if (tab.contents.isDestroyed()) {
        throw new BrowserToolError('tab_not_found: No native browser tab with that ID in this room');
      }
      if (!this.#onScreen(tab)) await this.#stash(tab);
      let data = null;
      try {
        if (!tab.authPrompt) {
          await this.#send(tab, 'Runtime.evaluate',
            { expression: FRAMES_DRAWN, awaitPromise: true }, this.#stashAttemptMs);
        }
        data = await this.#frame(tab, format, 75, this.#stashAttemptMs);
      } catch {
        // An unanswered or refused attempt is retried like an empty one.
      }
      if (data) return data;
      if (Date.now() >= end) {
        throw new BrowserToolError('capture_failed: The native tab has no frame to capture');
      }
      await sleep(50);
    }
  }

  // certificateError is the app-level certificate-error listener's
  // body, wired in main.cjs. The tab's profile trust list decides: a
  // trusted host+fingerprint pair is accepted, anything else fails the
  // load and leaves {host, code} pending on the tab for the state
  // surface and trust_certificate — the fingerprint stays in memory
  // only, never on the wire. A webContents that is no native tab is
  // refused like Chromium's default.
  certificateError(event, webContents, url, error, certificate, callback) {
    const tab = this.#tabForContents(webContents);
    if (!tab) {
      callback(false);
      return;
    }
    const host = urlHost(url);
    const fingerprint = typeof certificate?.fingerprint === 'string' ? certificate.fingerprint : '';
    if (trustMatch(trustRead(this.#trustFile(tab.profile), this.#log), host, fingerprint)) {
      event.preventDefault();
      callback(true);
      return;
    }
    callback(false);
    // Only the main frame's own certificate failure becomes the tab's
    // pending state: the failing URL's host must be the host of the
    // navigation the main frame is loading. A subresource — an image,
    // script, or iframe on another host — is refused without pending
    // state, so it can never banner the page or pin the wrong host.
    if (tab.navTarget != null && host !== '' && host === urlHost(tab.navTarget)) {
      tab.certificate = { host, code: String(error ?? '') };
      tab.certificateFingerprint = fingerprint;
    }
  }

  // login is the app-level login listener's body, wired in main.cjs.
  // Proxy challenges and webContents that are no native tab pass
  // through untouched; a native tab's challenge becomes the tab's
  // authPrompt — one at a time, answered through auth_answer or settled
  // by navigation, the safety timer, or tab close. Credentials never
  // reach the log.
  login(event, webContents, details, authInfo, callback) {
    if (authInfo?.isProxy) {
      callback();
      return;
    }
    const tab = this.#tabForContents(webContents);
    if (!tab) {
      callback();
      return;
    }
    event.preventDefault();
    if (tab.authPrompt) {
      callback();
      return;
    }
    const prompt = {
      id: randomBytes(8).toString('hex'),
      origin: urlOrigin(details?.url),
      realm: typeof authInfo?.realm === 'string' ? authInfo.realm : '',
      callback,
      timer: null,
    };
    tab.authPrompt = prompt;
    prompt.timer = setTimeout(() => this.#authTimeout(tab, prompt), AUTH_PROMPT_TIMEOUT_MS);
    prompt.timer.unref?.();
    tab.authPromptNotify?.();
  }

  // #authTimeout is the sign-in prompt's safety timer: it fires only
  // while its own prompt is still the tab's open one.
  #authTimeout(tab, prompt) {
    if (tab.authPrompt !== prompt) return;
    settleAuthPrompt(tab);
  }

  // #tabForContents resolves the native tab an app-level event's
  // webContents belongs to — by identity, or by webContents id when the
  // event hands a different wrapper for the same contents.
  #tabForContents(webContents) {
    for (const tab of this.#tabs.values()) {
      if (tab.contents === webContents) return tab;
      if (webContents?.id != null && tab.contents.id === webContents.id) return tab;
    }
    return null;
  }

  // #trustFile is the profile's certificate trust document path.
  #trustFile(profile) {
    return join(this.#userDataPath ?? app.getPath('userData'), TRUST_DIR, `${profile}.json`);
  }

  // #page is the contract's page shape: the live URL, title, and
  // main-frame loading flag — all synchronous WebContents reads that
  // never wait on the renderer — plus the CSS-pixel layout viewport.
  // Page.getLayoutMetrics can hang for the whole pending-navigation
  // window, so it is capped at 300 ms and its last good value is
  // cached on the tab; an unknown read falls back to that cache, or to
  // the view's bounds when nothing was ever measured. The page answer
  // never fails because of metrics.
  // #page is where the tab is. getURL names the address that failed while
  // the error page shows; the page's own url is the error page's, so
  // nothing reads the failed site as reached.
  async #page(tab) {
    const contents = tab.contents;
    const { width, height } = await this.#viewport(tab);
    const failed = tab.loadError;
    const page = {
      url: failed ? 'chrome-error://chromewebdata/' : contents.getURL().slice(0, 4096),
      // A blank tab's document titles itself after its address; the web
      // client names an untitled about:blank tab "New tab".
      title: failed || tab.blank ? '' : contents.getTitle().slice(0, 512),
      // While the tab is still blank, the address it was asked to load
      // is its pending address — kept through a stop so a reload loads
      // it, gone once any page commits (blank ends on the first commit,
      // error page included).
      ...(tab.blank && tab.navTarget && { pendingUrl: tab.navTarget.slice(0, 4096) }),
      ...(tab.requestedURL && { requestedUrl: tab.requestedURL }),
      width,
      height,
      loading: contents.isLoadingMainFrame(),
      canGoBack: contents.navigationHistory.canGoBack(),
      canGoForward: contents.navigationHistory.canGoForward(),
    };
    if (failed) page.error = { ...failed };
    return page;
  }

  // #pageResult is every page-carrying response's shared shape: the
  // page object itself plus the tab's pending security state as sibling
  // keys — certificate only while an untrusted certificate is pending
  // (the fingerprint never leaves memory) and authPrompt only while a
  // sign-in prompt is open (never its callback).
  async #pageResult(tab) {
    const result = { page: await this.#page(tab) };
    if (tab.certificate) {
      result.certificate = { host: tab.certificate.host, code: tab.certificate.code };
    }
    if (tab.authPrompt) {
      result.authPrompt = { id: tab.authPrompt.id, origin: tab.authPrompt.origin, realm: tab.authPrompt.realm };
    }
    return result;
  }

  // #refreshRequested rereads the address the current history entry was
  // asked for: Page.getNavigationHistory's userTypedURL — the address
  // before any redirect — dropped when the previous entry was asked for
  // the same one, which is a pushState move away from the page that was
  // asked for. Reads are sequenced so a late answer of an older
  // navigation never overwrites a newer one.
  #refreshRequested(tab) {
    const seq = (tab.requestedSeq = (tab.requestedSeq ?? 0) + 1);
    tab.contents.debugger.sendCommand('Page.getNavigationHistory')
      .then((history) => {
        if (this.#tabs.get(tab.id) !== tab || tab.requestedSeq !== seq) return;
        const entries = history?.entries ?? [];
        const i = history?.currentIndex ?? -1;
        let requested = '';
        if (i >= 0 && i < entries.length) {
          requested = entries[i].userTypedURL ?? '';
          if (i > 0 && (entries[i - 1].userTypedURL ?? '') === requested) requested = '';
        }
        tab.requestedURL = netText(requested, 4096);
      })
      .catch(() => {});
  }

  // #viewport answers the CSS-pixel layout viewport. A hung or failed
  // metrics read resolves to the tab's last measured size; with no
  // measurement yet it falls back to the view's bounds — and when even
  // those are degenerate (a fresh tab not yet placed) one more capped
  // metrics read runs, because a live renderer answers it late rather
  // than never.
  async #viewport(tab) {
    let metrics = await this.#metrics(tab);
    let viewport = metrics?.cssLayoutViewport ?? metrics?.layoutViewport ?? {};
    let width = Math.round(Number(viewport.clientWidth) || 0);
    let height = Math.round(Number(viewport.clientHeight) || 0);
    if (width <= 0 || height <= 0) {
      if (tab.viewport) return tab.viewport;
      const bounds = tab.view.getBounds();
      width = Math.round(Number(bounds?.width) || 0);
      height = Math.round(Number(bounds?.height) || 0);
      if (width <= 0 || height <= 0) {
        metrics = await this.#metrics(tab, 1200);
        viewport = metrics?.cssLayoutViewport ?? metrics?.layoutViewport ?? {};
        width = Math.round(Number(viewport.clientWidth) || 0);
        height = Math.round(Number(viewport.clientHeight) || 0);
      }
      if (width <= 0 || height <= 0) return { width, height };
    }
    tab.viewport = { width, height };
    return tab.viewport;
  }

  // #metrics is one capped Page.getLayoutMetrics read: it resolves to
  // the result, or null when the renderer does not answer inside ms —
  // the pending-navigation window where the command hangs. The default
  // 300 ms keeps a state read inside its 2 s bound; the degenerate
  // retry waits longer because a live renderer answers late, not never.
  async #metrics(tab, ms = 300) {
    return Promise.race([
      this.#send(tab, 'Page.getLayoutMetrics').catch(() => null),
      sleep(ms).then(() => null),
    ]);
  }

  #send(tab, method, params = {}, ms = OPERATION_TIMEOUT_MS) {
    return deadline(tab.contents.debugger.sendCommand(method, params), ms);
  }

  // #hostJS runs one program in the host window's page — the still
  // paint and its clear — and never rejects: a missing or destroyed
  // host, or a refused evaluate, resolves false so the cover flow
  // hides the view exactly as it would without a still.
  #hostJS(program) {
    const host = this.#host;
    try {
      if (!host || host.isDestroyed() || typeof host.webContents?.executeJavaScript !== 'function') {
        return Promise.resolve(false);
      }
      return Promise.resolve(host.webContents.executeJavaScript(program)).then(() => true, () => false);
    } catch {
      return Promise.resolve(false);
    }
  }

  // #cover paints the covered slot's still: the tab's last frame as a
  // JPEG becomes the slot's CSS background at the place the view had,
  // so hiding the view leaves no black frame. `run` is the #covering
  // token place() handed out — a probe that moved on abandons the run,
  // and the finally only hides what is still this run's to hide.
  async #cover(tab, placement, probe, zoomFactor, run) {
    const z = Number.isFinite(zoomFactor) && zoomFactor > 0 ? zoomFactor : 1;
    try {
      const still = await this.#frame(tab, 'jpeg', 90, STILL_TIMEOUT_MS);
      if (still && this.#covering === run) {
        this.#still = tab.id;
        await deadline(this.#hostJS(stillPaint({
          tabId: tab.id,
          url: 'data:image/jpeg;base64,' + still.toString('base64'),
          width: placement.bounds.width / z,
          height: placement.bounds.height / z,
          x: placement.bounds.x / z - probe.x,
          y: placement.bounds.y / z - probe.y,
        })), STILL_TIMEOUT_MS);
      }
    } catch {
      // No still: the slot shows whatever is under the overlay.
    } finally {
      if (this.#covering === run) {
        this.#covering = null;
        if (!tab.contents.isDestroyed()) tab.view.setVisible(false);
        if (this.#shown === tab.id) this.#shown = null;
      }
    }
  }

  // #hostUp: the window tab views show in is usable — it exists, is not
  // destroyed, and is visible or minimized. A minimized window still
  // composites its views, so it counts as up.
  #hostUp() {
    const host = this.#host;
    return Boolean(host) && !host.isDestroyed() && (host.isVisible() || host.isMinimized());
  }

  // #onScreen: the tab's view is the one the Browser panel is showing —
  // the live placement, inside the host, with the host up.
  #onScreen(tab) {
    return tab.id === this.#shown && !tab.stashed && this.#hostUp();
  }

  // #stash moves a tab's view into the stash — one window created on
  // first use and never shown — so an off-screen tab still gets a real
  // page size. Chromium draws nothing in a window that is not shown
  // unless its page turns background throttling off, so a stashed tab
  // does; place() turns it on again. Repeated calls only re-assert that
  // and the bounds: a failed load's error page starts throttled and
  // reports no did-navigate. A device tab takes its device size; a responsive tab takes
  // the last live pane size, or the size Core assumes for a new room. A
  // live visual scale does not apply inside the stash: the metrics
  // override goes out without scale and place() sends the scale again
  // when the panel takes the tab back.
  async #stash(tab) {
    if (!this.#stashWindow || this.#stashWindow.isDestroyed()) {
      this.#stashWindow = this.#stashFactory();
    }
    const stash = this.#stashWindow;
    if (!tab.stashed) {
      stash.contentView.addChildView(tab.view);
      tab.stashed = true;
    }
    tab.contents.setBackgroundThrottling(false);
    const size = tab.device.responsive === false
      ? { width: tab.device.width, height: tab.device.height }
      : tab.paneSize ?? STASH_SIZE;
    const bounds = { x: 0, y: 0, width: size.width, height: size.height };
    const current = tab.view.getBounds();
    if (current.x !== bounds.x || current.y !== bounds.y ||
      current.width !== bounds.width || current.height !== bounds.height) {
      tab.view.setBounds(bounds);
    }
    tab.view.setVisible(true);
    const zoom = tab.device.zoom ?? 1;
    if (this.#metricsStale(tab, bounds, zoom) && !(zoom === 1 && tab.appliedScale === null)) {
      await this.#setMetrics(tab, tab.device, bounds, zoom === 1 ? null : zoom);
    }
  }

  // #setMetrics gives the page the viewport for a picture of size, drawn at
  // scale; null draws it at its own size.
  async #setMetrics(tab, device, size, scale) {
    const metrics = layoutMetrics(device, size);
    tab.appliedScale = scale;
    tab.appliedSize = `${metrics.width}x${metrics.height}`;
    await this.#send(tab, 'Emulation.setDeviceMetricsOverride', scale === null ? metrics : { ...metrics, scale });
  }

  #metricsStale(tab, size, scale) {
    const metrics = layoutMetrics(tab.device, size);
    return scale !== tab.appliedScale || `${metrics.width}x${metrics.height}` !== tab.appliedSize;
  }

  // #destroyStash drops the stash window. It runs after the tabs are
  // gone — shutdown and the host's close — so the hidden window cannot
  // keep the app alive.
  #destroyStash() {
    const stash = this.#stashWindow;
    this.#stashWindow = null;
    if (stash && !stash.isDestroyed()) stash.destroy();
  }

  // place applies one probe result: the matched tab's view takes the
  // computed bounds and shows — a device tab's page also gets its visual
  // scale through Emulation.setDeviceMetricsOverride's scale parameter —
  // and every other non-stashed view hides; a stashed view stays visible
  // inside the stash. A host that is hidden without being minimized
  // counts as no placement: nothing shows. A covered slot keeps its
  // tab's view up while #cover paints the page into the slot's
  // background, then hides it; a null probe — no slot or no matching
  // tab — hides everything the host was showing.
  // The last probe and zoom are kept so device() can re-place
  // immediately after a device change.
  place(probe, zoomFactor) {
    this.#lastProbe = probe;
    this.#lastZoom = zoomFactor;
    const placement = this.#hostUp()
      ? placeNativeView({
        probe,
        tabs: [...this.#tabs.values()],
        zoomFactor,
      })
      : null;
    const wasShown = this.#shown;
    const live = placement && !placement.covered ? placement : null;
    const covering = placement?.covered && wasShown === placement.tabId;
    if (!covering) this.#covering = null;
    for (const tab of this.#tabs.values()) {
      if (live && tab.id === live.tabId) {
        if (tab.stashed) {
          const view = this.#host.contentView;
          view.addChildView(tab.view);
          // A page that comes from another window stays hidden to itself
          // until the window's views change again, so change them once.
          const spacer = this.#spacerFactory();
          view.addChildView(spacer);
          view.removeChildView(spacer);
          tab.contents.setBackgroundThrottling(true);
          tab.stashed = false;
        }
        tab.view.setBounds(live.bounds);
        if (tab.device.responsive) {
          tab.paneSize = { width: live.bounds.width, height: live.bounds.height };
        }
        tab.view.setVisible(true);
        if (live.scale !== null && this.#metricsStale(tab, live.bounds, live.scale)) {
          this.#setMetrics(tab, tab.device, live.bounds, live.scale).catch((error) => this.#log(`native browser scale: ${error?.message ?? error}`));
        }
      } else if (!tab.stashed && !(covering && tab.id === placement.tabId)) {
        tab.view.setVisible(false);
      }
    }
    this.#shown = live || covering ? placement.tabId : null;
    // The still leaves one probe tick after the live view is back —
    // never in the tick that shows it — or the tick a different tab's
    // placement names.
    if (this.#still && (this.#still !== placement?.tabId || (live && wasShown === live.tabId))) {
      this.#still = null;
      this.#hostJS(STILL_CLEAR);
    }
    if (covering && !this.#covering) {
      const tab = [...this.#tabs.values()].find((t) => t.id === placement.tabId);
      if (tab) {
        this.#covering = { tabId: placement.tabId };
        this.#cover(tab, placement, probe, zoomFactor, this.#covering);
      }
    }
  }

  // #drop forgets one tab and detaches its view: out of the window that
  // holds it — the stash or the host — its debugger released, its
  // contents closed. Idempotent — the
  // map entry is the guard, so the destroyed/render-process-gone paths
  // and close() can share it.
  #drop(tab) {
    if (!this.#tabs.delete(tab.id)) return;
    // A popup that closes itself gives way to its opener at once.
    if (tab.openerId && this.#shown === tab.id && !this.#stopped) this.#dispatchTabsChanged();
    if (this.#shown === tab.id) this.#shown = null;
    if (this.#covering?.tabId === tab.id) this.#covering = null;
    fetchContinueAll(tab);
    settleAuthPrompt(tab);
    const waiter = tab.fetch?.waiter;
    if (waiter) {
      tab.fetch.waiter = null;
      clearTimeout(waiter.timer);
      waiter.resolve({ request: null });
    }
    // The view lives in the stash or the host — whichever holds it.
    const holder = tab.stashed ? this.#stashWindow : this.#host;
    if (holder && !holder.isDestroyed()) {
      try {
        holder.contentView.removeChildView(tab.view);
      } catch {
        // The view is already detached.
      }
    }
    const contents = tab.contents;
    if (!contents.isDestroyed()) {
      try {
        if (contents.debugger.isAttached()) contents.debugger.detach();
      } catch {
        // The debugger is already detached.
      }
      contents.close({ waitForBeforeUnload: false });
    }
  }

  #tab(roomId, tabId) {
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    const tab = this.#tabs.get(tabId);
    if (!tab || tab.roomId !== roomId || tab.contents.isDestroyed()) {
      throw new BrowserToolError('tab_not_found: No native browser tab with that ID in this room');
    }
    return tab;
  }

  // #operation serializes calls on one tab. Live calls — the reads and
  // load controls that must work while a page loads (state, show,
  // close, reload, stop) — skip every gate: they run immediately, even
  // while a navigate holds the tab busy, and they never mark it busy so
  // they cannot release another operation's mark. Every other call
  // reports tab_busy for a busy or loading tab.
  async #operation(tab, run, { live = false } = {}) {
    const gate = operationGate(tab, live);
    if (gate.blocked) {
      throw new BrowserToolError('tab_busy: Wait for the native tab to finish');
    }
    if (!gate.mark) return run();
    tab.busy = true;
    try {
      return await run();
    } finally {
      tab.busy = false;
    }
  }

  shutdown() {
    this.#stopped = true;
    for (const tab of [...this.#tabs.values()]) this.#drop(tab);
    this.#shown = null;
    this.#covering = null;
    this.#destroyStash();
  }
}

module.exports = {
  AUTH_PROMPT_TIMEOUT_MS, FETCH_QUEUE_CAP, MAX_PROFILES, NAV_RING_CAP, NativeBrowser, ProfileSessions,
  fetchAnswerPlan, fetchContinueAll, fetchPause, fetchTakeAnswer, fetchWait, iconListener, identityCommands, inputGate,
  listGate, navEvent, navListeners, operationGate, placeNativeView, profileApplyPlan, ringDrain, ringPush,
  settleAuthPrompt, trustMatch, trustRead, trustWrite, unpackedExtension, urlHost, urlOrigin, validProfileName, pageOrigin, PROBE,
  stillPaint, STILL_CLEAR,
};
