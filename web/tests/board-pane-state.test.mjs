// The Board pane's kept slice: sanitizeBoardSlice/boardSlice pure rules,
// the viewOf/applyView round trip through doc.panes.board, and the pane's
// side — kept filters on the first load after remount, the view-ready
// gate, and a gone ticket falling back to the list.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const { defaultFilters } = await import('../lib/board.js');
const { viewOf, applyView } = await import('../lib/views.js');
const { sanitizeBoardSlice, boardSlice } = await import('../lib/board-pane-state.js');
const { BoardPane } = await import('../components/board.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.projectThreads = {};
  state.toasts = [];
});

// until waits, bounded, for the rendered state a check reads.
async function until(check, message = '') {
  for (let t = 0; t < 2000; t += 10) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  const found = check();
  if (!found && message) assert.fail(message);
  return found;
}

// ---------- the pure slice rules ----------

test('B1 sanitizeBoardSlice refuses a non-object slice', () => {
  const d = defaultFilters();
  assert.equal(sanitizeBoardSlice(null, 'p', d), null);
  assert.equal(sanitizeBoardSlice('x', 'p', d), null);
});

test('B2 sanitizeBoardSlice drops another project\'s slice whole', () => {
  assert.equal(sanitizeBoardSlice({ projectId: 'other', ticket: '#7' }, 'p', defaultFilters()), null);
});

test('B3 sanitizeBoardSlice keeps only filter keys whose type matches the defaults', () => {
  const out = sanitizeBoardSlice({
    projectId: 'p',
    filters: { status: 'open', q: 'x', sort: 'recent', unread: true, bogus: 1 },
  }, 'p', defaultFilters());
  // defaults.status is an array, so the string 'open' drops; bogus is unknown.
  assert.deepEqual(out.filters, { q: 'x', sort: 'recent', unread: true });
});

test('B4 sanitizeBoardSlice keeps all-string arrays and drops mixed ones', () => {
  const d = defaultFilters();
  const bad = sanitizeBoardSlice({ projectId: 'p', filters: { status: [1, 'x'] } }, 'p', d);
  assert.equal(bad.filters, undefined, 'a mixed array kept its key');
  const good = sanitizeBoardSlice({ projectId: 'p', filters: { kind: ['bug', 'task'] } }, 'p', d);
  assert.deepEqual(good.filters, { kind: ['bug', 'task'] });
});

test('B5 sanitizeBoardSlice keeps a finite non-negative scroll only', () => {
  const d = defaultFilters();
  assert.equal(sanitizeBoardSlice({ projectId: 'p', scroll: -5 }, 'p', d).scroll, undefined);
  assert.equal(sanitizeBoardSlice({ projectId: 'p', scroll: NaN }, 'p', d).scroll, undefined);
  assert.equal(sanitizeBoardSlice({ projectId: 'p', scroll: 240 }, 'p', d).scroll, 240);
});

// ---------- the view document round trip ----------

// viewRoom is the minimum viewOf/applyView read; info.projectId is what
// paneProjectId resolves for a room with no place params.
const viewRoom = (panes) => ({
  draft: '', refs: [], quotes: [], files: [], recording: null,
  pane: undefined, paneKept: '', browserUrl: '', info: { projectId: 'p1' }, panes,
});

test('B6 viewOf/applyView round-trips a room\'s panes.board', () => {
  const filters = { ...defaultFilters(), preset: 'done', q: 'needle' };
  const raw = { projectId: 'p1', view: { name: 'ticket', ref: '#7' }, filters, scrollTop: 240 };
  const doc = viewOf(viewRoom({ board: raw }));
  assert.deepEqual(doc.panes.board, { projectId: 'p1', ticket: '#7', filters, scroll: 240 });
  const fresh = viewRoom(undefined);
  applyView(fresh, doc, true);
  assert.deepEqual(fresh.panes.board, raw);
});

test('B7 applyView drops a board slice for another project', () => {
  const fresh = viewRoom(undefined);
  applyView(fresh, { panes: { board: { projectId: 'other', ticket: '#7', filters: {}, scroll: 5 } } }, true);
  assert.equal(fresh.panes?.board, undefined, 'another project\'s slice was restored');
});

test('B8 boardSlice answers null for the new-ticket form with nothing else kept', () => {
  assert.equal(boardSlice('p', { view: { name: 'new' }, filters: defaultFilters(), scrollTop: 0 }), null);
  assert.equal(boardSlice('p', { view: { name: 'list' }, filters: defaultFilters(), scrollTop: 0 }), null);
});

test('B9 boardSlice keeps the ticket ref while the detail view is up', () => {
  assert.deepEqual(
    boardSlice('p', { view: { name: 'ticket', ref: '#7' }, filters: defaultFilters(), scrollTop: 0 }),
    { projectId: 'p', ticket: '#7' },
  );
});

// ---------- the pane's side ----------

const boardRoom = (panes, view = { ready: true, sent: '' }) => ({
  id: 'c1', sel: { workspace: '/w' }, info: { projectId: 'p1' }, panes, view,
});
const LIST_EMPTY = { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } };
const mountBoard = (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" room=${r} />`, host);
  return host;
};
const ticketsCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets'));

test('BP1 a filter change survives an unmount: the remount\'s first tickets call carries it', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const r = boardRoom({});
  const host = mountBoard(r);
  await until(() => host.textContent.includes('No tickets yet'), 'the list never rendered');
  const done = [...host.querySelectorAll('button')].find((b) => b.textContent.trim().startsWith('Done'));
  assert.ok(done, 'the Done preset never rendered');
  done.click();
  await until(() => r.panes?.board?.filters?.preset === 'done', 'the filter never reached the room');
  render(null, host);
  const seen = calls.length;
  const again = mountBoard(r);
  await until(() => calls.slice(seen).some((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets')), 'the remount never asked for tickets');
  const first = calls.slice(seen).find((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets'));
  assert.ok(first.url.includes('status=done'), 'the first tickets call after remount used ' + first.url);
  assert.ok(calls.slice(seen).every((c) => !c.url.startsWith('/api/projects/p1/tickets') || c.url.includes('status=done')), 'a tickets call carried the default filters');
  render(null, again);
});

test('BP2 with the view document not ready the pane does not call api.tickets', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const r = boardRoom({}, { ready: false, sent: '' });
  const host = mountBoard(r);
  await sleep(120);
  assert.equal(ticketsCalls().length, 0, 'api.tickets was called before the view was ready');
  r.view.ready = true;
  emit();
  await until(() => ticketsCalls().length > 0, 'the list never loaded once the view was ready');
  render(null, host);
});

test('BP3 a restored ticket that answers 404 falls back to the list with no error', async () => {
  mockApi({
    // The detail route must precede the list prefix: /tickets/9 starts with /tickets.
    'GET /api/projects/p1/tickets/9': [404, { code: 'not_found' }],
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const r = boardRoom({ board: { projectId: 'p1', view: { name: 'ticket', ref: '9' }, filters: {}, scrollTop: 0 } });
  const host = mountBoard(r);
  await until(() => host.textContent.includes('No tickets yet'), 'the gone ticket never fell back to the list');
  assert.equal(host.textContent.includes('Could not'), false, 'an error block showed for a gone ticket');
  await until(() => r.panes?.board?.view?.name === 'list', 'the fallback was never written back');
  render(null, host);
});
