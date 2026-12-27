// External links: the mark and destination tooltip Markdown and authored
// anchors share, and the desktop shell's routing of a primary activation
// into the thread's browser pane instead of a host window.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, calls, sleep, sockets } from './env.mjs';

const { html, render, useRef } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit, useStore } = await import('../lib/store.js');
const { externalURL } = await import('../lib/mdlinks.js');
const { renderInto, renderUserInto } = await import('../lib/markdown.js');
const { ExternalLink } = await import('../components/ui.js');
const { routeExternalClick, installExternalLinkRouting } = await import('../lib/extlinks.js');
const { requestBrowserURL, room, freshRoom } = await import('../lib/chat.js');
const { applyView } = await import('../lib/views.js');
const { useBrowser, BrowserPanel } = await import('../components/browser.js');
const { useXterm } = await import('../components/terminal.js');

installExternalLinkRouting();

const DESKTOP_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36 NusaShellDesktop/0.5.0';
const WEB_UA = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130 Safari/537.36';

// navigator is a getter-only global in Node; the shell check reads its
// userAgent, so tests swap the whole object and restore the descriptor.
const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
const setUA = (ua) => Object.defineProperty(globalThis, 'navigator', { value: { userAgent: ua }, configurable: true });
afterEach(() => { if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc); });

// until waits, bounded, for the rendered state a check reads; a timeout
// fails the test rather than returning falsy for the next assert to trip
// over.
async function until(check, message = '', ms = 3000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  assert.fail(message || 'timed out waiting');
}

// opened records every window.open the fallback path could make.
const opened = [];

beforeEach(() => {
  state.rooms = {};
  state.route = { view: 'chat', id: 'c1' };
  state.lastRoomId = '';
  state.toasts = [];
  state.sidebarOpen = false;
  location._hash = '';
  doc.body.innerHTML = '';
  calls.length = 0;
  sockets.length = 0;
  opened.length = 0;
  terms.length = 0;
  addons.length = 0;
  globalThis.open = (...args) => { opened.push(args); };
  mockApi({});
  setUA(WEB_UA);
});

// ---------- externalURL ----------

test('externalURL answers the canonical address only for a real cross-origin http(s) link', () => {
  const base = 'http://localhost/';
  assert.equal(externalURL('https://example.com/docs?a=1#frag', base), 'https://example.com/docs?a=1#frag');
  assert.equal(externalURL('HTTPS://EXAMPLE.COM', base), 'https://example.com/');
  assert.equal(externalURL('http://other.test:8080/x', base), 'http://other.test:8080/x');
  // A lookalike host and a different port are still another origin.
  assert.equal(externalURL('https://localhost.evil.test', base), 'https://localhost.evil.test/');
  assert.equal(externalURL('https://localhost:8443', base), 'https://localhost:8443/');
  assert.equal(externalURL('https://app.test/a', 'https://app.test/'), '');
  assert.equal(externalURL('https://other.test', 'https://app.test/'), 'https://other.test/');
});

test('externalURL declines internal routes, files, fragments, and non-http schemes', () => {
  const base = 'http://localhost/';
  for (const href of [
    '', null, undefined,
    '/api/files?path=%2Fw%2Fa.txt', '#/c/c1', '?x=1',
    'http://localhost/docs', 'http://localhost:80/',
    'notes.txt', 'notes.txt:3', '~/doc.md',
    'mailto:a@b.c', 'tel:+123', 'file:///etc/passwd',
    'ftp://files.test/x', 'javascript:alert(1)',
  ]) {
    assert.equal(externalURL(href, base), '', `${href} is not external`);
  }
  // Protocol-relative inherits the page's scheme and still leaves the app.
  assert.equal(externalURL('//cdn.test/x', base), 'http://cdn.test/x');
});

// ---------- Markdown profiles ----------

const anchors = (root) => [...root.querySelectorAll('a[href]')];
const marks = (root) => [...root.querySelectorAll('.ext-mark')];

test('renderInto marks a real external link once, with the destination as its tooltip', () => {
  const root = document.createElement('div');
  renderInto(root, 'see [the docs](https://example.com/docs) and [again](https://example.com/docs)', { conversationId: 'c1' });
  const as = anchors(root).filter((a) => (a.getAttribute('href') || '').startsWith('https://example.com'));
  assert.equal(as.length, 2);
  for (const a of as) {
    assert.equal(a.getAttribute('data-tip'), 'https://example.com/docs');
    assert.equal(a.getAttribute('title'), null, 'the native title is gone');
    assert.equal(marks(a).length, 1, 'one mark per link');
    assert.equal(a.querySelector('.ext-mark').getAttribute('aria-hidden'), 'true');
    assert.ok(a.querySelector('.ext-mark svg path'), 'the mark draws the shared glyph');
  }
});

test('renderInto leaves internal, fragment, file, and mailto links unmarked', () => {
  const root = document.createElement('div');
  renderInto(root, [
    '[same origin](http://localhost/page)',
    '[app route](/api/files?path=%2Fw%2Fa.txt)',
    '[a file](notes.txt:3)',
    '[mail](mailto:a@b.c)',
  ].join('\n\n'), { conversationId: 'c1' });
  assert.equal(marks(root).length, 0, 'no external marks');
  for (const a of anchors(root)) assert.equal(a.getAttribute('data-tip'), null, `${a.getAttribute('href')} got a destination tip`);
});

test('renderUserInto marks the owner profile the same way', () => {
  const root = document.createElement('div');
  renderUserInto(root, 'read [this](https://blog.test/post) later', [], { conversationId: 'c1' });
  const a = anchors(root).find((x) => (x.getAttribute('href') || '').includes('blog.test'));
  assert.ok(a, 'the link rendered');
  assert.equal(a.getAttribute('data-tip'), 'https://blog.test/post');
  assert.equal(marks(a).length, 1);
});

// ---------- ExternalLink ----------

function mountLink(props) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ExternalLink} ...${props}>label</${ExternalLink}>`, host);
  return host;
}

test('ExternalLink marks a cross-origin href and keeps the anchor\'s own behavior', () => {
  const host = mountLink({ href: 'https://example.com/x', class: 'text-accent' });
  const a = host.querySelector('a');
  assert.equal(a.getAttribute('href'), 'https://example.com/x');
  assert.equal(a.getAttribute('data-tip'), 'https://example.com/x');
  assert.equal(a.getAttribute('target'), '_blank');
  assert.equal(a.getAttribute('rel'), 'noopener noreferrer');
  assert.ok(a.className.includes('text-accent'));
  assert.equal(a.textContent, 'label');
  assert.equal(marks(a).length, 1);
  assert.equal(a.querySelectorAll('.ext-mark').length, 1, 'one mark, not a double');
});

test('ExternalLink stays a plain anchor for internal, fragment, and mailto hrefs', () => {
  for (const href of ['#/settings/models', 'mailto:a@b.c', '/api/files?path=%2Fw%2Fa.txt', 'notes.txt']) {
    const host = mountLink({ href });
    const a = host.querySelector('a');
    assert.equal(a.getAttribute('data-tip'), null, `${href} got a tip`);
    assert.equal(marks(a).length, 0, `${href} got a mark`);
    render(null, host);
    host.remove();
  }
});

test('ExternalLink passes a caller\'s rel through', () => {
  const host = mountLink({ href: 'https://example.com/x', rel: 'noreferrer' });
  assert.equal(host.querySelector('a').getAttribute('rel'), 'noreferrer');
});

// ---------- routeExternalClick ----------

const clickEv = (opts = {}) => {
  const e = new Ev('click', { bubbles: true });
  e.button = opts.button ?? 0;
  for (const k of ['ctrlKey', 'metaKey', 'shiftKey', 'altKey']) if (opts[k]) e[k] = true;
  if (opts.prevented) e.preventDefault();
  return e;
};

const fakeAnchor = (href, attrs = {}) => {
  const a = doc.createElement('a');
  a.setAttribute('href', href);
  for (const [k, v] of Object.entries(attrs)) a.setAttribute(k, v);
  doc.body.appendChild(a);
  return a;
};

test('routeExternalClick takes only an unmodified primary click on a real external href', () => {
  setUA(DESKTOP_UA);
  const a = fakeAnchor('https://example.com/x');
  const e = clickEv();
  e.target = a;
  assert.equal(routeExternalClick(e, a.getAttribute('href')), true);
  assert.equal(e.defaultPrevented, true);
  assert.deepEqual(room('c1').pendingBrowserURL, { url: 'https://example.com/x' });
});

test('routeExternalClick declines core web, modifiers, middle click, prevented default, download, and internal hrefs', () => {
  const href = 'https://example.com/x';
  // Core web keeps the browser's own anchors.
  setUA(WEB_UA);
  const a = fakeAnchor(href);
  assert.equal(routeExternalClick(clickEv(), href), false);
  // Desktop declines every non-primary or modified activation.
  setUA(DESKTOP_UA);
  for (const opts of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }, { button: 2 }, { prevented: true }]) {
    const e = clickEv(opts);
    e.target = a;
    assert.equal(routeExternalClick(e, href), false, JSON.stringify(opts));
    assert.equal(e.defaultPrevented, opts.prevented === true, JSON.stringify(opts));
  }
  // A download is never hijacked, and internal destinations are not external.
  const dl = fakeAnchor(href, { download: '' });
  const e1 = clickEv(); e1.target = dl;
  assert.equal(routeExternalClick(e1, href), false);
  for (const internal of ['#/c/c1', '/api/files?path=%2Fw%2Fa.txt', 'mailto:a@b.c', 'http://localhost/x']) {
    assert.equal(routeExternalClick(clickEv(), internal), false, internal);
  }
});

test('the delegated document click routes an external anchor on the desktop only', () => {
  setUA(DESKTOP_UA);
  const r = room('c1');
  const a = fakeAnchor('https://routed.test/page');
  const e = clickEv();
  a.dispatchEvent(e);
  assert.equal(e.defaultPrevented, true);
  assert.deepEqual(r.pendingBrowserURL, { url: 'https://routed.test/page' });
  // A same-origin anchor in the same document is left alone.
  const b = fakeAnchor('http://localhost/inner');
  const e2 = clickEv();
  b.dispatchEvent(e2);
  assert.equal(e2.defaultPrevented, false);
});

// ---------- requestBrowserURL ----------

test('requestBrowserURL lands on the room on screen, the last thread, or the home draft — never a minted room', () => {
  // The chat view's own room.
  state.route = { view: 'chat', id: 'c1' };
  requestBrowserURL('https://one.test/');
  assert.deepEqual(room('c1').pendingBrowserURL, { url: 'https://one.test/' });
  // The latest request wins.
  requestBrowserURL('https://two.test/');
  assert.deepEqual(room('c1').pendingBrowserURL, { url: 'https://two.test/' });
  // Elsewhere it goes to the last thread visited.
  state.route = { view: 'settings' };
  state.lastRoomId = 'c_last';
  requestBrowserURL('https://three.test/');
  assert.deepEqual(room('c_last').pendingBrowserURL, { url: 'https://three.test/' });
  assert.equal(location.hash, '#/c/c_last');
  // With no thread visited it is the home draft, still no minted room.
  state.route = { view: 'settings' };
  state.lastRoomId = '';
  state.rooms = {};
  requestBrowserURL('https://four.test/');
  assert.deepEqual(freshRoom().pendingBrowserURL, { url: 'https://four.test/' });
  assert.equal(location.hash, '#/');
  assert.deepEqual(Object.keys(state.rooms), ['new'], 'no conversation was minted for the link');
});

// ---------- Desktop click → thread browser ----------

let browser;
function Probe({ room: r }) {
  useStore();
  const pane = r.pane || null;
  const setPane = (p) => { if (p) r.paneLast = p; r.pane = p || null; emit(); };
  browser = useBrowser(r, pane, setPane);
  return pane === 'browser'
    ? html`<${BrowserPanel} room=${r} browser=${browser} />`
    : html`<div data-pane=${pane || 'none'}></div>`;
}

function mountRoom(r) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} room=${r} />`, host);
  return { host, done: () => { render(null, host); host.remove(); } };
}

const browserMocks = (post) => ({
  'POST /api/conversations/': post,
  'GET /api/conversations/c1/browser': { open: false, page: null },
  'GET /api/browser/install': { missing: false },
  'GET /api/browser/profiles': { data: [] },
});

test('a desktop click on an external link POSTs the thread browser and shows its panel', async () => {
  setUA(DESKTOP_UA);
  mockApi(browserMocks({ open: true, page: { url: 'https://example.com/docs', title: 'Docs', width: 1280, height: 800 }, native: false, profile: 'default', tabs: null, device: null }));
  const r = room('c1');
  const { host, done } = mountRoom(r);
  try {
    const a = fakeAnchor('https://example.com/docs');
    const e = clickEv();
    a.dispatchEvent(e);
    assert.equal(e.defaultPrevented, true, 'the click was taken over');
    const post = await until(() => calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser'), 'the browser start POST');
    assert.deepEqual(post.body, { url: 'https://example.com/docs' });
    assert.equal(r.pendingBrowserURL, null, 'the one-shot request was spent');
    await until(() => r.pane === 'browser', 'the browser pane');
    // The panel's live view connects and shows the address bar.
    const sock = await until(() => sockets.find((s) => s.url.includes('/browser/ws')), 'the live socket');
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve({ type: 'state', page: { url: 'https://example.com/docs', width: 1280, height: 800, loading: false }, device: { preset: 'desktop', width: 1280, height: 800 }, lease: { controller: 'v1', agentLock: false }, profile: 'default' });
    await until(() => host.querySelector('#browser-address'), 'the browser panel');
    assert.equal(opened.length, 0, 'a handled desktop click never falls back to a host window');
  } finally { done(); }
});

test('a browser start that fails shows the panel error and never falls back', async () => {
  setUA(DESKTOP_UA);
  mockApi(browserMocks([500, { code: 'browser_unavailable', detail: 'no browser runtime' }]));
  const r = room('c1');
  const { host, done } = mountRoom(r);
  try {
    const a = fakeAnchor('https://example.com/docs');
    a.dispatchEvent(clickEv());
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser'), 'the browser start POST');
    await until(() => host.textContent.includes('Could not open the browser'), 'the start error');
    assert.match(host.textContent, /no browser runtime/);
    assert.equal(opened.length, 0);
    assert.equal(location.hash, '', 'no navigation happened');
  } finally { done(); }
});

test('on core web the same click is not intercepted and no browser request flies', async () => {
  setUA(WEB_UA);
  mockApi(browserMocks({ open: true, page: null }));
  const r = room('c1');
  const { done } = mountRoom(r);
  try {
    const a = fakeAnchor('https://example.com/docs');
    const e = clickEv();
    a.dispatchEvent(e);
    assert.equal(e.defaultPrevented, false, 'core web keeps the anchor default');
    await sleep(50);
    assert.equal(calls.some((c) => c.method === 'POST'), false, 'no browser start');
    assert.equal(r.pendingBrowserURL, null);
    assert.equal(r.pane !== 'browser', true);
  } finally { done(); }
});

test('a link request waits for view hydration, then opens Browser over the saved pane', async () => {
  setUA(DESKTOP_UA);
  mockApi(browserMocks({ open: true, page: { url: 'https://hydro.test/', title: 'H', width: 1280, height: 800 }, native: false, profile: 'default', tabs: null, device: null }));
  const r = room('c1');
  // The kept view is still in flight; it saved the Files pane.
  r.view = { ready: false, sent: '', timer: 0 };
  applyView(r, { pane: 'files' }, true);
  r.pendingBrowserURL = { url: 'https://hydro.test/' };
  const { host, done } = mountRoom(r);
  try {
    await sleep(40);
    assert.equal(calls.some((c) => c.method === 'POST'), false, 'started before the view hydrated');
    assert.equal(r.pane, 'files', 'the saved pane still shows while the request waits');
    // Hydration lands: the restore is done, so the link\'s selection is
    // the last word and cannot be overwritten.
    r.view.ready = true;
    emit();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/c1/browser'), 'the browser start POST');
    assert.equal(r.pane, 'browser');
    const sock = await until(() => sockets.find((s) => s.url.includes('/browser/ws')), 'the live socket');
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve({ type: 'state', page: { url: 'https://hydro.test/', width: 1280, height: 800, loading: false }, device: { preset: 'desktop', width: 1280, height: 800 }, lease: { controller: 'v1', agentLock: false }, profile: 'default' });
    await until(() => host.querySelector('#browser-address'), 'the browser panel');
  } finally { done(); }
});

test('a draft link waits out a sending draft and opens the minted thread id', async () => {
  setUA(DESKTOP_UA);
  mockApi(browserMocks({ open: true, page: { url: 'https://draft.test/', title: 'D', width: 1280, height: 800 }, native: false, profile: 'default', tabs: null, device: null }));
  const r = freshRoom();
  r.pendingBrowserURL = { url: 'https://draft.test/' };
  r.pendingOpen = { requestId: 'req-1', kind: 'send' };
  const { done } = mountRoom(r);
  try {
    await sleep(40);
    assert.equal(calls.some((c) => c.method === 'POST'), false, 'started while the draft was sending');
    assert.notEqual(r.pane, 'browser');
    // The first send mints the thread: the room gets its id and the busy
    // flag lifts, and the queued link opens on that final id.
    r.id = 'c_mint';
    r.pendingOpen = null;
    emit();
    const post = await until(() => calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/c_mint/browser'), 'the browser start on the minted id');
    assert.deepEqual(post.body, { url: 'https://draft.test/' });
    await until(() => r.pane === 'browser', 'the browser pane');
  } finally { done(); }
});

test('queued link URLs serialize: A then C start, B is dropped, and A\'s late error never shows', async () => {
  setUA(DESKTOP_UA);
  const gates = {};
  let releaseA;
  let releaseC;
  gates['https://a.test/'] = new Promise((res) => { releaseA = () => res([500, { code: 'x', detail: 'A failed' }]); });
  gates['https://c.test/'] = new Promise((res) => { releaseC = () => res({ open: true, page: { url: 'https://c.test/', title: 'C', width: 1280, height: 800 }, native: false, profile: 'default', tabs: null, device: null }); });
  mockApi({
    'POST /api/conversations/': (call) => gates[call.body?.url] ?? [500, { detail: 'unscripted ' + call.body?.url }],
    'GET /api/conversations/c1/browser': { open: false, page: null },
    'GET /api/browser/install': { missing: false },
  });
  const r = room('c1');
  const { done } = mountRoom(r);
  try {
    r.pendingBrowserURL = { url: 'https://a.test/' };
    emit();
    await until(() => calls.some((c) => c.method === 'POST' && c.body?.url === 'https://a.test/'), 'A in flight');
    // B then C queue while A is out — only the newest survives.
    r.pendingBrowserURL = { url: 'https://b.test/' };
    emit();
    r.pendingBrowserURL = { url: 'https://c.test/' };
    emit();
    // A fails late: its error lands, then C starts — B never flies.
    releaseA();
    await until(() => calls.some((c) => c.method === 'POST' && c.body?.url === 'https://c.test/'), 'C in flight');
    const posts = calls.filter((c) => c.method === 'POST').map((c) => c.body.url);
    assert.deepEqual(posts, ['https://a.test/', 'https://c.test/'], 'A then C; B was dropped');
    await until(() => browser.linkStart?.url === 'https://c.test/', 'C is the pending start');
    assert.equal(browser.linkStart.error, '');
    await sleep(30);
    assert.equal(state.toasts.some((t) => t.message.includes('Could not open')), false, 'A\'s late error surfaced');
    releaseC();
    await until(() => browser.linkStart === null, 'C settled');
    assert.equal(browser.open, true, 'the panel shows the browser C opened');
    assert.equal(browser.page?.url, 'https://c.test/');
    assert.equal(r.pane, 'browser');
    assert.equal(opened.length, 0);
  } finally { done(); }
});

test('a link start refused while the browser is open toasts; the live panel shows no start-form error', async () => {
  setUA(DESKTOP_UA);
  state.toasts = [];
  mockApi({
    'POST /api/conversations/': [500, { code: 'browser_unavailable', detail: 'no browser runtime' }],
    'GET /api/conversations/c1/browser': { open: true, page: { url: 'https://live.test/', title: 'Live', width: 1280, height: 800 }, native: false, profile: 'default', tabs: null, device: null },
    'GET /api/browser/install': { missing: false },
    'GET /api/browser/profiles': { data: [] },
  });
  const r = room('c1');
  r.pane = 'browser';
  const { host, done } = mountRoom(r);
  try {
    const sock = await until(() => sockets.find((s) => s.url.includes('/browser/ws')), 'the live socket');
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve({ type: 'state', page: { url: 'https://live.test/', width: 1280, height: 800, loading: false }, device: { preset: 'desktop', width: 1280, height: 800 }, lease: { controller: 'v1', agentLock: false }, profile: 'default' });
    await until(() => host.querySelector('#browser-address'), 'the live panel');
    r.pendingBrowserURL = { url: 'https://refused.test/' };
    emit();
    await until(() => calls.some((c) => c.method === 'POST' && c.body?.url === 'https://refused.test/'), 'the refused start');
    const toast = await until(() => state.toasts.find((t) => t.kind === 'error' && t.message.includes('Could not open the browser')), 'the refusal toast');
    assert.match(toast.message, /no browser runtime/);
    await sleep(30);
    assert.equal(host.textContent.includes('Could not open the browser'), false, 'the live panel showed the start-form error');
    assert.equal(opened.length, 0);
  } finally { done(); }
});

// ---------- terminal links ----------

// The xterm surface under test is the wiring, not the grid: a stub
// Terminal captures the options useXterm hands it, and a stub addon
// captures the handler and hover callbacks it is built with.
const terms = [];
const addons = [];
class FakeTerm {
  constructor(opts) {
    this.opts = opts;
    this.cols = 80;
    this.rows = 24;
    terms.push(this);
  }
  open() {}
  dispose() {}
  write() {}
  focus() {}
  resize(c, r) { this.cols = c; this.rows = r; }
  onData() {}
  onResize() {}
  loadAddon() {}
}
class FakeAddon {
  constructor(handler, opts) { this.handler = handler; this.opts = opts; addons.push(this); }
  activate() {}
  dispose() {}
}

function TermProbe() {
  const box = useRef(null);
  useXterm(box, '/api/conversations/c1/terminal', {}, 0, 'failed');
  return html`<div ref=${box}></div>`;
}

function mountTerm() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TermProbe} />`, host);
  return { host, done: () => { render(null, host); host.remove(); } };
}

const termEvent = () => ({ button: 0, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, clientX: 30, clientY: 40 });

const stubTerm = () => {
  window.Terminal = FakeTerm;
  window.WebLinksAddon = { WebLinksAddon: FakeAddon };
  globalThis.getComputedStyle = () => ({ getPropertyValue: () => '' });
  globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
};
const unstubTerm = () => { window.Terminal = undefined; window.WebLinksAddon = undefined; };

test('the terminal link handlers route an external URL on the desktop and keep their own fallbacks elsewhere', async () => {
  stubTerm();
  const { done } = mountTerm();
  try {
    await until(() => terms.length === 1 && addons.length === 1, 'the terminal and its link addon');
    const linkHandler = terms[0].opts.linkHandler;
    assert.ok(linkHandler?.activate, 'OSC 8 links get a handler, not an absent default');
    const r = room('c1');
    // Desktop: the click is taken and the room asks for its browser pane.
    setUA(DESKTOP_UA);
    const e1 = termEvent();
    linkHandler.activate(e1, 'https://term.test/x');
    assert.equal(e1.defaultPrevented, true);
    assert.deepEqual(r.pendingBrowserURL, { url: 'https://term.test/x' });
    assert.equal(opened.length, 0, 'no window.open for a handled link');
    // The web-links addon's handler is the same route.
    r.pendingBrowserURL = null;
    addons[0].handler(termEvent(), 'https://addon.test/y');
    assert.deepEqual(r.pendingBrowserURL, { url: 'https://addon.test/y' });
    // Core web: the addon link keeps its window.open; an event already
    // prevented opens nothing.
    setUA(WEB_UA);
    r.pendingBrowserURL = null;
    addons[0].handler(termEvent(), 'https://core.test/z');
    assert.deepEqual(opened, [['https://core.test/z', '_blank', 'noopener']]);
    const prevented = termEvent();
    prevented.preventDefault();
    addons[0].handler(prevented, 'https://blocked.test/');
    assert.equal(opened.length, 1, 'a prevented click opened a window anyway');
    assert.equal(r.pendingBrowserURL, null);
  } finally {
    unstubTerm();
    done();
  }
});

test('an OSC 8 link the router declines keeps the bundled confirm and opener behavior', async () => {
  stubTerm();
  const confirms = [];
  const wins = [];
  globalThis.confirm = (msg) => { confirms.push(msg); return true; };
  globalThis.open = () => { const w = { opener: {}, location: {} }; wins.push(w); return w; };
  const { done } = mountTerm();
  try {
    await until(() => terms.length === 1, 'the terminal');
    const linkHandler = terms[0].opts.linkHandler;
    // Core web: routeExternalClick declines, so the bundled default runs —
    // its confirm text, a blank window, the opener cleared, then the href.
    setUA(WEB_UA);
    linkHandler.activate(termEvent(), 'https://osc.test/page');
    assert.equal(confirms.length, 1);
    assert.match(confirms[0], /Do you want to navigate to https:\/\/osc\.test\/page\?/);
    assert.match(confirms[0], /WARNING: This link could potentially be dangerous/);
    assert.equal(wins.length, 1);
    assert.equal(wins[0].opener, null, 'the opener was not cleared');
    assert.equal(wins[0].location.href, 'https://osc.test/page');
    // A declined confirm opens nothing.
    globalThis.confirm = () => false;
    linkHandler.activate(termEvent(), 'https://no.test/');
    assert.equal(wins.length, 1);
    // Desktop still routes the external OSC 8 link instead of confirming.
    setUA(DESKTOP_UA);
    const e = termEvent();
    linkHandler.activate(e, 'https://desk.test/');
    assert.equal(e.defaultPrevented, true);
    assert.equal(confirms.length, 1, 'the desktop path confirmed anyway');
    assert.deepEqual(room('c1').pendingBrowserURL, { url: 'https://desk.test/' });
  } finally {
    delete globalThis.confirm;
    globalThis.open = (...args) => { opened.push(args); };
    unstubTerm();
    done();
  }
});

test('a hovered terminal link tips only for external URLs, with the mark and canonical address', async () => {
  stubTerm();
  const { done } = mountTerm();
  try {
    await until(() => terms.length === 1 && addons.length === 1, 'the terminal and its link addon');
    const linkHandler = terms[0].opts.linkHandler;
    const ev = termEvent();
    // Internal and non-http destinations get no bubble at all.
    for (const uri of ['http://localhost/inner', '#/c/c1', 'ftp://files.test/x']) {
      linkHandler.hover(ev, uri);
      await sleep(10);
      assert.equal(doc.body.querySelector('[role="tooltip"]'), null, `${uri} showed a tip`);
    }
    // An external one shows the canonical URL and the shared mark; a
    // non-canonical spelling normalizes in the bubble.
    linkHandler.hover(ev, 'HTTPS://Example.COM:443/a/../b?x=1');
    const tip = await until(() => doc.body.querySelector('[role="tooltip"]'), 'the link tooltip');
    assert.match(tip.textContent, /https:\/\/example\.com\/b\?x=1/);
    assert.ok(tip.querySelector('svg'), 'the tooltip carries the external mark');
    linkHandler.leave(ev, 'HTTPS://Example.COM:443/a/../b?x=1');
    await until(() => !doc.body.querySelector('[role="tooltip"]'), 'the tooltip leaving');
    // The addon's hover is the same surface.
    addons[0].opts.hover(termEvent(), 'https://addon.test/h');
    const tip2 = await until(() => doc.body.querySelector('[role="tooltip"]'), 'the addon tooltip');
    assert.match(tip2.textContent, /https:\/\/addon\.test\/h/);
    addons[0].opts.leave(termEvent(), 'https://addon.test/h');
  } finally {
    unstubTerm();
    done();
  }
});
