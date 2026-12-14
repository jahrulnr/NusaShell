// Board pane navigation (ticket #196): the list↔ticket Back restore, the
// Recent strip, and previous/next — pure pref/neighbour cases first, then
// the pane mounted through the DOM harness.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { calls, mockApi, sleep } from './env.mjs';

const { RECENT_MAX, recentTickets, recordRecent, neighbour } = await import('../lib/board-nav.js');
const { state } = await import('../lib/store.js');
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { BoardPane } = await import('../components/board.js');

const resetRecents = () => {
  for (const k of Object.keys(state.prefs)) if (k.startsWith('boardRecent:')) delete state.prefs[k];
};

// ---------- pure: recents ----------

test('N-a recordRecent puts the newest first and dedupes by ref', () => {
  resetRecents();
  recordRecent('p1', { ref: '#1', title: 'One' });
  recordRecent('p1', { ref: '#2', title: 'Two' });
  recordRecent('p1', { ref: '#1', title: 'One renamed' });
  assert.deepEqual(recentTickets('p1'), [
    { ref: '#1', title: 'One renamed' },
    { ref: '#2', title: 'Two' },
  ]);
});

test('N-b recordRecent keeps RECENT_MAX entries after more opens', () => {
  resetRecents();
  for (let i = 1; i <= RECENT_MAX + 1; i++) recordRecent('p1', { ref: '#' + i, title: 'T' + i });
  const got = recentTickets('p1');
  assert.equal(got.length, RECENT_MAX);
  assert.equal(got[0].ref, '#' + (RECENT_MAX + 1), 'the newest open leads');
  assert.equal(got.at(-1).ref, '#2', 'the oldest fell off');
});

test('N-c recentTickets is per project', () => {
  resetRecents();
  recordRecent('pa', { ref: '#1', title: 'Alpha' });
  recordRecent('pb', { ref: '#9', title: 'Beta' });
  assert.deepEqual(recentTickets('pa'), [{ ref: '#1', title: 'Alpha' }]);
  assert.deepEqual(recentTickets('pb'), [{ ref: '#9', title: 'Beta' }]);
  assert.deepEqual(recentTickets('pc'), []);
});

test('N-d malformed storage and bad writes read as empty or no-op', () => {
  resetRecents();
  state.prefs['boardRecent:px'] = 'junk';
  assert.deepEqual(recentTickets('px'), []);
  state.prefs['boardRecent:px'] = [{ ref: '#1' }, { title: 'x' }, 'nope', { ref: '#2', title: 'Two' }];
  assert.deepEqual(recentTickets('px'), [{ ref: '#2', title: 'Two' }]);
  recordRecent('px', { ref: '', title: 'x' });
  recordRecent('px', { ref: '#3' });
  assert.deepEqual(recentTickets('px'), [{ ref: '#2', title: 'Two' }], 'bad writes change nothing');
});

// ---------- pure: neighbour ----------

const rows = (...refs) => refs.map((ref, i) => ({ id: 'tk_' + i, ref, title: 'T' + ref }));

test('N-d neighbour walks the loaded list and stops at its ends', () => {
  const list = rows('#1', '#2', '#3');
  assert.equal(neighbour(list, '#2', 1), '#3');
  assert.equal(neighbour(list, '#2', -1), '#1');
  assert.equal(neighbour(list, '#1', -1), '', 'first row has no previous');
  assert.equal(neighbour(list, '#3', 1), '', 'last row has no next');
  assert.equal(neighbour(list, '#9', 1), '', 'a ref outside the list has none');
  assert.equal(neighbour([], '#1', 1), '', 'an empty list has none');
  assert.equal(neighbour(null, '#1', -1), '');
});

// ---------- component: the pane ----------

const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'medium', labels: [], blocked: false, archived: false, ownerUnread: false,
  assignee: null, reporter: { kind: 'owner', name: 'owner' },
  createdAt: new Date(Date.now() - 3600e3).toISOString(), updatedAt: new Date(Date.now() - 60e3).toISOString(),
  ...over,
});

const detailFor = (n, title) => ({
  ticket: ticket({ id: 'tk_' + n, number: n, ref: '#' + n, title: title || 'Ticket ' + n, status: 'todo', kind: 'task' }),
  comments: [], activity: [], watchers: [],
});

const listOf = (specs) => ({
  tickets: specs.map(([n, title], i) => ticket({ id: 'tk_' + n, number: n, ref: '#' + n, title: title || 'Ticket ' + n, status: 'todo', kind: 'task', updatedAt: new Date(Date.now() - i * 1000).toISOString() })),
  total: specs.length,
  counts: { live: specs.length, archived: 0, unread: 0, byStatus: { todo: specs.length } },
});

const LIST60 = listOf(Array.from({ length: 60 }, (_, i) => [i + 1]));

function mockBoard(pid, list) {
  mockApi({
    // The detail route must precede the list prefix: /tickets/4 starts with /tickets.
    ['GET /api/projects/' + pid + '/tickets/']: (call) => {
      const n = Number(call.url.match(/\/tickets\/(\d+)/)?.[1]);
      return detailFor(n, list.tickets?.find((t) => t.number === n)?.title);
    },
    ['GET /api/projects/' + pid + '/tickets']: list,
    ['GET /api/projects/' + pid + '/conversations']: [],
  });
  state.projectThreads = { [pid]: [] };
}

function mount(projectId = 'p1') {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId=${projectId} room=${{ id: 'c1', info: { projectId } }} />`, host);
  return host;
}

const unmount = (host) => { render(null, host); host.remove(); };

async function until(what, ok, tries = 400) {
  for (let i = 0; i < tries; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const row = (host, ref) => host.querySelector(`[data-ticket-row="${ref}"]`);
const rowsEl = (host) => [...host.querySelectorAll('.overflow-y-auto')].find((el) => el.querySelector('[data-ticket-row]'));
const backBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Back to the list');
const navBtn = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label);
const openRow = async (host, ref) => {
  const r = row(host, ref);
  assert.ok(r, 'row ' + ref + ' renders');
  r.focus();
  r.click();
  await until('the ticket detail', () => navBtn(host, 'Next ticket'));
};
const listCalls = (pid) => calls.filter((c) => c.method === 'GET' && c.url.startsWith(`/api/projects/${pid}/tickets?`));
const detailCalls = (pid, n) => calls.filter((c) => c.method === 'GET' && c.url.startsWith(`/api/projects/${pid}/tickets/${n}?`));
const key = (k) => { const e = new Ev('keydown', { bubbles: true }); e.key = k; return e; };

test('N1 Back restores the active row, the loaded rows, and never refetches', async () => {
  resetRecents();
  mockBoard('p1', LIST60);
  const host = mount('p1');
  await until('the ticket rows', () => row(host, '#4'));
  assert.equal(listCalls('p1').length, 1, 'the first load is the only list call so far');
  await openRow(host, '#4');
  backBtn(host).click();
  await until('the list again', () => row(host, '#4'));
  await until('the focus restore', () => doc.activeElement?.getAttribute?.('data-ticket-row') === '#4');
  assert.equal(host.querySelectorAll('[data-ticket-row]').length, 60, 'all loaded rows are back');
  assert.equal(listCalls('p1').length, 1, 'Back made no api.tickets call');
  unmount(host);
});

test('N2 Back restores the scroll position', async () => {
  resetRecents();
  mockBoard('p2', LIST60);
  const host = mount('p2');
  await until('the ticket rows', () => row(host, '#1'));
  const el = rowsEl(host);
  el.scrollTop = 240;
  el.dispatchEvent(new Ev('scroll'));
  await openRow(host, '#1');
  backBtn(host).click();
  await until('the list again', () => row(host, '#1'));
  await until('the scroll restore', () => rowsEl(host).scrollTop === 240, 4000);
  assert.equal(rowsEl(host).scrollTop, 240, 'the rows container scrolls back to 240');
  unmount(host);
});

test('N3 the Recent strip lists the last opened tickets, newest first, and hides on a query', async () => {
  resetRecents();
  mockBoard('p3', listOf([[10, 'Alpha ticket'], [20, 'Beta ticket']]));
  const host = mount('p3');
  await until('the ticket rows', () => row(host, '#10'));
  await openRow(host, '#10');
  backBtn(host).click();
  await until('the list again', () => row(host, '#10'));
  await openRow(host, '#20');
  backBtn(host).click();
  await until('the recent strip', () => [...host.querySelectorAll('span')].some((s) => s.textContent === 'Recent'));
  const strip = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Recent')?.parentElement;
  const labels = [...strip.querySelectorAll('button')].map((b) => b.textContent.trim());
  assert.deepEqual(labels, ['#20 Beta ticket', '#10 Alpha ticket'], 'newest open first');
  const search = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search tickets');
  search.value = 'login';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await until('the strip hiding', () => ![...host.querySelectorAll('span')].some((s) => s.textContent === 'Recent'));
  unmount(host);
});

test('N4 next/previous walk the loaded list and disable at its ends', async () => {
  resetRecents();
  mockBoard('p4', LIST60);
  const host = mount('p4');
  await until('the ticket rows', () => row(host, '#4'));
  await openRow(host, '#4');
  navBtn(host, 'Next ticket').click();
  await until('the next detail', () => detailCalls('p4', 5).length === 1);
  assert.equal(detailCalls('p4', 4).length, 1, 'the opened ticket loaded once');
  backBtn(host).click();
  await until('the list again', () => row(host, '#60'));
  await openRow(host, '#60');
  assert.ok(navBtn(host, 'Next ticket').getAttribute('disabled') != null, 'no next at the last row');
  assert.equal(navBtn(host, 'Previous ticket').getAttribute('disabled'), null, 'previous still works');
  backBtn(host).click();
  await until('the list again', () => row(host, '#1'));
  await openRow(host, '#1');
  assert.ok(navBtn(host, 'Previous ticket').getAttribute('disabled') != null, 'no previous at the first row');
  assert.equal(navBtn(host, 'Next ticket').getAttribute('disabled'), null, 'next still works');
  unmount(host);
});

test('N5 j/k move between tickets unless the owner is typing', async () => {
  resetRecents();
  mockBoard('p5', LIST60);
  const host = mount('p5');
  await until('the ticket rows', () => row(host, '#4'));
  await openRow(host, '#4');
  doc.body.dispatchEvent(key('j'));
  await until('the j move', () => detailCalls('p5', 5).length === 1);
  const area = [...host.querySelectorAll('textarea')].find((t) => t.getAttribute('aria-label') === 'Comment');
  assert.ok(area, 'the comment composer renders');
  area.dispatchEvent(key('j'));
  await sleep(50);
  assert.equal(detailCalls('p5', 6).length, 0, 'j inside the composer does not move');
  unmount(host);
});
