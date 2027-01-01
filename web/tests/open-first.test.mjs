// NusaShell opened with no address of its own lands on NusaBoss. Any address,
// '#/' (New thread) included, is kept, and an install that cannot show
// NusaBoss yet keeps the New thread screen with its setup wizard.
import { mockApi, sleep } from './env.mjs';
import { installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');

const BOSS = { enabled: true, conversationId: 'c_boss', watchRoomId: 'c_watch', heartbeat: { on: true, interval: '30m0s' }, incidents: [], deliveries: [], sources: [] };
const API = { data: [{ id: 'p1', name: 'API', enabled: true, models: [{ id: 'm1' }] }] };
const serve = (over = {}) => mockApi({
  'GET /api/conversations/c_boss/messages': { messages: [], effectiveStart: 0, total: 0 },
  'GET /api/conversations/c_boss': { id: 'c_boss', title: 'NusaBoss', resident: true, workspace: '' },
  'GET /api/boss': BOSS,
  'GET /api/providers': API,
  'GET /api/agents': { data: [] },
  ...over,
});
const open = async (hash, over) => {
  history.replaceState(null, '', '/' + hash);
  serve(over);
  chat.start();
  const first = state.route.view;
  await sleep(40);
  return first;
};

beforeEach(() => {
  state.boss = null;
  state.bossLoad = { status: 'loading', error: null };
  state.providers = { items: [], status: 'idle', error: null };
  state.agents = { items: [], status: 'idle', error: null };
  state.rooms = {};
});

test('the bare address opens NusaBoss, and never New thread on the way', async () => {
  assert.equal(await open(''), 'opening');
  assert.equal(state.route.view, 'chat');
  assert.equal(state.route.id, 'c_boss');
  assert.equal(location.hash, '#/c/c_boss');
});

test('an address is kept, New thread included', async () => {
  await open('#/');
  assert.equal(state.route.view, 'home');
  await open('#/settings/boss');
  assert.equal(state.route.view, 'settings');
});

test('a new install opens on New thread, where its setup is', async () => {
  await open('', { 'GET /api/providers': { data: [] } });
  assert.equal(state.route.view, 'home');
  assert.equal(location.hash, '');
});

test('NusaBoss off, or not answering, opens on New thread', async () => {
  await open('', { 'GET /api/boss': { ...BOSS, enabled: false } });
  assert.equal(state.route.view, 'home');
  state.boss = null;
  await open('', { 'GET /api/boss': [500, { code: 'internal', detail: 'down' }] });
  assert.equal(state.route.view, 'home');
});

test('a screen opened while NusaShell still asks wins', async () => {
  let release;
  const held = new Promise((r) => { release = r; });
  const opening = open('', { 'GET /api/boss': async () => { await held; return BOSS; } });
  chat.navigate('#/settings/boss');
  await opening;
  release();
  await sleep(20);
  assert.equal(state.route.view, 'settings');
  assert.equal(location.hash, '#/settings/boss');
});
