// Deep-history merge, the deep-room LRU, and the scroll anchor: a room
// that paged past its newest page keeps those pages across a tail refresh,
// only the five most recently read rooms keep them at all, and the row the
// reader left on is what a re-entry restores.
import './env.mjs';
import { installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class FakeIntersectionObserver {
  constructor(call, options) { this.call = call; this.options = options; this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.IntersectionObserver = FakeIntersectionObserver;

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
class FakeResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeResizeObserver;
globalThis.CSS = globalThis.CSS || { escape: (s) => String(s) };

const { mockApi, calls } = await import('./env.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { anchorAt } = await import('../components/transcript.js');

const msg = (n, content) => ({ id: 'm' + n, role: 'user', content: content || 'msg ' + n });
const range = (from, to, content) => {
  const out = [];
  for (let n = from; n < to; n++) out.push(msg(n, content ? content(n) : undefined));
  return out;
};
const ids = (r) => r.messages.map((m) => m.id);

// db maps a conversation id to its full message list; the route answers
// start/limit slices the way the server does, negative start counting
// back from the end.
const db = new Map();
const messageCalls = (cid) => calls.filter((c) => c.url.startsWith(`/api/conversations/${cid}/messages`));

function serve() {
  mockApi({
    'GET /api/conversations/': (call) => {
      const m = call.url.match(/\/api\/conversations\/([^/]+)\/messages\?(.+)/);
      const all = db.get(decodeURIComponent(m[1])) || [];
      const params = new URLSearchParams(m[2]);
      const start = Number(params.get('start'));
      const limit = Number(params.get('limit'));
      const from = start < 0 ? Math.max(0, all.length + start) : start;
      return { messages: all.slice(from, from + limit), effectiveStart: from, total: all.length };
    },
  });
}

// deepRoom preloads a room holding messages[from..to) with hist.start=from,
// the state a reader is in after paging back into history.
function deepRoom(cid, from, to, { scrollAnchor } = {}) {
  const r = chat.room(cid);
  r.messages = range(from, to);
  r.hist.start = from;
  r.hist.total = to - from;
  r.hist.status = 'ready';
  if (scrollAnchor) r.scrollAnchor = scrollAnchor;
  return r;
}

beforeEach(() => {
  db.clear();
  state.rooms = {};
  chat.resetDeepRoomsForTest();
  serve();
});

// ---------- tail merge (H1–H9) ----------

test('H1 re-entry with no new messages keeps every held page', async () => {
  db.set('c_h1', range(0, 5000));
  const r = deepRoom('c_h1', 3740, 5000);
  const before = ids(r);
  await chat.loadHistory(r, { force: true });
  assert.equal(r.messages.length, 1260);
  assert.equal(r.hist.start, 3740);
  assert.deepEqual(ids(r), before, 'held ids unchanged');
  assert.equal(messageCalls('c_h1').length, 1, 'one tail read, no gap read');
});

test('H2 new messages at the tail extend the held pages', async () => {
  db.set('c_h2', range(0, 5003));
  const r = deepRoom('c_h2', 3740, 5000);
  await chat.loadHistory(r, { force: true });
  assert.equal(r.messages.length, 1263);
  assert.equal(r.hist.start, 3740);
  assert.deepEqual(ids(r).slice(-3), ['m5000', 'm5001', 'm5002']);
});

test('H3 a changed message inside the page range is replaced', async () => {
  db.set('c_h3', range(0, 5000, (n) => (n === 4950 ? 'changed content' : undefined)));
  const r = deepRoom('c_h3', 3740, 5000);
  await chat.loadHistory(r, { force: true });
  const hit = r.messages.find((m) => m.id === 'm4950');
  assert.equal(hit.content, 'changed content');
  assert.equal(r.messages.length, 1260);
  assert.equal(r.hist.start, 3740);
});

test('H4 a held message the server dropped inside the page range is gone', async () => {
  // The held tail carries a phantom the page does not: the merge keeps the
  // pages before effectiveStart and takes the page wholesale behind it.
  const held = [...range(3740, 4940), msg('mGhost'), ...range(4941, 5000)];
  db.set('c_h4', range(0, 5000));
  const r = chat.room('c_h4');
  r.messages = held;
  r.hist.start = 3740;
  r.hist.total = 5000;
  r.hist.status = 'ready';
  await chat.loadHistory(r, { force: true });
  assert.equal(r.messages.find((m) => m.id === 'mGhost'), undefined);
  assert.equal(r.messages.length, 1260);
  assert.equal(r.hist.start, 3740);
});

test('H5 a gap of 20 is bridged by exactly one read and stays contiguous', async () => {
  db.set('c_h5', range(0, 5080));
  const r = deepRoom('c_h5', 3740, 5000);
  await chat.loadHistory(r, { force: true });
  const callsFor = messageCalls('c_h5');
  assert.equal(callsFor.length, 2, 'tail page plus one gap read');
  // The gap read begins one position early — at the held tail's last index —
  // so the same answer bridges the gap and verifies the held range.
  assert.match(callsFor[1].url, /start=4999&limit=21/);
  assert.equal(r.messages.length, 1340);
  assert.equal(r.hist.start, 3740);
  assert.deepEqual(ids(r), range(3740, 5080).map((m) => m.id), 'contiguous held+gap+page');
});

test('H6 a gap of 140 replaces the held pages and clears the anchor', async () => {
  db.set('c_h6', range(0, 5200));
  const r = deepRoom('c_h6', 3740, 5000, { scrollAnchor: { key: 'hist:m4000', offset: -10 } });
  await chat.loadHistory(r, { force: true });
  assert.equal(messageCalls('c_h6').length, 1, 'no gap read for a wide gap');
  assert.equal(r.messages.length, 60);
  assert.equal(r.hist.start, 5140);
  assert.equal(r.hist.more, true);
  assert.equal(r.scrollAnchor, null);
});

test('H7 a shrunken history is replaced by the page', async () => {
  db.set('c_h7', range(0, 3000));
  const r = deepRoom('c_h7', 3740, 5000, { scrollAnchor: { key: 'hist:m4000', offset: -10 } });
  await chat.loadHistory(r, { force: true });
  assert.equal(r.messages.length, 60);
  assert.equal(r.hist.start, 2940);
  assert.equal(r.scrollAnchor, null);
});

test('H8 a first load is one request and lands as before', async () => {
  db.set('c_h8', range(0, 5000));
  const r = chat.room('c_h8');
  await chat.loadHistory(r, { force: true });
  assert.equal(messageCalls('c_h8').length, 1);
  assert.equal(r.messages.length, 60);
  assert.equal(r.hist.start, 4940);
  assert.equal(r.hist.total, 5000);
  assert.equal(r.hist.more, true);
  assert.equal(r.hist.status, 'ready');
});

test('H9 a failed gap read falls back to the replace', async () => {
  db.set('c_h9', range(0, 5080));
  mockApi({
    'GET /api/conversations/': (call) => {
      const u = new URL(call.url, 'http://test');
      if (u.searchParams.get('start') === '4999') return [500, { code: 'boom', detail: 'gap read failed' }];
      const all = db.get('c_h9');
      const start = Number(u.searchParams.get('start'));
      const limit = Number(u.searchParams.get('limit'));
      const from = start < 0 ? Math.max(0, all.length + start) : start;
      return { messages: all.slice(from, from + limit), effectiveStart: from, total: all.length };
    },
  });
  const r = deepRoom('c_h9', 3740, 5000);
  await chat.loadHistory(r, { force: true });
  assert.equal(r.hist.status, 'ready');
  assert.equal(r.messages.length, 60);
  assert.equal(r.hist.start, 5020);
});

// ---------- deep-history LRU (L1–L2) ----------

// lruRoom preloads a room deeper than one page against a 1121-message
// conversation, so the tail refresh overlaps and the room stays deep.
function lruRoom(cid) {
  db.set(cid, range(0, 1121));
  return deepRoom(cid, 1000, 1061, { scrollAnchor: { key: 'hist:m1000', offset: -5 } });
}

test('L1 the sixth deep room evicts the least recently read one', async () => {
  const rooms = ['c_l1_a', 'c_l1_b', 'c_l1_c', 'c_l1_d', 'c_l1_e', 'c_l1_f'].map(lruRoom);
  for (const r of rooms) await chat.loadHistory(r, { force: true });
  const [a, b, c, d, e, f] = rooms;
  assert.equal(a.messages.length, 60, 'A trimmed to its newest page');
  assert.equal(a.hist.start, 1061);
  assert.equal(a.hist.more, true);
  assert.equal(a.scrollAnchor, null);
  for (const r of [b, c, d, e, f]) {
    assert.equal(r.messages.length, 121, `${r.id} keeps its deep history`);
    assert.equal(r.hist.start, 1000);
    assert.deepEqual(r.scrollAnchor, { key: 'hist:m1000', offset: -5 });
  }
  // Re-touching B before F keeps both at the deep end, so C is next: A
  // paging deeper again rejoins the set and evicts it.
  await chat.loadHistory(b, { force: true });
  await chat.loadHistory(f, { force: true });
  await chat.loadEarlier(a);
  assert.equal(c.messages.length, 60, 'C is the next eviction');
  assert.equal(c.hist.start, 1061);
  assert.equal(b.messages.length, 121);
  assert.equal(f.messages.length, 121);
  assert.equal(a.messages.length, 120, 'A rejoined the deep set');
});

test('L2 a room at one page never enters the deep set', async () => {
  // G holds exactly one page against a 1060-message conversation: the tail
  // refresh overlaps it back to 60 and it must never occupy an LRU slot.
  db.set('c_l2_g', range(0, 1060));
  const g = chat.room('c_l2_g');
  g.messages = range(1000, 1060);
  g.hist.start = 1000;
  g.hist.total = 1060;
  g.hist.status = 'ready';
  g.scrollAnchor = { key: 'hist:m1000', offset: -5 };
  const rooms = [g];
  for (const cid of ['c_l2_a', 'c_l2_b', 'c_l2_c', 'c_l2_d', 'c_l2_e']) rooms.push(lruRoom(cid));
  for (const r of rooms) await chat.loadHistory(r, { force: true });
  assert.equal(g.messages.length, 60);
  assert.equal(g.hist.start, 1000);
  assert.deepEqual(g.scrollAnchor, { key: 'hist:m1000', offset: -5 }, 'G was never trimmed');
  // Five deep rooms fill the set exactly: had G counted, one would have
  // been evicted already.
  assert.equal(rooms[1].messages.length, 121, 'the oldest deep room kept its pages');
});

// ---------- anchorAt (A1–A4) ----------

const arows = [
  { key: 'hist:a', top: -50, bottom: 30 },
  { key: 'hist:b', top: 30, bottom: 120 },
  { key: 'hist:c', top: 120, bottom: 300 },
];
const at = (rows, viewTop) => anchorAt(rows.length, (i) => rows[i], viewTop);

test('A1 the row crossing the viewport top is the anchor', () => {
  assert.deepEqual(at(arows, 50), { key: 'hist:b', offset: -20 });
  assert.deepEqual(at(arows, 0), { key: 'hist:a', offset: -50 });
});

test('A2 a viewport top exactly on a boundary picks the next row', () => {
  assert.deepEqual(at(arows, 30), { key: 'hist:b', offset: 0 });
  assert.deepEqual(at(arows, 120), { key: 'hist:c', offset: 0 });
});

test('A3 every row above the viewport anchors on the last row', () => {
  assert.deepEqual(at(arows, 400), { key: 'hist:c', offset: -280 });
});

test('A4 no rows means no anchor', () => {
  assert.equal(anchorAt(0, () => null, 0), null);
});

test('A5 rowAt is read O(log count) times, not once per row', () => {
  const rows = Array.from({ length: 5000 }, (_, i) => ({ key: 'hist:r' + i, top: i * 10 - 100, bottom: i * 10 - 90 }));
  let reads = 0;
  anchorAt(rows.length, (i) => { reads++; return rows[i]; }, 0);
  assert.ok(reads <= Math.ceil(Math.log2(rows.length)) + 2, `${reads} rowAt reads for 5,000 rows`);
});
