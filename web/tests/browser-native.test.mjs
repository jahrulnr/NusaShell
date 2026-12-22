// The desktop-native browser in the panel: the status's `native` flag
// swaps the live view for the shell's slot — or a pointer to the desktop
// app — and drops every control the native tabs cannot take. The address
// bar navigates through the status POST instead of the live socket.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

// The DOM harness has no sessionStorage; the identity notice's dismissal is
// session-scoped, so the test gets a Map-backed one it can clear per test.
const sessionStore = new Map();
globalThis.sessionStorage = {
  getItem: (k) => (sessionStore.has(k) ? sessionStore.get(k) : null),
  setItem: (k, v) => { sessionStore.set(k, String(v)); },
  removeItem: (k) => { sessionStore.delete(k); },
  clear: () => sessionStore.clear(),
};

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BrowserPanel, useBrowser } = await import('../components/browser.js');
const { inDesktopShell } = await import('../lib/desktopshell.js');
const { room } = await import('../lib/chat.js');

const DESKTOP_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36 NusaShellDesktop/0.5.0';
const WEB_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36';

// navigator is a getter-only global in Node; the shell check reads its
// userAgent, so tests swap the whole object and restore the descriptor.
const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
const setUA = (ua) => Object.defineProperty(globalThis, 'navigator', { value: { userAgent: ua }, configurable: true });

afterEach(() => { if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc); });

const TABS = [
  { id: 't1', url: 'https://a.test/', title: 'Alpha', active: true },
  { id: 't2', url: 'https://b.test/', title: 'Beta', active: false },
];

function browser(extra = {}) {
  return {
    id: 'c1', open: true, panel: true, page: { url: 'https://a.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
    ...extra,
  };
}

// until waits for what the panel does next instead of guessing how long it
// takes: a fixed pause loses the race when the whole suite loads the machine.
async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const labelled = (host, label) => [...host.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);
const textButton = (host, text) => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const slot = (host) => host.querySelector('[data-native-browser-slot]');
// The shim's selector engine has no "#id" and no spaces inside attribute
// values, so labelled controls are found by walking attributes instead.
const addressInput = (host) => [...host.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Address');
const typeOverlay = (host) => [...host.querySelectorAll('textarea')].find((el) => el.getAttribute('aria-label') === 'Type into the page');
const selectLabelled = (host, label) => [...host.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === label);

// mountNative renders the panel with a desktop-lease status: no socket is
// expected, so the wait is a settle, not a connection.
async function mountNative(extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const opened = sockets.length;
  render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${browser({ native: true, tabs: TABS, ...extra })} />`, host);
  await sleep(30);
  return { host, opened, done: () => { render(null, host); host.remove(); } };
}

// mountLive renders the chromedp panel and answers its socket with a state
// frame, the same drive the live-view tests use.
async function mountLive(tabs) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const opened = sockets.length;
  render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${browser()} />`, host);
  await until('the live socket', () => sockets.length > opened);
  const sock = sockets.at(-1);
  sock.open();
  sock.serve({ type: 'hello', viewer: 'v1' });
  sock.serve({
    type: 'state',
    page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
    device: { preset: 'desktop', width: 1280, height: 800 },
    lease: { controller: null, agentLock: false },
    profile: 'default',
    tabs,
  });
  await until('the toolbar', () => labelled(host, 'Reload') && selectLabelled(host, 'Device'));
  return { host, sock, done: () => { render(null, host); host.remove(); } };
}

beforeEach(() => {
  calls.length = 0;
  state.sidebarOpen = false;
  state.toasts = [];
  sessionStore.clear();
  setUA(WEB_UA);
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
    'POST /api/conversations/': { open: true, native: true, page: { url: 'https://a.test/' } },
  });
});

test('inDesktopShell reads only the NusaShellDesktop/ user-agent token', () => {
  setUA(DESKTOP_UA);
  assert.equal(inDesktopShell(), true);
  setUA(WEB_UA);
  assert.equal(inDesktopShell(), false);
  setUA('NusaShellDesktop');
  assert.equal(inDesktopShell(), false, 'the token needs its version slash');
  setUA('');
  assert.equal(inDesktopShell(), false);
});

test('a native status reaches the panel state with its tabs', async () => {
  let seen;
  function Probe({ r }) { seen = useBrowser(r, null, () => {}); return null; }
  mockApi({
    'GET /api/conversations/c_probe/browser': {
      open: true, native: true, profile: 'work',
      page: { url: 'https://a.test/', width: 1280, height: 800 },
      tabs: TABS,
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} r=${room('c_probe')} />`, host);
  await until('the status', () => seen?.native === true);
  assert.equal(seen.open, true);
  assert.equal(seen.profile, 'work', 'the status profile did not reach the panel state');
  assert.deepEqual(seen.tabs, TABS);
  render(null, host);
  host.remove();
});

test('inside the desktop shell the active tab gets the slot with both data attributes', async () => {
  setUA(DESKTOP_UA);
  const { host, opened, done } = await mountNative();
  try {
    const el = slot(host);
    assert.ok(el, 'no slot rendered');
    assert.equal(el.getAttribute('data-conversation-id'), 'c1');
    assert.equal(el.getAttribute('data-tab-id'), 't1', 'the active tab is t1');
    // The slot is the view's own flex cell — the pre-#346 markup: the
    // element carrying the data attributes fills the row, and no
    // absolute overlay sibling covers it for annotate.
    for (const cls of ['flex-1', 'min-h-0', 'min-w-0', 'ml-2']) assert.ok(el.className.split(/\s+/).includes(cls), 'missing ' + cls);
    for (const cls of ['absolute', 'inset-0', 'relative']) assert.ok(!el.className.split(/\s+/).includes(cls), 'the slot kept ' + cls);
    assert.equal(host.querySelectorAll('[data-native-browser-slot]').length, 1, 'exactly one slot');
    assert.equal([...host.querySelectorAll('div')].filter((d) => d.classList.contains('absolute') && d.classList.contains('inset-0')).length, 0, 'an absolute overlay rendered beside the slot');
    assert.equal(sockets.length, opened, 'the live socket opened under native');
    assert.equal(host.textContent.includes('Connecting'), false, 'a connecting state showed');
    assert.equal(host.querySelector('img'), null, 'a live frame rendered');
    assert.equal(typeOverlay(host), undefined, 'the input overlay rendered');
  } finally { done(); }
});

test('no active tab means no slot', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ tabs: [{ id: 't1', url: 'https://a.test/', title: 'Alpha', active: false }] });
  try {
    assert.equal(slot(host), null);
    assert.equal(host.textContent.includes('This browser runs in NusaShell Desktop.'), false);
  } finally { done(); }
});

test('outside the desktop shell the panel points at NusaShell Desktop instead of a slot', async () => {
  const { host, opened, done } = await mountNative(); // beforeEach UA has no token
  try {
    assert.equal(slot(host), null, 'a slot rendered outside the desktop shell');
    assert.ok(host.textContent.includes('This browser runs in NusaShell Desktop.'));
    assert.equal(sockets.length, opened, 'the live socket opened under native');
  } finally { done(); }
});

test('a single native tab hides the strip; several show it enabled', async () => {
  setUA(DESKTOP_UA);
  const one = await mountNative({ tabs: [TABS[0]] });
  try {
    assert.equal(one.host.querySelector('[role="tablist"]'), null, 'the strip showed for one tab');
    assert.equal(one.host.querySelector('[id="browser-tab-t1"]'), null);
  } finally { one.done(); }
  const many = await mountNative();
  try {
    const strip = many.host.querySelector('[role="tablist"]');
    assert.ok(strip, 'the strip hid for two tabs');
    assert.ok(many.host.querySelector('[id="browser-tab-t1"]'));
    assert.ok(many.host.querySelector('[id="browser-tab-t2"]'));
    assert.ok(!many.host.querySelector('[id="browser-tab-t1"]').disabled, 'a native tab cannot be selected');
    assert.ok(!labelled(many.host, 'New tab')?.disabled);
  } finally { many.done(); }
});

test('native shows the P1 controls and hides the rest from the DOM', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ device: { preset: 'desktop', width: 1280, height: 800 } });
  try {
    // The shown set: history, reload/stop, the device picker, address bar,
    // tabs, Console, the recording bar, End session — the Desktop slot aside.
    for (const label of ['Back', 'Forward', 'Reload', 'Console']) assert.ok(labelled(host, label), label + ' missing');
    assert.ok(selectLabelled(host, 'Device'), 'the device picker missing');
    const address = addressInput(host);
    assert.ok(address, 'the address bar is gone');
    assert.ok(!address.readOnly, 'the address bar stayed read-only');
    assert.ok(textButton(host, 'End session'), 'End session is gone');
    assert.ok(textButton(host, 'Record'), 'the recording bar is gone');
    assert.ok(host.querySelector('[role="tablist"]'), 'the tab strip is gone with two tabs');
    // The hidden set is absent, not disabled.
    for (const label of ['Annotate']) assert.ok(!labelled(host, label) && !textButton(host, label), label + ' still rendered');
    assert.equal(selectLabelled(host, 'Browser profile'), undefined, 'the profile picker rendered');
    assert.equal(selectLabelled(host, 'Fill a saved login'), undefined, 'the login-fill picker rendered');
    for (const text of ['Take over', 'Release', 'Whole page', 'Not now', 'Save']) {
      assert.ok(!textButton(host, text), text + ' still rendered');
    }
    assert.equal(host.querySelector('.browser-console'), null, 'the console panel rendered');
    assert.equal(host.querySelector('img'), null, 'a live frame rendered');
    assert.equal(typeOverlay(host), undefined, 'the input overlay rendered');
    assert.equal(host.querySelector('textarea[aria-label="Run JavaScript in the page"]'), null, 'the console prompt rendered');
  } finally { done(); }
});

test('native Back and Forward POST the history deltas', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative();
  try {
    labelled(host, 'Back').dispatchEvent(new Ev('click'));
    await until('the back POST', () => calls.some((c) => c.url === '/api/conversations/c1/browser/history'));
    let post = calls.find((c) => c.url === '/api/conversations/c1/browser/history');
    assert.equal(post.method, 'POST');
    assert.deepEqual(post.body, { delta: -1 });
    labelled(host, 'Forward').dispatchEvent(new Ev('click'));
    await until('the forward POST', () => calls.filter((c) => c.url === '/api/conversations/c1/browser/history').length === 2);
    post = calls.filter((c) => c.url === '/api/conversations/c1/browser/history')[1];
    assert.deepEqual(post.body, { delta: 1 });
  } finally { done(); }
});

test('native Reload becomes Stop while the page loads', async () => {
  setUA(DESKTOP_UA);
  const idle = await mountNative({ page: { url: 'https://a.test/', loading: false } });
  try {
    labelled(idle.host, 'Reload').dispatchEvent(new Ev('click'));
    await until('the reload POST', () => calls.some((c) => c.url === '/api/conversations/c1/browser/reload'));
    assert.equal(labelled(idle.host, 'Reload') !== undefined, true);
    assert.equal(labelled(idle.host, 'Stop loading'), undefined);
  } finally { idle.done(); }
  const loading = await mountNative({ page: { url: 'https://a.test/', loading: true } });
  try {
    const stop = labelled(loading.host, 'Stop loading');
    assert.ok(stop, 'Stop loading missing while page.loading');
    assert.equal(labelled(loading.host, 'Reload'), undefined, 'Reload still offered while loading');
    stop.dispatchEvent(new Ev('click'));
    await until('the stop POST', () => calls.some((c) => c.url === '/api/conversations/c1/browser/stop'));
  } finally { loading.done(); }
});

test('native device select PUTs the preset and disables while in flight', async () => {
  setUA(DESKTOP_UA);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
    'POST /api/conversations/': { open: true, native: true, page: { url: 'https://a.test/' } },
    'PUT /api/conversations/c1/browser/device': () => gate.then(() => ({ open: true, native: true })),
  });
  const { host, done } = await mountNative({ device: { preset: 'responsive', width: 1280, height: 800 } });
  try {
    const sel = selectLabelled(host, 'Device');
    assert.ok(sel, 'the device picker missing');
    // slim-select picks through its events seam, as the other tests do.
    sel._slim.events.beforeChange([{ value: 'mobile' }]);
    await until('the device PUT', () => calls.some((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/device'));
    const put = calls.find((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/device');
    assert.deepEqual(put.body, { preset: 'mobile' });
    // slim-select owns the disabled state; the bare <select> never gets it.
    await until('the picker to disable', () => selectLabelled(host, 'Device')?._slim?.disabled === true);
    release();
    await until('the picker to re-enable', () => selectLabelled(host, 'Device')?._slim?.disabled === false);
  } finally { done(); }
});

test('a refused native action toasts the server problem and keeps state', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    // The specific route must precede the generic POST prefix.
    'POST /api/conversations/c1/browser/history': [502, { code: 'upstream_error', detail: 'the desktop browser preview could not complete the operation' }],
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
  });
  const { host, done } = await mountNative();
  try {
    labelled(host, 'Back').dispatchEvent(new Ev('click'));
    await until('the refusal toast', () => state.toasts.some((t) => /could not complete/.test(t.text || t.message || '')));
    assert.ok(addressInput(host), 'the pane lost its state after the refusal');
  } finally { done(); }
});

test('the native status poll runs once a second, one in flight, and stops on unmount', async () => {
  setUA(DESKTOP_UA);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  let statusCalls = 0;
  mockApi({
    'GET /api/conversations/c_poll/browser': () => { statusCalls++; return gate; },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  function Probe({ r }) { useBrowser(r, 'browser', () => {}); return null; }
  render(html`<${Probe} r=${room('c_poll')} />`, host);
  await until('the first poll', () => statusCalls === 1);
  await sleep(2200); // interval ticks at 1s and 2s, both skipped while the read hangs
  assert.equal(statusCalls, 1, 'a second poll stacked on the hung one');
  release({ open: true, native: true, page: { url: 'https://a.test/' } });
  await until('the next poll', () => statusCalls === 2);
  render(null, host);
  host.remove();
  const at = statusCalls;
  await sleep(1300);
  assert.equal(statusCalls, at, 'the poll kept running after unmount');
});

test('the native address bar navigates through the status POST, not a socket', async () => {
  setUA(DESKTOP_UA);
  const { host, opened, done } = await mountNative();
  try {
    const address = addressInput(host);
    address.value = 'https://new.test/path';
    address.dispatchEvent(new Ev('input'));
    await sleep(20); // let the controlled input's state reach the form
    const form = address.closest('form');
    form.dispatchEvent(new Ev('submit'));
    await until('the navigate POST', () => calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser'));
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser');
    assert.deepEqual(post.body, { url: 'https://new.test/path' });
    assert.equal(sockets.length, opened, 'a socket carried the navigation');
  } finally { done(); }
});

test('the chromedp panel keeps its socket, controls, and socket navigate', async () => {
  const { host, sock, done } = await mountLive(TABS);
  try {
    assert.equal(slot(host), null);
    for (const label of ['Console', 'Back', 'Forward', 'Reload']) assert.ok(labelled(host, label), label + ' missing');
    assert.ok(selectLabelled(host, 'Device'), 'the device picker missing');
    assert.ok(selectLabelled(host, 'Browser profile'), 'the profile picker missing');
    assert.ok(textButton(host, 'Annotate'), 'Annotate missing');
    assert.ok(textButton(host, 'Take over') || textButton(host, 'Release'), 'the drive control missing');
    assert.ok(textButton(host, 'End session'));
    assert.ok(host.querySelector('[role="tablist"]'), 'the tab strip missing');
    assert.ok(typeOverlay(host), 'the input overlay missing');
    // The chromedp strip shows even for the synthesized single tab.
    const single = await mountLive();
    try { assert.ok(single.host.querySelector('[role="tablist"]'), 'the single-tab strip hid'); } finally { single.done(); }

    const address = addressInput(host);
    address.value = 'https://else.test/';
    address.dispatchEvent(new Ev('input'));
    await sleep(20);
    address.closest('form').dispatchEvent(new Ev('submit'));
    await until('the navigate frame', () => sock.sent.at(-1)?.type === 'navigate');
    assert.deepEqual(sock.sent.at(-1), { type: 'navigate', url: 'https://else.test/' });
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser').length, 0,
      'the chromedp path POSTed instead of using the socket');
  } finally { done(); }
});

// ---------- P3a2: native annotate controls ----------

const PICK = {
  pickId: 'p1', marker: 1,
  descriptor: { kind: 'element', tagName: 'button', name: 'Mark', selector: 'button#mark',
    rect: { x: 120, y: 80, width: 20, height: 20 } },
  upload: 'up1',
};

// mountAnn renders the panel with a given annotation status; show()
// re-renders with a new one, the way the 1s status poll delivers it.
async function mountAnn(annotation, extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const r = room('c1');
  const show = (ann) => render(html`<${BrowserPanel} room=${r} browser=${browser({ native: true, tabs: TABS, annotation: ann, ...extra })} />`, host);
  show(annotation);
  await sleep(30);
  return { host, r, show, done: () => { render(null, host); host.remove(); } };
}

const annotateCalls = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser/annotate');
const modeCalls = () => calls.filter((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/annotate/mode');
const clearCalls = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser/annotate/clear');

test('native annotate toggle arms and disarms through the mode route, pressed from status', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'PUT /api/conversations/c1/browser/annotate/mode': () => gate.then(() => ({ open: true, native: true, annotation: { armed: true } })),
    'POST /api/conversations/c1/browser/annotate/clear': null,
  });
  const { host, done } = await mountAnn({ armed: false }, { applyStatus: (res) => applied.push(res) });
  try {
    const toggle = textButton(host, 'Annotate');
    assert.ok(toggle, 'the Annotate toggle missing under a native lease');
    assert.equal(toggle.getAttribute('aria-pressed'), 'false');
    assert.equal(textButton(host, 'Whole page'), undefined, 'Whole page showed while disarmed');
    toggle.dispatchEvent(new Ev('click'));
    await until('the mode PUT', () => modeCalls().length === 1);
    assert.deepEqual(modeCalls()[0].body, { armed: true });
    await until('the toggle to disable', () => textButton(host, 'Annotate')?.getAttribute('disabled') != null);
    release();
    await until('the answered status applied', () => applied.length === 1);
    assert.equal(applied[0].annotation.armed, true, 'the route answer was not rendered');
    assert.equal(clearCalls().length, 0, 'disarm clear fired on arm');
  } finally { done(); }

  // Disarm: PUT armed:false plus the badge clear the chromedp toggle sends.
  const off = await mountAnn({ armed: true });
  try {
    const toggle = textButton(off.host, 'Annotate');
    assert.equal(toggle.getAttribute('aria-pressed'), 'true');
    assert.ok(textButton(off.host, 'Whole page'), 'Whole page missing while armed');
    toggle.dispatchEvent(new Ev('click'));
    await until('the disarm PUT', () => modeCalls().length === 2);
    assert.deepEqual(modeCalls()[1].body, { armed: false });
    await until('the clear POST', () => clearCalls().length === 1);
  } finally { off.done(); }
});

test('native status annotation field absent hides the annotate controls', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountAnn(undefined);
  try {
    assert.equal(textButton(host, 'Annotate'), undefined, 'Annotate rendered without the annotation field');
    assert.equal(textButton(host, 'Whole page'), undefined);
  } finally { done(); }
});

test('a native pick posts the element annotate once per seq and renders no comment UI', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { x: 125, y: 90, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the annotate POST', () => annotateCalls().length === 1);
    assert.deepEqual(annotateCalls()[0].body, { kind: 'element', x: 125, y: 90, marker: 1 });
    await sleep(60);
    // The page draws the card; the web draws nothing — no dialog, no
    // overlay, and the slot stays the plain flex cell.
    assert.equal(host.querySelector('[role="dialog"]'), null, 'a comment dialog rendered for a native pick');
    assert.equal(r.files.length, 0, 'a mark landed without a result');
    assert.ok(slot(host), 'the native slot vanished while a pick was pending');
    assert.equal([...host.querySelectorAll('div')].filter((d) => d.classList.contains('absolute') && d.classList.contains('inset-0')).length, 0, 'an overlay covered the slot');
    // The pending pick keeps the page controls disabled until the
    // card's answer lands.
    assert.ok(textButton(host, 'Whole page')?.getAttribute('disabled') != null, 'Whole page stayed enabled while pending');
    // The same pick on the next status read posts nothing more.
    show({ armed: true, pick: { x: 125, y: 90, seq: 1 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the same pick posted twice');
  } finally { done(); }
});

test('a native result add commits the described pick with the card comment', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { x: 125, y: 90, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { x: 125, y: 90, seq: 1 }, result: { seq: 1, action: 'add', comment: '  click this  ', screenshot: true } });
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'click this', 'the card comment was not trimmed');
    assert.equal(r.files[0].screenshot, true, 'the screenshot flag did not carry');
    assert.equal(r.files[0].marker, 1);
    assert.equal(r.files[0].pickId, 'p1');
    await until('the page record cleared', () => clearCalls().length === 1);
    // The pending state is gone: the controls are free and the same
    // result on a later read is handled once.
    await until('Whole page re-enabled', () => textButton(host, 'Whole page')?.getAttribute('disabled') == null);
    show({ armed: true, pick: { x: 125, y: 90, seq: 1 }, result: { seq: 1, action: 'add', comment: 'again', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 1, 'the same result committed twice');
    assert.equal(clearCalls().length, 1, 'the same result cleared twice');
    // A second pick describes and waits for its own card — its badge
    // number climbs because the first mark sits in the draft.
    show({ armed: true, pick: { x: 130, y: 95, seq: 2 } });
    await until('the second annotate POST', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 130, y: 95, marker: 2 });
  } finally { done(); }
});

test('a native result cancel clears the page record without a mark', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { x: 10, y: 20, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 }, result: { seq: 1, action: 'cancel', comment: '', screenshot: false } });
    await until('the page record cleared', () => clearCalls().length === 1);
    await sleep(30);
    assert.equal(r.files.length, 0, 'a cancel added a mark');
    assert.equal(host.querySelector('[role="dialog"]'), null);
  } finally { done(); }
});

test('a result that lands before the describe waits and commits once', async () => {
  setUA(DESKTOP_UA);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({ 'POST /api/conversations/c1/browser/annotate': () => gate.then(() => PICK) });
  const { r, show, done } = await mountAnn({ armed: true });
  try {
    r.files.length = 0;
    show({ armed: true, pick: { x: 5, y: 6, seq: 1 } });
    await until('the annotate POST', () => annotateCalls().length === 1);
    // The owner answered the card while the describe is still in flight.
    show({ armed: true, pick: { x: 5, y: 6, seq: 1 }, result: { seq: 1, action: 'add', comment: 'early', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 0, 'the early result committed before the describe');
    release();
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'early');
    assert.equal(r.files[0].screenshot, false);
    await until('the page record cleared', () => clearCalls().length === 1);
    // The same result stays handled.
    show({ armed: true, pick: { x: 5, y: 6, seq: 1 }, result: { seq: 1, action: 'add', comment: 'early', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 1);
    assert.equal(clearCalls().length, 1);
  } finally { done(); }
});

test('a refused describe drops a waiting result: toast, clear, no mark, no retry', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/annotate': [409, { code: 'conflict', detail: 'another mark is still being made' }],
  });
  const { r, show, done } = await mountAnn({ armed: true });
  try {
    r.files.length = 0;
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 } });
    await until('the annotate POST', () => annotateCalls().length === 1);
    // The owner answered the card while the describe was refused.
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 }, result: { seq: 1, action: 'add', comment: 'lost', screenshot: true } });
    await until('the refusal toast', () => state.toasts.some((t) => /another mark is still being made/.test(t.text || t.message || '')));
    await until('the page record cleared', () => clearCalls().length === 1);
    await sleep(60);
    assert.equal(r.files.length, 0, 'a refused describe committed a mark');
    // The seq is handled: the same result never clears again, and the
    // refused pick never re-posts.
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 }, result: { seq: 1, action: 'add', comment: 'lost', screenshot: true } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the refused pick re-posted');
    assert.equal(clearCalls().length, 1, 'the handled result cleared again');
    assert.equal(r.files.length, 0);
  } finally { done(); }
});

test('a native region pick posts the chromedp region body once per seq', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': { ...PICK, descriptor: { kind: 'region', rect: { x: 100, y: 200, width: 200, height: 120 } } } });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { kind: 'region', x: 100, y: 200, width: 200, height: 120, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the region annotate POST', () => annotateCalls().length === 1);
    assert.deepEqual(annotateCalls()[0].body, { kind: 'region', x: 100, y: 200, width: 200, height: 120, marker: 1 });
    await sleep(60);
    assert.equal(host.querySelector('[role="dialog"]'), null, 'a region pick opened a comment dialog');
    // Settle the pending pick, then a region pick missing its size
    // posts nothing.
    show({ armed: true, pick: { kind: 'region', x: 100, y: 200, width: 200, height: 120, seq: 1 }, result: { seq: 1, action: 'cancel', comment: '', screenshot: false } });
    await until('the page record cleared', () => clearCalls().length === 1);
    show({ armed: true, pick: { kind: 'region', x: 1, y: 2, seq: 2 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'a sizeless region pick posted');
  } finally { done(); }
});

test('a refused native pick toasts the server text and retries only after re-arm', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/annotate': [409, { code: 'conflict', detail: 'another mark is still being made' }],
  });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { x: 10, y: 20, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the refusal toast', () => state.toasts.some((t) => /another mark is still being made/.test(t.text || t.message || '')));
    assert.equal(host.querySelector('[role="dialog"]'), null, 'a refused pick opened the comment');
    assert.equal(annotateCalls().length, 1);
    // Not consumed, but not re-posted either: the same pick on later
    // status reads stays silent until the picker epoch restarts.
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the refused pick re-posted without a re-arm');
    // Re-arm: disarm, re-arm, the picker's seq restarts at 1 — the same
    // coordinates post again, which is the retry the rule allows.
    show({ armed: false });
    show({ armed: true });
    show({ armed: true, pick: { x: 10, y: 20, seq: 1 } });
    await until('the retry POST', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 10, y: 20, marker: 1 });
  } finally { done(); }
});

test('native annotate shows no region drag, hover chip, or comment dialog', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, show, done } = await mountAnn({ armed: true });
  try {
    assert.equal(host.querySelector('img'), null, 'a live frame rendered');
    assert.equal(host.querySelector('[role="dialog"]'), null);
    const bar = host.textContent;
    assert.equal(textButton(host, 'Annotate')?.getAttribute('title'), 'Click an element in the page to annotate it', 'the armed hint missing from the tooltip');
    assert.ok(!bar.includes('Click an element in the page to annotate it'), 'the armed hint is still visible text');
    assert.ok(!bar.includes('Annotate marks the page for your next message'), 'the disarmed hint is still visible text');
    assert.ok(!bar.includes('drag a region'), 'the chromedp drag hint leaked into native');
    assert.ok(!bar.includes('Esc to stop'), 'the chromedp Esc hint leaked into native');
    // No pointer path reaches the page and no comment UI renders: the
    // pick arrives through the status field and the page draws the card.
    show({ armed: true, pick: { x: 5, y: 6, seq: 1 } });
    await until('the pick POST', () => annotateCalls().length === 1);
    await sleep(60);
    assert.equal(host.querySelectorAll('[role="dialog"]').length, 0, 'a comment dialog rendered for a native pick');
  } finally { done(); }
});

test('native Whole page describes and commits at once with no comment UI', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': { ...PICK, descriptor: { kind: 'page', pageUrl: 'https://a.test/', title: 'Alpha' } } });
  const { host, r, done } = await mountAnn({ armed: true });
  try {
    r.files.length = 0;
    const page = textButton(host, 'Whole page');
    assert.ok(page, 'Whole page missing while armed');
    page.dispatchEvent(new Ev('click'));
    await until('the page annotate POST', () => annotateCalls().length === 1);
    assert.deepEqual(annotateCalls()[0].body, { kind: 'page', marker: 1 });
    // No card answers a page pick, so the mark commits immediately:
    // empty comment, screenshot on, page record cleared.
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, '');
    assert.equal(r.files[0].screenshot, true);
    assert.equal(r.files[0].kind, 'page');
    await until('the page record cleared', () => clearCalls().length === 1);
    assert.equal(host.querySelector('[role="dialog"]'), null, 'Whole page opened a comment dialog');
    await until('Whole page re-enabled', () => textButton(host, 'Whole page')?.getAttribute('disabled') == null);
  } finally { done(); }
});

test('only one native annotate POST is in flight; a second pick queues behind it', async () => {
  setUA(DESKTOP_UA);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({ 'POST /api/conversations/c1/browser/annotate': () => gate.then(() => PICK) });
  const { r, show, done } = await mountAnn({ armed: true, pick: { x: 1, y: 1, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the first annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { x: 2, y: 2, seq: 2 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'a second POST stacked on the hung one');
    release();
    // The first describe lands into pending; its card's cancel settles
    // it, and only then does the queued pick post.
    await sleep(60);
    show({ armed: true, pick: { x: 2, y: 2, seq: 2 }, result: { seq: 1, action: 'cancel', comment: '', screenshot: false } });
    await until('the queued pick to post', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 2, y: 2, marker: 1 });
  } finally { done(); }
});

test('native annotate controls share the recording row; the hint is a tooltip', async () => {
  setUA(DESKTOP_UA);
  const { host, show, done } = await mountAnn({ armed: false });
  try {
    const annotate = textButton(host, 'Annotate');
    const record = textButton(host, 'Record');
    assert.ok(annotate, 'Annotate missing under a native lease');
    assert.ok(record, 'Record missing');
    assert.equal(annotate.parentElement, record.parentElement, 'Annotate and Record are not in the same row');
    for (const text of ['Annotate marks the page for your next message', 'Click an element in the page to annotate it.']) {
      assert.ok(!host.textContent.includes(text), text + ' still renders as visible text');
    }
    assert.equal(annotate.getAttribute('title'), 'Annotate marks the page for your next message');
    show({ armed: true });
    await until('the armed title', () => textButton(host, 'Annotate')?.getAttribute('title') === 'Click an element in the page to annotate it');
    const whole = textButton(host, 'Whole page');
    assert.ok(whole, 'Whole page missing while armed');
    assert.equal(whole.parentElement, textButton(host, 'Record').parentElement, 'Whole page left the recording row');
  } finally { done(); }
});

// ---------- P3b3: native recording bar + console ----------

// mountRec renders the panel with a given status recording, the way the
// 1s status poll delivers it; show() re-renders with a new one.
async function mountRec(recording, extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const show = (rec) => render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${browser({ native: true, tabs: TABS, recording: rec, ...extra })} />`, host);
  show(recording);
  await sleep(30);
  return { host, show, done: () => { render(null, host); host.remove(); } };
}

const recPost = (verb) => calls.filter((c) => c.method === 'POST' && c.url === `/api/conversations/c1/recording/${verb}`);

test('native RecordingBar shows Record, Pause+Stop, Resume+Stop by the status field', async () => {
  setUA(DESKTOP_UA);
  const idle = await mountRec(null);
  try {
    assert.ok(textButton(idle.host, 'Record'), 'Record missing while not recording');
    assert.equal(textButton(idle.host, 'Pause'), undefined);
    assert.equal(textButton(idle.host, 'Resume'), undefined);
    assert.equal(textButton(idle.host, 'Stop'), undefined);
  } finally { idle.done(); }
  const rec = await mountRec({ id: 'rec1', status: 'recording' });
  try {
    assert.equal(textButton(rec.host, 'Record'), undefined, 'Record still offered while recording');
    assert.ok(textButton(rec.host, 'Pause'), 'Pause missing while recording');
    assert.ok(textButton(rec.host, 'Stop'), 'Stop missing while recording');
    assert.equal(textButton(rec.host, 'Resume'), undefined);
    assert.ok(rec.host.textContent.includes('Recording this tab'));
  } finally { rec.done(); }
  const paused = await mountRec({ id: 'rec1', status: 'paused' });
  try {
    assert.ok(textButton(paused.host, 'Resume'), 'Resume missing while paused');
    assert.ok(textButton(paused.host, 'Stop'), 'Stop missing while paused');
    assert.equal(textButton(paused.host, 'Pause'), undefined);
    assert.equal(textButton(paused.host, 'Record'), undefined);
    assert.ok(paused.host.textContent.includes('Recording paused'));
  } finally { paused.done(); }
});

test('native recording controls POST their verb and apply the answered status', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'POST /api/conversations/c1/recording/start': { open: true, native: true, recording: { id: 'rec1', status: 'recording' } },
    'POST /api/conversations/c1/recording/pause': { open: true, native: true, recording: { id: 'rec1', status: 'paused' } },
    'POST /api/conversations/c1/recording/resume': { open: true, native: true, recording: { id: 'rec1', status: 'recording' } },
    'POST /api/conversations/c1/recording/stop': { open: true, native: true },
  });
  const { host, show, done } = await mountRec(null, { applyStatus: (res) => applied.push(res) });
  try {
    textButton(host, 'Record').dispatchEvent(new Ev('click'));
    await until('the start POST', () => recPost('start').length === 1);
    assert.equal(recPost('start')[0].body, undefined, 'start carried a body');
    await until('the start status applied', () => applied.length === 1);
    assert.equal(applied[0].recording.status, 'recording');

    show({ id: 'rec1', status: 'recording' });
    await until('the pause button', () => textButton(host, 'Pause'));
    textButton(host, 'Pause').dispatchEvent(new Ev('click'));
    await until('the pause POST', () => recPost('pause').length === 1);
    await until('the pause status applied', () => applied.length === 2);
    assert.equal(applied[1].recording.status, 'paused');

    show({ id: 'rec1', status: 'paused' });
    await until('the resume button', () => textButton(host, 'Resume'));
    textButton(host, 'Resume').dispatchEvent(new Ev('click'));
    await until('the resume POST', () => recPost('resume').length === 1);
    await until('the resume status applied', () => applied.length === 3);
    assert.equal(applied[2].recording.status, 'recording');

    show({ id: 'rec1', status: 'recording' });
    await until('the stop button', () => textButton(host, 'Stop'));
    textButton(host, 'Stop').dispatchEvent(new Ev('click'));
    await until('the stop POST', () => recPost('stop').length === 1);
    await until('the stop status applied', () => applied.length === 4);
    assert.equal(applied[3].recording, undefined, 'the stop answer still carried a recording');
  } finally { done(); }
});

test('a refused native recording call toasts the server text and keeps state', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'POST /api/conversations/c1/recording/start': [409, { code: 'conflict', detail: 'a recording is already running in this thread' }],
  });
  const { host, done } = await mountRec(null, { applyStatus: (res) => applied.push(res) });
  try {
    textButton(host, 'Record').dispatchEvent(new Ev('click'));
    await until('the refusal toast', () => state.toasts.some((t) => /already running/.test(t.text || t.message || '')));
    assert.equal(applied.length, 0, 'a refused call applied a status');
    assert.ok(textButton(host, 'Record'), 'the bar lost its state after the refusal');
    assert.equal(textButton(host, 'Pause'), undefined);
  } finally { done(); }
});

test('only one native recording call is in flight; the controls disable', async () => {
  setUA(DESKTOP_UA);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'POST /api/conversations/c1/recording/start': () => gate.then(() => ({ open: true, native: true, recording: { id: 'rec1', status: 'recording' } })),
  });
  const { host, done } = await mountRec(null);
  try {
    const rec = textButton(host, 'Record');
    rec.dispatchEvent(new Ev('click'));
    await until('the start POST', () => recPost('start').length === 1);
    await until('Record to disable', () => textButton(host, 'Record')?.getAttribute('disabled') != null);
    textButton(host, 'Record').dispatchEvent(new Ev('click'));
    await sleep(40);
    assert.equal(recPost('start').length, 1, 'a second start stacked on the hung one');
    release();
    await until('Record to re-enable', () => textButton(host, 'Record')?.getAttribute('disabled') == null);
  } finally { done(); }
});

test('native Console button opens the panel with the page console entries', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'GET /api/conversations/c1/browser/console': { data: [{ level: 'log', text: 'native-hello', ts: 1 }] },
  });
  const { host, done } = await mountNative();
  try {
    const btn = labelled(host, 'Console');
    assert.ok(btn, 'the Console button missing under a native lease');
    assert.equal(host.querySelector('.browser-console'), null, 'the panel opened unasked');
    btn.dispatchEvent(new Ev('click'));
    await until('the console panel', () => host.querySelector('.browser-console'));
    await until('the console entry', () => host.textContent.includes('native-hello'));
    const prompt = [...host.querySelectorAll('textarea')].find((el) => el.getAttribute('aria-label') === 'Run JavaScript in the page');
    assert.ok(prompt, 'the eval prompt missing');
  } finally { done(); }
});

// ---------- P4b: login offer banner and login-fill select in native ----------

// The offer and the page's saved logins, shared by the native REST
// checks and the chromedp socket check so the two bodies compare.
const LOGIN_OFFER = { id: 'offer_1', origin: 'https://a.test', username: 'e2e-user' };
const PAGE_LOGINS = {
  data: [
    { id: 'login_1', profile: 'default', origin: 'https://a.test', username: 'e2e-user', updatedAt: '2026-01-01T00:00:00Z' },
    { id: 'login_2', profile: 'default', origin: 'https://a.test', username: '', updatedAt: '2026-01-01T00:00:00Z' },
  ],
};
const offerPost = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser/login-offer');
const autofillPost = () => calls.filter((c) => c.method === 'POST' && c.url.includes('/browser/logins/') && c.url.endsWith('/autofill'));

// mountLogin renders the panel with a given status loginOffer, the way
// the 1s native poll (or the socket's state frame) delivers it; show()
// re-renders with a new one — the status the decide route answers.
async function mountLogin(offer, extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const show = (o) => render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${browser({ native: true, tabs: TABS, loginOffer: o, ...extra })} />`, host);
  show(offer);
  await sleep(30);
  return { host, show, done: () => { render(null, host); host.remove(); } };
}

test('native loginOffer shows the banner with the offer origin and username', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountLogin(LOGIN_OFFER, { profile: 'default' });
  try {
    const banner = [...host.querySelectorAll('[role="alert"]')].find((el) => el.textContent.includes('Save the login'));
    assert.ok(banner, 'the offer banner did not render');
    const text = banner.textContent;
    assert.ok(text.includes('e2e-user'), `username missing: ${text}`);
    assert.ok(text.includes('https://a.test'), `origin missing: ${text}`);
    assert.ok(text.includes('default profile'), `profile missing: ${text}`);
    assert.ok(textButton(host, 'Not now'), 'dismiss missing');
    assert.ok(textButton(host, 'Save'), 'save missing');
  } finally { done(); }
});

test('native Save POSTs login-offer save:true — the WS frame fields', async () => {
  setUA(DESKTOP_UA);
  // Chromedp side first: the same offer over the socket's state frame,
  // the Save click's frame is the body the REST route mirrors.
  const live = await mountLive(TABS);
  let frame;
  try {
    live.sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: null, agentLock: false },
      profile: 'default',
      tabs: TABS,
      loginOffer: LOGIN_OFFER,
    });
    await until('the chromedp banner', () => textButton(live.host, 'Save'));
    textButton(live.host, 'Save').dispatchEvent(new Ev('click'));
    frame = live.sock.sent.find((f) => f.type === 'login');
    assert.deepEqual(frame, { type: 'login', id: 'offer_1', save: true });
  } finally { live.done(); }

  const applied = [];
  mockApi({
    'POST /api/conversations/c1/browser/login-offer': { open: true, native: true },
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
  });
  const { host, done } = await mountLogin(LOGIN_OFFER, { applyStatus: (res) => applied.push(res) });
  try {
    textButton(host, 'Save').dispatchEvent(new Ev('click'));
    await until('the offer POST', () => offerPost().length === 1);
    const post = offerPost()[0];
    assert.equal(post.method, 'POST');
    // The REST body is the frame minus its type: id and save, nothing
    // else — the captured credentials never leave the server.
    assert.deepEqual(post.body, { id: frame.id, save: frame.save });
    await until('the status applied', () => applied.length === 1);
    assert.equal(applied[0].open, true, 'the answered status was not applied');
  } finally { done(); }
});

test('native Not now POSTs login-offer save:false', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'POST /api/conversations/c1/browser/login-offer': { open: true, native: true },
  });
  const { host, done } = await mountLogin(LOGIN_OFFER, { applyStatus: (res) => applied.push(res) });
  try {
    textButton(host, 'Not now').dispatchEvent(new Ev('click'));
    await until('the dismiss POST', () => offerPost().length === 1);
    assert.deepEqual(offerPost()[0].body, { id: 'offer_1', save: false });
    await until('the status applied', () => applied.length === 1);
  } finally { done(); }
});

test('a refused offer decision toasts the server text and keeps the banner', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/login-offer': [409, { code: 'conflict', detail: 'that login is not for this page' }],
  });
  const { host, done } = await mountLogin(LOGIN_OFFER);
  try {
    textButton(host, 'Save').dispatchEvent(new Ev('click'));
    await until('the refusal toast', () => state.toasts.some((t) => /not for this page/.test(t.text || t.message || '')));
    assert.ok(textButton(host, 'Save'), 'the banner went away on a refusal');
    assert.ok(textButton(host, 'Not now'), 'the banner lost its dismiss');
  } finally { done(); }
});

test('the native login-fill select lists page logins and POSTs autofill once', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/conversations/c1/browser/logins': PAGE_LOGINS,
    'POST /api/conversations/c1/browser/logins/login_1/autofill': { open: true, native: true },
  });
  const { host, done } = await mountNative({ applyStatus: (res) => applied.push(res) });
  try {
    await until('the fill select', () => selectLabelled(host, 'Fill a saved login'));
    const sel = selectLabelled(host, 'Fill a saved login');
    sel._slim.events.afterChange([{ value: 'login_1' }]);
    await until('the autofill POST', () => autofillPost().length === 1);
    assert.equal(autofillPost()[0].url, '/api/conversations/c1/browser/logins/login_1/autofill');
    assert.equal(autofillPost()[0].body, undefined, 'the autofill route takes no body');
    await sleep(40);
    assert.equal(autofillPost().length, 1, 'a second autofill stacked');
    await until('the status applied', () => applied.length === 1);
    // The hint moved off the row and onto the fill control's tooltip.
    assert.ok(!host.textContent.includes('The saved credential is typed into the page this thread is driving'));
    assert.equal(selectLabelled(host, 'Fill a saved login').closest('[title]')?.getAttribute('title'),
      'The saved credential is typed into the page this thread is driving');
  } finally { done(); }
});

test('a refused autofill toasts the server text', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'GET /api/conversations/c1/browser/logins': PAGE_LOGINS,
    'POST /api/conversations/c1/browser/logins/login_1/autofill': [409, { code: 'conflict', detail: 'the page has no login form to fill' }],
  });
  const { host, done } = await mountNative();
  try {
    await until('the fill select', () => selectLabelled(host, 'Fill a saved login'));
    selectLabelled(host, 'Fill a saved login')._slim.events.afterChange([{ value: 'login_1' }]);
    await until('the refusal toast', () => state.toasts.some((t) => /no login form/.test(t.text || t.message || '')));
  } finally { done(); }
});

test('chromedp login controls still send the socket frames', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/conversations/c1/browser/logins': PAGE_LOGINS });
  const { host, sock, done } = await mountLive(TABS);
  try {
    // The owner holds the lease, so the fill select shows; the offer
    // rides the state frame like before.
    sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: 'v1', agentLock: false },
      profile: 'default',
      tabs: TABS,
      loginOffer: LOGIN_OFFER,
    });
    await until('the chromedp fill select', () => selectLabelled(host, 'Fill a saved login'));
    selectLabelled(host, 'Fill a saved login')._slim.events.afterChange([{ value: 'login_1' }]);
    await until('the autofill frame', () => sock.sent.some((f) => f.type === 'autofill'));
    assert.deepEqual(sock.sent.find((f) => f.type === 'autofill'), { type: 'autofill', id: 'login_1' });
    textButton(host, 'Not now').dispatchEvent(new Ev('click'));
    await until('the login frame', () => sock.sent.some((f) => f.type === 'login' && f.save === false));
    assert.deepEqual(sock.sent.find((f) => f.type === 'login'), { type: 'login', id: 'offer_1', save: false });
    assert.equal(autofillPost().length + offerPost().length, 0, 'chromedp sent a REST login call');
  } finally { done(); }
});

// ---------- P4c3: native profile picker + identity notice ----------

const PROFILES = {
  data: [
    { name: 'default', settings: {}, running: true, tabs: 1, notApplied: ['exec', 'window', 'args'] },
    { name: 'work', settings: { userAgent: 'WorkBot/1.0' }, running: false, tabs: 0, notApplied: ['exec', 'window', 'args'] },
  ],
};
const profilePut = () => calls.filter((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/profile');
const identityNotice = (host) => host.textContent.includes('A profile is your own signed-in identity');

test('native shows the profile picker with the list and the status profile', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/browser/profiles': PROFILES });
  const { host, done } = await mountNative({ profile: 'work', tabs: [TABS[0]] });
  try {
    const sel = selectLabelled(host, 'Browser profile');
    assert.ok(sel, 'the profile picker missing under a lease');
    // _data is the option list the component pushed into slim-select.
    await until('the profile options', () => sel._data && sel._data.includes('"default"') && sel._data.includes('"work"'));
    assert.ok(calls.some((c) => c.method === 'GET' && c.url === '/api/browser/profiles'), 'the profile list was not fetched');
    assert.equal(sel._value, 'work', 'the picker does not show the status profile');
    assert.ok(!sel._slim.disabled, 'the picker disabled without a call in flight');
  } finally { done(); }
});

test('a native profile pick PUTs {profile} once and applies the answered status', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/browser/profiles': PROFILES,
    'PUT /api/conversations/c1/browser/profile': { data: { open: true, native: true, profile: 'work', page: { url: 'https://a.test/' }, tabs: [{ id: 't9', url: 'https://a.test/', title: 'Alpha', active: true }] } },
  });
  const { host, done } = await mountNative({ profile: 'default', tabs: [TABS[0]], applyStatus: (res) => applied.push(res) });
  try {
    const sel = selectLabelled(host, 'Browser profile');
    assert.ok(sel, 'the profile picker missing under a lease');
    await until('the profile options', () => sel._data && sel._data.includes('"work"'));
    sel._slim.events.beforeChange([{ value: 'work' }]);
    await until('the profile PUT', () => profilePut().length === 1);
    assert.deepEqual(profilePut()[0].body, { profile: 'work' });
    await until('the answered status applied', () => applied.length === 1);
    assert.equal(applied[0].profile, 'work', 'the route answer was not applied');
    await sleep(40);
    assert.equal(profilePut().length, 1, 'a second PUT stacked on the pick');
  } finally { done(); }
});

test('a refused native profile switch toasts the server text and keeps the value', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/browser/profiles': PROFILES,
    'PUT /api/conversations/c1/browser/profile': [502, { code: 'upstream_error', detail: 'the desktop browser could not switch profiles' }],
  });
  const { host, done } = await mountNative({ profile: 'default', tabs: [TABS[0]], applyStatus: (res) => applied.push(res) });
  try {
    const sel = selectLabelled(host, 'Browser profile');
    assert.ok(sel, 'the profile picker missing under a lease');
    await until('the profile options', () => sel._data && sel._data.includes('"work"'));
    sel._slim.events.beforeChange([{ value: 'work' }]);
    await until('the refusal toast', () => state.toasts.some((t) => /could not switch profiles/.test(t.text || t.message || '')));
    assert.equal(profilePut().length, 1);
    assert.equal(applied.length, 0, 'a refused switch applied a status');
    assert.equal(sel._value, 'default', 'the picker moved to the refused profile');
  } finally { done(); }
});

test('the native identity notice follows the profile entry, chromedp copy', async () => {
  setUA(DESKTOP_UA);
  // notApplied non-empty: the notice shows, same copy and dismiss as chromedp.
  mockApi({ 'GET /api/browser/profiles': PROFILES });
  const shown = await mountNative({ profile: 'work', tabs: [TABS[0]] });
  try {
    await until('the profile options', () => {
      const sel = selectLabelled(shown.host, 'Browser profile');
      return sel && sel._data && sel._data.includes('"work"');
    });
    assert.ok(identityNotice(shown.host), 'the notice hid with notApplied set');
    const dismiss = textButton(shown.host, 'Dismiss');
    assert.ok(dismiss, 'the notice lost its dismiss');
  } finally { shown.done(); }
  // Identity settings alone also show it.
  mockApi({
    'GET /api/browser/profiles': { data: [{ name: 'work', settings: { locale: 'id-ID' }, running: true, tabs: 1, notApplied: [] }] },
  });
  const ident = await mountNative({ profile: 'work', tabs: [TABS[0]] });
  try {
    await until('the identity notice', () => identityNotice(ident.host));
  } finally { ident.done(); }
  // Empty notApplied and no identity settings: the notice stays away.
  mockApi({
    'GET /api/browser/profiles': { data: [{ name: 'work', settings: {}, running: true, tabs: 1, notApplied: [] }] },
  });
  const hidden = await mountNative({ profile: 'work', tabs: [TABS[0]] });
  try {
    await until('the profile options', () => {
      const sel = selectLabelled(hidden.host, 'Browser profile');
      return sel && sel._data && sel._data.includes('"work"');
    });
    await sleep(30);
    assert.equal(identityNotice(hidden.host), false, 'the notice showed with nothing to disclose');
  } finally { hidden.done(); }
});
