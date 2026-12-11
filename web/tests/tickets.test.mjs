// "#N" in a message links to the board ticket it names: the project's ticket
// index pages live and archived numbers, rendered prose links only the ones
// that exist, and a click opens the room's board pane on that ticket.
import { calls, mockApi, sockets } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { ticketIndex } = await import('../lib/tickets.js');
const { renderInto } = await import('../lib/markdown.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');
const { BoardPane } = await import('../components/board.js');

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ticketsRoute answers the list endpoint by its query: offset pages, the
// archived flag splits live from archived.
const ticketsRoute = (live, archived) => (call) => {
  const url = new URL(call.url, 'http://x');
  const offset = Number(url.searchParams.get('offset') || 0);
  const isArchived = url.searchParams.get('archived') === '1';
  const all = isArchived ? archived : live;
  const page = all.slice(offset, offset + 200);
  return { tickets: page.map((n) => ({ number: n, ref: '#' + n, title: 't' + n })), total: all.length, counts: null };
};

let ws;
before(() => {
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  ws.sent.length = 0;
  calls.length = 0;
  chat.navigate('#/');
});

test('the index loads live and archived numbers and links only those', async () => {
  mockApi({ 'GET /api/projects/p_idx/tickets': ticketsRoute([10, 42], [7]) });
  const idx = ticketIndex('p_idx');
  assert.equal(idx.has(10), false, 'nothing links before the first load');
  await sleep(20);
  assert.equal(idx.has(10), true);
  assert.equal(idx.has(42), true);
  assert.equal(idx.has(7), true, 'archived tickets link too');
  assert.equal(idx.has(99), false);
  const archivedCall = calls.find((c) => c.url.includes('archived=1'));
  assert.ok(archivedCall, 'the index never asked for archived tickets');
});

test('the index pages until total', async () => {
  const many = Array.from({ length: 250 }, (_, i) => i + 1);
  mockApi({ 'GET /api/projects/p_page/tickets': ticketsRoute(many, []) });
  const idx = ticketIndex('p_page');
  await sleep(30);
  assert.equal(idx.has(250), true, 'ticket 250 beyond the first page never loaded');
  const listCalls = calls.filter((c) => c.url.includes('/api/projects/p_page/tickets') && !c.url.includes('archived'));
  assert.ok(listCalls.length >= 2, 'paging stopped after one page');
});

test('rendered prose links an existing ticket and skips the rest', async () => {
  mockApi({ 'GET /api/projects/p_link/tickets': ticketsRoute([10], []) });
  const idx = ticketIndex('p_link');
  await sleep(20);
  const host = doc.createElement('div');
  renderInto(host, 'lihat #10 dan #99, `code #10`, [x](http://a/#10), abc#10, dan #10 lagi', { ticket: idx });
  const links = [...host.querySelectorAll('a[data-ticket]')];
  assert.equal(links.length, 2, 'only the two real #10 mentions link: ' + host.innerHTML);
  assert.equal(links[0].dataset.ticket, '10');
  assert.equal(links[0].className, 'mention ticket');
  assert.match(links[0].getAttribute('title'), /Open ticket #10/);
  assert.equal(host.textContent.includes('#99'), true, '#99 stays text');
});

test('a click opens the room board pane on the ticket', async () => {
  mockApi({
    'GET /api/projects/p_click/tickets': ticketsRoute([10], []),
    'GET /api/projects/p_click/tickets/': { ticket: { number: 10 }, comments: [], activity: [] },
  });
  const r = chat.room('c_tickets');
  Object.assign(r, {
    id: 'c_tickets',
    messages: [{ id: 'u1', role: 'user', content: 'see #10' }],
    info: { runtime: 'harness', lifecycle: 'idle', projectId: 'p_click' },
    queue: [], hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await sleep(30);
    const a = host.querySelector('a[data-ticket="10"]');
    assert.ok(a, 'the #10 mention never linked');
    const ev = new Ev('click', { bubbles: true });
    ev.button = 0;
    a.dispatchEvent(ev);
    assert.equal(r.pane, 'board');
    assert.equal(r.boardOpen?.ref, '10');
    assert.ok(r.boardOpen?.at > 0);
  } finally { unmount(host); }
});

test('a room without a project links nothing', async () => {
  mockApi({ 'GET /api/projects/': ticketsRoute([10], []) });
  const r = chat.room('c_noproj');
  Object.assign(r, {
    id: 'c_noproj',
    messages: [{ id: 'u1', role: 'user', content: 'see #10' }],
    info: { runtime: 'harness', lifecycle: 'idle' },
    queue: [], hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await sleep(30);
    assert.equal(host.querySelector('a[data-ticket]'), null, 'a projectless room linked a ticket');
  } finally { unmount(host); }
});

test('BoardPane opens the ticket a message link named', async () => {
  mockApi({
    'GET /api/projects/p_open/tickets/7': { ticket: { id: 't7', number: 7, title: 'the ticket' }, comments: [], activity: [], watchers: [] },
    'GET /api/projects/p_open/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/conversations': { data: [] },
  });
  const host = mount(html`<${BoardPane} projectId=${'p_open'} open=${{ ref: '7', at: 1 }} room=${{ id: 'c1', info: { projectId: 'p_open' } }} />`);
  try {
    await sleep(30);
    const detail = calls.find((c) => c.url.includes('/api/projects/p_open/tickets/7'));
    assert.ok(detail, 'the pane never fetched ticket 7');
    assert.match(host.textContent, /the ticket|Ticket|Loading/i);
  } finally { unmount(host); }
});

// ---------- update payloads: omission, empty refusal, clear ----------

const updTicket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Crash on save', body: 'see the trace', kind: 'bug', status: 'todo', priority: 'high',
  labels: ['auth'], files: [], blocked: false, blockedReason: '', archived: false, ownerUnread: false, assignee: null,
  reporter: { kind: 'owner', name: 'owner' },
  createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
  ...over,
});
const updDetail = (t) => ({ ticket: t, comments: [], activity: [], watchers: [] });
const updMount = (at) => {
  state.projectThreads = { p1: [] };
  return mount(html`<${BoardPane} projectId=${'p1'} open=${{ ref: '1', at }} room=${{ id: 'c1', info: { projectId: 'p1' } }} />`);
};
const patches = () => calls.filter((c) => c.method === 'PATCH');
// The shim's selector engine cannot match a quoted attribute value that
// contains a space, so aria-label lookups walk the elements instead.
const byAria = (host, tag, label) => [...host.querySelectorAll(tag)].find((el) => el.getAttribute('aria-label') === label);

test('removing the last label sends clear, and the chip leaves before the answer', async () => {
  let answer;
  mockApi({
    'GET /api/projects/p1/tickets/1': updDetail(updTicket()),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': () => new Promise((resolve) => {
      answer = () => resolve([200, updTicket({ labels: [] })]);
    }),
  });
  const host = updMount(11);
  try {
    await sleep(90);
    const chip = byAria(host, 'button', 'Remove label auth');
    assert.ok(chip, 'the label chip renders');
    chip.click();
    await sleep(10);
    assert.deepEqual(patches().at(-1)?.body, { clear: ['labels'] }, 'the last label leaves through clear, not an empty list');
    assert.ok(!byAria(host, 'button', 'Remove label auth'), 'the optimistic overlay drops the chip before the answer');
    answer();
    await sleep(40);
  } finally { unmount(host); }
});

test('blocking a ticket that has no reason sends only the flag', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': updDetail(updTicket()),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': updTicket({ blocked: true }),
  });
  const host = updMount(12);
  try {
    await sleep(90);
    host.querySelector('button[role="switch"][aria-label="Blocked"]').click();
    await sleep(30);
    assert.deepEqual(patches().at(-1)?.body, { blocked: true }, 'no empty blockedReason rides along');
  } finally { unmount(host); }
});

test('emptying the blocked reason explains instead of sending', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': updDetail(updTicket({ blocked: true, blockedReason: 'waiting on owner' })),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': updTicket({ blocked: true, blockedReason: 'waiting on owner' }),
  });
  const host = updMount(13);
  try {
    await sleep(90);
    const input = byAria(host, 'input', 'Blocked reason');
    assert.ok(input, 'the reason editor renders on a blocked ticket');
    input.value = '';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(10);
    assert.ok(host.textContent.includes('empty reason cannot be saved'), 'the hint explains why nothing saves');
    const enter = new Ev('keydown', { bubbles: true });
    enter.key = 'Enter';
    input.dispatchEvent(enter);
    await sleep(10);
    assert.equal(patches().length, 0, 'an empty reason is never sent');
  } finally { unmount(host); }
});

test('emptying the description sends clear body, not an empty string', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': updDetail(updTicket()),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': updTicket({ body: '' }),
  });
  const host = updMount(14);
  try {
    await sleep(90);
    [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Edit').click();
    await sleep(10);
    const area = host.querySelector('textarea[aria-label="Description"]');
    assert.ok(area, 'the editor opens');
    area.value = '';
    area.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(10);
    [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click();
    await sleep(30);
    assert.deepEqual(patches().at(-1)?.body, { clear: ['body'] }, 'the emptied description leaves through clear');
  } finally { unmount(host); }
});
