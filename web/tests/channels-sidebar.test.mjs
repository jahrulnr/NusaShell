// #50: the sidebar's Channels section. One row per room however many chats
// answer it, the same ThreadRow as everywhere else, kept apart from loose
// Threads while a project keeps its own — and never a section that blocks
// Projects or Threads when its own read fails.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, setPref } = await import('../lib/store.js');
const { loadChannelRooms, loadConversations } = await import('../lib/chat.js');
const { Sidebar, mergeChannelRooms, chatSummary, chatTitles } = await import('../components/sidebar.js');

// link is one chat that answers a room, in the shape the list row carries.
const link = (channel, chatId, extra = {}) => ({ channel, chatId, key: `${channel}:${chatId}:`, display: chatId, group: false, since: '2026-12-01T09:00:00Z', ...extra });

const WA = link('whatsapp', '6281234567890@s.whatsapp.net', { display: 'Ana' });
const WA_GROUP = link('whatsapp', '628111@g.us', { display: 'Bandung Mendadak', group: true });
const TG_GROUP = link('telegram', '-100123', { display: 'Team', group: true, thread: '42' });

const room = (id, title, extra = {}) => ({ id, title, updatedAt: extra.updatedAt || '2026-12-01T10:00:00Z', pinned: false, links: [], ...extra });

const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} />`, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const channelRows = (host) => host.querySelectorAll('[data-thread-row]').filter((el) => el.closest('[id="channel-rooms"]'));
// The shim's selector parser splits on whitespace, so a value with spaces is
// matched by hand rather than by an attribute selector.
const byLabel = (root, tag, label) => root.querySelectorAll(tag).find((el) => el.getAttribute('aria-label') === label);
const rowIds = (root) => [...root.querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row'));

beforeEach(() => {
  state.convs = { items: [], total: 0, hasMore: false, status: 'ready', error: null, more: false };
  state.projects = { items: [], status: 'ready', error: null };
  state.projectThreads = {};
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.threadSearch = { q: '', status: 'idle', rows: [], total: 0, hasMore: false, more: false, error: null };
  state.prefs = { ...state.prefs, channelsOpen: undefined };
  state.rooms = {};
  state.boss = null;
  state.deleting = [];
  state.writing = {};
  state.route = { view: 'home' };
});

test('a linked room is one Channels row however many chats answer it', async () => {
  // The same room reaches the tab from the Channels read and the main list,
  // and two chats answer it: one row, the first chat on its second line.
  const both = room('c_bandung', 'Bandung Mendadak', { links: [WA_GROUP, TG_GROUP] });
  state.channelRooms = { status: 'ready', items: [both], error: null, total: 1 };
  state.convs = { items: [both, room('c_plain', 'Loose room')], total: 2, hasMore: false, status: 'ready', error: null, more: false };
  const host = mount();
  try {
    host.querySelector('[aria-controls="channel-rooms"]').click();
    // setPref asks the store for a render; the section follows one flush later.
    await sleep(10);
    const rows = channelRows(host);
    assert.equal(rows.length, 1, 'one row for a room two chats answer');
    assert.equal(rows[0].getAttribute('data-thread-row'), 'c_bandung');
    assert.match(rows[0].textContent, /Bandung Mendadak/);
    // The second line names the first chat and counts the rest.
    assert.match(rows[0].textContent, /WhatsApp · Bandung Mendadak · group · \+1 more/);
    // The tooltip lists every chat on its own line.
    assert.equal(rows[0].getAttribute('title'), 'WhatsApp — Bandung Mendadak (group)\nTelegram — Team (group) · topic 42');
  } finally { unmount(host); }
});

test('Channels is collapsed until the owner opens it, and the pref keeps it open', async () => {
  state.channelRooms = { status: 'ready', items: [room('c_wa', 'Ana', { links: [WA] })], error: null, total: 1 };
  const host = mount();
  try {
    const header = host.querySelector('[aria-controls="channel-rooms"]');
    assert.ok(header, 'the section header shows on its own, not the list');
    assert.equal(header.getAttribute('aria-expanded'), 'false');
    assert.equal(host.querySelector('[id="channel-rooms"]'), null, 'collapsed by default');
    header.click();
    await sleep(10);
    assert.equal(state.prefs.channelsOpen, true, 'opening is remembered');
    assert.ok(host.querySelector('[id="channel-rooms"]'), 'the list opens');
    assert.equal(host.querySelector('[aria-controls="channel-rooms"]').getAttribute('aria-expanded'), 'true');
  } finally { unmount(host); }
  // A fresh mount reads the pref, so the section stays open across reloads.
  const again = mount();
  try {
    assert.ok(again.querySelector('[id="channel-rooms"]'), 'the remembered state is expanded');
    setPref('channelsOpen', false);
    await sleep(10);
    assert.equal(again.querySelector('[id="channel-rooms"]'), null, 'closing is remembered too');
  } finally { unmount(again); }
});

test('a search asks the server and lists its flat results', async () => {
  state.prefs = { ...state.prefs, channelsOpen: false };
  state.channelRooms = {
    status: 'ready',
    items: [room('c_bandung', 'Standup notes', { links: [WA_GROUP] }), room('c_team', 'Plan', { links: [TG_GROUP] })],
    error: null,
    total: 2,
  };
  state.projects = { items: [{ id: 'p_1', name: 'Site', folders: [], threads: 1, pinned: false }], status: 'ready', error: null };
  state.convs = {
    items: [room('c_bandung', 'Standup notes', { links: [WA_GROUP] }), room('c_team', 'Plan', { links: [TG_GROUP] }), room('c_plain', 'Plain room')],
    total: 3, hasMore: false, status: 'ready', error: null, more: false,
  };
  mockApi({
    'GET /api/conversations': { data: [room('c_hit', 'Server hit', { projectId: 'p_1' })], page: { offset: 0, limit: 30, total: 1, hasMore: false } },
  });
  const host = mount();
  try {
    byLabel(host, 'button', 'Search threads and projects').click();
    await sleep(10);
    const input = byLabel(host, 'input', 'Search threads and projects');
    input.value = 'bandung';
    fire(input, 'input');
    // Nothing is asked before the debounce, then one request carries q.
    assert.equal(calls.filter((c) => c.url.includes('q=')).length, 0, 'a request fired before the debounce');
    await sleep(300);
    const hit = calls.find((c) => c.url.includes('q=bandung'));
    assert.ok(hit, 'the debounced request carried q=bandung: ' + JSON.stringify(calls.map((c) => c.url)));
    await sleep(20);
    // The server's rows render flat — the sectioned lists are gone while
    // searching, and the project thread names its project.
    assert.deepEqual(rowIds(host), ['c_hit']);
    assert.equal(host.querySelector('[aria-controls="channel-rooms"]'), null, 'Channels stays hidden in search mode');
    assert.match(host.textContent, /Server hit/);
    assert.match(host.textContent, /Site/);
    // The loaded pages are untouched by the search.
    assert.equal(state.convs.items.length, 3);
    // Clearing restores the sections — chat-name matching is the server's
    // now, so 'bandung' finds only what the server answered.
    input.value = '';
    fire(input, 'input');
    await sleep(10);
    assert.ok(host.querySelector('[aria-controls="channel-rooms"]'), 'the sections are back once the query clears');
    assert.equal(state.threadSearch.status, 'idle');
  } finally { unmount(host); }
});

test('a linked room stays out of loose Threads while its project keeps it', async () => {
  const project = { id: 'p_1', name: 'Site', folders: ['/work'], pinned: false, threads: 1 };
  state.projects = { items: [project], status: 'ready', error: null };
  const assigned = room('c_assigned', 'Assigned room', { projectId: 'p_1', links: [WA] });
  const unassigned = room('c_unassigned', 'Unassigned room', { links: [TG_GROUP] });
  const plain = room('c_plain', 'Plain room');
  state.channelRooms = { status: 'ready', items: [assigned, unassigned], error: null, total: 2 };
  state.convs = { items: [assigned, unassigned, plain], total: 3, hasMore: false, status: 'ready', error: null, more: false };
  const host = mount();
  try {
    // Loose Threads holds the plain room only: a linked room is the Channels
    // section's row, and its project's when it is assigned there.
    const threads = host.querySelectorAll('h2').find((h) => h.textContent === 'Threads').parentNode.parentNode;
    const loose = rowIds(threads);
    assert.deepEqual(loose, ['c_plain']);
    // The project keeps its assigned room…
    const projectsList = host.querySelectorAll('ul').find((ul) => rowIds(ul).includes('c_assigned'));
    assert.ok(projectsList, 'the project lists its linked room');
    // …and Channels holds both linked rooms, the assigned one included.
    host.querySelector('[aria-controls="channel-rooms"]').click();
    await sleep(10);
    assert.deepEqual(rowIds(host.querySelector('[id="channel-rooms"]')).sort(), ['c_assigned', 'c_unassigned']);
  } finally { unmount(host); }
});

test('a failed Channels read is one compact row, never a blocked sidebar', () => {
  state.channelRooms = { status: 'error', items: [], error: 'channelLinked exploded', total: 0 };
  state.convs = { items: [room('c_plain', 'Plain room')], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  const host = mount();
  try {
    assert.match(host.textContent, /Channels unavailable/);
    assert.ok(host.querySelectorAll('button').some((b) => b.textContent.trim() === 'Retry'), 'Retry is offered');
    // Projects and Threads still render with their own headings and rows.
    assert.match(host.textContent, /Projects/);
    assert.match(host.textContent, /Threads/);
    assert.deepEqual(rowIds(host), ['c_plain']);
  } finally { unmount(host); }
});

test('no linked rooms and no error leaves Channels off the sidebar entirely', () => {
  state.convs = { items: [room('c_plain', 'Plain room')], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  const host = mount();
  try {
    assert.equal(host.textContent.includes('Channels'), false, 'the section is not announced when it cannot exist');
    assert.equal(host.querySelector('[aria-controls="channel-rooms"]'), null);
  } finally { unmount(host); }
});

test('the section header counts its rows and marks the channels they answer on', () => {
  state.channelRooms = {
    status: 'ready',
    items: [room('c_wa', 'Ana', { links: [WA] }), room('c_tg', 'Team', { links: [TG_GROUP] })],
    error: null,
    total: 2,
  };
  const host = mount();
  try {
    const header = host.querySelector('[aria-controls="channel-rooms"]');
    assert.match(header.textContent, /Channels/);
    assert.match(header.textContent, /WA/);
    assert.match(header.textContent, /TG/);
    assert.match(header.textContent, /2$/);
  } finally { unmount(host); }
});

test('mergeChannelRooms dedupes by id, keeps linked rooms only, and sorts pin-then-recent', () => {
  const older = room('c_old', 'Old', { links: [WA], updatedAt: '2026-12-01T09:00:00Z' });
  const pinned = room('c_pin', 'Pinned', { links: [WA], pinned: true, updatedAt: '2026-11-01T09:00:00Z' });
  const newer = room('c_new', 'New', { links: [TG_GROUP], updatedAt: '2026-12-02T09:00:00Z' });
  const merged = mergeChannelRooms([[older, pinned], [newer, room('c_plain', 'Plain')], [older]]);
  assert.deepEqual(merged.map((x) => x.id), ['c_pin', 'c_new', 'c_old']);
  // A later source wins, so a renamed row replaces the older copy.
  const renamed = [{ ...older, title: 'Renamed' }];
  assert.equal(mergeChannelRooms([[older], renamed])[0].title, 'Renamed');
  // A staler copy of the same room that carries no chats cannot take the row
  // away — the main list may predate the rooms' links (a page loaded before
  // this build, for one).
  const stripped = [{ ...older, links: [], title: 'Stale copy' }];
  assert.deepEqual(mergeChannelRooms([[older], stripped]).map((x) => [x.id, x.title]), [['c_old', 'Old']]);
});

test('the chat line and tooltip read a chat the way the owner sees it', () => {
  assert.equal(chatSummary([WA]), 'WhatsApp · Ana');
  assert.equal(chatSummary([TG_GROUP]), 'Telegram · Team · group · topic 42');
  assert.equal(chatSummary([TG_GROUP, WA]), 'Telegram · Team · group · topic 42 · +1 more');
  assert.equal(chatSummary([]), '');
  assert.equal(chatTitles([WA_GROUP, TG_GROUP]), 'WhatsApp — Bandung Mendadak (group)\nTelegram — Team (group) · topic 42');
});

test('loadChannelRooms asks for the whole linked set, without a page', async () => {
  const row = room('c_wa', 'Ana', { links: [WA] });
  mockApi({ 'GET /api/conversations': { data: [row], page: { offset: 0, limit: 1, total: 1, hasMore: false } } });
  await loadChannelRooms();
  assert.equal(calls[0].url, '/api/conversations?channelLinked=true', 'no offset, no limit: the server answers the set whole');
  assert.equal(state.channelRooms.status, 'ready');
  assert.deepEqual(state.channelRooms.items.map((x) => x.id), ['c_wa']);
  assert.equal(state.channelRooms.total, 1);
});

test('a failed channels refresh keeps the rows and says so in a toast', async () => {
  mockApi({ 'GET /api/conversations': { data: [room('c_wa', 'Ana', { links: [WA] })], page: { offset: 0, limit: 1, total: 1, hasMore: false } } });
  await loadChannelRooms();
  mockApi({ 'GET /api/conversations': [500, { code: 'internal', detail: 'boom' }] });
  await loadChannelRooms();
  assert.equal(state.channelRooms.status, 'ready', 'the rows it had stay on screen');
  assert.deepEqual(state.channelRooms.items.map((x) => x.id), ['c_wa']);
  assert.match(state.toasts[0]?.message || '', /Could not refresh channels: .*boom/);
});

test('a failed first channels read is an error state, not an empty section', async () => {
  state.channelRooms = { status: 'idle', items: [], error: null, total: 0 };
  mockApi({ 'GET /api/conversations': [500, { code: 'internal', detail: 'boom' }] });
  await loadChannelRooms();
  assert.equal(state.channelRooms.status, 'error');
  assert.match(state.channelRooms.error, /boom/);
});

test('a list refresh replaces a row whose only change is the chats answering it', async () => {
  // sameRecords must see links: a room whose last chat was unlinked has to
  // leave the Channels index on the refresh that follows, not on a reload.
  const linked = room('c_kopi', 'Kopi order list', { links: [WA_GROUP] });
  state.convs = { items: [linked], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  const unlinked = room('c_kopi', 'Kopi order list');
  mockApi({ 'GET /api/conversations': { data: [unlinked], page: { offset: 0, limit: 30, total: 1, hasMore: false } } });
  await loadConversations();
  assert.deepEqual(state.convs.items[0].links, [], 'the row kept the chat it no longer has');
  assert.deepEqual(mergeChannelRooms([state.convs.items]), [], 'an unlinked room is not a Channels row');
});
