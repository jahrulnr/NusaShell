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
      open: true, native: true,
      page: { url: 'https://a.test/', width: 1280, height: 800 },
      tabs: TABS,
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} r=${room('c_probe')} />`, host);
  await until('the status', () => seen?.native === true);
  assert.equal(seen.open, true);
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
    for (const cls of ['flex-1', 'min-h-0', 'min-w-0', 'ml-2']) assert.ok(el.className.split(/\s+/).includes(cls), 'missing ' + cls);
    assert.equal(host.querySelectorAll('[data-native-browser-slot]').length, 1, 'exactly one slot');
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

test('native hides every control the tabs cannot take and keeps address bar, tabs, End session', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative();
  try {
    for (const label of ['Console', 'Back', 'Forward', 'Reload']) {
      assert.ok(!labelled(host, label), label + ' still rendered');
    }
    assert.equal(selectLabelled(host, 'Device'), undefined, 'the device picker rendered');
    assert.equal(selectLabelled(host, 'Browser profile'), undefined, 'the profile picker rendered');
    for (const text of ['Annotate', 'Take over', 'Release', 'Whole page', 'Record']) {
      assert.ok(!textButton(host, text), text + ' still rendered');
    }
    assert.equal(host.querySelector('.browser-device-tools'), null);
    const address = addressInput(host);
    assert.ok(address, 'the address bar is gone');
    assert.ok(!address.readOnly, 'the address bar stayed read-only');
    assert.ok(textButton(host, 'End session'), 'End session is gone');
    assert.ok(host.querySelector('[role="tablist"]'), 'the tab strip is gone with two tabs');
  } finally { done(); }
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
