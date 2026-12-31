// The agent-page forward: a browser state carrying agentOpened brings the
// thread's pane forward once per page NusaShell opened — on a wide screen
// directly, on a narrow one through a notice whose Open action is the
// owner's own forward, since the pane would cover the chat there.
import { mockApi, calls } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

installDOM();

const { useBrowser } = await import('../components/browser.js');
const { room, emit, useStore } = await import('../lib/chat.js').then(async (chat) => ({ ...chat, emit: (await import('../lib/store.js')).emit, useStore: (await import('../lib/store.js')).useStore }));

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  state.toasts = [];
  dismissToast();
});

// Probe mounts useBrowser the way chat.js does and hands the test the
// hook's answer plus the pane setter's calls.
let browserState;
let panes;
function Probe({ room: r }) {
  useStore();
  const pane = r.pane || null;
  const setPane = (p) => { panes.push(p); if (p) r.paneLast = p; r.pane = p || null; emit(); };
  browserState = useBrowser(r, pane, setPane);
  return null;
}

const agentState = (url, tab = 't2') => ({
  open: true, native: false, page: { url }, tabs: [
    { id: 't1', url: 'http://127.0.0.1:3000/', title: '', active: false, loading: false },
    { id: tab, url, title: '', active: true, loading: false },
  ],
  agentOpened: true,
});

const setup = async () => {
  panes = [];
  state.rooms = {};
  mockApi({ 'GET /api/conversations/c1/browser': { open: false } });
  const r = room('c1');
  mount(html`<${Probe} room=${r} />`);
  await new Promise((resolve) => setTimeout(resolve, 0));
  return r;
};

test('a wide screen brings the pane forward once per agent-opened page', async () => {
  globalThis.matchMedia = () => ({ matches: true });
  const r = await setup();
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, ['browser'], 'the first agentOpened state forwards the pane');
  // The same page seen again — the owner closed the pane, the mark still
  // stands — must not pull it forward a second time.
  r.pane = null;
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, ['browser'], 'the same page does not forward again');
  // A second page the agent opened is a new forward.
  browserState.applyStatus(agentState('http://127.0.0.1:9000/', 't3'));
  assert.deepEqual(panes, ['browser', 'browser'], 'a new agent-opened page forwards again');
});

test('the owner stepping away and back to the marked page does not re-forward', async () => {
  globalThis.matchMedia = () => ({ matches: true });
  await setup();
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, ['browser']);
  // The mark clears when the owner switches tabs, then stands again on
  // the same page: the latch already spent its forward.
  browserState.applyStatus({ open: true, native: false, page: { url: 'http://127.0.0.1:8123/' }, tabs: [{ id: 't2', url: 'http://127.0.0.1:8123/', active: true }], agentOpened: false });
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, ['browser'], 'returning to the same marked page stays quiet');
});

test('a closed session re-arms the forward for the next opened page', async () => {
  globalThis.matchMedia = () => ({ matches: true });
  const r = await setup();
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, ['browser']);
  browserState.applyStatus({ open: false });
  r.pane = null;
  // The browser restarted: same address, fresh tab ids — still a new page.
  browserState.applyStatus(agentState('http://127.0.0.1:8123/', 't1'));
  assert.deepEqual(panes, ['browser', 'browser'], 'a reopened session forwards again');
});

test('a narrow screen gets the notice with an Open action instead of the pane', async () => {
  globalThis.matchMedia = () => ({ matches: false });
  const r = await setup();
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.deepEqual(panes, [], 'the pane stays closed under lg');
  const notice = state.toasts.find((t) => t.message === 'NusaShell opened a page in the Browser tab.');
  assert.ok(notice, 'the notice shows');
  assert.equal(notice.action?.label, 'Open');
  notice.action.run();
  assert.deepEqual(panes, ['browser'], 'Open is the owner’s own forward');
  assert.equal(r.pane, 'browser');
  // Once the owner has been told, the same page does not toast again.
  state.toasts = [];
  dismissToast();
  browserState.applyStatus(agentState('http://127.0.0.1:8123/'));
  assert.equal(state.toasts.length, 0, 'the same page does not notice twice');
});

test('a state without agentOpened never forwards', async () => {
  globalThis.matchMedia = () => ({ matches: true });
  await setup();
  browserState.applyStatus({ open: true, native: false, page: { url: 'http://127.0.0.1:8123/' }, tabs: [{ id: 't2', url: 'http://127.0.0.1:8123/', active: true }], agentOpened: false });
  assert.deepEqual(panes, [], 'an ordinary open session stays put');
});

// The status loader's generic session-open must leave an agent-opened
// page to apply's own forward — the pane on a wide screen, the notice on
// a narrow one — or the pane covers the chat the owner is reading. These
// drive the real async loader: a busy room's mount load and the
// turn-end reload both answer fromTurn.
const busySetup = async (body, wide) => {
  globalThis.matchMedia = () => ({ matches: wide });
  panes = [];
  state.rooms = {};
  state.toasts = [];
  dismissToast();
  mockApi({ 'GET /api/conversations/c1/browser': body });
  const r = room('c1');
  r.live = { turn: 't1' };
  mount(html`<${Probe} room=${r} />`);
  return r;
};

const until = async (cond, what) => {
  for (let i = 0; i < 200 && !cond(); i++) await new Promise((resolve) => setTimeout(resolve, 0));
  assert.ok(cond(), what);
};

const browserPolls = () => calls.filter((c) => c.method === 'GET' && c.url.includes('/api/conversations/c1/browser')).length;
const agentNotice = () => state.toasts.filter((t) => t.message === 'NusaShell opened a page in the Browser tab.');

test('the loader keeps the pane closed on a narrow screen for an agent-opened page', async () => {
  const r = await busySetup(agentState('http://127.0.0.1:8123/'), false);
  await until(() => browserState.open === true, 'the status answer never applied');
  assert.deepEqual(panes, [], 'the generic session-open must not fire for agentOpened');
  assert.equal(agentNotice().length, 1, 'the narrow-screen notice shows once');
  // The turn ends: the loader runs again fromTurn — the same marked page
  // must not toast a second time.
  r.live = null;
  emit();
  await until(() => browserPolls() >= 2, 'the turn-end reload never polled');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(browserPolls(), 2, 'exactly the mount load and the turn-end reload');
  assert.equal(agentNotice().length, 1, 'repeated polling does not duplicate the notice');
  assert.deepEqual(panes, [], 'the pane stays closed throughout');
});

test('the loader forwards once on a wide screen for an agent-opened page', async () => {
  await busySetup(agentState('http://127.0.0.1:8123/'), true);
  await until(() => browserState.open === true, 'the status answer never applied');
  assert.deepEqual(panes, ['browser'], 'the agent-open handler forwards the pane exactly once');
});

test('the loader keeps the generic open for a non-agent session on a wide screen', async () => {
  await busySetup({ open: true, native: false, page: { url: 'http://127.0.0.1:8123/' }, tabs: [{ id: 't2', url: 'http://127.0.0.1:8123/', active: true }], agentOpened: false }, true);
  await until(() => browserState.open === true, 'the status answer never applied');
  assert.deepEqual(panes, ['browser'], 'a turn-started session still opens the pane');
  assert.equal(agentNotice().length, 0, 'a wide screen gets the pane, not the notice');
});

test('the loader notices instead of covering the chat for a non-agent session on a narrow screen', async () => {
  const r = await busySetup({ open: true, native: false, page: { url: 'http://127.0.0.1:8123/' }, tabs: [{ id: 't2', url: 'http://127.0.0.1:8123/', active: true }], agentOpened: false }, false);
  await until(() => browserState.open === true, 'the status answer never applied');
  assert.deepEqual(panes, [], 'the pane stays closed under lg');
  assert.equal(agentNotice().length, 1, 'the narrow-screen notice shows once');
  const notice = agentNotice()[0];
  assert.equal(notice.action?.label, 'Open');
  notice.action.run();
  assert.deepEqual(panes, ['browser'], 'Open is the owner’s own forward');
  // The turn ends: the loader runs again fromTurn — the seen session must
  // not toast a second time.
  r.live = null;
  emit();
  await until(() => browserPolls() >= 2, 'the turn-end reload never polled');
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(agentNotice().length, 1, 'repeated polling does not repeat the notice');
});

test('the loader reads agentOpened through the wrapped state answer', async () => {
  await busySetup({ data: agentState('http://127.0.0.1:8123/') }, false);
  await until(() => browserState.open === true, 'the status answer never applied');
  assert.deepEqual(panes, [], 'a wrapped agentOpened answer gets the notice, not the pane');
  assert.equal(agentNotice().length, 1, 'the narrow-screen notice shows once');
});
