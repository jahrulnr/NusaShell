// The desktop-native browser in the panel: the status's `native` flag
// swaps the live view for the shell's slot — or a pointer to the desktop
// app — and drops every control the native tabs cannot take. The address
// bar navigates through the status POST instead of the live socket.
import { calls, mockApi, sleep, sockets, fireEvent } from './env.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { api } = await import('../lib/api.js');
const { BrowserPanel, useBrowser } = await import('../components/browser.js');
const { inDesktopShell } = await import('../lib/desktopshell.js');
const { room, freshRoom } = await import('../lib/chat.js');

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
  const b = {
    id: 'c1', open: true, panel: true, page: { url: 'https://a.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
    ...extra,
  };
  b.start = async (url) => {
    await api.startBrowser(b.id, url);
    b.claimed.current = true;
    return true;
  };
  return b;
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
// Popovers and the options menu are role="dialog" panels; several can be
// open at once (a chip popover over the sign-in card), so they are found
// by their aria-label, never by position.
const dialogs = (host) => [...host.querySelectorAll('[role="dialog"]')];
const dialogLabelled = (host, label) => dialogs(host).find((el) => el.getAttribute('aria-label') === label);
const menuButtons = (host) => [...(host.querySelector('[role="menu"]')?.querySelectorAll('button') || [])];
const menuItem = (host, text) => menuButtons(host).find((el) => el.textContent.trim() === text);
const openOptions = async (host) => {
  labelled(host, 'Browser options').dispatchEvent(new Ev('click'));
  await until('the options menu', () => host.querySelector('[role="menu"]'));
};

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

async function mountStatefulNative() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const originalGetElementById = doc.getElementById;
  // The component's focus-after-create path uses the browser API; the
  // minimal DOM shim supplies activeElement/focus but not this lookup.
  doc.getElementById = (id) => [...host.querySelectorAll('input')].find((el) => el.getAttribute('id') === id) || null;
  const r = room('c1');
  function Panel() {
    const b = useBrowser(r, 'browser', () => {});
    return html`<${BrowserPanel} room=${r} browser=${b} />`;
  }
  render(html`<${Panel} />`, host);
  await until('stateful native status and toolbar', () => addressInput(host) && labelled(host, 'New tab'));
  return { host, done: () => {
    render(null, host);
    host.remove();
    if (originalGetElementById === undefined) delete doc.getElementById;
    else doc.getElementById = originalGetElementById;
  } };
}

// mountLive renders the chromedp panel and answers its socket with a state
// frame, the same drive the live-view tests use.
async function mountLive(tabs, extraState = {}) {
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
    ...extraState,
  });
  await until('the toolbar', () => labelled(host, 'Reload') && labelled(host, 'Browser options'));
  return { host, sock, done: () => { render(null, host); host.remove(); } };
}

beforeEach(() => {
  calls.length = 0;
  state.sidebarOpen = false;
  state.toasts = [];
  state.confirm = null;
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
      recording: { id: 'stale_rec', status: 'recording' },
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} r=${room('c_probe')} />`, host);
  await until('the status', () => seen?.native === true);
  assert.equal(seen.open, true);
  assert.equal(seen.profile, 'work', 'the status profile did not reach the panel state');
  assert.deepEqual(seen.tabs, TABS);
  assert.equal(seen.recording, undefined, 'stale status recording reached panel state');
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

test('the tab strip renders even for a single native tab', async () => {
  setUA(DESKTOP_UA);
  const one = await mountNative({ tabs: [TABS[0]] });
  try {
    const strip = one.host.querySelector('[role="tablist"]');
    assert.ok(strip, 'the strip hid for one tab');
    assert.ok(one.host.querySelector('[id="browser-tab-t1"]'), 'the tab is missing');
    assert.ok(labelled(one.host, 'New tab'), 'New tab is missing');
    assert.ok(!labelled(one.host, 'New tab')?.disabled, 'New tab disabled under a lease');
  } finally { one.done(); }
  const many = await mountNative();
  try {
    assert.ok(many.host.querySelector('[id="browser-tab-t1"]'));
    assert.ok(many.host.querySelector('[id="browser-tab-t2"]'));
    assert.ok(!many.host.querySelector('[id="browser-tab-t1"]').disabled, 'a native tab cannot be selected');
    assert.ok(!labelled(many.host, 'New tab')?.disabled);
  } finally { many.done(); }
});

test('native shows the toolbar controls and hides the rest from the DOM', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ device: { preset: 'desktop', width: 1280, height: 800 } });
  try {
    // The toolbar: history, reload, the address bar with its site chip,
    // and the Browser options menu — Console, profile, device,
    // and End session live inside that menu, not on rows of their own.
    for (const label of ['Back', 'Forward', 'Reload']) assert.ok(labelled(host, label), label + ' missing');
    assert.ok(labelled(host, 'View site information'), 'the https site chip missing');
    const address = addressInput(host);
    assert.ok(address, 'the address bar is gone');
    assert.ok(!address.readOnly, 'the address bar stayed read-only');
    assert.ok(labelled(host, 'Browser options'), 'the options menu button missing');
    assert.ok(host.querySelector('[role="tablist"]'), 'the tab strip is gone');
    // The hidden set is absent, not disabled.
    for (const label of ['Annotate', 'Console']) assert.ok(!labelled(host, label) && !textButton(host, label), label + ' still rendered');
    for (const label of ['Browser profile', 'Fill a saved login', 'Device']) {
      assert.ok(!selectLabelled(host, label), label + ' still rendered');
    }
    for (const text of ['Take over', 'Release', 'Whole page', 'Not now', 'Save login', 'Save login?', 'Saved logins', 'End session', 'Show console']) {
      assert.ok(!textButton(host, text) && !labelled(host, text), text + ' still rendered');
    }
    assert.ok(!host.querySelector('[role="alert"]'), 'a banner still renders');
    assert.ok(!host.querySelector('.browser-console'), 'the console panel rendered');
    assert.ok(!host.querySelector('img'), 'a live frame rendered');
    assert.ok(!typeOverlay(host), 'the input overlay rendered');
    assert.ok(!host.querySelector('textarea[aria-label="Run JavaScript in the page"]'), 'the console prompt rendered');
  } finally { done(); }
});

test('stale recording objects in status and socket state render no recording UI', async () => {
  const { host, done } = await mountLive(TABS, { recording: { id: 'stale_socket_rec', status: 'recording' } });
  try {
    assert.equal(textButton(host, 'Record'), undefined);
    assert.equal(textButton(host, 'Pause'), undefined);
    assert.equal(textButton(host, 'Resume'), undefined);
    assert.equal(textButton(host, 'Stop'), undefined);
    assert.ok(!host.textContent.includes('Recording this tab'));
    await openOptions(host);
    assert.ok(!host.querySelector('[role="menu"]')?.textContent.includes('Record'));
  } finally { done(); }
});

test('native Back and Forward are disabled when there is no history', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ page: { url: 'https://a.test/', canGoBack: false, canGoForward: false } });
  try {
    for (const label of ['Back', 'Forward']) assert.notEqual(labelled(host, label).getAttribute('disabled'), null, label + ' is enabled');
  } finally { done(); }
});

const FAILED = { url: 'chrome-error://chromewebdata/', title: '', loading: false, canGoBack: false, canGoForward: false, error: { url: 'https://down.test/a', code: 'ERR_NAME_NOT_RESOLVED' } };

test('a native page that failed to load gives up its slot, shows why, and reloads', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ page: FAILED });
  try {
    assert.equal(slot(host), null, 'the shell would draw its tab over the message');
    const view = host.querySelector('[role="alert"]');
    assert.ok(view, 'no load error view');
    for (const text of ["This site can't be reached", 'No server was found at down.test.', 'ERR_NAME_NOT_RESOLVED']) {
      assert.ok(view.textContent.includes(text), text + ' missing: ' + view.textContent);
    }
    assert.equal(addressInput(host).value ?? addressInput(host).getAttribute('value'), 'https://down.test/a');
    assert.equal(labelled(host, 'View site information'), undefined, 'a site that was not reached shows a lock');
    textButton(host, 'Reload').dispatchEvent(new Ev('click'));
    await until('the reload POST', () => calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser/reload'));
  } finally { done(); }
});

test('native Back and Forward POST the history deltas', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ page: { url: 'https://a.test/', canGoBack: true, canGoForward: true } });
  try {
    for (const label of ['Back', 'Forward']) assert.equal(labelled(host, label).getAttribute('disabled'), null, label + ' is disabled');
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

test('native device pick in the options menu PUTs the preset', async () => {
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
    await openOptions(host);
    const phone = menuItem(host, 'Phone');
    assert.ok(phone, 'the Phone device item missing');
    assert.equal(phone.getAttribute('role'), 'menuitemradio');
    phone.dispatchEvent(new Ev('click'));
    await until('the device PUT', () => calls.some((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/device'));
    const put = calls.find((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/device');
    assert.deepEqual(put.body, { preset: 'mobile' });
    // While the call is in flight the reopened menu's radios stay disabled.
    await openOptions(host);
    await until('the radios to disable', () => menuItem(host, 'Phone')?.getAttribute('disabled') != null);
    release();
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

test('New tab clears and focuses the address immediately, survives blank status, and submits typed address', async () => {
  setUA(DESKTOP_UA);
  let status = {
    open: true, native: true, profile: 'default', tabs: TABS,
    page: { url: 'https://a.test/', title: 'Alpha', width: 1280, height: 800 },
  };
  let statusGets = 0, statusInFlight = 0;
  mockApi({
    'GET /api/conversations/c1/browser': async () => {
      statusGets++; statusInFlight++;
      try { await Promise.resolve(); return status; } finally { statusInFlight--; }
    },
    'GET /api/browser/history': { data: [] },
    'POST /api/conversations/c1/browser/tabs': () => {
      status = {
        ...status,
        page: { url: 'about:blank', title: 'about:blank', width: 1280, height: 800 },
        tabs: [...TABS.map((tab) => ({ ...tab, active: false })), { id: 't3', url: 'about:blank', title: 'New tab', active: true }],
      };
      return { ok: true };
    },
    'POST /api/conversations/c1/browser': (call) => {
      status = { ...status, page: { ...status.page, url: call.body.url, title: 'Two' } };
      return status;
    },
  });
  const { host, done } = await mountStatefulNative();
  await until('initial status and native poll settled', () => statusGets >= 2 && statusInFlight === 0);
  calls.length = 0;
  statusGets = 0;
  try {
    labelled(host, 'New tab').dispatchEvent(new Ev('click'));
    await until('blank-tab POST then immediate status GET', () => {
      const post = calls.findIndex((call) => call.method === 'POST' && call.url === '/api/conversations/c1/browser/tabs');
      const get = calls.findIndex((call) => call.method === 'GET' && call.url === '/api/conversations/c1/browser');
      return post >= 0 && get > post;
    });
    const postAt = calls.findIndex((call) => call.method === 'POST' && call.url === '/api/conversations/c1/browser/tabs');
    const getAt = calls.findIndex((call) => call.method === 'GET' && call.url === '/api/conversations/c1/browser');
    assert.ok(getAt > postAt, 'status was not read after the new-tab POST');
    assert.equal(calls.filter((call) => call.method === 'GET' && call.url === '/api/conversations/c1/browser').length, 1,
      'New tab did not issue exactly one immediate status read');
    const panelState = () => {
      const address = addressInput(host);
      const tab = host.querySelector('[id="browser-tab-t3"]');
      return { value: address?.value ?? address?.getAttribute('value'), addressId: address?.getAttribute('id'), focusedId: doc.activeElement?.getAttribute?.('id'), selected: tab?.getAttribute('aria-selected'), foundById: doc.getElementById('browser-address') === address };
    };
    await until('new tab selected and focused address cleared', () => {
      const address = addressInput(host);
      const tab = host.querySelector('[id="browser-tab-t3"]');
      return (address?.value ?? address?.getAttribute('value')) === '' && doc.activeElement === address && tab?.getAttribute('aria-selected') === 'true';
    }).catch((error) => { throw new Error(`${error.message}: ${JSON.stringify(panelState())}`); });
    assert.equal(status.page.url, 'about:blank', 'status did not answer with the new blank page');
    assert.equal(addressInput(host).value ?? addressInput(host).getAttribute('value'), '', 'about:blank status replaced the edited empty address');
    assert.equal(state.toasts.length, 0, 'New tab showed an error toast');

    const address = addressInput(host);
    address.value = 'https://two.test/path';
    address.dispatchEvent(new Ev('input'));
    await sleep(20);
    address.closest('form').dispatchEvent(new Ev('submit'));
    await until('typed address POST', () => calls.some((call) => call.method === 'POST' && call.url === '/api/conversations/c1/browser'));
    const navigate = calls.find((call) => call.method === 'POST' && call.url === '/api/conversations/c1/browser');
    assert.deepEqual(navigate.body, { url: 'https://two.test/path' });
  } finally { done(); }
});

test('blurring an untouched new-tab address restores the active page address', async () => {
  setUA(DESKTOP_UA);
  let status = {
    open: true, native: true, profile: 'default', tabs: TABS,
    page: { url: 'https://a.test/', title: 'Alpha', width: 1280, height: 800 },
  };
  let statusGets = 0, statusInFlight = 0;
  mockApi({
    'GET /api/conversations/c1/browser': async () => {
      statusGets++; statusInFlight++;
      try { await Promise.resolve(); return status; } finally { statusInFlight--; }
    },
    'GET /api/browser/history': { data: [] },
    'POST /api/conversations/c1/browser/tabs': () => {
      status = {
        ...status,
        page: { url: 'about:blank', title: 'about:blank', width: 1280, height: 800 },
        tabs: [...TABS.map((tab) => ({ ...tab, active: false })), { id: 't3', url: 'about:blank', title: 'New tab', active: true }],
      };
      return { ok: true };
    },
  });
  const { host, done } = await mountStatefulNative();
  await until('initial status and native poll settled', () => statusGets >= 2 && statusInFlight === 0);
  statusGets = 0;
  try {
    labelled(host, 'New tab').dispatchEvent(new Ev('click'));
    await until('new blank tab status', () => host.querySelector('[id="browser-tab-t3"]')?.getAttribute('aria-selected') === 'true');
    await until('address focused empty', () => doc.activeElement === addressInput(host)
      && (addressInput(host).value ?? addressInput(host).getAttribute('value')) === '');
    const address = addressInput(host);
    address.blur();
    // Preact stores this handler under the capitalized prop name in the test
    // DOM shim, so the synthetic event preserves that spelling.
    address.dispatchEvent(new Ev('Blur', { bubbles: true }));
    await until('active address restored on blur', () => (addressInput(host).value ?? addressInput(host).getAttribute('value')) === 'about:blank');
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

// ---------- site chip: the address bar's security readout ----------

test('an https page shows the lock chip and a secure site popover', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative();
  try {
    const chip = labelled(host, 'View site information');
    assert.ok(chip, 'the https chip missing');
    assert.ok(!host.textContent.includes('Not secure'), 'Not secure showed on https');
    chip.dispatchEvent(new Ev('click'));
    await until('the site popover', () => dialogLabelled(host, 'Site information'));
    const pop = dialogLabelled(host, 'Site information');
    assert.equal(pop.getAttribute('role'), 'dialog', 'the popover is not a dialog for the probe');
    assert.ok(pop.textContent.includes('a.test'), 'the host missing');
    assert.ok(pop.textContent.includes('Connection is secure'), 'the secure line missing');
    assert.ok(!pop.textContent.includes('Trust and reload'), 'a trust action showed on plain https');
  } finally { done(); }
});

test('an http page shows Not secure and the warning popover', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative({ page: { url: 'http://a.test/', width: 1280, height: 800 } });
  try {
    const chip = labelled(host, 'Not secure, view site information');
    assert.ok(chip, 'the http chip missing');
    assert.ok(chip.textContent.includes('Not secure'), 'the chip lost its text');
    chip.dispatchEvent(new Ev('click'));
    await until('the site popover', () => dialogLabelled(host, 'Site information'));
    const text = dialogLabelled(host, 'Site information').textContent;
    assert.ok(text.includes('Connection is not secure'), 'the insecure line missing');
    assert.ok(text.includes("Don't enter passwords or other sensitive information on this site."), 'the warning missing');
  } finally { done(); }
});

test('a certificate shows the bad Not secure chip whose popover offers trust', async () => {
  setUA(DESKTOP_UA);
  const CERT = { host: 'bad.test', code: 'net::ERR_CERT_AUTHORITY_INVALID' };
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
    'POST /api/conversations/c1/browser/certificate': { open: true, native: true },
    'POST /api/conversations/c1/browser/reload': { open: true, native: true },
  });
  const { host, done } = await mountNative({ certificate: CERT, page: { url: 'https://bad.test/', width: 1280, height: 800 } });
  try {
    const chip = labelled(host, 'Not secure, view site information');
    assert.ok(chip, 'the certificate chip missing');
    assert.ok(chip.className.includes('text-bad'), 'the chip is not bad-colored');
    chip.dispatchEvent(new Ev('click'));
    await until('the site popover', () => dialogLabelled(host, 'Site information'));
    const pop = dialogLabelled(host, 'Site information');
    const text = pop.textContent;
    assert.ok(text.includes('Certificate not trusted'), 'the cert line missing');
    assert.ok(text.includes('bad.test uses a certificate this browser does not trust (ERR_CERT_AUTHORITY_INVALID)'), 'the cert body missing');
    assert.ok(textButton(pop, 'Trust and reload'), 'the trust button missing');
    textButton(pop, 'Trust and reload').dispatchEvent(new Ev('click'));
    await until('both posts', () => calls.some((c) => c.url.endsWith('/browser/certificate')) && calls.some((c) => c.url.endsWith('/browser/reload')));
    const cert = calls.find((c) => c.url.endsWith('/browser/certificate'));
    const reload = calls.find((c) => c.url.endsWith('/browser/reload'));
    assert.deepEqual(cert.body, { host: 'bad.test', trust: true });
    assert.ok(calls.indexOf(cert) < calls.indexOf(reload), 'reload before certificate');
  } finally { done(); }
});

test('the chromedp panel starts by REST when nobody has the driving lease', async () => {
  const { host, sock, done } = await mountLive(TABS);
  try {
    assert.ok(!slot(host));
    for (const label of ['Back', 'Forward', 'Reload']) assert.ok(labelled(host, label), label + ' missing');
    assert.ok(textButton(host, 'Annotate'), 'Annotate missing');
    assert.ok(textButton(host, 'Take over') || textButton(host, 'Release'), 'the drive control missing');
    assert.ok(labelled(host, 'Browser options'), 'the options menu missing');
    assert.ok(host.querySelector('[role="tablist"]'), 'the tab strip missing');
    assert.ok(typeOverlay(host), 'the input overlay missing');
    // Console, profile, device, and End session live in the options menu.
    await openOptions(host);
    assert.ok(host.querySelector('[role="menu"]'), 'the menu has no menu role');
    for (const text of ['Show console', 'End session']) assert.ok(menuItem(host, text), text + ' missing');
    assert.ok(!host.querySelector('[role="menu"]')?.textContent.includes('Record'), 'recording UI remains in the menu');
    assert.ok(menuButtons(host).some((el) => el.getAttribute('role') === 'menuitemradio'), 'no radio items in the menu');
    // The chromedp strip shows even for the synthesized single tab.
    const single = await mountLive();
    try { assert.ok(single.host.querySelector('[role="tablist"]'), 'the single-tab strip hid'); } finally { single.done(); }

    const address = addressInput(host);
    address.value = 'https://else.test/';
    address.dispatchEvent(new Ev('input'));
    await sleep(20);
    address.closest('form').dispatchEvent(new Ev('submit'));
    await until('REST start and takeover', () =>
      calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser')
      && sock.sent.some((m) => m.type === 'takeover'));
    const start = calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser');
    assert.deepEqual(start.body, { url: 'https://else.test/' });
    assert.equal(sock.sent.filter((m) => m.type === 'takeover').length, 1);
    assert.equal(sock.sent.some((m) => m.type === 'navigate'), false, 'a viewer without the lease sent navigate');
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
    assert.deepEqual(modeCalls()[0].body, { armed: true, theme: 'dark' });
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
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 } });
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
    show({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the same pick posted twice');
  } finally { done(); }
});

test('a native result add commits the described pick with the card comment', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: '  click this  ', screenshot: true } });
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'click this', 'the card comment was not trimmed');
    assert.equal(r.files[0].screenshot, true, 'the screenshot flag did not carry');
    assert.equal(r.files[0].marker, 1);
    assert.equal(r.files[0].pickId, 'p1');
    await until('the page record cleared', () => clearCalls().length === 1);
    // The pending state is gone: the controls are free and the same
    // result on a later read is handled once.
    await until('Whole page re-enabled', () => textButton(host, 'Whole page')?.getAttribute('disabled') == null);
    show({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'again', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 1, 'the same result committed twice');
    assert.equal(clearCalls().length, 1, 'the same result cleared twice');
    // A second pick describes and waits for its own card — its badge
    // number climbs because the first mark sits in the draft.
    show({ armed: true, pick: { epoch: 'e1', x: 130, y: 95, seq: 2 } });
    await until('the second annotate POST', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 130, y: 95, marker: 2 });
  } finally { done(); }
});

test('a native result cancel clears the page record without a mark', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'cancel', comment: '', screenshot: false } });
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
    show({ armed: true, pick: { epoch: 'e1', x: 5, y: 6, seq: 1 } });
    await until('the annotate POST', () => annotateCalls().length === 1);
    // The owner answered the card while the describe is still in flight.
    show({ armed: true, pick: { epoch: 'e1', x: 5, y: 6, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'early', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 0, 'the early result committed before the describe');
    release();
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'early');
    assert.equal(r.files[0].screenshot, false);
    await until('the page record cleared', () => clearCalls().length === 1);
    // The same result stays handled.
    show({ armed: true, pick: { epoch: 'e1', x: 5, y: 6, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'early', screenshot: false } });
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
    show({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 } });
    await until('the annotate POST', () => annotateCalls().length === 1);
    // The owner answered the card while the describe was refused.
    show({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'lost', screenshot: true } });
    await until('the refusal toast', () => state.toasts.some((t) => /another mark is still being made/.test(t.text || t.message || '')));
    await until('the page record cleared', () => clearCalls().length === 1);
    await sleep(60);
    assert.equal(r.files.length, 0, 'a refused describe committed a mark');
    // The seq is handled: the same result never clears again, and the
    // refused pick never re-posts.
    show({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'lost', screenshot: true } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the refused pick re-posted');
    assert.equal(clearCalls().length, 1, 'the handled result cleared again');
    assert.equal(r.files.length, 0);
  } finally { done(); }
});

test('a native region pick posts the chromedp region body once per seq', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': { ...PICK, descriptor: { kind: 'region', rect: { x: 100, y: 200, width: 200, height: 120 } } } });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', kind: 'region', x: 100, y: 200, width: 200, height: 120, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the region annotate POST', () => annotateCalls().length === 1);
    assert.deepEqual(annotateCalls()[0].body, { kind: 'region', x: 100, y: 200, width: 200, height: 120, marker: 1 });
    await sleep(60);
    assert.equal(host.querySelector('[role="dialog"]'), null, 'a region pick opened a comment dialog');
    // Settle the pending pick, then a region pick missing its size
    // posts nothing.
    show({ armed: true, pick: { epoch: 'e1', kind: 'region', x: 100, y: 200, width: 200, height: 120, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'cancel', comment: '', screenshot: false } });
    await until('the page record cleared', () => clearCalls().length === 1);
    show({ armed: true, pick: { epoch: 'e1', kind: 'region', x: 1, y: 2, seq: 2 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'a sizeless region pick posted');
  } finally { done(); }
});

test('a refused native pick toasts the server text and retries only after re-arm', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/annotate': [409, { code: 'conflict', detail: 'another mark is still being made' }],
  });
  const { host, r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the refusal toast', () => state.toasts.some((t) => /another mark is still being made/.test(t.text || t.message || '')));
    assert.equal(host.querySelector('[role="dialog"]'), null, 'a refused pick opened the comment');
    assert.equal(annotateCalls().length, 1);
    // Not consumed, but not re-posted either: the same pick on later
    // status reads stays silent until the picker epoch restarts.
    show({ armed: true, pick: { epoch: 'e1', x: 10, y: 20, seq: 1 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'the refused pick re-posted without a re-arm');
    // Re-arm: disarm, re-arm — the new install mints a fresh epoch and
    // its seq restarts at 1, so the same coordinates post again, which
    // is the retry the rule allows.
    show({ armed: false });
    show({ armed: true });
    show({ armed: true, pick: { epoch: 'e2', x: 10, y: 20, seq: 1 } });
    await until('the retry POST', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 10, y: 20, marker: 1 });
  } finally { done(); }
});

test('a re-armed pick posts once and only its own epoch result commits', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'POST /api/conversations/c1/browser/annotate': PICK });
  const { r, show, done } = await mountAnn({ armed: true });
  try {
    r.files.length = 0;
    // Epoch A's second pick posts and waits on its card.
    show({ armed: true, pick: { epoch: 'a', seq: 2, x: 10, y: 20 } });
    await until('the first annotate POST', () => annotateCalls().length === 1);
    // The status poll misses the disarm: armed stays true and the pick
    // jumps straight to epoch B's first pick — no null, no disarm.
    show({ armed: true, pick: { epoch: 'b', seq: 1, x: 10, y: 20 } });
    // A stale epoch-A result — seq 1, the same seq the new pick
    // carries — must neither commit nor block the new describe.
    show({ armed: true, pick: { epoch: 'b', seq: 1, x: 10, y: 20 }, result: { epoch: 'a', seq: 1, action: 'add', comment: 'stale', screenshot: true } });
    await until('the second annotate POST', () => annotateCalls().length === 2);
    await sleep(60);
    assert.equal(r.files.length, 0, 'the stale result committed a mark');
    assert.equal(clearCalls().length, 0, 'the stale result cleared the page record');
    // The new pick's own result commits once, with only its comment.
    show({ armed: true, pick: { epoch: 'b', seq: 1, x: 10, y: 20 }, result: { epoch: 'b', seq: 1, action: 'add', comment: 'fresh', screenshot: false } });
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'fresh', 'the stale comment landed');
    assert.equal(r.files[0].screenshot, false);
    await until('the page record cleared', () => clearCalls().length === 1);
    // The same status read again commits nothing twice.
    show({ armed: true, pick: { epoch: 'b', seq: 1, x: 10, y: 20 }, result: { epoch: 'b', seq: 1, action: 'add', comment: 'fresh', screenshot: false } });
    await sleep(60);
    assert.equal(r.files.length, 1, 'the result committed twice');
    assert.equal(clearCalls().length, 1, 'the result cleared twice');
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
    show({ armed: true, pick: { epoch: 'e1', x: 5, y: 6, seq: 1 } });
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
  const { r, show, done } = await mountAnn({ armed: true, pick: { epoch: 'e1', x: 1, y: 1, seq: 1 } });
  try {
    r.files.length = 0;
    await until('the first annotate POST', () => annotateCalls().length === 1);
    show({ armed: true, pick: { epoch: 'e1', x: 2, y: 2, seq: 2 } });
    await sleep(60);
    assert.equal(annotateCalls().length, 1, 'a second POST stacked on the hung one');
    release();
    // The first describe lands into pending; its card's cancel settles
    // it, and only then does the queued pick post.
    await sleep(60);
    show({ armed: true, pick: { epoch: 'e1', x: 2, y: 2, seq: 2 }, result: { epoch: 'e1', seq: 1, action: 'cancel', comment: '', screenshot: false } });
    await until('the queued pick to post', () => annotateCalls().length === 2);
    assert.deepEqual(annotateCalls()[1].body, { kind: 'element', x: 2, y: 2, marker: 1 });
  } finally { done(); }
});

test('native annotate controls sit in the toolbar; the hint is a tooltip', async () => {
  setUA(DESKTOP_UA);
  const { host, show, done } = await mountAnn({ armed: false });
  try {
    const annotate = textButton(host, 'Annotate');
    assert.ok(annotate, 'Annotate missing under a native lease');
    assert.ok(annotate.closest('.browser-toolbar'), 'Annotate left the toolbar');
    for (const text of ['Annotate marks the page for your next message', 'Click an element in the page to annotate it.']) {
      assert.ok(!host.textContent.includes(text), text + ' still renders as visible text');
    }
    assert.equal(annotate.getAttribute('title'), 'Annotate marks the page for your next message');
    show({ armed: true });
    await until('the armed title', () => textButton(host, 'Annotate')?.getAttribute('title') === 'Click an element in the page to annotate it');
    const whole = textButton(host, 'Whole page');
    assert.ok(whole, 'Whole page missing while armed');
    assert.ok(whole.closest('.browser-toolbar'), 'Whole page left the toolbar');
  } finally { done(); }
});

// A draft thread has no id yet, but its browser already does — the id
// its first send carries. Annotation keeps working before the first message.
test('a native draft gets annotate on its browser id', async () => {
  setUA(DESKTOP_UA);
  const DRAFT = 'c_draft1';
  const r = freshRoom();
  r.draftBrowserId = DRAFT;
  r.files = [];
  mockApi({
    [`PUT /api/conversations/${DRAFT}/browser/annotate/mode`]: { open: true, native: true, annotation: { armed: true } },
    [`POST /api/conversations/${DRAFT}/browser/annotate`]: PICK,
    [`POST /api/conversations/${DRAFT}/browser/annotate/clear`]: null,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const show = (ann) => render(html`<${BrowserPanel} room=${r} browser=${browser({ id: DRAFT, native: true, tabs: TABS, annotation: ann })} />`, host);
  show({ armed: false });
  await sleep(30);
  try {
    assert.equal(r.id, null, 'the draft is not a thread');
    assert.ok(textButton(host, 'Annotate'), 'Annotate missing on a native draft');

    // The toggle PUTs the mode on the draft browser id.
    textButton(host, 'Annotate').dispatchEvent(new Ev('click'));
    await until('the mode PUT', () => calls.some((c) => c.method === 'PUT' && c.url === `/api/conversations/${DRAFT}/browser/annotate/mode`));
    const put = calls.find((c) => c.method === 'PUT' && c.url === `/api/conversations/${DRAFT}/browser/annotate/mode`);
    assert.deepEqual(put.body, { armed: true, theme: 'dark' });

    // A pick the page recorded POSTs annotate on that id, and the
    // card's add lands the mark in the draft's files.
    show({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 } });
    await until('the annotate POST', () => calls.some((c) => c.method === 'POST' && c.url === `/api/conversations/${DRAFT}/browser/annotate`));
    const post = calls.find((c) => c.method === 'POST' && c.url === `/api/conversations/${DRAFT}/browser/annotate`);
    assert.deepEqual(post.body, { kind: 'element', x: 125, y: 90, marker: 1 });
    show({ armed: true, pick: { epoch: 'e1', x: 125, y: 90, seq: 1 }, result: { epoch: 'e1', seq: 1, action: 'add', comment: 'draft mark', screenshot: true } });
    await until('the mark in the draft', () => r.files.length === 1);
    assert.equal(r.files[0].comment, 'draft mark');
    assert.equal(r.files[0].pickId, 'p1');
  } finally { render(null, host); host.remove(); }
});

test('the options menu Show console opens the panel with the page console entries', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'GET /api/conversations/c1/browser/console': { data: [{ level: 'log', text: 'native-hello', ts: 1 }] },
  });
  const { host, done } = await mountNative();
  try {
    assert.ok(!host.querySelector('.browser-console'), 'the panel opened unasked');
    await openOptions(host);
    menuItem(host, 'Show console').dispatchEvent(new Ev('click'));
    await until('the console panel', () => host.querySelector('.browser-console'));
    await until('the console entry', () => host.textContent.includes('native-hello'));
    const prompt = [...host.querySelectorAll('textarea')].find((el) => el.getAttribute('aria-label') === 'Run JavaScript in the page');
    assert.ok(prompt, 'the eval prompt missing');
    // The item flips to Hide console while the panel is open.
    await openOptions(host);
    assert.ok(menuItem(host, 'Hide console'), 'the item did not flip to Hide console');
  } finally { done(); }
});

// ---------- P4b: login offer pill and saved-logins chip ----------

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
const loginsGet = () => calls.some((c) => c.method === 'GET' && c.url === '/api/conversations/c1/browser/logins');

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

// The save popover's buttons, once it is open.
const savePopover = async (host) => {
  await until('the save popover', () => dialogLabelled(host, 'Save this login?'));
  return dialogLabelled(host, 'Save this login?');
};
const openSavePopover = async (host) => {
  labelled(host, 'Save login?').dispatchEvent(new Ev('click'));
  return savePopover(host);
};

test('native loginOffer shows the Save login? pill in the address bar, not a banner', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountLogin(LOGIN_OFFER, { profile: 'default' });
  try {
    const pill = labelled(host, 'Save login?');
    assert.ok(pill, 'the save pill missing');
    assert.ok(pill.closest('form'), 'the pill left the address bar');
    assert.ok(!host.querySelector('[role="alert"]'), 'a save banner still renders');
    const pop = await openSavePopover(host);
    assert.equal(pop.getAttribute('role'), 'dialog', 'the popover is not a dialog for the probe');
    const text = pop.textContent;
    assert.ok(text.includes('Save this login?'), `title missing: ${text}`);
    assert.ok(text.includes('e2e-user'), `username missing: ${text}`);
    assert.ok(text.includes('a.test'), `host missing: ${text}`);
    assert.ok(text.includes('Saved in the default profile.'), `profile missing: ${text}`);
    assert.ok(textButton(pop, 'Not now'), 'dismiss missing');
    assert.ok(textButton(pop, 'Save login'), 'save missing');
  } finally { done(); }
});

test('native Save login POSTs login-offer save:true — the WS frame fields', async () => {
  setUA(DESKTOP_UA);
  // Chromedp side first: the same offer over the socket's state frame
  // while the viewer drives; the Save click's frame is the body the REST
  // route mirrors.
  const live = await mountLive(TABS);
  let frame;
  try {
    live.sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: 'v1', agentLock: false },
      profile: 'default',
      tabs: TABS,
      loginOffer: LOGIN_OFFER,
    });
    await until('the chromedp pill', () => labelled(live.host, 'Save login?'));
    const pop = await openSavePopover(live.host);
    textButton(pop, 'Save login').dispatchEvent(new Ev('click'));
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
    const pop = await openSavePopover(host);
    textButton(pop, 'Save login').dispatchEvent(new Ev('click'));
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
    const pop = await openSavePopover(host);
    textButton(pop, 'Not now').dispatchEvent(new Ev('click'));
    await until('the dismiss POST', () => offerPost().length === 1);
    assert.deepEqual(offerPost()[0].body, { id: 'offer_1', save: false });
    await until('the status applied', () => applied.length === 1);
  } finally { done(); }
});

test('closing the save popover without a choice keeps the offer and the pill', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountLogin(LOGIN_OFFER);
  try {
    await openSavePopover(host);
    // Light dismiss: a pointerdown outside the popover and its anchor.
    doc.body.dispatchEvent(new Ev('pointerdown', { bubbles: true }));
    await until('the popover to close', () => !dialogLabelled(host, 'Save this login?'));
    assert.ok(labelled(host, 'Save login?'), 'the pill went away with the popover');
    assert.equal(offerPost().length, 0, 'closing sent a decision');
    // Reopening still offers the choice.
    const again = await openSavePopover(host);
    assert.ok(textButton(again, 'Save login'));
  } finally { done(); }
});

test('a refused offer decision toasts the server text and keeps the pill', async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/login-offer': [409, { code: 'conflict', detail: 'that login is not for this page' }],
  });
  const { host, done } = await mountLogin(LOGIN_OFFER);
  try {
    const pop = await openSavePopover(host);
    textButton(pop, 'Save login').dispatchEvent(new Ev('click'));
    await until('the refusal toast', () => state.toasts.some((t) => /not for this page/.test(t.text || t.message || '')));
    assert.ok(labelled(host, 'Save login?'), 'the pill went away on a refusal');
    const again = await openSavePopover(host);
    assert.ok(textButton(again, 'Save login'), 'the popover lost its save');
  } finally { done(); }
});

test('saved logins show the key chip; Fill POSTs autofill once', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/conversations/c1/browser/logins': PAGE_LOGINS,
    'POST /api/conversations/c1/browser/logins/login_1/autofill': { open: true, native: true },
  });
  const { host, done } = await mountNative({ applyStatus: (res) => applied.push(res) });
  try {
    await until('the saved-logins chip', () => labelled(host, 'Saved logins'));
    assert.ok(!labelled(host, 'Save login?'), 'the offer pill showed without an offer');
    assert.ok(!selectLabelled(host, 'Fill a saved login'), 'the fill select still renders');
    labelled(host, 'Saved logins').dispatchEvent(new Ev('click'));
    await until('the logins popover', () => dialogLabelled(host, 'Saved logins for a.test'));
    const pop = dialogLabelled(host, 'Saved logins for a.test');
    assert.equal(pop.getAttribute('role'), 'dialog', 'the popover is not a dialog for the probe');
    assert.ok(pop.textContent.includes('e2e-user'), 'the username missing');
    assert.ok(pop.textContent.includes('(no username)'), 'the empty username fallback missing');
    const fills = [...pop.querySelectorAll('button')].filter((el) => el.textContent.trim() === 'Fill');
    assert.equal(fills.length, 2, 'one Fill per login');
    fills[0].dispatchEvent(new Ev('click'));
    await until('the autofill POST', () => autofillPost().length === 1);
    assert.equal(autofillPost()[0].url, '/api/conversations/c1/browser/logins/login_1/autofill');
    assert.equal(autofillPost()[0].body, undefined, 'the autofill route takes no body');
    await sleep(40);
    assert.equal(autofillPost().length, 1, 'a second autofill stacked');
    await until('the status applied', () => applied.length === 1);
    // Fill closes the popover.
    await until('the popover to close', () => !dialogLabelled(host, 'Saved logins for a.test'));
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
    await until('the saved-logins chip', () => labelled(host, 'Saved logins'));
    labelled(host, 'Saved logins').dispatchEvent(new Ev('click'));
    await until('the logins popover', () => dialogLabelled(host, 'Saved logins for a.test'));
    const fill = [...dialogLabelled(host, 'Saved logins for a.test').querySelectorAll('button')].find((el) => el.textContent.trim() === 'Fill');
    fill.dispatchEvent(new Ev('click'));
    await until('the refusal toast', () => state.toasts.some((t) => /no login form/.test(t.text || t.message || '')));
  } finally { done(); }
});

test('a chromedp viewer that is not driving sees no login chip', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/conversations/c1/browser/logins': PAGE_LOGINS });
  const { host, sock, done } = await mountLive(TABS);
  try {
    // Watching, not driving: the offer and the saved logins stay hidden.
    sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: null, agentLock: false },
      profile: 'default',
      tabs: TABS,
      loginOffer: LOGIN_OFFER,
    });
    await until('the logins fetch', loginsGet);
    await sleep(50);
    assert.ok(!labelled(host, 'Save login?'), 'the offer pill showed to a watcher');
    assert.ok(!labelled(host, 'Saved logins'), 'the saved-logins chip showed to a watcher');
  } finally { done(); }
});

test('chromedp login chip sends the socket frames', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/conversations/c1/browser/logins': PAGE_LOGINS });
  const { host, sock, done } = await mountLive(TABS);
  try {
    // The viewer drives, so the chip shows; the offer rides a later state frame.
    sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: 'v1', agentLock: false },
      profile: 'default',
      tabs: TABS,
    });
    await until('the saved-logins chip', () => labelled(host, 'Saved logins'));
    labelled(host, 'Saved logins').dispatchEvent(new Ev('click'));
    await until('the logins popover', () => dialogLabelled(host, 'Saved logins for a.test'));
    const fill = [...dialogLabelled(host, 'Saved logins for a.test').querySelectorAll('button')].find((el) => el.textContent.trim() === 'Fill');
    fill.dispatchEvent(new Ev('click'));
    await until('the autofill frame', () => sock.sent.some((f) => f.type === 'autofill'));
    assert.deepEqual(sock.sent.find((f) => f.type === 'autofill'), { type: 'autofill', id: 'login_1' });
    // Now the offer arrives on the state frame: the pill takes the key's place.
    sock.serve({
      type: 'state',
      page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: 'v1', agentLock: false },
      profile: 'default',
      tabs: TABS,
      loginOffer: LOGIN_OFFER,
    });
    await until('the save pill', () => labelled(host, 'Save login?'));
    const pop = await openSavePopover(host);
    textButton(pop, 'Not now').dispatchEvent(new Ev('click'));
    await until('the login frame', () => sock.sent.some((f) => f.type === 'login'));
    assert.deepEqual(sock.sent.find((f) => f.type === 'login'), { type: 'login', id: 'offer_1', save: false });
    assert.equal(autofillPost().length + offerPost().length, 0, 'chromedp sent a REST login call');
  } finally { done(); }
});

// ---------- P4c3: native profile picker ----------

const PROFILES = {
  data: [
    { name: 'default', settings: {}, running: true, tabs: 1, notApplied: ['exec', 'window', 'args'] },
    { name: 'work', settings: { userAgent: 'WorkBot/1.0' }, running: false, tabs: 0, notApplied: ['exec', 'window', 'args'] },
  ],
};
const profilePut = () => calls.filter((c) => c.method === 'PUT' && c.url === '/api/conversations/c1/browser/profile');

test('the options menu lists only Profile, Device, Zoom, Find, console, and End session', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/browser/profiles': PROFILES });
  const { host, done } = await mountNative({ profile: 'work', tabs: [TABS[0]], device: { preset: 'desktop', width: 1280, height: 800 } });
  try {
    await openOptions(host);
    const menu = host.querySelector('[role="menu"]');
    assert.ok(menu, 'the menu panel missing');
    for (const group of ['Profile', 'Device']) assert.ok(menu.textContent.includes(group), `the ${group} group missing`);
    for (const item of ['Show console', 'End session']) assert.ok(menuItem(host, item), `${item} missing`);
    assert.equal(menuButtons(host).filter((el) => el.getAttribute('role') === 'menuitem').map((el) => el.textContent.trim()).join('|'), 'Find in page|Show console|End session');
    assert.equal(menu.querySelectorAll('[role="separator"]').length, 2, 'a menu separator is missing');
    assert.ok(!menu.textContent.includes('Record'), 'recording UI remains in the menu');
    const radios = menuButtons(host).filter((el) => el.getAttribute('role') === 'menuitemradio');
    const names = radios.map((el) => el.textContent.trim());
    assert.ok(names.includes('default') && names.includes('work'), `profile radios missing: ${names}`);
    const work = radios.find((el) => el.textContent.trim() === 'work');
    assert.equal(work.getAttribute('aria-checked'), 'true', 'the status profile is not checked');
    const def = radios.find((el) => el.textContent.trim() === 'default');
    assert.equal(def.getAttribute('aria-checked'), 'false', 'the other profile reads checked');
    assert.ok(calls.some((c) => c.method === 'GET' && c.url === '/api/browser/profiles'), 'the profile list was not fetched');
    assert.ok(!radios.some((el) => el.getAttribute('disabled') != null), 'a radio disabled without a call in flight');
  } finally { done(); }
});

test('a native profile pick with one tab PUTs {profile} without asking', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/browser/profiles': PROFILES,
    'PUT /api/conversations/c1/browser/profile': { data: { open: true, native: true, profile: 'work', page: { url: 'https://a.test/' }, tabs: [{ id: 't9', url: 'https://a.test/', title: 'Alpha', active: true }] } },
  });
  const { host, done } = await mountNative({ profile: 'default', tabs: [TABS[0]], applyStatus: (res) => applied.push(res) });
  try {
    await openOptions(host);
    const work = menuButtons(host).find((el) => el.getAttribute('role') === 'menuitemradio' && el.textContent.trim() === 'work');
    assert.ok(work, 'the work profile radio missing');
    work.dispatchEvent(new Ev('click'));
    await until('the profile PUT', () => profilePut().length === 1);
    assert.deepEqual(profilePut()[0].body, { profile: 'work' });
    assert.ok(!state.confirm, 'a single-tab switch still asked to confirm');
    await until('the answered status applied', () => applied.length === 1);
    assert.equal(applied[0].data.profile, 'work', 'the route answer was not applied');
    await sleep(40);
    assert.equal(profilePut().length, 1, 'a second PUT stacked on the pick');
  } finally { done(); }
});

test('a native profile pick with two tabs asks to confirm, then PUTs', async () => {
  setUA(DESKTOP_UA);
  const applied = [];
  mockApi({
    'GET /api/browser/profiles': PROFILES,
    'PUT /api/conversations/c1/browser/profile': { data: { open: true, native: true, profile: 'work', page: { url: 'https://a.test/' }, tabs: [{ id: 't9', url: 'https://a.test/', title: 'Alpha', active: true }] } },
  });
  const { host, done } = await mountNative({ profile: 'default', applyStatus: (res) => applied.push(res) });
  try {
    await openOptions(host);
    const work = menuButtons(host).find((el) => el.getAttribute('role') === 'menuitemradio' && el.textContent.trim() === 'work');
    assert.ok(work, 'the work profile radio missing');
    work.dispatchEvent(new Ev('click'));
    await until('the confirm', () => state.confirm);
    assert.equal(state.confirm.title, 'Switch to work?');
    assert.equal(profilePut().length, 0, 'the PUT fired before the confirm');
    state.confirm.resolve(true);
    await until('the profile PUT', () => profilePut().length === 1);
    assert.deepEqual(profilePut()[0].body, { profile: 'work' });
    await until('the answered status applied', () => applied.length === 1);
    assert.equal(applied[0].data.profile, 'work');
  } finally { done(); state.confirm = null; }
});

test('declining the profile confirm sends nothing', async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/browser/profiles': PROFILES });
  const { host, done } = await mountNative({ profile: 'default' });
  try {
    await openOptions(host);
    const work = menuButtons(host).find((el) => el.getAttribute('role') === 'menuitemradio' && el.textContent.trim() === 'work');
    work.dispatchEvent(new Ev('click'));
    await until('the confirm', () => state.confirm);
    state.confirm.resolve(false);
    await sleep(50);
    assert.equal(profilePut().length, 0, 'a declined switch still PUT');
  } finally { done(); state.confirm = null; }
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
    await openOptions(host);
    const work = menuButtons(host).find((el) => el.getAttribute('role') === 'menuitemradio' && el.textContent.trim() === 'work');
    work.dispatchEvent(new Ev('click'));
    await until('the profile PUT', () => profilePut().length === 1);
    await until('the refusal toast', () => state.toasts.some((t) => /could not switch profiles/.test(t.text || t.message || '')));
    assert.equal(applied.length, 0, 'a refused switch applied a status');
    // The menu reopens on the profile the session still runs.
    await openOptions(host);
    const radios = menuButtons(host).filter((el) => el.getAttribute('role') === 'menuitemradio');
    const def = radios.find((el) => el.textContent.trim() === 'default');
    const refused = radios.find((el) => el.textContent.trim() === 'work');
    assert.equal(def.getAttribute('aria-checked'), 'true', 'the picker moved to the refused profile');
    assert.equal(refused.getAttribute('aria-checked'), 'false');
  } finally { done(); }
});

test('the options menu End session DELETEs the browser session', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative();
  try {
    await openOptions(host);
    menuItem(host, 'End session').dispatchEvent(new Ev('click'));
    await until('the close DELETE', () => calls.some((c) => c.method === 'DELETE' && c.url === '/api/conversations/c1/browser'));
  } finally { done(); }
});

test('zoom steps from the menu, which stays open, and resets', async () => {
  setUA(DESKTOP_UA);
  const device = { preset: 'responsive', width: 1280, height: 800, zoom: 110 };
  const { host, done } = await mountNative({ device });
  try {
    await openOptions(host);
    for (const [label, percent] of [['Zoom in', 125], ['Zoom out', 100], ['Zoom 110%, reset', 100]]) {
      calls.length = 0;
      await until(label + ' to enable', () => labelled(host, label)?.getAttribute('disabled') == null);
      labelled(host, label).dispatchEvent(new Ev('click'));
      await until('the zoom PUT', () => calls.some((c) => c.method === 'PUT'));
      const put = calls.find((c) => c.method === 'PUT');
      assert.deepEqual([put.url, put.body], ['/api/conversations/c1/browser/zoom', { percent }]);
      assert.ok(host.querySelector('[role="menu"]'), 'the menu closed after a step');
    }
  } finally { done(); }
});

test("the shell's find shortcut opens the find row", async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mountNative();
  try {
    fireEvent('nusashell:browser-find');
    await until('the find row', () => host.querySelector('[role="search"]'));
  } finally { done(); }
});

test("the shell's popup-tab event immediately refreshes browser status", async () => {
  setUA(DESKTOP_UA);
  mockApi({ 'GET /api/conversations/c1/browser': { open: true, native: true, tabs: TABS, page: { url: 'https://a.test/' } } });
  const { done } = await mountNative({ reload: () => api.browser('c1') });
  try {
    calls.length = 0;
    fireEvent('nusashell:browser-tabs');
    await until('the immediate browser status GET', () => calls.some((c) => c.method === 'GET' && c.url === '/api/conversations/c1/browser'));
    assert.equal(calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c1/browser').length, 1);
  } finally { done(); }
});

test("the shell's open-tab event posts the address to the tabs route", async () => {
  setUA(DESKTOP_UA);
  mockApi({
    'POST /api/conversations/c1/browser/tabs': { ok: true },
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
    'POST /api/conversations/': { open: true, native: true, page: { url: 'https://a.test/' } },
  });
  const { done } = await mountNative();
  try {
    fireEvent('nusashell:browser-open', { detail: { url: 'https://x.test/a"b' } });
    await until('the tabs POST', () => calls.some((c) => c.url === '/api/conversations/c1/browser/tabs'));
    const post = calls.find((c) => c.url === '/api/conversations/c1/browser/tabs');
    assert.equal(post.method, 'POST');
    assert.deepEqual(post.body, { url: 'https://x.test/a"b' });
  } finally { done(); }
});
