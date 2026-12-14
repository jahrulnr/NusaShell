// Ticket detail data layer: one read primes both paged collections,
// commentsBefore/activityBefore cursors walk older pages, refreshHead
// merges or gap-resets, chronologicalComments memoizes on rows identity.
// Each test uses a unique ref so the paged LRU never leaks across tests.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTicketDetail } from '../lib/ticket-detail.js';

const comment = (id, seq) => ({ id, seq, body: id });
const activity = (seq) => ({ seq, kind: 'status', field: 'status' });

const page = (items, nextCursor, hasMore = nextCursor !== undefined) => ({
  total: items.length, returned: items.length, remaining: hasMore ? 1 : 0, hasMore, nextCursor,
});

// res: { ticket, comments (oldest first), commentsPage, activity (newest
// first), activityPage }. A queued Error or function(opts) throws/replies
// for that call; the last entry repeats.
const makeRead = (script) => {
  const calls = [];
  const read = async (opts) => {
    calls.push(opts);
    const next = script.length > 1 ? script.shift() : script[script.length - 1];
    const value = typeof next === 'function' ? next(opts) : next;
    if (value instanceof Error) throw value;
    return value;
  };
  return { read, calls };
};

const detailRes = ({ ticket = { id: 't' }, comments = [], cpage, activity = [], apage }) => ({
  ticket,
  comments,
  commentsPage: cpage || page(comments, undefined, false),
  activity,
  activityPage: apage || page(activity, undefined, false),
});

const chronoIds = (d) => d.chronologicalComments().map((c) => c.id);
const rowIds = (d) => d.comments.getState().rows.map((c) => c.id);

test('T1 open makes exactly one read with seen and limit, no cursors', async () => {
  const { read, calls } = makeRead([detailRes({})]);
  const d = createTicketDetail({ projectId: 'p', ref: 't1', read });
  await d.open({ seen: true });
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0], { seen: true, limit: 20 });
  d.dispose();
});

test('T2 open primes comments newest-first; chronologicalComments is oldest first', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const { read } = makeRead([detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 't2', read });
  await d.open({});
  assert.deepEqual(chronoIds(d), ['c1', 'c2', 'c3']);
  assert.deepEqual(rowIds(d), ['c3', 'c2', 'c1']);
  d.dispose();
});

test('T3 loadEarlier comments reads commentsBefore the page cursor and appends older rows', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const c0a = comment('c0a', 9), c0b = comment('c0b', 10);
  const { read, calls } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    detailRes({ comments: [c0a, c0b], cpage: page([c0a, c0b], 9, false) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't3', read });
  await d.open({});
  assert.equal(calls.length, 1);
  await d.loadEarlier('comments');
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[1], { commentsBefore: 11, limit: 20 });
  assert.deepEqual(chronoIds(d), ['c0a', 'c0b', 'c1', 'c2', 'c3']);
  d.dispose();
});

test('T4 refresh merges the new head, keeps older rows, no duplicates', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const c0a = comment('c0a', 9), c0b = comment('c0b', 10);
  const c4 = comment('c4', 14);
  const { read, calls } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    detailRes({ comments: [c0a, c0b], cpage: page([c0a, c0b], 9, false) }),
    detailRes({ ticket: { id: 't', v: 2 }, comments: [c2, c3, c4], cpage: page([c2, c3, c4], 12, true) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't4', read });
  await d.open({});
  await d.loadEarlier('comments');
  await d.refresh();
  assert.deepEqual(calls[2], { limit: 20 });
  assert.equal('seen' in calls[2], false);
  assert.deepEqual(chronoIds(d), ['c0a', 'c0b', 'c1', 'c2', 'c3', 'c4']);
  assert.equal(new Set(rowIds(d)).size, rowIds(d).length);
  d.dispose();
});

test('T5 refresh page sharing no key resets to the new first page', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const x7 = comment('x7', 70), x8 = comment('x8', 80);
  const { read } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    detailRes({ comments: [x7, x8], cpage: page([x7, x8], 70, true) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't5', read });
  await d.open({});
  await d.refresh();
  assert.deepEqual(chronoIds(d), ['x7', 'x8']);
  d.dispose();
});

test('T6 history pages backward by activityBefore and appends newest-first', async () => {
  const a1 = activity(10), a2 = activity(20), a3 = activity(30);
  const a0 = activity(5);
  const { read, calls } = makeRead([
    detailRes({ activity: [a3, a2, a1], apage: page([a3, a2, a1], 10, true) }),
    detailRes({ activity: [a0], apage: page([a0], undefined, false) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't6', read });
  await d.open({});
  assert.deepEqual(d.history.getState().rows.map((a) => a.seq), [30, 20, 10]);
  await d.loadEarlier('history');
  assert.deepEqual(calls[1], { activityBefore: 10, limit: 20 });
  assert.deepEqual(d.history.getState().rows.map((a) => a.seq), [30, 20, 10, 5]);
  d.dispose();
});

test('T7 a failed loadEarlier keeps rows, sets error, retry clears and appends', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const c0a = comment('c0a', 9), c0b = comment('c0b', 10);
  const { read } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    new Error('boom'),
    detailRes({ comments: [c0a, c0b], cpage: page([c0a, c0b], 9, false) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't7', read });
  await d.open({});
  await d.loadEarlier('comments');
  let state = d.comments.getState();
  assert.equal(state.status, 'error');
  assert.equal(state.error, 'boom');
  assert.deepEqual(rowIds(d), ['c3', 'c2', 'c1']);
  await d.loadEarlier('comments');
  state = d.comments.getState();
  assert.equal(state.status, 'idle');
  assert.equal(state.error, null);
  assert.deepEqual(chronoIds(d), ['c0a', 'c0b', 'c1', 'c2', 'c3']);
  d.dispose();
});

test('T8 empty ticket: no comments, hasMore false, loadEarlier fetches nothing', async () => {
  const { read, calls } = makeRead([detailRes({})]);
  const d = createTicketDetail({ projectId: 'p', ref: 't8', read });
  await d.open({});
  assert.deepEqual(chronoIds(d), []);
  assert.equal(d.comments.getState().hasMore, false);
  await d.loadEarlier('comments');
  assert.equal(calls.length, 1);
  d.dispose();
});

test('T9 ticket getter returns the open ticket, then the refreshed one', async () => {
  const t1 = { id: 'tk1' }, t2 = { id: 'tk2' };
  const { read } = makeRead([
    detailRes({ ticket: t1 }),
    detailRes({ ticket: t2 }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't9', read });
  assert.equal(d.ticket, null);
  await d.open({});
  assert.equal(d.ticket, t1);
  await d.refresh();
  assert.equal(d.ticket, t2);
  d.dispose();
});

test('T10 chronologicalComments memoizes on rows identity', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13), c4 = comment('c4', 14);
  const { read } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, false) }),
    detailRes({ comments: [c2, c3, c4], cpage: page([c2, c3, c4], 12, false) }),
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 't10', read });
  await d.open({});
  const first = d.chronologicalComments();
  assert.equal(d.chronologicalComments(), first);
  await d.refresh();
  const second = d.chronologicalComments();
  assert.notEqual(second, first);
  assert.deepEqual(second.map((c) => c.id), ['c1', 'c2', 'c3', 'c4']);
  d.dispose();
});

test('T11 dispose stops loadEarlier from reading', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const { read, calls } = makeRead([detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 't11', read });
  await d.open({});
  d.dispose();
  await d.loadEarlier('comments');
  assert.equal(calls.length, 1);
});
