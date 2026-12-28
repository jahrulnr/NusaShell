// The Workers tab: paneTabs gating, the sort/group rules, the row's pane
// props, and the activity trigger that reloads a parent's worker set.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// Components pull the Markdown renderer, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { onResourceChange } = await import('../lib/freshness.js');
const chat = await import('../lib/chat.js');
const { paneTabs } = await import('../components/sidepane.js');
const { sortWorkers, groupWorkers } = await import('../components/workers.js');
const { ThreadRow } = await import('../components/sidebar.js');

let ws;

const row = (id, over = {}) => ({
  id, title: id,
  createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  lifecycle: 'idle', ...over,
});

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('paneTabs offers Workers only while the room has workers, and last', () => {
  const ids = (n) => paneTabs('p1', { roots: [] }, n).map((t) => t.id);
  assert.deepEqual(ids(0), ['browser', 'files', 'board', 'terminal']);
  assert.deepEqual(ids(1), ['browser', 'files', 'board', 'terminal', 'workers']);
  assert.deepEqual(ids(2), ['browser', 'files', 'board', 'terminal', 'workers']);
});

test('sortWorkers orders by mode without mutating its input', () => {
  const fixture = [
    row('live', { activeTurnId: 't1', createdAt: '2026-01-02T00:00:00Z', updatedAt: '2026-01-04T00:00:00Z' }),
    row('failed', { lifecycle: 'failed', createdAt: '2026-01-04T00:00:00Z', updatedAt: '2026-01-03T00:00:00Z' }),
    row('interrupted', { lifecycle: 'interrupted', createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z' }),
    row('idle', { lifecycle: 'idle', createdAt: '2026-01-03T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' }),
  ];
  const before = fixture.map((x) => x.id);
  assert.deepEqual(sortWorkers(fixture, 'recent').map((x) => x.id), ['live', 'failed', 'interrupted', 'idle']);
  assert.deepEqual(sortWorkers(fixture, 'oldest').map((x) => x.id), ['interrupted', 'live', 'idle', 'failed']);
  assert.deepEqual(sortWorkers(fixture, 'status').map((x) => x.id), ['live', 'failed', 'interrupted', 'idle']);
  assert.deepEqual(fixture.map((x) => x.id), before, 'the input order is untouched');
});

test('groupWorkers keeps first-seen group order and labels the empty one', () => {
  const sorted = [
    { id: '1', workerGroup: 'a' },
    { id: '2', workerGroup: '' },
    { id: '3', workerGroup: 'a' },
    { id: '4', workerGroup: 'b' },
  ];
  const groups = groupWorkers(sorted);
  assert.deepEqual(groups.map((g) => [g.label, g.items.map((x) => x.id)]), [
    ['a', ['1', '3']],
    ['Ungrouped', ['2']],
    ['b', ['4']],
  ]);
});

test('ThreadRow drops the worker badge and honors onOpen and actions', async () => {
  const opened = [];
  const host = mount(html`<${ThreadRow} thread=${row('w_1', { workerOf: 'c_p' })}
    onOpen=${(id) => opened.push(id)} actions=${false} />`);
  await sleep(10);
  const badge = [...host.querySelectorAll('span')].find((el) => el.textContent.trim() === 'worker');
  assert.equal(badge, undefined, 'the worker badge is gone');
  const more = [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').startsWith('Thread actions'));
  assert.equal(more, undefined, 'actions={false} renders no row menu');
  const hash = location.hash;
  const a = host.querySelector('a');
  assert.ok(a, 'the row is still a link');
  a.click();
  await sleep(0);
  assert.deepEqual(opened, ['w_1'], 'a plain click opens the worker in the pane');
  assert.equal(location.hash, hash, 'the click does not navigate');
  host.remove();
});

test('a worker activity frame reloads the on-screen parent\'s workers', async () => {
  mockApi({
    'GET /api/conversations?workerOf=c_p': [200, {
      data: [row('w_1', { workerOf: 'c_p', workerGroup: 'g' })],
      page: { offset: 0, limit: 1, total: 1, hasMore: false },
    }],
  });
  chat.navigate('#/c/c_p');
  await sleep(80);
  const r = state.rooms.c_p;
  assert.ok(r, 'the parent room exists');
  assert.equal(r.workers.items.length, 1, 'openRoom loaded the worker set');
  calls.length = 0;
  const edges = [];
  const off = onResourceChange('activity', ({ changes }) => { edges.push(...changes.map((c) => c.id)); });
  ws.serve({ type: 'conversation.activity', conversationId: 'w_1', turnId: 't9', payload: { state: 'opened', kind: 'send' } });
  await sleep(40);
  const reloads = calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations?workerOf=c_p');
  assert.equal(reloads.length, 1, 'the activity frame reloaded the parent\'s workers once');
  // The same frame reaches lists outside lib/chat.js, under the room's id.
  await sleep(300);
  off();
  assert.deepEqual(edges, ['w_1']);
});
