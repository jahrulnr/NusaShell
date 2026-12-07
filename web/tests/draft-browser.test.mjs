// A new thread's browser before the thread exists: the id it is named by is
// minted only when the owner starts a browser, a tab alone names nothing,
// and the id stays out of the view the server keeps.
import { calls, mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { freshRoom } = await import('../lib/chat.js');
const { useBrowser } = await import('../components/browser.js');
const { viewOf } = await import('../lib/views.js');

let browser;
function Probe({ room, pane }) {
  browser = useBrowser(room, pane, () => {});
  return null;
}

function mount(room, pane = null) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} room=${room} pane=${pane} />`, host);
  return () => { render(null, host); host.remove(); };
}

beforeEach(() => {
  state.rooms = {};
  calls.length = 0;
  mockApi({ 'POST /api/conversations/': { open: true, page: null }, 'GET /api/conversations/': { open: false } });
});

test('a draft names its browser when the owner starts one, and keeps that name', async () => {
  const r = freshRoom();
  const done = mount(r);
  try {
    assert.equal(r.draftBrowserId, undefined, 'a draft named a browser before one was started');
    await browser.start('example.com');
    const id = r.draftBrowserId;
    assert.match(id, /^c_[0-9a-f]{32}$/);
    assert.equal(r.id, null, 'starting a browser made the draft a thread');
    const posts = calls.filter((c) => c.method === 'POST');
    assert.deepEqual(posts.map((c) => c.url), [`/api/conversations/${id}/browser`]);
    assert.deepEqual(posts[0].body, { url: 'example.com' });
    await browser.start('example.org');
    assert.equal(r.draftBrowserId, id, 'a second start named another browser');
    assert.equal(calls.filter((c) => c.method === 'POST').at(-1).url, `/api/conversations/${id}/browser`);
  } finally { done(); }
});

test('opening a draft browser tab names nothing and reads no status', async () => {
  const r = freshRoom();
  const done = mount(r, 'browser');
  try {
    await sleep(30);
    assert.equal(r.draftBrowserId, undefined);
    assert.equal(browser.id, '');
    assert.deepEqual(calls.map((c) => `${c.method} ${c.url}`), []);
  } finally { done(); }
});

test('a draft browser id stays out of the view the server keeps', async () => {
  const r = freshRoom();
  const done = mount(r, 'browser');
  try {
    await browser.start('example.com');
    const saved = JSON.stringify(viewOf(r));
    assert.ok(!saved.includes(r.draftBrowserId), `the saved view carries the browser id: ${saved}`);
  } finally { done(); }
});

test('a draft browser does not start while its first send is in flight', async () => {
  const r = freshRoom();
  r.pendingOpen = { requestId: 'req-1' };
  const done = mount(r, 'browser');
  try {
    assert.equal(browser.startBlocked, true);
    assert.equal(await browser.start('example.com'), false);
    assert.equal(calls.some((c) => c.method === 'POST'), false, 'a browser was started while the send was in flight');
    assert.equal(r.draftBrowserId, undefined);
  } finally { done(); }
});

test('a started draft browser is claimed for the owner before the panel shows it', async () => {
  mockApi({ 'POST /api/conversations/': { open: true, page: null }, 'GET /api/conversations/': { open: true, page: null } });
  const r = freshRoom();
  const done = mount(r, 'browser');
  try {
    assert.equal(browser.startBlocked, false);
    await browser.start('example.com');
    assert.equal(browser.claimed.current, true);
    await sleep(20);
    assert.equal(browser.open, true);
  } finally { done(); }
});
