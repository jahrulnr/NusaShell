// "Reference in message" (#196 ch.2): the toolbar button, the actions-menu
// item, and the list-row button all run referenceTicket — the same chip a
// drop writes — into the pane's room draft, then tell the host (the phone
// overlay closes on it). A busy composer refuses and only toasts.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');
const { Composer } = await import('../components/composer.js');
const { room, referenceTicket } = await import('../lib/chat.js');
const { ticketCandidate } = await import('../lib/board.js');
const { insertReference } = await import('../lib/references.js');

const t0 = Date.now();
const iso = (s) => new Date(t0 + s * 1000).toISOString();

const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'high', labels: [], blocked: false, blockedManual: false, blockedReason: '',
  blockedBy: [], blocks: [], archived: false, ownerUnread: false,
  assignee: null, reporter: { kind: 'owner', name: 'owner' }, files: [],
  createdAt: iso(0), updatedAt: iso(1),
  ...over,
});

const LIST = { tickets: [ticket(), ticket({ id: 'tk_2', number: 2, ref: '#2', title: 'Second ticket' })], total: 2, counts: { live: 2, archived: 0, unread: 0, byStatus: {} } };
const detailDoc = (t = ticket()) => ({
  ticket: t, comments: [], commentsPage: { total: 0, returned: 0, remaining: 0, hasMore: false },
  activity: [], activityPage: { total: 0, returned: 0, remaining: 0, hasMore: false }, watchers: [],
});

// Detail routes must precede the list route: mockApi matches by prefix and
// "/tickets/1?…" also starts with "/tickets".
const API = {
  'GET /api/projects/p1/tickets/1': detailDoc(),
  'GET /api/projects/p1/tickets/2': detailDoc(ticket({ id: 'tk_2', number: 2, ref: '#2', title: 'Second ticket' })),
  'GET /api/projects/p1/tickets': LIST,
  'GET /api/projects/p1/conversations': [],
};

function mountBoard(r, onReferenced) {
  state.projectThreads = { p1: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} room=${r} onReferenced=${onReferenced} />`, host);
  return host;
}
function mountList(r, onReferenced) {
  state.projectThreads = { p1: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" room=${r} onReferenced=${onReferenced} />`, host);
  return host;
}

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}
const unmount = (host) => { render(null, host); host.remove(); };
const refButtons = (host) => [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Reference in message');

// What a drop of this ticket writes: ticketCandidate through insertReference.
const expected = (t, draft = '') => {
  const at = draft.length;
  return insertReference(draft, at, ticketCandidate(t), []);
};

test('R1 referenceTicket writes the same chip a drop produces', () => {
  mockApi(API);
  const r = room('c_r1');
  r.draft = 'look at this';
  r.refs = [];
  const t = ticket();
  assert.equal(referenceTicket(r, t), true);
  const want = expected(t, 'look at this');
  assert.equal(r.draft, want.text, 'draft matches insertReference output');
  assert.deepEqual(r.refs, want.refs, 'refs match insertReference output');
  assert.equal(r.refs.at(-1).kind, 'ticket');
  assert.equal(r.refs.at(-1).id, t.id);
  assert.equal(r.refs.at(-1).label, '#1');
});

test('R2 a busy composer refuses and keeps the draft', () => {
  mockApi(API);
  const r = room('c_r2');
  r.draft = 'half-written';
  r.refs = [];
  r.live = { turnId: 'turn_x' };
  assert.equal(referenceTicket(r, ticket()), false);
  assert.equal(r.draft, 'half-written', 'draft untouched');
  assert.equal(r.refs.length, 0);
});

test('R3 the toolbar button inserts once and moves focus to the composer', async () => {
  mockApi({ ...API, 'GET /api/commands': { items: [] } });
  const r = room('c_r3');
  let referenced = 0;
  const host = mountBoard(r, () => { referenced++; });
  // The thread's composer mounts beside the pane, as it does in the app.
  const composerHost = doc.createElement('div');
  doc.body.appendChild(composerHost);
  render(html`<${Composer} room=${r} />`, composerHost);
  await until('the ticket toolbar', () => refButtons(host).length > 0);
  await sleep(30); // let the composer finish its mount pass
  // The composer autofocuses on mount in this shim; park focus on the
  // button first so the assertion proves the reference moved it.
  const btn = refButtons(host)[0];
  btn.focus();
  assert.equal(doc.activeElement, btn, 'focus parked on the action');
  btn.click();
  await sleep(30);
  assert.equal(referenced, 1, 'onReferenced fired once');
  assert.equal(r.draft, '#1', 'the #1 reference landed in the draft');
  assert.equal(r.refs.at(-1).kind, 'ticket');
  const ta = composerHost.querySelector('textarea[aria-label="Message"]');
  assert.ok(ta, 'the composer textarea exists');
  assert.equal(doc.activeElement, ta, 'focus moved to the composer');
  unmount(host);
  unmount(composerHost);
});

test('R4 the reference action calls the overlay-close callback once', async () => {
  mockApi(API);
  const r = room('c_r4');
  let referenced = 0;
  const host = mountBoard(r, () => { referenced++; });
  await until('the ticket toolbar', () => refButtons(host).length > 0);
  // The actions-menu item is the second surface on the detail view.
  const menuBtn = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Ticket actions');
  menuBtn.click();
  await until('the menu item', () => [...host.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Reference in message'));
  [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Reference in message').click();
  await sleep(20);
  assert.equal(referenced, 1, 'onReferenced fired once for the menu path');
  assert.equal(r.draft, '#1', 'the menu path wrote the same chip');
  unmount(host);
});

test('R5 the list row button references that row\'s ticket', async () => {
  mockApi(API);
  const r = room('c_r5');
  let referenced = 0;
  const host = mountList(r, () => { referenced++; });
  await until('the rows', () => host.querySelectorAll('[data-ticket-row]').length === 2);
  const row2 = [...host.querySelectorAll('[data-ticket-row]')].find((row) => row.getAttribute('data-ticket-row') === '#2');
  const row = row2.closest('div');
  const btn = [...row.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Reference in message');
  assert.ok(btn, 'the row carries a Reference in message button');
  btn.click();
  await sleep(20);
  assert.equal(referenced, 1);
  assert.ok(r.draft.includes('#2'), 'the row ticket ref landed, got: ' + r.draft);
  assert.equal(r.refs.at(-1).id, 'tk_2');
  unmount(host);
});

test('R6 the drag ref keeps draggable and loses the native title', async () => {
  mockApi(API);
  const r = room('c_r6');
  const host = mountBoard(r, () => {});
  await until('the ticket toolbar', () => refButtons(host).length > 0);
  const grip = [...host.querySelectorAll('span')].find((s) => s.getAttribute('draggable') === 'true' && s.textContent.includes('#1'));
  assert.ok(grip, 'the header ref is draggable');
  assert.equal(grip.getAttribute('title'), null, 'no native title bubble');
  assert.ok(grip.getAttribute('data-tip'), 'the app tooltip carries the hint');
  unmount(host);
});
