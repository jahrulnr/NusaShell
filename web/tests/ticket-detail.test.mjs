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

// applyCommentChange is the data half of a resource.changed commentChange —
// and of a local edit/delete's own confirmation, which sends the same
// shape. It patches loaded rows only and never reads.

test('T12 an edit change rewrites the body and keeps every other field', async () => {
  const c1 = { id: 'c1', seq: 11, body: 'old text', author: { kind: 'owner' }, files: [{ id: 'f1' }], createdAt: 'then' };
  const c2 = comment('c2', 12);
  const { read, calls } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, true) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc1', read });
  await d.open({});
  const before = calls.length;
  d.applyCommentChange({ id: 'c1', body: 'new text' });
  const row = d.comments.getState().rows.find((r) => r.id === 'c1');
  assert.equal(row.body, 'new text');
  assert.equal(row.seq, 11);
  assert.equal(row.author.kind, 'owner');
  assert.equal(row.files.length, 1);
  assert.equal(row.createdAt, 'then');
  assert.equal(d.comments.getState().rows.length, 2, 'the other comment is untouched');
  assert.equal(calls.length, before, 'applying a change reads nothing');
  d.dispose();
});

test('T13 an edit change carries the empty string, not a delete', async () => {
  const c1 = { id: 'c1', seq: 11, body: 'old', author: { kind: 'owner' }, files: [{ id: 'f1' }], createdAt: 'then' };
  const { read } = makeRead([detailRes({ comments: [c1], cpage: page([c1], 11, false) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc2', read });
  await d.open({});
  d.applyCommentChange({ id: 'c1', body: '' });
  const row = d.comments.getState().rows.find((r) => r.id === 'c1');
  assert.ok(row, 'an empty body is still an edit, not a removal');
  assert.equal(row.body, '');
  assert.equal(row.files.length, 1, 'attachments survive the empty body');
  d.dispose();
});

test('T14 a delete change drops only the matching loaded row', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const { read, calls } = makeRead([detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc3', read });
  await d.open({});
  const before = calls.length;
  d.applyCommentChange({ id: 'c2', deleted: true });
  assert.deepEqual(rowIds(d), ['c3', 'c1'], 'the target alone is gone');
  assert.equal(calls.length, before, 'a delete reads nothing either');
  d.dispose();
});

test('T15 an unloaded or malformed change is a complete no-op', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  const { read, calls } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, true) })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc4', read });
  await d.open({});
  let notes = 0;
  d.comments.subscribe(() => notes++);
  const gen = d.comments.getState().generation;
  d.applyCommentChange({ id: 'not-loaded', body: 'x' });
  d.applyCommentChange({ id: 'not-loaded', deleted: true });
  d.applyCommentChange({ deleted: true });
  d.applyCommentChange(null);
  d.applyCommentChange({ id: 'c1' });
  assert.equal(notes, 0, 'a no-op change still notified');
  assert.equal(d.comments.getState().generation, gen);
  assert.deepEqual(rowIds(d), ['c2', 'c1']);
  assert.equal(calls.length, 1, 'no reads for changes');
  d.dispose();
});

test('T16 commentsTotal is not touched locally — the next read stays authoritative', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  const cpage = { total: 9, returned: 2, remaining: 7, hasMore: true, nextCursor: 11 };
  const { read } = makeRead([detailRes({ comments: [c1, c2], cpage })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc5', read });
  await d.open({});
  assert.equal(d.comments.total, 9);
  d.applyCommentChange({ id: 'c1', body: 'edited' });
  d.applyCommentChange({ id: 'c2', deleted: true });
  assert.equal(d.comments.total, 9, 'a local edit/delete must not recount the ticket');
  d.dispose();
});

test('T17 two controllers on the same ticket converge on the same change', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const doc = () => detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) });
  const a = createTicketDetail({ projectId: 'p', ref: 'tc6', read: makeRead([doc()]).read });
  const b = createTicketDetail({ projectId: 'p', ref: 'tc6', read: makeRead([doc()]).read });
  await a.open({});
  await b.open({});
  // The resource.changed fan-out reaches every open pane: each applies the
  // same change to its own loaded rows.
  const change = { id: 'c2', body: 'synced' };
  a.applyCommentChange(change);
  b.applyCommentChange(change);
  assert.deepEqual(rowIds(a), rowIds(b));
  assert.equal(a.comments.getState().rows.find((r) => r.id === 'c2').body, 'synced');
  assert.equal(b.comments.getState().rows.find((r) => r.id === 'c2').body, 'synced');
  a.applyCommentChange({ id: 'c3', deleted: true });
  b.applyCommentChange({ id: 'c3', deleted: true });
  assert.deepEqual(rowIds(a), ['c2', 'c1']);
  assert.deepEqual(rowIds(b), ['c2', 'c1']);
  a.dispose();
  b.dispose();
});

test('T18 a change during an older-page load drops the stale page', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const c0 = comment('c0', 9);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const { read, calls } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    () => gate,
  ]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc7', read });
  await d.open({});
  const pending = d.loadEarlier('comments');
  assert.equal(calls.length, 2, 'the older-page read is in flight');
  d.applyCommentChange({ id: 'c2', body: 'patched' });
  release(detailRes({ comments: [c0], cpage: page([c0], 9, false) }));
  await pending;
  const s = d.comments.getState();
  assert.deepEqual(rowIds(d), ['c3', 'c2', 'c1'], 'the stale page appended anyway');
  assert.equal(s.rows.find((r) => r.id === 'c2').body, 'patched');
  assert.equal(s.status, 'idle');
  // The cursor survived: the next older page still asks at the held seq.
  await d.loadEarlier('comments');
  assert.deepEqual(calls[2], { commentsBefore: 11, limit: 20 }, 'paging did not resume at the cursor');
  d.dispose();
});

// The wire's commentChange is {id, deleted} — no body. An edit notice
// ({id, deleted:false}) invalidates in-flight page reads and fetches the
// comment itself only when its row is loaded; the fetch lands only while
// no later change for that id has arrived.

// makeReadComment scripts the per-comment GET; calls records each id.
const makeReadComment = (script) => {
  const calls = [];
  const readComment = async (id) => {
    calls.push(id);
    const next = script.length > 1 ? script.shift() : script[script.length - 1];
    const value = typeof next === 'function' ? next(id) : next;
    if (value instanceof Error) throw value;
    return value;
  };
  return { readComment, calls };
};

const fetchedComment = (id, seq, body, over = {}) => ({
  id, seq, body, author: { kind: 'owner' }, files: [], createdAt: 'then', ...over,
});

test('T19 an edit notice fetches the loaded comment once and replaces the row', async () => {
  const c1 = { id: 'c1', seq: 11, body: 'old', author: { kind: 'owner' }, files: [{ id: 'f1' }], createdAt: 'then' };
  const c2 = comment('c2', 12);
  const { read } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, true) })]);
  const fetched = fetchedComment('c1', 11, 'fetched body', { files: [{ id: 'f1' }, { id: 'f2' }] });
  const { readComment, calls: ccalls } = makeReadComment([fetched]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc8', read, readComment });
  await d.open({});
  const applied = d.applyCommentChange({ id: 'c1', deleted: false });
  assert.ok(applied && typeof applied.then === 'function', 'a loaded edit notice returns the fetch promise');
  await applied;
  assert.deepEqual(ccalls, ['c1'], 'exactly one comment read');
  const row = d.comments.getState().rows.find((r) => r.id === 'c1');
  assert.equal(row.body, 'fetched body');
  assert.equal(row.files.length, 2, 'the whole projection replaced the row');
  assert.equal(row.seq, 11);
  assert.equal(row.createdAt, 'then');
  d.dispose();
});

test('T20 an edit notice for an unloaded id drops pending pages and reads no comment', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12), c3 = comment('c3', 13);
  const c0 = comment('c0', 9);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const { read } = makeRead([
    detailRes({ comments: [c1, c2, c3], cpage: page([c1, c2, c3], 11, true) }),
    () => gate,
    detailRes({ comments: [c0], cpage: page([c0], 9, false) }),
  ]);
  const { readComment, calls: ccalls } = makeReadComment([fetchedComment('x', 1, 'x')]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc9', read, readComment });
  await d.open({});
  const pending = d.loadEarlier('comments');
  const applied = d.applyCommentChange({ id: 'c-unloaded', deleted: false });
  assert.equal(applied, undefined, 'an unloaded id fetches nothing');
  release(detailRes({ comments: [c0], cpage: page([c0], 9, false) }));
  await pending;
  assert.deepEqual(rowIds(d), ['c3', 'c2', 'c1'], 'the stale page appended anyway');
  assert.equal(ccalls.length, 0, 'an unloaded id fetched a comment');
  await d.loadEarlier('comments');
  assert.deepEqual(rowIds(d), ['c3', 'c2', 'c1', 'c0'], 'paging resumed at the cursor');
  d.dispose();
});

test('T21 a delete during a pending edit fetch keeps the row gone', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  const { read } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, false) })]);
  let release;
  const gate = new Promise((r) => { release = r; });
  const { readComment } = makeReadComment([() => gate]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc10', read, readComment });
  await d.open({});
  const applied = d.applyCommentChange({ id: 'c1', deleted: false });
  d.applyCommentChange({ id: 'c1', deleted: true });
  assert.deepEqual(rowIds(d), ['c2'], 'the delete did not remove the row');
  release(fetchedComment('c1', 11, 'too late'));
  await applied;
  assert.deepEqual(rowIds(d), ['c2'], 'the late fetch resurrected the deleted row');
  d.dispose();
});

test('T22 an earlier edit fetch resolving after a later one cannot overwrite it', async () => {
  const c1 = comment('c1', 11);
  const { read } = makeRead([detailRes({ comments: [c1], cpage: page([c1], 11, false) })]);
  const releases = [];
  const readComment = (id) => new Promise((resolve) => {
    const n = releases.length + 1;
    releases.push(() => resolve(fetchedComment(id, 11, 'fetch-' + n)));
  });
  const d = createTicketDetail({ projectId: 'p', ref: 'tc11', read, readComment });
  await d.open({});
  const first = d.applyCommentChange({ id: 'c1', deleted: false });
  const second = d.applyCommentChange({ id: 'c1', deleted: false });
  assert.equal(releases.length, 2, 'each notice fetched the comment');
  releases[1]();
  await second;
  assert.equal(d.comments.getState().rows[0].body, 'fetch-2');
  releases[0]();
  await first;
  assert.equal(d.comments.getState().rows[0].body, 'fetch-2', 'the stale fetch overwrote the newer body');
  d.dispose();
});

test('T23 a head read started before a change cannot land after it', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  let release;
  const gate = new Promise((r) => { release = r; });
  const opened = detailRes({ ticket: { id: 't' }, comments: [c1, c2], cpage: page([c1, c2], 11, false) });
  const stale = detailRes({ ticket: { id: 't', v: 'stale' }, comments: [c1, c2], cpage: page([c1, c2], 11, false) });
  const { read } = makeRead([opened, () => gate]);
  const { readComment } = makeReadComment([fetchedComment('c2', 12, 'event body')]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc12', read, readComment });
  await d.open({});
  const refreshing = d.refresh();
  const applied = d.applyCommentChange({ id: 'c2', deleted: false });
  await applied;
  release(stale);
  await refreshing;
  assert.equal(d.ticket.v, undefined, 'the stale head read replaced the ticket');
  assert.equal(d.comments.getState().rows.find((r) => r.id === 'c2').body, 'event body', 'the stale page reverted the patch');
  d.dispose();
});

test('T24 a failed comment fetch keeps the row and rejects; a 404 removes it', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  const { read } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, false) })]);
  const gone = new Error('gone');
  gone.code = 'not_found';
  const { readComment } = makeReadComment([new Error('boom'), gone]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc13', read, readComment });
  await d.open({});
  await assert.rejects(d.applyCommentChange({ id: 'c1', deleted: false }), /boom/);
  assert.equal(d.comments.getState().rows.find((r) => r.id === 'c1').body, 'c1', 'the row kept its body');
  await d.applyCommentChange({ id: 'c2', deleted: false });
  assert.deepEqual(rowIds(d), ['c1'], 'the 404 did not remove the row');
  d.dispose();
});

test('T25 an empty fetched body lands as an empty string with attachments kept', async () => {
  const c1 = { id: 'c1', seq: 11, body: 'old', author: { kind: 'owner' }, files: [{ id: 'f1' }], createdAt: 'then' };
  const { read } = makeRead([detailRes({ comments: [c1], cpage: page([c1], 11, false) })]);
  const { readComment } = makeReadComment([fetchedComment('c1', 11, '', { files: [{ id: 'f1' }] })]);
  const d = createTicketDetail({ projectId: 'p', ref: 'tc14', read, readComment });
  await d.open({});
  await d.applyCommentChange({ id: 'c1', deleted: false });
  const row = d.comments.getState().rows[0];
  assert.equal(row.body, '');
  assert.equal(row.files.length, 1, 'the attachments survived the empty body');
  d.dispose();
});

test('T26 two controllers converge on the same edit notice', async () => {
  const c1 = comment('c1', 11), c2 = comment('c2', 12);
  const doc = () => detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, false) });
  const fetched = fetchedComment('c2', 12, 'synced');
  const a = createTicketDetail({ projectId: 'p', ref: 'tc15', read: makeRead([doc()]).read, readComment: makeReadComment([fetched]).readComment });
  const b = createTicketDetail({ projectId: 'p', ref: 'tc15', read: makeRead([doc()]).read, readComment: makeReadComment([fetched]).readComment });
  await a.open({});
  await b.open({});
  await Promise.all([
    a.applyCommentChange({ id: 'c2', deleted: false }),
    b.applyCommentChange({ id: 'c2', deleted: false }),
  ]);
  assert.equal(a.comments.getState().rows.find((r) => r.id === 'c2').body, 'synced');
  assert.equal(b.comments.getState().rows.find((r) => r.id === 'c2').body, 'synced');
  a.dispose();
  b.dispose();
});

test('T27 onActors sees every accepted read\'s thread actors — head, pages, and comment fetches', async () => {
  const author = (id, removed) => ({ kind: 'thread', id, name: '@' + id, ...(removed ? { removed: true } : {}) });
  const c1 = { ...comment('c1', 11), author: author('r_head') };
  const c2 = comment('c2', 12);
  const a1 = { ...activity(20), actor: author('r_act', true) };
  const cOld = { ...comment('c0', 9), author: author('r_old') };
  const { read } = makeRead([
    detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, true), activity: [a1], apage: page([a1], 19, true) }),
    detailRes({ comments: [cOld], cpage: page([cOld], 9, false), activity: [], apage: page([], undefined, false) }),
    detailRes({ comments: [], cpage: page([], undefined, false), activity: [a1], apage: page([a1], 19, false) }),
  ]);
  const seen = [];
  const d = createTicketDetail({ projectId: 'p', ref: 'tc16', read, onActors: (views) => seen.push(views.map((v) => v.id)) });
  await d.open({});
  assert.deepEqual(seen, [['r_head', 'r_act']], 'open reports the head page actors once');
  await d.loadEarlier('comments');
  assert.deepEqual(seen[1], ['r_old'], 'an older comment page reports its own actors');
  await d.loadEarlier('history');
  assert.deepEqual(seen[2], ['r_act'], 'an older history page reports its actors');
  d.dispose();
});

test('T28 onActors sees the fetched comment\'s author and skips stale reads', async () => {
  const c1 = { ...comment('c1', 11), author: { kind: 'thread', id: 'r1', name: '@r1' } };
  const c2 = comment('c2', 12);
  const { read } = makeRead([detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, false) })]);
  const fetched = fetchedComment('c1', 11, 'new', { author: { kind: 'thread', id: 'r1', name: '@r1', removed: true } });
  const { readComment } = makeReadComment([fetched]);
  const seen = [];
  const d = createTicketDetail({ projectId: 'p', ref: 'tc17', read, readComment, onActors: (views) => seen.push(views) });
  await d.open({});
  assert.deepEqual(seen[0].map((v) => v.id), ['r1'], 'open reported the comment author');
  await d.applyCommentChange({ id: 'c1', deleted: false });
  assert.equal(seen.length, 2, 'the comment fetch reported its author');
  assert.equal(seen[1][0].removed, true, 'the fetched flag lands too');
  // A superseded open never reports: its actors are not what is on screen.
  const seen2 = [];
  let release;
  const gate = new Promise((r) => { release = r; });
  const { read: read2 } = makeRead([() => gate]);
  const d2 = createTicketDetail({ projectId: 'p', ref: 'tc18', read: read2, onActors: (views) => seen2.push(views) });
  const pendingOpen = d2.open({});
  const pendingRefresh = d2.refresh(); // bumps version — the gated open is now stale
  release(detailRes({ comments: [{ ...c1, author: { kind: 'thread', id: 'r_stale', name: '@s' } }] }));
  await pendingOpen;
  await pendingRefresh;
  assert.equal(seen2.length, 1, 'only the accepted refresh read reported actors');
  d.dispose();
  d2.dispose();
});

test('T29 a page fetch disposed mid-flight reports no actors', async () => {
  const author = (id) => ({ kind: 'thread', id, name: '@' + id, removed: true });
  const c1 = { ...comment('c1', 11), author: author('r_head') };
  const c2 = comment('c2', 12);
  const cOld = { ...comment('c0', 9), author: author('r_stale') };
  let release;
  const gate = new Promise((r) => { release = r; });
  const { read } = makeRead([
    detailRes({ comments: [c1, c2], cpage: page([c1, c2], 11, true) }),
    () => gate,
  ]);
  const seen = [];
  const d = createTicketDetail({ projectId: 'p', ref: 'tc19', read, onActors: (views) => seen.push(views.map((v) => v.id)) });
  await d.open({});
  const pending = d.loadEarlier('comments');
  d.dispose(); // the pane closed while the older page was in flight
  release(detailRes({ comments: [cOld], cpage: page([cOld], 9, false) }));
  await pending;
  assert.deepEqual(seen, [['r_head']], 'only the accepted head read reported actors');
});

test('T30 a page fetch superseded mid-flight reports no actors', async () => {
  const author = (id) => ({ kind: 'thread', id, name: '@' + id, removed: false });
  const a1 = { ...activity(20), actor: author('r_head') };
  const aOld = { ...activity(5), actor: author('r_stale') };
  const aNew = { ...activity(21), actor: author('r_fresh') };
  let release;
  const gate = new Promise((r) => { release = r; });
  const { read } = makeRead([
    detailRes({ activity: [a1], apage: page([a1], 19, true) }),
    () => gate,
    detailRes({ activity: [aNew, a1], apage: page([aNew, a1], 20, true) }),
  ]);
  const seen = [];
  const d = createTicketDetail({ projectId: 'p', ref: 'tc20', read, onActors: (views) => seen.push(views.map((v) => v.id)) });
  await d.open({});
  const pending = d.loadEarlier('history');
  await d.refresh(); // a newer head read supersedes the in-flight page fetch
  release(detailRes({ activity: [aOld], apage: page([aOld], 4, false) }));
  await pending;
  const flat = seen.flat();
  assert.ok(flat.includes('r_head'), 'the head read reported');
  assert.ok(flat.includes('r_fresh'), 'the refresh reported');
  assert.ok(!flat.includes('r_stale'), 'the superseded page reported stale actors');
  d.dispose();
});
