// The live browser panel's paste and load controls: the owner drives the
// remote tab through the socket, not through the hidden textarea's own keys.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { api } = await import('../lib/api.js');
const { freshRoom } = await import('../lib/chat.js');
const { BrowserPanel } = await import('../components/browser.js');

function browser() {
  const b = {
    id: 'c1', open: true, panel: true, page: { url: 'https://example.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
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

async function mountPanel({ connect = true, lease = { controller: 'v1', agentLock: false }, room = { id: 'c1' }, b = browser() } = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const opened = sockets.length;
  render(html`<${BrowserPanel} room=${room} browser=${b} />`, host);
  await until('the live socket', () => sockets.length > opened);
  const sock = sockets.at(-1);
  if (connect) {
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve({
      type: 'state',
      page: { url: 'https://example.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease,
      profile: 'default',
    });
  }
  await until(connect ? 'the browser controls' : 'the connecting address field', () => addressInput(host) && labelled(host, 'Reload'));
  return { host, sock, b, room, done: () => { render(null, host); host.remove(); } };
}

const textarea = (host) => [...host.querySelectorAll('textarea')].find((el) => el.getAttribute('aria-label') === 'Type into the page');
const labelled = (host, label) => [...host.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);
const textButton = (host, text) => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === text);

beforeEach(() => {
  calls.length = 0;
  state.sidebarOpen = false;
  state.toasts = [];
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
  });
});

test('Annotate has a stable tooltip and disables only when the live socket closes', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const annotate = textButton(host, 'Annotate');
    assert.ok(annotate, 'Annotate is missing');
    assert.equal(annotate.getAttribute('title'), 'Mark elements, regions or the page for your next message');
    assert.equal(annotate.getAttribute('disabled'), null, 'Annotate disabled while connected');
    sock.close();
    await until('Annotate to disable with the closed socket', () => textButton(host, 'Annotate')?.getAttribute('disabled') != null);
    assert.equal(textButton(host, 'Annotate')?.getAttribute('title'), 'Mark elements, regions or the page for your next message');
  } finally { done(); }
});

test('socket actions are disabled while the live connection is not open', async () => {
  const { host, done } = await mountPanel({ connect: false });
  try {
    for (const label of ['Back', 'Forward', 'Reload']) {
      assert.ok(labelled(host, label)?.getAttribute('disabled') !== null, `${label} remained enabled while connecting`);
    }
    assert.ok(textButton(host, 'Take over')?.getAttribute('disabled') !== null,
      'Take over remained enabled while connecting');
    labelled(host, 'Browser options').dispatchEvent(new Ev('click'));
    await until('the browser options menu', () => host.querySelector('[role="menu"]'));
    const deviceItems = [...host.querySelectorAll('[role="menuitemradio"]')].filter((el) => el.textContent.includes('Desktop'));
    assert.ok(deviceItems.length > 0, 'Desktop device option missing');
    assert.ok(deviceItems.every((el) => el.getAttribute('disabled') !== null), 'device option remained enabled while connecting');
  } finally { done(); }
});

test('the reload control becomes stop while loading, with the progress bar only then', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    assert.ok(labelled(host, 'Reload'));
    assert.equal(host.querySelector('.browser-loading'), null);
    labelled(host, 'Reload').click();
    assert.equal(sock.sent.at(-1).type, 'reload');

    sock.serve({ type: 'state', page: { url: 'https://example.test/', loading: true }, device: { preset: 'desktop' }, lease: { controller: 'v1', agentLock: false }, profile: 'default' });
    await until('the stop control', () => labelled(host, 'Stop loading'));
    assert.ok(labelled(host, 'Stop loading'));
    assert.ok(host.querySelector('.browser-loading'));
    labelled(host, 'Stop loading').click();
    assert.equal(sock.sent.at(-1).type, 'stop');

    sock.serve({ type: 'state', page: { url: 'https://example.test/', loading: false }, device: { preset: 'desktop' }, lease: { controller: 'v1', agentLock: false }, profile: 'default' });
    await until('the reload control', () => labelled(host, 'Reload'));
    assert.ok(labelled(host, 'Reload'));
    assert.equal(host.querySelector('.browser-loading'), null);
  } finally { done(); }
});

test('Ctrl+V is left for the paste event instead of prevented and sent as a key', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const before = sock.sent.length;
    const ev = new Ev('keydown');
    ev.key = 'v'; ev.ctrlKey = true; ev.metaKey = false; ev.altKey = false; ev.shiftKey = false; ev.isComposing = false;
    textarea(host).dispatchEvent(ev);
    assert.equal(ev.defaultPrevented, false);
    assert.equal(sock.sent.length, before);
  } finally { done(); }
});

test('a text paste sends text, and a file paste sends paste_files as base64', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const text = new Ev('paste');
    text.clipboardData = { files: [], getData: (type) => type === 'text/plain' ? 'hello paste' : '' };
    textarea(host).dispatchEvent(text);
    assert.deepEqual(sock.sent.at(-1), { type: 'text', text: 'hello paste' });

    const file = {
      name: 'shot.png', type: 'image/png', size: 3,
      arrayBuffer: async () => new Uint8Array([1, 2, 3]).buffer,
    };
    const files = new Ev('paste');
    files.clipboardData = { files: [file], getData: () => 'files win' };
    textarea(host).dispatchEvent(files);
    await until('the paste_files frame', () => sock.sent.at(-1)?.type === 'paste_files');
    assert.equal(sock.sent.at(-1).type, 'paste_files');
    assert.deepEqual(sock.sent.at(-1).files, [{ name: 'shot.png', mime: 'image/png', data: 'AQID' }]);
  } finally { done(); }
});

test('a draft thread shows Annotate on its browser id before the first send', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const r = freshRoom();
  r.draftBrowserId = 'c_draft2';
  const opened = sockets.length;
  render(html`<${BrowserPanel} room=${r} browser=${browser({ id: 'c_draft2' })} />`, host);
  try {
    assert.equal(r.id, null, 'the draft is not a thread');
    await until('the live socket', () => sockets.length > opened);
    const sock = sockets.at(-1);
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve({
      type: 'state',
      page: { url: 'https://example.test/', width: 1280, height: 800, loading: false },
      device: { preset: 'desktop', width: 1280, height: 800 },
      lease: { controller: 'v1', agentLock: false },
      profile: 'default',
    });
    await until('the Annotate control', () => textButton(host, 'Annotate'));
    textButton(host, 'Annotate').dispatchEvent(new Ev('click'));
    await until('annotate mode on', () => textButton(host, 'Annotate')?.getAttribute('aria-pressed') === 'true');
  } finally { render(null, host); host.remove(); }
});

const addressInput = (host) => host.querySelector('[id="browser-address"]');
const inputValue = (el) => el?.value ?? el?.getAttribute?.('value');
const stateFrame = (page, lease = { controller: 'v1', agentLock: false }) => ({
  type: 'state', page,
  device: { preset: 'desktop' }, lease, profile: 'default',
});
const enterAddress = async (host, value) => {
  const input = addressInput(host);
  input.dispatchEvent(new Ev('Focus'));
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(20); // Browser input and Enter are separate events; let the controlled value commit.
  const key = new Ev('keydown', { bubbles: true });
  key.key = 'Enter';
  input.dispatchEvent(key);
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
};

test('address bar submits the typed URL through REST while the socket is connecting', async () => {
  let answer;
  mockApi({
    'GET /api/browser/history': { data: [] },
    'POST /api/conversations/c1/browser': () => new Promise((resolve) => { answer = resolve; }),
  });
  const { host, sock, done } = await mountPanel({ connect: false });
  try {
    const target = 'https://typed.test/while-connecting';
    await enterAddress(host, target);
    await until('the REST browser start request', () => calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser')));
    const posts = calls.filter((c) => c.method === 'POST' && c.url.endsWith('/browser'));
    assert.equal(posts.length, 1);
    assert.deepEqual(posts[0].body, { url: target });
    assert.equal(inputValue(addressInput(host)), target, 'the pending address was replaced');
    host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
    await sleep(10);
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url.endsWith('/browser')).length, 1,
      'a second submit started another browser request');
    answer({ open: true, page: { url: target, width: 1280, height: 800 } });
    await sleep(10);
    assert.equal(inputValue(addressInput(host)), target, 'the successful address was replaced before socket state arrived');
    assert.equal(sock.readyState, 0, 'the test must still be in the socket-connecting state');
    sock.open();
    sock.serve({ type: 'hello', viewer: 'v1' });
    sock.serve(stateFrame({ url: 'https://example.test/', width: 1280, height: 800, loading: false }, { controller: '', agentLock: false }));
    await sleep(10);
    assert.equal(inputValue(addressInput(host)), target, 'a stale state frame replaced the successful address');
    sock.serve(stateFrame({ url: target, width: 1280, height: 800, loading: false }, { controller: 'v1', agentLock: false }));
    await until('the live state to confirm the started address', () => inputValue(addressInput(host)) === target);
  } finally { done(); }
});

test('an open socket with nobody driving accepts the address and sends one takeover', async () => {
  mockApi({
    'GET /api/browser/history': { data: [] },
    'POST /api/conversations/c1/browser': { open: true, page: { url: 'https://typed.test/', width: 1280, height: 800 } },
  });
  const { host, sock, done } = await mountPanel({ lease: { controller: '', agentLock: false } });
  try {
    const target = 'https://typed.test/';
    await enterAddress(host, target);
    await until('the single takeover frame', () => sock.sent.some((m) => m.type === 'takeover'));
    await sleep(10);
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url.endsWith('/browser')).length, 1);
    assert.equal(sock.sent.filter((m) => m.type === 'takeover').length, 1, 'takeover was duplicated');
  } finally { done(); }
});

test('a driving address uses one navigate frame and no REST start', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const target = 'https://typed.test/driving';
    await enterAddress(host, target);
    assert.deepEqual(sock.sent.at(-1), { type: 'navigate', url: target });
    assert.equal(calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser')), false);
  } finally { done(); }
});

test('another viewer or an agent lock keeps the address read-only and sends nothing', async () => {
  for (const lease of [
    { controller: 'v2', agentLock: false },
    { controller: '', agentLock: true },
  ]) {
    const { host, sock, done } = await mountPanel({ lease });
    try {
      await enterAddress(host, 'https://blocked.test/');
      assert.equal(sock.sent.length, 0, `socket sent under lease ${JSON.stringify(lease)}`);
      assert.equal(calls.some((c) => c.method === 'POST'), false, `HTTP mutation sent under lease ${JSON.stringify(lease)}`);
    } finally { done(); }
  }
});

test('a refused REST navigation toasts and keeps the typed address', async () => {
  mockApi({
    'GET /api/browser/history': { data: [] },
    'POST /api/conversations/c1/browser': [503, { code: 'browser_unavailable', detail: 'browser is unavailable' }],
  });
  const { host, done } = await mountPanel({ lease: { controller: '', agentLock: false } });
  try {
    const target = 'https://typed.test/fails';
    await enterAddress(host, target);
    await until('the navigation error toast', () => state.toasts.length > 0);
    assert.equal(state.toasts[0].message, 'browser is unavailable');
    assert.equal(inputValue(addressInput(host)), target, 'the failed address was replaced');
  } finally { done(); }
});

test('a start refusal that returns false keeps the typed address instead of clearing it', async () => {
  let starts = 0;
  const b = browser();
  b.start = async () => { starts++; return false; };
  const { host, sock, done } = await mountPanel({ b, lease: { controller: '', agentLock: false } });
  try {
    const target = 'https://typed.test/refused';
    await enterAddress(host, target);
    await until('the refused start result', () => starts === 1);
    sock.serve(stateFrame({ url: 'https://example.test/', width: 1280, height: 800, loading: false }, { controller: '', agentLock: false }));
    await sleep(10);
    assert.equal(inputValue(addressInput(host)), target, 'false start result was treated as success');
  } finally { done(); }
});

test('a draft startBlocked keeps the address read-only and does not submit', async () => {
  const room = { id: null, draftBrowserId: 'c_draft', live: true };
  const b = browser();
  b.id = room.draftBrowserId;
  b.startBlocked = true;
  const { host, sock, done } = await mountPanel({ room, b, lease: { controller: '', agentLock: false } });
  try {
    await enterAddress(host, 'https://blocked.test/draft');
    assert.equal(calls.some((c) => c.method === 'POST'), false);
    assert.equal(sock.sent.length, 0);
  } finally { done(); }
});

test('a failed load keeps the unreachable address in the bar, editable', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame({ url: 'chrome-error://chromewebdata/', error: { url: 'https://down.test/a?b=1', code: 'ERR_CONNECTION_REFUSED' }, loading: false }));
    await until('the failed address', () => inputValue(addressInput(host)) === 'https://down.test/a?b=1');
    assert.equal(host.querySelector('[aria-label="View site information"]'), null, 'an error page shows no site information');
    sock.serve(stateFrame({ url: 'https://example.test/ok', loading: false }));
    await until('the recovered address', () => inputValue(addressInput(host)) === 'https://example.test/ok');
  } finally { done(); }
});

test('a failed load does not overwrite an address being edited', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const input = addressInput(host);
    // The shim's elements lack the on* IDL properties, so Preact keys the
    // handler 'Focusfalse' while a lowercase 'focus' event looks up
    // 'focusfalse' and throws inside its proxy. 'Focus' matches both ways.
    input.dispatchEvent(new Ev('Focus'));
    input.value = 'https://typed.test/';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await until('the typed address', () => inputValue(addressInput(host)) === 'https://typed.test/');
    sock.serve(stateFrame({ url: 'chrome-error://chromewebdata/', error: { url: 'https://down.test/a?b=1', code: 'ERR_CONNECTION_REFUSED' }, loading: false }));
    await sleep(30);
    assert.equal(inputValue(addressInput(host)), 'https://typed.test/', 'the typed address survived the failed-load frame');
  } finally { done(); }
});

test('a paste over the file or byte cap sends nothing and explains itself', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const before = sock.sent.length;
    const big = { name: 'big.bin', type: 'application/octet-stream', size: 20 * 1024 * 1024 + 1, arrayBuffer: async () => { throw new Error('must not be read'); } };
    const ev = new Ev('paste');
    ev.clipboardData = { files: [big], getData: () => '' };
    textarea(host).dispatchEvent(ev);
    await until('the refusal toast', () => state.toasts.length > 0);
    assert.equal(sock.sent.length, before);
    assert.equal(state.toasts[0]?.kind, 'error');
    assert.match(state.toasts[0]?.message || '', /too large/);
  } finally { done(); }
});

const FAILED = { url: 'chrome-error://chromewebdata/', loading: false, canGoBack: true, canGoForward: false, error: { url: 'http://127.0.0.1:9/x', code: 'ERR_CONNECTION_REFUSED' } };

test('Back and Forward follow the page history', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    const off = (label) => labelled(host, label).getAttribute('disabled') !== null;
    assert.deepEqual([off('Back'), off('Forward')], [true, true], 'a page with no history');
    sock.serve(stateFrame({ url: 'https://example.test/2', canGoBack: true, canGoForward: false, loading: false }));
    await until('Back to enable', () => !off('Back'));
    assert.equal(off('Forward'), true);
  } finally { done(); }
});

test('the load error view reloads the page while driving', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame(FAILED));
    await until('the load error view', () => host.querySelector('[role="alert"]'));
    assert.ok(host.querySelector('[role="alert"]').textContent.includes('127.0.0.1:9 refused to connect.'));
    textButton(host, 'Reload').dispatchEvent(new Ev('click'));
    assert.deepEqual(sock.sent.at(-1), { type: 'reload' });
    sock.serve(stateFrame({ ...FAILED, loading: true }));
    await until('Reload to disable during the retry', () => textButton(host, 'Reload').getAttribute('disabled') !== null);
    sock.serve(stateFrame({ url: 'http://127.0.0.1:9/x', loading: false }));
    await until('the page to return', () => !host.querySelector('[role="alert"]'));
  } finally { done(); }
});

test('the load error view retries the failed address when nobody drives, and waits when it cannot', async () => {
  const { host, sock, done } = await mountPanel({ lease: { controller: '', agentLock: false } });
  try {
    sock.serve(stateFrame(FAILED, { controller: 'v2', agentLock: false }));
    await until('a disabled Reload', () => textButton(host, 'Reload') && textButton(host, 'Reload').getAttribute('disabled') !== null);
    sock.serve(stateFrame(FAILED, { controller: '', agentLock: false }));
    await until('an enabled Reload', () => textButton(host, 'Reload').getAttribute('disabled') === null);
    textButton(host, 'Reload').dispatchEvent(new Ev('click'));
    await until('the retry POST', () => calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser')));
    assert.deepEqual(calls.find((c) => c.method === 'POST' && c.url.endsWith('/browser')).body, { url: FAILED.error.url });
  } finally { done(); }
});

test('closing the only tab ends the browser session', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve({ ...stateFrame({ url: 'https://example.test/', loading: false }), tabs: [{ id: 't1', url: 'https://example.test/', title: 'Only', active: true }] });
    await until('the tab', () => labelled(host, 'Close Only'));
    labelled(host, 'Close Only').dispatchEvent(new Ev('click'));
    await until('the DELETE', () => calls.some((c) => c.method === 'DELETE'));
    assert.equal(calls.find((c) => c.method === 'DELETE').url, '/api/conversations/c1/browser');
  } finally { done(); }
});

test('find in page searches while typing, steps with Enter, and clears its marks on close', async () => {
  const answers = [];
  mockApi({
    'POST /api/conversations/c1/browser/find': (c) => { answers.push(c.body); return c.body.query === 'none' ? { matches: 0, active: 0 } : { matches: 12, active: 3 }; },
    'GET /api/browser/profiles': { data: [] },
  });
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame({ url: 'https://example.test/', loading: false }));
    const press = (el, key, extra = {}) => {
      const e = new Ev('keydown');
      Object.assign(e, { key, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...extra });
      el.dispatchEvent(e);
    };
    const open = async () => {
      sock.sent.length = 0;
      labelled(host, 'Browser options').dispatchEvent(new Ev('click'));
      await until('the menu item', () => textButton(host, 'Find in page'));
      textButton(host, 'Find in page').dispatchEvent(new Ev('click'));
      await until('the find row', () => host.querySelector('[role="search"]'));
      return host.querySelector('[role="search"]');
    };
    const row = await open();
    const field = row.querySelector('input');
    const type = (value) => { field.value = value; field.dispatchEvent(new Ev('input')); };
    type('nusa');
    await until('the first search', () => answers.length === 1);
    assert.deepEqual(answers[0], { query: 'nusa', step: 0 });
    await until('the count', () => row.textContent.includes('3 of 12'));
    row.dispatchEvent(new Ev('submit'));
    await until('the next match', () => answers.length === 2);
    press(field, 'Enter', { shiftKey: true });
    await until('the previous match', () => answers.length === 3);
    assert.deepEqual(answers.slice(1).map((a) => a.step), [1, -1]);
    type('none');
    await until('no matches', () => row.textContent.includes('No matches'));
    assert.notEqual(labelled(row, 'Next match').getAttribute('disabled'), null);
    press(field, 'Escape');
    await until('the row to close', () => !host.querySelector('[role="search"]'));
    assert.deepEqual(answers.at(-1), { query: '', step: 0 });
    assert.ok(!sock.sent.some((m) => m.type === 'key'), 'a find key reached the page');
  } finally { done(); }
});

// ---------- document tabs (chapter 2b) ----------

const docPage = { url: '/tmp/x.csv', file: '/tmp/x.csv', loading: false, width: 1280, height: 800 };
const downloadLink = (host) => [...host.querySelectorAll('a')]
  .find((el) => el.getAttribute('aria-label') === 'Download file');

test('a document tab shows its file path, a download control, and remembers the path', async () => {
  const room = { id: 'c1' };
  const { host, sock, done } = await mountPanel({ room });
  try {
    sock.serve(stateFrame(docPage));
    await until('the file path in the address bar', () => inputValue(addressInput(host)) === '/tmp/x.csv');
    const dl = downloadLink(host);
    assert.ok(dl, 'the Download file control is missing');
    const href = dl.getAttribute('href') || '';
    assert.ok(href.includes('/api/conversations/c1/files'), `the download href is ${href}`);
    assert.ok(href.includes('download=1'), `the download href lacks download=1: ${href}`);
    assert.ok(href.includes('path='), `the download href lacks the path: ${href}`);
    await until('the remembered address', () => room.browserUrl === '/tmp/x.csv');
  } finally { done(); }
});

test('Enter on the document tab\'s unchanged path reloads it', async () => {
  mockApi({ 'POST /api/conversations/c1/browser/reload': [200, { data: { open: true, page: docPage } }] });
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame(docPage));
    await until('the file path', () => inputValue(addressInput(host)) === '/tmp/x.csv');
    const sent = sock.sent.length;
    await enterAddress(host, '/tmp/x.csv');
    await until('the reload request', () => calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser/reload')));
    assert.equal(calls.some((c) => c.url.endsWith('/browser/tabs')), false, 'the unchanged path opened a tab');
    assert.equal(sock.sent.slice(sent).some((m) => m.type === 'navigate'), false, 'the path went over the socket as a URL');
  } finally { done(); }
});

test('Enter on another absolute path opens it through the path form, never the url form', async () => {
  mockApi({ 'POST /api/conversations/c1/browser/tabs': [201, { data: { open: true, page: { url: '/other/f.md', file: '/other/f.md' } } }] });
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame(docPage));
    await until('the file path', () => inputValue(addressInput(host)) === '/tmp/x.csv');
    await enterAddress(host, '/other/f.md');
    await until('the tabs request', () => calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser/tabs')));
    const post = calls.find((c) => c.method === 'POST' && c.url.endsWith('/browser/tabs'));
    assert.deepEqual(post.body, { path: '/other/f.md', reuse: true });
    assert.equal(calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser')), false, 'the path went through the url form');
    assert.equal(sock.sent.some((m) => m.type === 'navigate' && m.url === '/other/f.md'), false);
  } finally { done(); }
});

test('a web address still navigates through the socket, never the path form', async () => {
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame(docPage));
    await until('the file path', () => inputValue(addressInput(host)) === '/tmp/x.csv');
    await enterAddress(host, 'https://example.test/next');
    assert.deepEqual(sock.sent.at(-1), { type: 'navigate', url: 'https://example.test/next' });
    assert.equal(calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser/tabs')), false);
  } finally { done(); }
});

test('the load error\'s retry reloads a document tab instead of navigating to the path', async () => {
  mockApi({ 'POST /api/conversations/c1/browser/reload': [200, { data: { open: true } }] });
  const { host, sock, done } = await mountPanel();
  try {
    sock.serve(stateFrame({
      url: 'chrome-error://chromewebdata/', file: '/gone.csv', loading: false,
      error: { url: '/gone.csv', code: 'ERR_ABORTED' }, width: 1280, height: 800,
    }));
    await until('the load error card', () => textButton(host, 'Reload'));
    const sent = sock.sent.length;
    textButton(host, 'Reload').click();
    await until('the reload request', () => calls.some((c) => c.method === 'POST' && c.url.endsWith('/browser/reload')));
    assert.equal(calls.some((c) => c.url.endsWith('/browser/tabs')), false, 'the retry opened a tab');
    assert.equal(sock.sent.slice(sent).some((m) => m.type === 'navigate'), false, 'the retry navigated over the socket');
  } finally { done(); }
});
