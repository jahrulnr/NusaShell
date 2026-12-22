// The live browser panel's paste and load controls: the owner drives the
// remote tab through the socket, not through the hidden textarea's own keys.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { freshRoom } = await import('../lib/chat.js');
const { BrowserPanel } = await import('../components/browser.js');

function browser() {
  return {
    id: 'c1', open: true, panel: true, page: { url: 'https://example.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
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

async function mountPanel() {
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
    page: { url: 'https://example.test/', width: 1280, height: 800, loading: false },
    device: { preset: 'desktop', width: 1280, height: 800 },
    lease: { controller: 'v1', agentLock: false },
    profile: 'default',
  });
  await until('the driving textarea', () => textarea(host) && labelled(host, 'Reload'));
  return { host, sock, done: () => { render(null, host); host.remove(); } };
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
