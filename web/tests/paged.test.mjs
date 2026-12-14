// Paged collection controller: offset and cursor paging, prepend place,
// error retention, generation drops, refreshHead merge/gap rules, the
// bounded keyed cache, and listener semantics. fetchPage is a fake that
// records every call; each test uses a distinct cache key.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createPagedCollection } from '../lib/paged.js';

const keyOf = (item) => item.id;
const ids = (rows) => rows.map((r) => r.id);

// Offset-mode fake over `total` synthetic rows r0..rN-1.
const offsetFetch = (total, calls = []) => async ({ offset = 0, limit }) => {
  calls.push(offset);
  const items = [];
  for (let i = offset; i < Math.min(offset + limit, total); i++) items.push({ id: `r${i}` });
  return { items, hasMore: offset + items.length < total, nextCursor: undefined };
};

// Cursor-mode fake: nextCursor carries the next offset as a string.
const cursorFetch = (total, calls = []) => async ({ cursor, limit }) => {
  calls.push(cursor);
  const start = cursor === undefined ? 0 : Number(cursor);
  const items = [];
  for (let i = start; i < Math.min(start + limit, total); i++) items.push({ id: `r${i}` });
  const next = start + items.length;
  return { items, hasMore: next < total, nextCursor: next < total ? String(next) : undefined };
};

// Scripted fake: each call shifts the next page; the last page repeats.
const scriptedFetch = (pages, calls = []) => async ({ offset = 0 }) => {
  calls.push(offset);
  const page = pages.length > 1 ? pages.shift() : pages[0];
  return { ...page, nextCursor: undefined };
};

const page = (items, hasMore) => ({ items, hasMore });

test('P1 offset paging appends pages with exact offsets', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'p1', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(5000, calls) });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  await c.loadNext();
  assert.equal(c.getState().rows.length, 200);
  assert.deepEqual(calls, [0, 50, 100, 150]);
  assert.equal(c.getState().hasMore, true);
  c.dispose();
});

test('P2 cursor paging chains nextCursor, undefined on the first page', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'p2', paging: 'cursor', pageSize: 10, keyOf, fetchPage: cursorFetch(35, calls) });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  await c.loadNext();
  assert.deepEqual(calls, [undefined, '10', '20', '30']);
  assert.equal(c.getState().rows.length, 35);
  assert.equal(c.getState().hasMore, false);
  c.dispose();
});

test('P3 a failed later page keeps rows and reports error; retry uses the loaded offset', async () => {
  const calls = [];
  let fail = true;
  const fetchPage = async ({ offset = 0, limit }) => {
    calls.push(offset);
    if (offset === 50 && fail) throw new Error('page two boom');
    const items = [];
    for (let i = offset; i < Math.min(offset + limit, 120); i++) items.push({ id: `r${i}` });
    return { items, hasMore: offset + items.length < 120, nextCursor: undefined };
  };
  const c = createPagedCollection({ key: 'p3', paging: 'offset', pageSize: 50, keyOf, fetchPage });
  await c.loadFirst();
  assert.equal(c.getState().rows.length, 50);
  await c.loadNext();
  let s = c.getState();
  assert.equal(s.rows.length, 50);
  assert.equal(s.status, 'error');
  assert.ok(s.error && s.error.length > 0);
  fail = false;
  await c.loadNext();
  s = c.getState();
  assert.equal(s.status, 'idle');
  assert.equal(s.rows.length, 100);
  assert.deepEqual(calls, [0, 50, 50]);
  c.dispose();
});

test('P4 a slower earlier loadFirst is dropped for the newer generation', async () => {
  const pending = [];
  const fetchPage = () =>
    new Promise((resolve) => {
      pending.push(resolve);
    });
  const c = createPagedCollection({ key: 'p4', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  const first = c.loadFirst();
  const second = c.loadFirst();
  assert.equal(pending.length, 2);
  pending[1]({ items: [{ id: 'new1' }, { id: 'new2' }], hasMore: false, nextCursor: undefined });
  await second;
  pending[0]({ items: [{ id: 'old1' }, { id: 'old2' }], hasMore: false, nextCursor: undefined });
  await first;
  const s = c.getState();
  assert.deepEqual(ids(s.rows), ['new1', 'new2']);
  assert.equal(s.status, 'idle');
  assert.equal(s.generation, 2);
  c.dispose();
});

test('P5 refreshHead refetches only the first page and merges by key', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'a' }, { id: 'b' }, { id: 'c' }], true),
      page([{ id: 'd' }, { id: 'e' }, { id: 'f' }], false),
      page([{ id: 'a', v: 2 }, { id: 'b', v: 2 }, { id: 'x' }], true),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p5', paging: 'offset', pageSize: 3, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'd', 'e', 'f']);
  await c.refreshHead();
  const rows = c.getState().rows;
  assert.deepEqual(ids(rows), ['x', 'a', 'b', 'c', 'd', 'e', 'f']);
  assert.equal(rows.filter((r) => r.id === 'a').length, 1);
  assert.equal(rows[1].v, 2);
  assert.deepEqual(calls, [0, 3, 0]);
  c.dispose();
});

test('P6 a disposed controller restores rows for the same key without fetching', async () => {
  const a = createPagedCollection({ key: 'p6', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(120) });
  await a.loadFirst();
  await a.loadNext();
  assert.equal(a.getState().rows.length, 100);
  a.dispose();
  const callsB = [];
  const b = createPagedCollection({ key: 'p6', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(120, callsB) });
  assert.equal(b.getState().rows.length, 100);
  assert.equal(b.getState().status, 'idle');
  assert.equal(callsB.length, 0);
  await b.refreshHead();
  assert.equal(callsB.length, 1);
  assert.equal(callsB[0], 0);
  b.dispose();
});

test('P7 concurrent loadNext calls fetch once; loadNext at hasMore false never fetches', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'p7', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(60, calls) });
  await c.loadFirst();
  await Promise.all([c.loadNext(), c.loadNext()]);
  assert.equal(calls.length, 2);
  assert.equal(c.getState().rows.length, 60);
  assert.equal(c.getState().hasMore, false);
  await c.loadNext();
  assert.equal(calls.length, 2);
  c.dispose();
});

test('P8 listeners fire once per state change and never on a no-op', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'p8', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(150, calls) });
  let a = 0;
  let b = 0;
  const unA = c.subscribe(() => a++);
  c.subscribe(() => b++);
  await c.loadFirst();
  assert.equal(a, 2);
  assert.equal(b, 2);
  a = 0;
  b = 0;
  await c.loadNext();
  assert.equal(a, 2);
  assert.equal(b, 2);
  unA();
  a = 0;
  b = 0;
  await c.loadNext();
  assert.equal(a, 0);
  assert.equal(b, 2);
  a = 0;
  b = 0;
  await c.loadNext();
  assert.equal(a, 0);
  assert.equal(b, 0);
  c.dispose();
});

test('P9 place prepend puts each new page in front', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'p9', paging: 'offset', pageSize: 2, place: 'prepend', keyOf, fetchPage: offsetFetch(6, calls) });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['r4', 'r5', 'r2', 'r3', 'r0', 'r1']);
  assert.deepEqual(calls, [0, 2, 4]);
  assert.equal(c.getState().hasMore, false);
  c.dispose();
});

test('P10 refreshHead on prepend inserts unseen keys at the tail and keeps held keys in place', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'n1' }, { id: 'n2' }], true),
      page([{ id: 'o1' }, { id: 'o2' }], true),
      page([{ id: 'o3' }, { id: 'o4' }], false),
      page([{ id: 'n1', v: 2 }, { id: 'n3' }], true),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p10', paging: 'offset', pageSize: 2, place: 'prepend', keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['o3', 'o4', 'o1', 'o2', 'n1', 'n2']);
  await c.refreshHead();
  const rows = c.getState().rows;
  assert.deepEqual(ids(rows), ['o3', 'o4', 'o1', 'o2', 'n1', 'n3']);
  assert.equal(rows[4].v, 2);
  assert.deepEqual(calls, [0, 2, 4, 0]);
  c.dispose();
});

test('P11 the keyed cache is bounded: the oldest key is evicted', async () => {
  const fetchPage = async ({ limit }) => ({
    items: [{ id: `k${limit}` }],
    hasMore: false,
    nextCursor: undefined,
  });
  for (let i = 0; i < 51; i++) {
    const c = createPagedCollection({ key: `evict-${i}`, paging: 'offset', pageSize: 1, keyOf, fetchPage });
    await c.loadFirst();
    c.dispose();
  }
  const again = createPagedCollection({ key: 'evict-0', paging: 'offset', pageSize: 1, keyOf, fetchPage });
  assert.equal(again.getState().rows.length, 0);
  const recent = createPagedCollection({ key: 'evict-50', paging: 'offset', pageSize: 1, keyOf, fetchPage });
  assert.equal(recent.getState().rows.length, 1);
  again.dispose();
  recent.dispose();
});

test('P12 refreshHead with no shared keys resets to the refreshed first page', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'a' }, { id: 'b' }], true),
      page([{ id: 'c' }, { id: 'd' }], false),
      page([{ id: 'x' }, { id: 'y' }, { id: 'z' }], true),
      page([{ id: 'w' }], false),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p12', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'd']);
  const genBefore = c.getState().generation;
  await c.refreshHead();
  let s = c.getState();
  assert.deepEqual(ids(s.rows), ['x', 'y', 'z']);
  assert.equal(s.hasMore, true);
  assert.equal(s.generation, genBefore + 1);
  await c.loadNext();
  s = c.getState();
  assert.deepEqual(ids(s.rows), ['x', 'y', 'z', 'w']);
  assert.deepEqual(calls, [0, 2, 0, 3]);
  c.dispose();
});

test('P13 refreshHead drops held rows inside the head range missing from the page', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'a' }, { id: 'b' }, { id: 'c' }], true),
      page([{ id: 'x' }, { id: 'y' }], false),
      page([{ id: 'a', v: 2 }, { id: 'x', v: 2 }], true),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p13', paging: 'offset', pageSize: 3, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'x', 'y']);
  await c.refreshHead();
  const rows = c.getState().rows;
  assert.deepEqual(ids(rows), ['a', 'x', 'y']);
  assert.equal(rows[0].v, 2);
  assert.equal(rows[1].v, 2);
  assert.deepEqual(calls, [0, 3, 0]);
  c.dispose();
});

test('P14 a replace:true page on loadNext resets the collection like a first page', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'a' }, { id: 'b' }], true),
      { items: [{ id: 'x' }, { id: 'y' }], hasMore: true, replace: true },
      page([{ id: 'z' }], false),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p14', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  await c.loadFirst();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b']);
  const genBefore = c.getState().generation;
  await c.loadNext();
  let s = c.getState();
  // The page declared itself a replacement: the held rows are gone, not
  // appended behind, and paging continues from the new head's offset.
  assert.deepEqual(ids(s.rows), ['x', 'y'], 'the replace page appended instead of resetting');
  assert.equal(s.hasMore, true);
  assert.equal(s.generation, genBefore + 1);
  await c.loadNext();
  s = c.getState();
  assert.deepEqual(ids(s.rows), ['x', 'y', 'z'], 'paging did not continue from the replaced head');
  c.dispose();
});

test('P15 refreshHead honors replace:true even when the page shares keys', async () => {
  const calls = [];
  const fetchPage = scriptedFetch(
    [
      page([{ id: 'a' }, { id: 'b' }, { id: 'c' }], true),
      page([{ id: 'x' }, { id: 'y' }], false),
      { items: [{ id: 'a', v: 9 }, { id: 'b', v: 9 }, { id: 'c', v: 9 }], hasMore: true, replace: true },
      page([{ id: 'd' }], false),
    ],
    calls,
  );
  const c = createPagedCollection({ key: 'p15', paging: 'offset', pageSize: 3, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'x', 'y']);
  const genBefore = c.getState().generation;
  await c.refreshHead();
  const s = c.getState();
  // Shared keys would normally merge and keep the x/y tail; replace:true
  // says the whole collection moved, so only the new head survives.
  assert.deepEqual(ids(s.rows), ['a', 'b', 'c'], 'the replace page merged instead of resetting');
  assert.equal(s.rows[0].v, 9);
  assert.equal(s.hasMore, true);
  assert.equal(s.generation, genBefore + 1);
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'd'], 'paging did not continue from the replaced head');
  c.dispose();
});
