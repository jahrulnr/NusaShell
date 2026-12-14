// "#N" in a message links to the board ticket it names: the project's ticket
// index pages live and archived numbers, rendered prose links only the ones
// that exist, and a click opens the room's board pane on that ticket.
import { calls, mockApi, sockets, sleep as keepAliveSleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, before, beforeEach, test } from 'node:test';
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

afterEach(() => {
  state.confirm?.resolve(false);
  state.confirm = null;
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
    // The manual-block switch lives in the Dependencies disclosure now.
    [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Dependencies'))?.click();
    await sleep(10);
    const toggle = byAria(host, 'button', 'Blocked manually');
    assert.ok(toggle, 'the manual blocked switch renders');
    toggle.click();
    await sleep(30);
    assert.deepEqual(patches().at(-1)?.body, { blocked: true }, 'no empty blockedReason rides along');
  } finally { unmount(host); }
});

test('emptying the blocked reason explains instead of sending', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': updDetail(updTicket({ blocked: true, blockedManual: true, blockedReason: 'waiting on owner' })),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': updTicket({ blocked: true, blockedManual: true, blockedReason: 'waiting on owner' }),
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

// ---------- deleted tickets: every pointer to them dies with them ----------

const waitFor = async (done, message) => {
  for (let i = 0; i < 100; i++) {
    if (done()) return;
    await keepAliveSleep(10);
  }
  assert.fail(message);
};
const confirmDelete = async () => {
  await waitFor(() => state.confirm?.confirm === 'Delete', 'the confirmation never opened');
  const { resolve } = state.confirm;
  state.confirm = null;
  resolve(true);
};

const delTicket = (n) => updTicket({ id: 'tk_' + n, number: n, ref: '#' + n, title: 'Ticket ' + n });
const delPane = (pid, r) => mount(html`<${BoardPane} projectId=${pid} open=${r.boardOpen} room=${r} />`);
const delRoom = (pid, ref) => ({ id: 'c_' + pid, info: { projectId: pid }, boardOpen: ref ? { ref, at: 1 } : undefined });
const rowButton = (host, ref) => [...host.querySelectorAll('[data-ticket-row]')].find((el) => el.getAttribute('data-ticket-row') === ref);
const clickDeleteItem = async (host) => {
  byAria(host, 'button', 'Ticket actions').click();
  await waitFor(() => [...host.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Delete'), 'the actions menu never opened');
  [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Delete').click();
};
const detailCalls = (pid, n) => calls.filter((c) => c.method === 'GET' && c.url.includes(`/api/projects/${pid}/tickets/${n}?seen=1`));

// delBoard answers a three-ticket project whose live set the test shrinks
// through the delete routes; failDelete makes that ref's DELETE answer 500.
const delBoard = (pid, { failDelete = new Set() } = {}) => {
  const live = new Set([1, 2, 3]);
  const rows = [delTicket(1), delTicket(2), delTicket(3)];
  const gone = () => [404, { code: 'not_found', detail: 'gone' }];
  const detail = (n) => () => (live.has(n) ? updDetail(rows[n - 1]) : gone());
  const routes = {};
  for (const n of [1, 2, 3]) routes[`GET /api/projects/${pid}/tickets/${n}`] = detail(n);
  for (const n of [1, 2, 3]) {
    routes[`DELETE /api/projects/${pid}/tickets/${n}`] = () => {
      if (failDelete.has(n)) return [500, { code: 'http_500', detail: 'boom' }];
      live.delete(n);
      return [204, null];
    };
  }
  routes[`GET /api/projects/${pid}/tickets`] = () => ({
    tickets: rows.filter((t) => live.has(t.number)), total: live.size, counts: null,
  });
  return { live, routes };
};

test('deleting the ticket a transcript link opened forgets the link', async () => {
  const { routes } = delBoard('pda');
  mockApi(routes);
  state.projectThreads = { pda: [] };
  const r = delRoom('pda', '0001'); // the transcript writes '#'-less, zero-padded refs
  const host = delPane('pda', r);
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #1 never opened');
    await clickDeleteItem(host);
    await confirmDelete();
    await waitFor(() => rowButton(host, '#2') && !byAria(host, 'button', 'Ticket actions'), 'the list never came back');
    assert.equal(r.boardOpen, undefined, 'the transcript shortcut survived the delete');
    const seen = detailCalls('pda', 1).length;
    assert.ok(seen >= 1, 'the detail was never fetched');
    unmount(host);
    const host2 = delPane('pda', r); // remount: boardOpen is gone, so the list stays
    try {
      await waitFor(() => rowButton(host2, '#2'), 'the list did not survive the remount');
      assert.equal(detailCalls('pda', 1).length, seen, 'reopening the pane refetched the deleted ticket');
    } finally { unmount(host2); }
  } finally { unmount(host); }
});

test('deleting a different ticket keeps the transcript shortcut', async () => {
  const { routes } = delBoard('pdb');
  mockApi(routes);
  state.projectThreads = { pdb: [] };
  const r = delRoom('pdb', '2');
  const host = delPane('pdb', r);
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #2 never opened');
    byAria(host, 'button', 'Back to the list').click();
    await waitFor(() => rowButton(host, '#1'), 'the list never rendered');
    rowButton(host, '#1').click();
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #1 never opened from the list');
    await clickDeleteItem(host);
    await confirmDelete();
    await waitFor(() => rowButton(host, '#2') && !byAria(host, 'button', 'Ticket actions'), 'the list never came back');
    assert.equal(r.boardOpen?.ref, '2', 'deleting #1 cleared the shortcut to #2');
  } finally { unmount(host); }
});

test('bulk delete clears only the shortcut of a ticket it removed', async () => {
  const { routes } = delBoard('pdc', { failDelete: new Set([2]) });
  mockApi(routes);
  state.projectThreads = { pdc: [] };
  const r = delRoom('pdc', '1');
  const host = delPane('pdc', r);
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #1 never opened');
    byAria(host, 'button', 'Back to the list').click();
    await waitFor(() => rowButton(host, '#1'), 'the list never rendered');
    byAria(host, 'button', 'Select #1').click();
    await waitFor(() => byAria(host, 'button', 'Select #1')?.getAttribute('aria-checked') === 'true', 'selection did not render');
    byAria(host, 'button', 'Select #2').click();
    await waitFor(() => byAria(host, 'button', 'Delete selected'), 'the bulk bar never appeared');
    byAria(host, 'button', 'Delete selected').click();
    await confirmDelete();
    await waitFor(() => r.boardOpen === undefined && !rowButton(host, '#1'), 'the deleted row and shortcut stayed');
    assert.ok(rowButton(host, '#2'), 'the failed delete removed its row anyway');
    rowButton(host, '#3').click();
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #3 did not open after the bulk delete');
  } finally { unmount(host); }
});

test('bulk delete keeps the shortcut of a ticket it failed to remove', async () => {
  const { routes } = delBoard('pdd', { failDelete: new Set([2]) });
  mockApi(routes);
  state.projectThreads = { pdd: [] };
  const r = delRoom('pdd', '2');
  const host = delPane('pdd', r);
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #2 never opened');
    byAria(host, 'button', 'Back to the list').click();
    await waitFor(() => rowButton(host, '#1'), 'the list never rendered');
    byAria(host, 'button', 'Select #1').click();
    await waitFor(() => byAria(host, 'button', 'Select #1')?.getAttribute('aria-checked') === 'true', 'selection did not render');
    byAria(host, 'button', 'Select #2').click();
    await waitFor(() => byAria(host, 'button', 'Delete selected'), 'the bulk bar never appeared');
    byAria(host, 'button', 'Delete selected').click();
    await confirmDelete();
    await waitFor(() => !rowButton(host, '#1') && rowButton(host, '#2'), 'the list did not settle after the mixed delete');
    assert.equal(r.boardOpen?.ref, '2', 'the failed delete cleared the shortcut to #2');
  } finally { unmount(host); }
});

test('a ticket gone before it opens returns to the list, not an error', async () => {
  mockApi({
    'GET /api/projects/pde/tickets/1': [404, { code: 'not_found', detail: 'gone' }],
    'GET /api/projects/pde/tickets': { tickets: [delTicket(2)], total: 1, counts: null },
  });
  state.projectThreads = { pde: [] };
  const r = delRoom('pde', '0001');
  const host = delPane('pde', r);
  try {
    await waitFor(() => rowButton(host, '#2'), 'the list never replaced the missing ticket');
    assert.ok(state.toasts.some((t) => t.message === 'This ticket no longer exists.'), 'no gone-toast');
    assert.equal(r.boardOpen, undefined, 'the shortcut to the missing ticket stayed');
    assert.ok(!host.textContent.includes('Could not load'), 'a deleted ticket rendered a retryable error');
  } finally { unmount(host); }
});

test('a ticket deleted elsewhere returns to the list on the board frame', async () => {
  let gone = false;
  mockApi({
    'GET /api/projects/pdf/tickets/1': () => (gone ? [404, { code: 'not_found', detail: 'gone' }] : updDetail(delTicket(1))),
    'GET /api/projects/pdf/tickets': { tickets: [delTicket(2)], total: 1, counts: null },
  });
  state.projectThreads = { pdf: [] };
  const r = delRoom('pdf', '1');
  const host = delPane('pdf', r);
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #1 never opened');
    gone = true;
    ws.serve({ type: 'board.changed', payload: { projectId: 'pdf', ticketId: 'tk_1' } });
    await waitFor(() => rowButton(host, '#2') && !byAria(host, 'button', 'Ticket actions'), 'the list never came back after the remote delete');
    assert.ok(state.toasts.some((t) => t.message === 'This ticket no longer exists.'), 'no gone-toast');
    assert.equal(r.boardOpen, undefined, 'the shortcut to the remotely deleted ticket stayed');
    assert.ok(!host.textContent.includes('Could not load'), 'a deleted ticket rendered a retryable error');
  } finally { unmount(host); }
});

test('a ticket that fails to load keeps its error, shortcut, and retry', async () => {
  let ok = false;
  mockApi({
    'GET /api/projects/pdg/tickets/1': () => (ok ? updDetail(delTicket(1)) : [500, { code: 'http_500', detail: 'boom' }]),
    'GET /api/projects/pdg/tickets': { tickets: [delTicket(2)], total: 1, counts: null },
  });
  state.projectThreads = { pdg: [] };
  const r = delRoom('pdg', '1');
  const host = delPane('pdg', r);
  const retryButton = () => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry');
  try {
    await waitFor(() => retryButton(), 'the error block never rendered');
    assert.ok(host.textContent.includes('Could not load the ticket'), 'the wrong error rendered');
    assert.equal(r.boardOpen?.ref, '1', 'a transient failure cleared the shortcut');
    ok = true;
    retryButton().click();
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'retry never loaded the ticket');
  } finally { unmount(host); }
});

test('a late refresh for the previous ticket cannot replace the active detail', async () => {
  const { routes } = delBoard('pdr');
  let finish;
  routes['PATCH /api/projects/pdr/tickets/1'] = () => new Promise((resolve) => {
    finish = () => resolve(delTicket(1));
  });
  routes['GET /api/projects/pdr/conversations'] = [];
  mockApi(routes);
  state.projectThreads = { pdr: [] };
  const r = delRoom('pdr', '1');
  const host = delPane('pdr', r);
  const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.includes('/api/projects/pdr/tickets') && !c.url.includes('/tickets/'));
  try {
    await waitFor(() => byAria(host, 'button', 'Ticket actions'), 'ticket #1 never opened');
    await waitFor(() => byAria(host, 'button', 'Remove label auth'), 'the label chip never rendered');
    byAria(host, 'button', 'Remove label auth').click();
    await waitFor(() => finish, 'the label patch never fired');
    byAria(host, 'button', 'Back to the list').click();
    await waitFor(() => rowButton(host, '#2'), 'the list never rendered');
    rowButton(host, '#2').click();
    await waitFor(() => byAria(host, 'button', 'Ticket actions') && host.textContent.includes('Ticket 2'), 'ticket #2 never opened');
    const detail1 = detailCalls('pdr', 1).length;
    const lists = listCalls().length;
    finish();
    await waitFor(() => listCalls().length > lists, 'the post-patch list reload never ran');
    await keepAliveSleep(30); // let a stray stale fetch land before judging
    assert.equal(detailCalls('pdr', 1).length, detail1, 'the stale refresh refetched ticket #1');
    assert.ok(host.textContent.includes('Ticket 2') && byAria(host, 'button', 'Ticket actions'), 'the previous ticket replaced the active detail');
  } finally { unmount(host); }
});
