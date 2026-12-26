// No change, no write, no emit: a pull or poll that answers exactly what is
// shown must keep the state object it already has and ask for no render.
// The first half covers the store loaders through emitCount(); the second
// drives the automations page's quiet re-read — a resource.changed notice
// stands in for the poll that used to arm an interval — and counts hook
// calls: a component's render runs its hooks, so zero new useState calls
// across a re-read means the identical answer re-rendered nothing.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { hookCalls } from './preact-counted.mjs';
import { state, emitCount } from '../lib/store.js';
import { resourceChanged } from '../lib/freshness.js';
import { loadProjects, loadProviders, loadAgents, loadBoss, loadConversations, loadInfo, room } from '../lib/chat.js';
import { Automations } from '../components/automations.js';

const projectRows = [{ id: 'p1', name: 'alpha', folders: ['/a'], pinned: false, threads: 0 }];

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.projects = { items: [], status: 'loading', error: null };
  state.providers = { items: [], status: 'loading', error: null };
  state.agents = { items: [], status: 'loading', error: null };
  state.boss = null;
  state.bossLoad = { status: 'loading', error: null };
  state.convs = { items: [], total: 0, hasMore: false, status: 'loading', error: null, more: false };
});

test('loadProjects keeps the rows and emits nothing when the answer is unchanged', async () => {
  mockApi({ 'GET /api/projects': { data: projectRows } });
  await loadProjects();
  const items = state.projects.items;
  assert.equal(state.projects.status, 'ready');

  const asked = emitCount();
  await loadProjects();
  assert.equal(emitCount(), asked, 'an identical answer asked for no render');
  assert.equal(state.projects.items, items, 'the rows keep their object');

  mockApi({ 'GET /api/projects': { data: [...projectRows, { id: 'p2', name: 'beta', folders: ['/b'], pinned: false, threads: 0 }] } });
  await loadProjects();
  assert.ok(emitCount() > asked, 'a changed answer emits');
  assert.notEqual(state.projects.items, items, 'changed rows replace the array');
  assert.equal(state.projects.items.length, 2);
});

test('loadProviders keeps the rows and emits nothing when the answer is unchanged', async () => {
  const rows = [{ id: 'or', name: 'OpenRouter', models: [] }];
  mockApi({ 'GET /api/providers': { data: rows } });
  await loadProviders();
  const items = state.providers.items;

  const asked = emitCount();
  await loadProviders();
  assert.equal(emitCount(), asked);
  assert.equal(state.providers.items, items);

  mockApi({ 'GET /api/providers': { data: [{ id: 'or', name: 'OpenRouter renamed', models: [] }] } });
  await loadProviders();
  assert.ok(emitCount() > asked);
  assert.notEqual(state.providers.items, items);
});

test('loadAgents keeps the rows and emits nothing when the answer is unchanged', async () => {
  const rows = [{ id: 'devin', name: 'Devin' }];
  mockApi({ 'GET /api/agents': { data: rows } });
  await loadAgents();
  const items = state.agents.items;

  const asked = emitCount();
  await loadAgents();
  assert.equal(emitCount(), asked);
  assert.equal(state.agents.items, items);

  mockApi({ 'GET /api/agents': { data: [] } });
  await loadAgents();
  assert.ok(emitCount() > asked);
  assert.notEqual(state.agents.items, items);
});

test('loadBoss keeps its object and emits nothing when the answer is unchanged', async () => {
  const status = { conversationId: 'c_boss', state: 'idle' };
  mockApi({ 'GET /api/boss': status });
  await loadBoss();
  const boss = state.boss;
  assert.equal(state.bossLoad.status, 'ready');

  const asked = emitCount();
  await loadBoss();
  assert.equal(emitCount(), asked);
  assert.equal(state.boss, boss);

  mockApi({ 'GET /api/boss': { ...status, state: 'checking' } });
  await loadBoss();
  assert.ok(emitCount() > asked);
  assert.notEqual(state.boss, boss);
});

test('loadConversations refresh emits nothing when the page is unchanged', async () => {
  const row = { id: 'c_1', title: 'a thread', projectId: '', pinned: false };
  mockApi({ 'GET /api/conversations': { data: [row], page: { total: 1 } } });
  await loadConversations();
  const items = state.convs.items;
  assert.equal(state.convs.status, 'ready');

  const asked = emitCount();
  await loadConversations();
  assert.equal(emitCount(), asked, 'an unchanged refresh asked for no render');
  assert.equal(state.convs.items, items, 'the rows keep their object');

  mockApi({ 'GET /api/conversations': { data: [{ ...row, title: 'renamed' }], page: { total: 1 } } });
  await loadConversations();
  assert.ok(emitCount() > asked, 'a changed row emits');
  assert.notEqual(state.convs.items, items);
});

const AUTO = {
  id: 'au_1', name: 'Morning brief', prompt: 'hi', agentId: '', providerId: 'or', modelId: 'm1',
  schedule: 'cron', cron: '0 9 * * *', timezone: 'UTC', thread: 'new', projectId: '', notify: null,
  expiresAt: null, enabled: true, expired: false, nextRunAt: '2099-01-01T09:00:00Z', lastRun: null,
  events: [], createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
};

const until = async (ok, message, ms = 2500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

test('an automation notice re-renders nothing when the answer is unchanged', async () => {
  let rows = [AUTO];
  mockApi({ 'GET /api/automations': () => ({ data: rows, timezone: 'UTC' }) });
  state.providers = { status: 'ready', items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'M1' }] }], error: null };
  state.agents = { status: 'ready', items: [], error: null };
  state.projects = { status: 'ready', items: [], error: null };

  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Automations} />`, host);
    await sleep(60);
    assert.ok(host.textContent.includes('Morning brief'), 'the row rendered');
    const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/automations').length;
    const before = reads();

    // A notice earns one quiet re-read; an identical answer keeps the
    // state object and asks for no render.
    hookCalls.useState = 0;
    resourceChanged({ kind: 'automation', id: 'au_1' });
    await until(() => reads() === before + 1, 'the notice did not re-read the list', 3000);
    await sleep(40);
    assert.equal(hookCalls.useState, 0, 'an identical answer re-rendered nothing');

    rows = [{ ...AUTO, name: 'Evening brief' }];
    resourceChanged({ kind: 'automation', id: 'au_1' });
    await until(() => reads() === before + 2, 'the second notice did not re-read', 3000);
    await until(() => host.textContent.includes('Evening brief'), 'the new name never reached the list', 3000);
    assert.ok(hookCalls.useState > 0, 'a changed answer re-renders');
  } finally {
    render(null, host);
    host.remove();
  }
});

// The queue poll re-reads the open room every few seconds while a message waits.
// A read that answers the record as it stands must not render the whole app again.
test('a room read that answers the record as shown emits nothing', async () => {
  const id = 'c_steady';
  const record = { id, title: 'Steady', workspace: '', runtime: 'harness', providerId: 'p', modelId: 'm' };
  mockApi({ [`GET /api/conversations/${id}`]: record });
  const r = room(id);
  await loadInfo(r, { force: true });
  assert.equal(r.infoStatus, 'ready');
  const shown = r.info;

  const asked = emitCount();
  await loadInfo(r, { force: true });
  assert.equal(emitCount(), asked, 'an identical read asked for no render');
  assert.equal(r.info, shown, 'the record keeps its object');

  mockApi({ [`GET /api/conversations/${id}`]: { ...record, title: 'Renamed' } });
  await loadInfo(r, { force: true });
  assert.ok(emitCount() > asked, 'a changed record emits');
  assert.equal(r.info.title, 'Renamed');
});
