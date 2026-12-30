// The stopped-server state: a page whose local server stopped listening
// shows "The server for this page has stopped." with a Reload button in
// place of the view. The tab strip and address bar stay, and the Desktop
// native slot hides so the shell does not keep compositing the dead page.
import { calls, mockApi, sleep } from './env.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BrowserPanel } = await import('../components/browser.js');

const DESKTOP_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36 NusaShellDesktop/0.5.0';
const WEB_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36';

// navigator is a getter-only global in Node; the shell check reads its
// userAgent, so tests swap the whole object and restore the descriptor.
const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
const setUA = (ua) => Object.defineProperty(globalThis, 'navigator', { value: { userAgent: ua }, configurable: true });
afterEach(() => { if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc); });

const TABS = [
  { id: 't1', url: 'http://127.0.0.1:8123/', title: 'Dev server', active: true },
  { id: 't2', url: 'http://127.0.0.1:9000/', title: 'Other', active: false },
];

function browser(extra = {}) {
  const b = {
    id: 'c1', open: true, panel: true, page: { url: 'http://127.0.0.1:8123/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
    ...extra,
  };
  b.start = async (url) => {
    const { api } = await import('../lib/api.js');
    await api.startBrowser(b.id, url);
    b.claimed.current = true;
    return true;
  };
  return b;
}

const stoppedPage = { url: 'http://127.0.0.1:8123/', stopped: true, width: 1280, height: 800 };
const addressInput = (host) => [...host.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Address');
const textButton = (host, text) => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const stoppedText = (host) => [...host.querySelectorAll('div')].some((el) => el.textContent.trim() === 'The server for this page has stopped.');

async function mount(extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${browser(extra)} />`, host);
  await sleep(30);
  return { host, done: () => { render(null, host); host.remove(); } };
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
    'POST /api/conversations/c1/browser/reload': { data: { open: true, page: stoppedPage } },
  });
});

test('a stopped page covers the view but keeps the strip and address bar', async () => {
  const { host, done } = await mount({ tabs: TABS, page: stoppedPage });
  try {
    assert.ok(stoppedText(host), 'the stopped message is missing');
    assert.ok(textButton(host, 'Reload'), 'the Reload button is missing');
    assert.ok(addressInput(host), 'the address bar went with the view');
    assert.ok(host.querySelector('#browser-tab-t1'), 'the tab strip went with the view');
    assert.ok(host.querySelector('#browser-tab-t2'), 'the other tab is missing');
    assert.ok(host.querySelector('[role="alert"]'), 'the stopped notice is not an alert');
  } finally { done(); }
});

test('Reload on a stopped page re-reads the page over REST', async () => {
  const { host, done } = await mount({ tabs: TABS, page: stoppedPage });
  try {
    textButton(host, 'Reload').dispatchEvent(new Ev('click'));
    await sleep(30);
    assert.ok(calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser/reload'),
      'Reload did not hit the reload route');
  } finally { done(); }
});

test('the stopped state clears with the page and the view returns', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const applied = [];
  const b = browser({
    tabs: TABS,
    page: stoppedPage,
    applyStatus: (res) => applied.push(res),
    reload: () => applied.push('reload'),
  });
  render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${b} />`, host);
  await sleep(30);
  try {
    assert.ok(stoppedText(host));
    // A cleared page means the socket/status feed stopped carrying
    // `stopped`; rerender with the live page and the notice is gone.
    b.page = { url: 'http://127.0.0.1:8123/', width: 1280, height: 800 };
    render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${b} />`, host);
    await sleep(30);
    assert.ok(!stoppedText(host), 'the stopped notice outlived the stopped page');
  } finally { render(null, host); host.remove(); }
});

test('a native stopped page hides the desktop slot and shows the notice', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mount({ native: true, tabs: TABS, page: stoppedPage, profile: 'default' });
  try {
    assert.ok(stoppedText(host), 'the stopped message is missing under native');
    assert.ok(!host.querySelector('[data-native-browser-slot]'), 'the native slot stayed up over a stopped page');
    assert.ok(addressInput(host), 'the address bar went with the view');
    assert.ok(host.querySelector('#browser-tab-t1'), 'the tab strip went with the view');
  } finally { done(); }
});

test('a live page under the desktop shell still gets its slot', async () => {
  setUA(DESKTOP_UA);
  const { host, done } = await mount({ native: true, tabs: TABS, page: { url: 'http://127.0.0.1:8123/', width: 1280, height: 800 }, profile: 'default' });
  try {
    assert.ok(!stoppedText(host), 'a live page shows the stopped notice');
    const slot = host.querySelector('[data-native-browser-slot]');
    assert.ok(slot, 'the native slot is missing for a live page');
    assert.equal(slot.getAttribute('data-tab-id'), 't1');
  } finally { done(); }
});
