// #464: the sidebar's Automations group is a server-filtered paged
// projection. It sits below Channels, stays out of loose Threads, retries
// without taking the other sections down, and bounds the rows it mounts at
// collection scale.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { resourceChanged, revalidateResources } = await import('../lib/freshness.js');
const {
  loadAutomationRooms,
  resetAutomationRoomsForTest,
  applyRoomInfo,
  removeRoomById,
} = await import('../lib/chat.js');
const { Sidebar } = await import('../components/sidebar.js');

const room = (id, title, extra = {}) => ({ id, title, updatedAt: '2026-12-01T10:00:00Z', pinned: false, links: [], ...extra });
const autoRoom = (n) => room(`c_auto${String(n).padStart(4, '0')}`, `Automation ${n}`, { automationRoom: true });
const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} />`, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const rowsIn = (root) => root ? [...root.querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row')) : [];
const automationList = (host) => host.querySelector('[id="automation-rooms"]')?.querySelector('ul');
const until = async (ok, message, ms = 2500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const textOrder = (root) => {
  const out = [];
  const walk = (n) => {
    if (n.nodeType === 3 && n.textContent.trim()) out.push(n.textContent.trim());
    for (const c of n.childNodes || []) walk(c);
  };
  walk(root);
  return out.join('\n');
};

function reset() {
  state.convs = { items: [], total: 0, hasMore: false, status: 'ready', error: null, more: false };
  state.projects = { items: [], status: 'ready', error: null };
  state.projectThreads = {};
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.threadSearch = { q: '', status: 'idle', rows: [], total: 0, hasMore: false, more: false, error: null };
  state.rooms = {};
  state.boss = null;
  state.deleting = [];
  state.writing = {};
  state.route = { view: 'home' };
  state.toasts = [];
  state.prefs = { ...state.prefs, channelsOpen: undefined, automationRoomsOpen: undefined };
  resetAutomationRoomsForTest();
  mockApi();
}

beforeEach(reset);

test('Automations renders below Channels before Projects and suppresses its rows from loose Threads', async () => {
  const linked = room('c_linked', 'Channel room', { links: [{ channel: 'whatsapp', chatId: '1', key: 'whatsapp:1:', display: 'Ana', since: '2026-12-01T09:00:00Z' }] });
  const auto = room('c_auto', 'Automation daily', { automationRoom: true });
  const plain = room('c_plain', 'Plain room');
  state.channelRooms = { status: 'ready', items: [linked], error: null, total: 1 };
  state.projects = { items: [{ id: 'p_1', name: 'Site', folders: [], threads: 0, pinned: false }], status: 'ready', error: null };
  state.convs = { items: [auto, plain, linked], total: 3, hasMore: false, status: 'ready', error: null, more: false };
  state.automationRooms = { status: 'ready', items: [auto], error: null, total: 1, hasMore: false, more: false, windowStart: 0 };
  const host = mount();
  try {
    const order = textOrder(host);
    for (const [a, b] of [['Channels', 'Automations'], ['Automations', 'Projects'], ['Projects', 'Threads']]) {
      assert.ok(order.indexOf(a) >= 0 && order.indexOf(a) < order.indexOf(b), `${a} does not precede ${b}: ${order}`);
    }
    const header = host.querySelector('[aria-controls="automation-rooms"]');
    assert.equal(header.getAttribute('aria-expanded'), 'false', 'the group is collapsed by default');
    header.click();
    await sleep(20);
    assert.equal(state.prefs.automationRoomsOpen, true, 'opening is remembered');
    assert.deepEqual(rowsIn(automationList(host)), ['c_auto']);
    const threadsHeading = host.querySelectorAll('h2').find((h) => h.textContent === 'Threads');
    const looseRows = rowsIn(threadsHeading.parentNode.parentNode);
    assert.deepEqual(looseRows, ['c_plain'], 'the automation row is not repeated in loose Threads');
    assert.equal(rowsIn(host).filter((id) => id === 'c_auto').length, 1, 'the automation row is mounted once');
  } finally { unmount(host); }
});

test('a failed automation read keeps retry visible and the other sections up', async () => {
  const retained = room('c_auto', 'Automation daily', { automationRoom: true });
  state.automationRooms = { status: 'error', items: [retained], error: 'boom', total: 1, hasMore: false, more: false, windowStart: 0 };
  state.convs = { items: [room('c_plain', 'Plain room')], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  state.projects = { items: [{ id: 'p_1', name: 'Site', folders: [], threads: 0, pinned: false }], status: 'ready', error: null };
  state.channelRooms = { status: 'error', items: [], error: 'channels down', total: 0 };
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/conversations': () => gate,
    'GET /api/projects': { data: [] },
    'GET /api/boss': { status: {} },
  });
  const host = mount();
  try {
    assert.match(host.textContent, /Automations unavailable/);
    assert.match(host.textContent, /Channels unavailable/);
    assert.match(host.textContent, /Projects/);
    assert.match(host.textContent, /Plain room/);
    const retry = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry' && b.parentNode.textContent.includes('Automations unavailable'));
    retry.click();
    await sleep(20);
    assert.match(host.textContent, /Projects/, 'the pending retry removed Projects');
    assert.match(host.textContent, /Plain room/, 'the pending retry removed loose Threads');
    release({ data: [retained], page: { offset: 0, limit: 30, total: 1, hasMore: false } });
    await until(() => state.automationRooms.status === 'ready', 'the automation retry never succeeded');
    await sleep(20);
    assert.ok(!host.textContent.includes('Automations unavailable'), 'the error stayed after retry succeeded');
    assert.match(host.textContent, /Projects/);
    assert.match(host.textContent, /Plain room/);
  } finally { unmount(host); }
});

test('the 5000-row automation collection pages forward without refetching and mounts a bounded window', async () => {
  const total = 5000;
  const rows = Array.from({ length: total }, (_, i) => autoRoom(i));
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') !== 'true') return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      const data = rows.slice(offset, offset + limit);
      return { data, page: { offset, limit, total, hasMore: offset + data.length < total } };
    },
    'GET /api/projects': { data: [] },
    'GET /api/boss': { status: {} },
  });
  await loadAutomationRooms();
  assert.equal(state.automationRooms.items.length, 30);
  state.prefs.automationRoomsOpen = true;
  const host = mount();
  try {
    await sleep(20);
    assert.equal(rowsIn(automationList(host)).length, 30, 'the first page mounts more than one window');
    const loadMore = () => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Load more');
    loadMore().click();
    await until(() => state.automationRooms.items.length === 60, 'the second automation page never landed');
    loadMore().click();
    await until(() => state.automationRooms.items.length === 90, 'the third automation page never landed');
    await sleep(20);
    const offsets = calls
      .map((c) => new URL(c.url, 'http://test'))
      .filter((u) => u.pathname === '/api/conversations' && u.searchParams.get('automationRooms') === 'true')
      .map((u) => Number(u.searchParams.get('offset')));
    assert.deepEqual(offsets, [0, 30, 60], 'paging refetched or skipped an offset: ' + JSON.stringify(calls.map((c) => c.url)));
    const mounted = rowsIn(automationList(host));
    assert.equal(mounted.length, 30, 'three loaded pages mounted unbounded rows');
    assert.equal(new Set(state.automationRooms.items.map((x) => x.id)).size, 90, 'loaded automation pages duplicate rows');
    assert.ok(host.querySelectorAll('button').some((b) => b.textContent.trim() === 'Show earlier'), 'the bounded window cannot move back');
  } finally { unmount(host); }
});

test('change notices and reconnects refresh in place while loaded automation pages and window state survive', async () => {
  const rows = Array.from({ length: 90 }, (_, i) => autoRoom(i));
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') !== 'true') return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      const data = rows.slice(offset, offset + limit);
      return { data, page: { offset, limit, total: rows.length, hasMore: offset + data.length < rows.length } };
    },
    'GET /api/projects': { data: [] },
    'GET /api/boss': { status: {} },
  });
  await loadAutomationRooms();
  await loadAutomationRooms(true);
  assert.equal(state.automationRooms.items.length, 60);
  state.automationRooms = { ...state.automationRooms, windowStart: 30 };
  rows[31] = { ...rows[31], title: 'Automation 31 renamed elsewhere' };
  resourceChanged({ kind: 'conversation', id: rows[31].id });
  await until(() => state.automationRooms.items.some((x) => x.title === 'Automation 31 renamed elsewhere'), 'the multi-tab change never landed', 3500);
  assert.equal(state.automationRooms.items.length, 60, 'the change notice dropped loaded pages');
  assert.equal(state.automationRooms.windowStart, 30, 'the change notice reset the mounted window');
  const beforeReconnectRows = state.automationRooms.items;
  revalidateResources();
  await sleep(900);
  assert.equal(state.automationRooms.items.length, 60, 'the reconnect dropped loaded pages');
  assert.equal(state.automationRooms.windowStart, 30, 'the reconnect reset the mounted window');
  assert.equal(new Set(state.automationRooms.items.map((x) => x.id)).size, 60, 'the reconnect duplicated rows');
  assert.notEqual(state.automationRooms.items, beforeReconnectRows, 'the reconnect never replaced the collection rows');
});

test('local membership changes and deletes patch the automation projection then reread it', async () => {
  const serverRows = [autoRoom(0), autoRoom(1)];
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') !== 'true') return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      const data = serverRows.slice(offset, offset + limit);
      return { data, page: { offset, limit, total: serverRows.length, hasMore: offset + data.length < serverRows.length } };
    },
    'GET /api/projects': { data: [] },
    'DELETE /api/conversations/': { ok: true },
  });
  await loadAutomationRooms();
  assert.deepEqual(state.automationRooms.items.map((x) => x.id), ['c_auto0000', 'c_auto0001']);

  serverRows.shift();
  calls.length = 0;
  applyRoomInfo({ ...autoRoom(0), automationRoom: false, projectId: 'p_1' });
  assert.deepEqual(state.automationRooms.items.map((x) => x.id), ['c_auto0001'], 'the project move did not leave the row');
  await until(() => calls.some((c) => c.method === 'GET' && new URL(c.url, 'http://test').searchParams.get('automationRooms') === 'true'), 'the project move never reread the automation projection');
  await until(() => state.automationRooms.items.length === 1 && state.automationRooms.status !== 'loading', 'the project-move reread never settled');

  serverRows.shift();
  calls.length = 0;
  await removeRoomById('c_auto0001');
  assert.deepEqual(state.automationRooms.items, [], 'the delete did not remove the row at once');
  await until(() => calls.some((c) => c.method === 'GET' && new URL(c.url, 'http://test').searchParams.get('automationRooms') === 'true'), 'the delete never reread the automation projection');
});

test('ordinary room info while the first automation read is pending still loads rows', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') === 'true') return gate;
      return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
    },
  });
  const pending = loadAutomationRooms();
  await until(() => calls.some((c) => new URL(c.url, 'http://test').searchParams.get('automationRooms') === 'true'), 'the first automation read never started');
  applyRoomInfo(room('c_plain', 'Plain unrelated room'));
  release({ data: [autoRoom(0)], page: { offset: 0, limit: 30, total: 1, hasMore: false } });
  await pending;
  assert.deepEqual(state.automationRooms.items.map((x) => x.id), ['c_auto0000'], 'an unrelated room record silently dropped the first automation page');
  assert.equal(state.automationRooms.status, 'ready');
});

test('a new head row with two pages held reloads before Load more without duplicates or skips', async () => {
  const rows = Array.from({ length: 90 }, (_, i) => autoRoom(i));
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') !== 'true') return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      const data = rows.slice(offset, offset + limit);
      return { data, page: { offset, limit, total: rows.length, hasMore: offset + data.length < rows.length } };
    },
    'GET /api/projects': { data: [] },
    'GET /api/boss': { status: {} },
  });
  await loadAutomationRooms();
  await loadAutomationRooms(true);
  assert.equal(state.automationRooms.items.length, 60);

  rows.unshift(room('c_auto_new_head', 'Automation new head', { automationRoom: true }));
  calls.length = 0;
  await loadAutomationRooms();
  assert.equal(state.automationRooms.items.length, 60, 'the held-range refresh did not stay bounded to the loaded range');
  assert.equal(state.automationRooms.items[0].id, 'c_auto_new_head');

  state.prefs.automationRoomsOpen = true;
  state.automationRooms = { ...state.automationRooms, windowStart: 30 };
  const host = mount();
  try {
    await sleep(20);
    const loadMore = () => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Load more');
    assert.ok(loadMore(), 'Load more is not offered at the end of the held window');
    loadMore().click();
    await until(() => state.automationRooms.items.length === 90, 'the next automation page never landed');
    const offsets = calls
      .map((c) => new URL(c.url, 'http://test'))
      .filter((u) => u.pathname === '/api/conversations' && u.searchParams.get('automationRooms') === 'true')
      .map((u) => Number(u.searchParams.get('offset')));
    assert.deepEqual(offsets, [0, 30, 60], 'refresh or paging used the wrong offsets: ' + JSON.stringify(offsets));
    const ids = state.automationRooms.items.map((x) => x.id);
    assert.equal(new Set(ids).size, ids.length, 'the collection duplicated rows: ' + ids.join(','));
    assert.deepEqual(ids.slice(0, 2), ['c_auto_new_head', 'c_auto0000']);
    assert.equal(ids.indexOf('c_auto0059'), 60, 'the shifted row was skipped or duplicated');
    await until(() => state.automationRooms.windowStart === 60 && loadMore(), 'the third page is not visible');
    loadMore().click();
    await until(() => rowsIn(automationList(host)).length === 1, 'the final partial page repeated rows from the previous page');
    assert.deepEqual(rowsIn(automationList(host)), [rows.at(-1).id]);
  } finally { unmount(host); }
});

test('an unannounced new automation room makes Load more read the held range again instead of repeating a row', async () => {
  const rows = Array.from({ length: 90 }, (_, i) => autoRoom(i));
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://test');
      if (url.searchParams.get('automationRooms') !== 'true') return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      const data = rows.slice(offset, offset + limit);
      return { data, page: { offset, limit, total: rows.length, hasMore: offset + data.length < rows.length } };
    },
    'GET /api/projects': { data: [] },
    'GET /api/boss': { status: {} },
  });
  await loadAutomationRooms();
  assert.equal(state.automationRooms.items.length, 30);
  // A new automation room at the head, with no refresh in between: the page
  // at offset 30 now starts with a row the collection already holds.
  rows.unshift(room('c_auto_new_head', 'Automation new head', { automationRoom: true }));
  await loadAutomationRooms(true);
  const ids = state.automationRooms.items.map((x) => x.id);
  assert.equal(new Set(ids).size, ids.length, 'the moved list duplicated a row: ' + ids.join(','));
  // The held range plus one page: the 30 held rows and the page above them.
  assert.deepEqual(ids, rows.slice(0, 60).map((x) => x.id), 'the held range was not read back in the server order');
});

// The two smart sections share one gap-px stack: 1rem above whichever shows
// first, 1px between them like project rows — measured after expanded content.
test('Channels and Automations sit one pixel apart like project rows, collapsed or expanded', async () => {
  const linked = room('c_linked', 'Channel room', { links: [{ channel: 'whatsapp', chatId: '1', key: 'whatsapp:1:', display: 'Ana', since: '2026-12-01T09:00:00Z' }] });
  const auto = room('c_auto', 'Automation daily', { automationRoom: true });
  state.channelRooms = { status: 'ready', items: [linked], error: null, total: 1 };
  state.convs = { items: [auto, linked], total: 2, hasMore: false, status: 'ready', error: null, more: false };
  state.automationRooms = { status: 'ready', items: [auto], error: null, total: 1, hasMore: false, more: false, windowStart: 0 };
  const host = mount();
  try {
    const channelsBox = host.querySelector('[aria-controls="channel-rooms"]').parentNode;
    const automationsBox = host.querySelector('[aria-controls="automation-rooms"]').parentNode;
    const wrap = channelsBox.parentNode;
    assert.ok(wrap.className.includes('gap-px'), `the sections lost their 1px stack: ${wrap.className}`);
    assert.ok(channelsBox.className.includes('pt-4') && !channelsBox.className.includes('pb-'), `channels wrapper: ${channelsBox.className}`);
    assert.ok(automationsBox.className.includes('pb-1') && !automationsBox.className.includes('pt-4'), `automations wrapper: ${automationsBox.className}`);
    for (const sel of ['[aria-controls="channel-rooms"]', '[aria-controls="automation-rooms"]']) {
      assert.ok(host.querySelector(sel).className.includes('h-8'), `${sel} lost its row height`);
    }
    // Collapsed: the two h-8 rows are the wrappers' only content, 1px apart.
    const sections = () => [...wrap.childNodes].filter((n) => n.nodeType === 1);
    assert.deepEqual(sections().slice(0, 2), [channelsBox, automationsBox], 'the sections are not adjacent in the gap stack');
    // Expanded: the gap is still between the wrappers — after the opened list.
    host.querySelector('[aria-controls="channel-rooms"]').click();
    await sleep(20);
    assert.ok(host.querySelector('#channel-rooms'), 'Channels did not expand');
    assert.deepEqual(sections().slice(0, 2), [channelsBox, automationsBox], 'expanding Channels moved the sections');
    assert.ok(wrap.contains(channelsBox) && wrap.contains(automationsBox), 'the gap stack broke on expand');
    assert.equal(state.prefs.channelsOpen, true, 'opening Channels was not remembered');
  } finally { unmount(host); }
});

test('Automations alone keeps its 1rem top space and Channels alone keeps the Projects gap', async () => {
  const auto = room('c_auto', 'Automation daily', { automationRoom: true });
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.convs = { items: [auto], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  state.automationRooms = { status: 'ready', items: [auto], error: null, total: 1, hasMore: false, more: false, windowStart: 0 };
  let host = mount();
  try {
    assert.equal(host.querySelector('[aria-controls="channel-rooms"]'), null, 'Channels rendered with nothing to show');
    const automationsBox = host.querySelector('[aria-controls="automation-rooms"]').parentNode;
    assert.ok(automationsBox.className.includes('pt-4') && automationsBox.className.includes('pb-1'), `automations-only wrapper: ${automationsBox.className}`);
    assert.ok(automationsBox.parentNode.className.includes('gap-px'), 'the lone section lost its stack');
  } finally { unmount(host); }

  const linked = room('c_linked', 'Channel room', { links: [{ channel: 'whatsapp', chatId: '1', key: 'whatsapp:1:', display: 'Ana', since: '2026-12-01T09:00:00Z' }] });
  state.channelRooms = { status: 'ready', items: [linked], error: null, total: 1 };
  state.convs = { items: [linked], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  state.automationRooms = { status: 'ready', items: [], error: null, total: 0, hasMore: false, more: false, windowStart: 0 };
  host = mount();
  try {
    assert.equal(host.querySelector('[aria-controls="automation-rooms"]'), null, 'Automations rendered with nothing to show');
    const channelsBox = host.querySelector('[aria-controls="channel-rooms"]').parentNode;
    assert.ok(channelsBox.className.includes('pt-4'), `channels-only wrapper: ${channelsBox.className}`);
    const projectsHead = [...host.querySelectorAll('div')].find((d) => d.firstElementChild?.textContent === 'Projects');
    assert.ok(projectsHead?.className.includes('pt-5'), `the Projects heading lost its top gap: ${projectsHead?.className}`);
  } finally { unmount(host); }
});
