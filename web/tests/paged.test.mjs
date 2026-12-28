// Paged collection controller: offset and cursor paging, prepend place,
// error retention, generation drops, refreshHead merge/gap rules, the
// bounded keyed cache, and listener semantics. fetchPage is a fake that
// records every call; each test uses a distinct cache key.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createPagedCollection, mergeHead } from '../lib/paged.js';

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

// listFetch serves a caller-owned ordered list by offset/limit, so a test
// can change the server's list between reads and inspect every offset asked.
const listFetch = (data, calls = []) => async ({ offset = 0, limit }) => {
  calls.push(offset);
  const items = data.slice(offset, offset + limit).map((r) => ({ ...r }));
  return { items, hasMore: offset + items.length < data.length, nextCursor: undefined };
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
  const data = [
    { id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }, { id: 'e' }, { id: 'f' }, { id: 'g' }, { id: 'h' },
  ];
  const c = createPagedCollection({ key: 'p5', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'd', 'e', 'f']);
  // A new thread at the head and two rows rewritten: the page proves the join.
  data.splice(0, 2, { id: 'x' }, { id: 'a', v: 2 }, { id: 'b', v: 2 });
  calls.length = 0;
  await c.refreshHead();
  const rows = c.getState().rows;
  assert.deepEqual(ids(rows), ['x', 'a', 'b', 'c', 'd', 'e', 'f']);
  assert.equal(rows.filter((r) => r.id === 'a').length, 1);
  assert.equal(rows[1].v, 2);
  assert.deepEqual(calls, [0], 'the refresh read the head page only');
  // Paging continues past the merged rows, at the offset the merged list
  // ends at (nothing is left on this server, so the page comes back empty).
  calls.length = 0;
  await c.loadNext();
  assert.deepEqual(calls, [7], 'the next page asked the offset the merged list ends at');
  assert.deepEqual(ids(c.getState().rows), ids(data), 'paging after the merge lost or repeated a row');
  assert.equal(c.getState().hasMore, false);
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

test('P12 refreshHead with no shared keys reads the held range again and takes the server list', async () => {
  const calls = [];
  const data = [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }];
  const c = createPagedCollection({ key: 'p12', paging: 'offset', pageSize: 2, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'd']);
  const genBefore = c.getState().generation;
  // The whole collection moved: none of the held keys is on the page.
  data.splice(0, data.length, { id: 'x' }, { id: 'y' }, { id: 'z' }, { id: 'w' });
  calls.length = 0;
  await c.refreshHead();
  let s = c.getState();
  assert.deepEqual(ids(s.rows), ['x', 'y', 'z', 'w'], 'the moved list was not read back');
  assert.equal(s.hasMore, false);
  assert.equal(s.generation, genBefore + 1);
  assert.deepEqual(calls, [0, 0, 2], 'the head read, then the held range from the top');
  await c.loadNext();
  s = c.getState();
  assert.equal(s.rows.length, 4, 'a Load more after the re-read fetched a page that was not there');
  c.dispose();
});

test('P13 refreshHead drops a held row the page no longer carries inside its range', async () => {
  const calls = [];
  const data = [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'x' }, { id: 'y' }];
  const c = createPagedCollection({ key: 'p13', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c', 'x', 'y']);
  // b is gone and a was rewritten: the page cannot prove the join, so the
  // held range is read again rather than guessed.
  data.splice(1, 1);
  data[0].v = 2;
  calls.length = 0;
  await c.refreshHead();
  const rows = c.getState().rows;
  assert.deepEqual(ids(rows), ['a', 'c', 'x', 'y']);
  assert.equal(rows[0].v, 2);
  assert.deepEqual(calls, [0, 0, 3], 'the head read, then the held range from the top');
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

test('P16 updateItem patches a loaded row, keeps the rest, and paging continues', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'pu1', paging: 'offset', pageSize: 3, keyOf, fetchPage: offsetFetch(9, calls) });
  await c.loadFirst();
  await c.loadNext();
  let notes = 0;
  c.subscribe(() => notes++);
  const gen = c.getState().generation;
  c.updateItem('r2', (row) => ({ ...row, v: 9 }));
  const s = c.getState();
  assert.equal(s.rows.length, 6);
  assert.equal(s.rows[2].v, 9);
  assert.equal(s.rows[2].id, 'r2');
  assert.equal(s.rows[0].id, 'r0');
  assert.equal(s.hasMore, true, 'the cursor side is preserved');
  assert.equal(s.status, 'idle');
  assert.equal(notes, 1, 'one notify for the mutation');
  assert.equal(s.generation, gen + 1);
  await c.loadNext();
  assert.deepEqual(calls, [0, 3, 6], 'the next page still resumes at the held offset');
  assert.equal(c.getState().rows.length, 9);
  c.dispose();
});

test('P17 updateItem with null drops only the matching row and moves the offset down', async () => {
  const calls = [];
  const data = [0, 1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ id: `r${i}` }));
  const c = createPagedCollection({ key: 'pu2', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  // The server confirmed r2 deleted: the row goes and the list below it
  // moves up one, so the paging offset must follow.
  data.splice(2, 1);
  c.updateItem('r2', () => null);
  const s = c.getState();
  assert.deepEqual(ids(s.rows), ['r0', 'r1', 'r3', 'r4', 'r5']);
  assert.equal(s.hasMore, true);
  calls.length = 0;
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ids(data), 'the next page skipped a row the drop moved up');
  assert.deepEqual(calls, [5], 'the next page asked the offset one row early');
  c.dispose();
});

test('P18 updateItem on an absent key does nothing at all', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'pu3', paging: 'offset', pageSize: 3, keyOf, fetchPage: offsetFetch(9, calls) });
  await c.loadFirst();
  await c.loadNext();
  let notes = 0;
  c.subscribe(() => notes++);
  const before = c.getState();
  c.updateItem('missing', (row) => ({ ...row, v: 1 }));
  const after = c.getState();
  assert.equal(notes, 0, 'an absent key never notifies');
  assert.equal(after.generation, before.generation, 'an absent key never bumps the generation');
  assert.deepEqual(ids(after.rows), ids(before.rows));
  assert.equal(after.hasMore, before.hasMore);
  assert.equal(after.status, before.status);
  assert.equal(calls.length, 2, 'no fetch for a mutation');
  c.dispose();
});

test('P19 a stale loadNext answer cannot resurrect the pre-mutation rows', async () => {
  const pending = [];
  const fetchPage = () => new Promise((resolve) => pending.push(resolve));
  const c = createPagedCollection({ key: 'pu4', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  const first = c.loadFirst();
  pending[0]({ items: [{ id: 'a' }, { id: 'b' }], hasMore: true, nextCursor: undefined });
  await first;
  const next = c.loadNext();
  assert.equal(pending.length, 2, 'the second page is in flight');
  c.updateItem('a', (row) => ({ ...row, v: 9 }));
  // The stale page-2 answer lands after the mutation: the generation moved
  // on and the request was aborted, so it is dropped silently.
  pending[1]({ items: [{ id: 'c' }, { id: 'd' }], hasMore: false, nextCursor: undefined });
  await next;
  const s = c.getState();
  assert.deepEqual(ids(s.rows), ['a', 'b'], 'the stale page appended anyway');
  assert.equal(s.rows[0].v, 9, 'the mutation was overwritten');
  assert.equal(s.status, 'idle');
  c.dispose();
});

test('P20 a stale refreshHead answer cannot overwrite an updateItem row', async () => {
  const pending = [];
  let call = 0;
  const fetchPage = ({ offset = 0 }) => {
    call++;
    if (call <= 2) {
      const start = offset;
      const items = [{ id: 'a' }, { id: 'b' }, { id: 'c' }].slice(start, start + 2);
      return Promise.resolve({ items, hasMore: start + items.length < 3, nextCursor: undefined });
    }
    return new Promise((resolve) => pending.push(resolve));
  };
  const c = createPagedCollection({ key: 'pu5', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['a', 'b', 'c']);
  const rh = c.refreshHead();
  assert.equal(pending.length, 1, 'the head refresh is in flight');
  c.updateItem('b', (row) => ({ ...row, v: 7 }));
  // The stale head page still carries b with its old shape; merged it
  // would revert v to 0 — the drop keeps the mutation.
  pending[0]({ items: [{ id: 'a' }, { id: 'b', v: 0 }], hasMore: true, nextCursor: undefined });
  await rh;
  const s = c.getState();
  assert.deepEqual(ids(s.rows), ['a', 'b', 'c']);
  assert.equal(s.rows[1].v, 7, 'the stale head page overwrote the mutation');
  assert.equal(s.status, 'idle');
  c.dispose();
});

test('P21 updateItem writes the cache a recreated controller restores', async () => {
  const c = createPagedCollection({ key: 'pu6', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(120) });
  await c.loadFirst();
  c.updateItem('r7', (row) => ({ ...row, v: 'patched' }));
  c.dispose();
  const calls = [];
  const again = createPagedCollection({ key: 'pu6', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(120, calls) });
  assert.equal(again.getState().rows[7].v, 'patched', 'the cache kept the pre-mutation row');
  assert.equal(calls.length, 0, 'the restored controller fetched anyway');
  again.dispose();
});

test('P22 an absent-key updateItem still drops the in-flight page that could carry the row', async () => {
  const pending = [];
  const fetchPage = () => new Promise((resolve) => pending.push(resolve));
  const c = createPagedCollection({ key: 'pu7', paging: 'offset', pageSize: 2, keyOf, fetchPage });
  const first = c.loadFirst();
  pending[0]({ items: [{ id: 'a' }, { id: 'b' }], hasMore: true, nextCursor: undefined });
  await first;
  const next = c.loadNext();
  assert.equal(pending.length, 2, 'the second page is in flight');
  // 'z' is not loaded, but the in-flight page-2 answer can still carry it —
  // the mutation must invalidate that answer even though no row matches.
  c.updateItem('z', (row) => ({ ...row, v: 9 }));
  pending[1]({ items: [{ id: 'c' }, { id: 'z', v: 0 }], hasMore: false, nextCursor: undefined });
  await next;
  const s = c.getState();
  assert.deepEqual(ids(s.rows), ['a', 'b'], 'the stale page appended anyway');
  assert.equal(s.status, 'idle', 'the aborted load left the status stuck');
  // Paging resumes from the held rows: the next read asks the server again
  // and lands the committed shape, not the stale one.
  const again = c.loadNext();
  pending[2]({ items: [{ id: 'c' }, { id: 'z', v: 9 }], hasMore: false, nextCursor: undefined });
  await again;
  const after = c.getState();
  assert.deepEqual(ids(after.rows), ['a', 'b', 'c', 'z']);
  assert.equal(after.rows[3].v, 9, 'the fresh page carried the mutation');
  c.dispose();
});

// ---------- reload(): quiet re-read of the held range ----------

const tick = () => new Promise((r) => setTimeout(r, 0));

// rowsFetch serves `data` by offset/limit like offsetFetch but over a
// caller-owned array, so a test can mutate a row between reads. `gate`
// receives each call's offset and may return a promise the answer waits
// on — the held-page trick that proves reload swaps only at the end.
const rowsFetch = (data, calls = [], gate) => async ({ offset = 0, limit }) => {
  calls.push(offset);
  const items = data.slice(offset, offset + limit).map((r) => ({ ...r }));
  const page = { items, hasMore: offset + items.length < data.length, nextCursor: undefined };
  if (gate) {
    const hold = gate(offset);
    if (hold) await hold;
  }
  return page;
};

test('P23 reload re-reads each loaded page once and swaps rows only at the end', async () => {
  const data = Array.from({ length: 8 }, (_, i) => ({ id: `r${i}`, v: i }));
  const calls = [];
  const releases = [];
  let holdLast = false;
  const c = createPagedCollection({
    key: 'pr1', paging: 'offset', pageSize: 2, keyOf,
    fetchPage: rowsFetch(data, calls, (offset) => (holdLast && offset === 4 ? new Promise((res) => releases.push(res)) : null)),
  });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  assert.deepEqual(calls, [0, 2, 4]);
  assert.equal(c.getState().rows.length, 6);

  calls.length = 0;
  holdLast = true;
  data[2] = { id: 'r2', v: 99 }; // a row on the second page changed
  const rl = c.reload();
  for (let i = 0; i < 10; i++) await tick();
  assert.deepEqual(calls, [0, 2, 4], 'reload did not ask offsets 0, 2, 4 once each');
  // The last page is still in flight: nothing on screen may have moved.
  assert.equal(c.getState().rows[2].v, 2, 'rows swapped before the last page answered');
  releases[0]();
  await rl;
  const s = c.getState();
  assert.equal(s.rows[2].v, 99, 'the changed row was not replaced');
  assert.equal(s.rows.length, 6);
  assert.equal(s.status, 'idle');

  // Paging continues from the re-read range: the next page asks offset 6.
  calls.length = 0;
  holdLast = false;
  await c.loadNext();
  assert.deepEqual(calls, [6]);
  assert.equal(c.getState().rows.length, 8);
  c.dispose();
});

test('P24 a failed reload keeps the held rows and reports error', async () => {
  const data = Array.from({ length: 6 }, (_, i) => ({ id: `r${i}`, v: i }));
  const calls = [];
  let failReload = false;
  const c = createPagedCollection({
    key: 'pr2', paging: 'offset', pageSize: 2, keyOf,
    fetchPage: async (a) => {
      calls.push(a.offset);
      if (failReload && a.offset === 2) throw new Error('page two boom');
      const items = data.slice(a.offset, a.offset + a.limit).map((r) => ({ ...r }));
      return { items, hasMore: a.offset + items.length < data.length, nextCursor: undefined };
    },
  });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  assert.equal(c.getState().rows.length, 6);

  failReload = true;
  await c.reload();
  const s = c.getState();
  assert.equal(s.status, 'error');
  assert.equal(s.error, 'page two boom');
  assert.deepEqual(ids(s.rows), ['r0', 'r1', 'r2', 'r3', 'r4', 'r5'], 'the held rows were dropped');
  c.dispose();
});

test('P25 a loadFirst during a reload wins and the stale reload is dropped', async () => {
  const data = Array.from({ length: 8 }, (_, i) => ({ id: `r${i}`, v: i }));
  const calls = [];
  const releases = [];
  let holdReload = false;
  const c = createPagedCollection({
    key: 'pr3', paging: 'offset', pageSize: 2, keyOf,
    fetchPage: rowsFetch(data, calls, (offset) => (holdReload && offset === 2 ? new Promise((res) => releases.push(res)) : null)),
  });
  await c.loadFirst();
  await c.loadNext(); // two pages held: offsets 0 and 2
  assert.equal(c.getState().rows.length, 4);

  holdReload = true;
  const rl = c.reload(); // re-reads offsets 0, then 2 — the second is held
  for (let i = 0; i < 10; i++) await tick();
  assert.deepEqual(calls.slice(-2), [0, 2], 'the reload did not reach its held page');

  // A filter change mid-reload is a new generation: its own first page
  // lands, and the stale reload's held answer is dropped on arrival.
  const lf = c.loadFirst();
  await lf;
  assert.equal(c.getState().rows.length, 2, 'loadFirst did not reset to one page');
  releases[0]();
  await rl;
  const s = c.getState();
  assert.equal(s.rows.length, 2, 'the stale reload appended its pages anyway');
  assert.equal(s.status, 'idle');
  c.dispose();
});

test('P26 reload of an empty collection reads one page', async () => {
  const calls = [];
  const c = createPagedCollection({ key: 'pr4', paging: 'offset', pageSize: 50, keyOf, fetchPage: offsetFetch(0, calls) });
  await c.loadFirst();
  assert.equal(c.getState().rows.length, 0);
  calls.length = 0;
  await c.reload();
  assert.deepEqual(calls, [0], 'an empty collection did not read exactly one page');
  assert.equal(c.getState().status, 'idle');
  c.dispose();
});

// ---------- mergeHead: the offset list's join rule ----------

test('P27 mergeHead joins a page that proves the join and refuses one that does not', () => {
  const row = (id) => ({ id });
  const held = ['a', 'b', 'c', 'd', 'e'].map(row);
  const page = (...xs) => xs.map(row);
  const cases = [
    ['an insert at the head', held, page('x', 'a', 'b'), ['x', 'a', 'b', 'c', 'd', 'e']],
    ['a deep held row bumped to the head', held, page('e', 'a', 'b'), ['e', 'a', 'b', 'c', 'd']],
    ['an unheld row bumped to the head', held, page('f', 'a', 'b'), ['f', 'a', 'b', 'c', 'd', 'e']],
    ['two inserts at the head', held, page('x', 'y', 'a'), ['x', 'y', 'a', 'b', 'c', 'd', 'e']],
    ['a removed row inside the page range', held, page('a', 'c', 'd'), null],
    ['a row moved below the page', held, page('b', 'c', 'd'), null],
    ['a page that shares nothing', held, page('x', 'y', 'z'), null],
    ['an empty page', held, page(), null],
    ['nothing held', [], page('x', 'y'), ['x', 'y']],
    ['a page longer than the held rows', page('a', 'b'), page('a', 'b', 'c'), null],
  ];
  for (const [name, rows, items, want] of cases) {
    const out = mergeHead(rows, items, keyOf);
    assert.deepEqual(out === null ? null : ids(out), want, name);
  }
  assert.deepEqual(ids(held), ['a', 'b', 'c', 'd', 'e'], 'mergeHead mutated the held rows');
});

// ---------- offset + append: the paging offset and the join ----------

test('P28 offset+append: a deep held row bumped to the head keeps every row, in the server order', async () => {
  const calls = [];
  const data = [0, 1, 2, 3, 4, 5].map((i) => ({ id: `r${i}` }));
  const c = createPagedCollection({ key: 'p28', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  assert.deepEqual(ids(c.getState().rows), ['r0', 'r1', 'r2', 'r3', 'r4', 'r5']);
  data.unshift(data.splice(5, 1)[0]); // r5 bumped to the head
  calls.length = 0;
  await c.refreshHead();
  assert.deepEqual(ids(c.getState().rows), ids(data), 'a held row the page never spoke about was dropped');
  assert.deepEqual(calls, [0], 'the page proved the join, so no re-read was needed');
  c.dispose();
});

test('P29 offset+append: the paging offset follows an insert found by refreshHead', async () => {
  const calls = [];
  const data = [0, 1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ id: `r${i}` }));
  const c = createPagedCollection({ key: 'p29', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  data.unshift({ id: 'n0' });
  calls.length = 0;
  await c.refreshHead();
  assert.deepEqual(ids(c.getState().rows), ['n0', 'r0', 'r1', 'r2', 'r3', 'r4', 'r5']);
  await c.loadNext();
  const rows = ids(c.getState().rows);
  assert.deepEqual(rows, ids(data), 'the next page repeated a row or skipped one');
  assert.deepEqual(calls, [0, 7], 'the next page did not ask the offset the insert moved to');
  c.dispose();
});

test('P30 offset+append: loadNext that repeats a held key reads the held range plus one page', async () => {
  const calls = [];
  const data = [0, 1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ id: `r${i}` }));
  const c = createPagedCollection({ key: 'p30', paging: 'offset', pageSize: 3, keyOf, fetchPage: listFetch(data, calls) });
  await c.loadFirst();
  await c.loadNext();
  // A thread appeared above the held rows: the page at offset 6 now starts
  // with r5, which is held.
  data.unshift({ id: 'n0' });
  calls.length = 0;
  await c.loadNext();
  const rows = ids(c.getState().rows);
  assert.equal(rows.filter((id, i) => rows.indexOf(id) !== i).length, 0, 'the repeated row was appended twice');
  assert.deepEqual(rows, ids(data.slice(0, 9)), 'the held range was not read back in the server order');
  assert.deepEqual(calls, [6, 0, 3, 6], 'the repeated page was appended instead of read again');
  calls.length = 0;
  await c.loadNext();
  assert.deepEqual(calls, [9]);
  assert.deepEqual(ids(c.getState().rows), ids(data));
  c.dispose();
});

test('P31 a quiet refresh whose held-range re-read fails keeps the rows and their status', async () => {
  const calls = [];
  const data = [0, 1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ id: `r${i}` }));
  let failPage = 0;
  const fetchPage = async ({ offset = 0, limit }) => {
    calls.push(offset);
    if (failPage !== 0 && offset === failPage) throw new Error('page two boom');
    const items = data.slice(offset, offset + limit).map((r) => ({ ...r }));
    return { items, hasMore: offset + items.length < data.length, nextCursor: undefined };
  };
  const c = createPagedCollection({ key: 'p31', paging: 'offset', pageSize: 3, keyOf, fetchPage });
  await c.loadFirst();
  await c.loadNext();
  const before = ids(c.getState().rows);
  data.splice(1, 1); // r1 deleted: the head page cannot prove the join
  failPage = 3; // the second page of the re-read throws
  calls.length = 0;
  await c.refreshHead(true);
  let s = c.getState();
  assert.deepEqual(ids(s.rows), before, 'a quiet failure dropped the held rows');
  assert.equal(s.status, 'idle', 'a quiet failure changed the status');
  assert.equal(s.error, null);
  assert.deepEqual(calls, [0, 0, 3], 'the quiet refresh never re-read the held range');

  // The same failure on a visible read is reported, and still keeps the rows.
  calls.length = 0;
  await c.refreshHead();
  s = c.getState();
  assert.equal(s.status, 'error');
  assert.equal(s.error, 'page two boom');
  assert.deepEqual(ids(s.rows), before);
  c.dispose();
});
