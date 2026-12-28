// #491: one flow decides how a room catches up with the server. The ports
// record what the flow asked for, so each trigger is tested without the app.
import './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { createRecovery, liveMark, needsLiveConfirmation, recordTurn, sameMark } = await import('../lib/recovery.js');

const liveTurn = (turnId, extra = {}) => ({ turnId, lastSeq: 4, terminal: null, ...extra });
const roomOf = (id, extra = {}) => ({ id, live: null, settling: false, pendingOpen: null, infoStatus: 'ready', hist: { status: 'ready' }, activityVersion: 0, ...extra });
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

let rooms;
let shown;
let asked;
let recovery;
beforeEach(() => {
  rooms = [];
  shown = null;
  asked = [];
  const note = (name) => (r, arg) => asked.push([name, r?.id, arg].filter((x) => x !== undefined).join(' '));
  recovery = createRecovery({
    rooms: () => rooms,
    onScreen: () => shown,
    open: note('open'),
    readRecord: note('record'),
    follow: (r, after) => asked.push(`follow ${r.id} ${r.live.turnId} ${after}`),
    turnStarted: note('started'),
    refresh: note('refresh'),
    readQueue: note('queue'),
    awake: () => asked.push('awake'),
    pollQueue: () => {},
  });
});
const show = (r) => { rooms.push(r); shown = r; return r; };
const rows = (...list) => new Map(list.map((x) => [x.id, x]));

test('a list row that names a turn attaches the room on screen once', () => {
  const r = show(roomOf('c_1'));
  recovery.listed(rows({ id: 'c_1', activeTurnId: 't_1', activeTurnKind: 'edit' }));
  recovery.listed(rows({ id: 'c_1', activeTurnId: 't_1', activeTurnKind: 'edit' }));
  assert.deepEqual(asked, ['started c_1', 'follow c_1 t_1 -1'], 'the turn was watched twice');
  assert.equal(r.live.kind, 'edit');
  assert.equal(r.live.adopted, true);
});

test('a list row confirms a running turn only when the row says the room is idle', () => {
  const r = show(roomOf('c_1', { live: liveTurn('t_1') }));
  recovery.listed(rows({ id: 'c_1', activeTurnId: 't_1' }));
  recovery.listed(rows({ id: 'c_1', turnActive: true }));
  recovery.listed(rows({ id: 'c_other' }));
  assert.deepEqual(asked, [], 'a row that names a turn, or no row, asked about it');
  recovery.listed(rows({ id: 'c_1' }));
  assert.deepEqual(asked, ['record c_1']);
  r.infoFlight = Promise.resolve();
  recovery.listed(rows({ id: 'c_1' }));
  assert.deepEqual(asked, ['record c_1'], 'a second read joined the one in flight');
});

test('an off-screen room only has its running turn confirmed', () => {
  show(roomOf('c_shown'));
  rooms.push(roomOf('c_idle', { infoStale: true }), roomOf('c_ended', { live: liveTurn('t_e', { terminal: {} }) }), roomOf('c_live', { live: liveTurn('t_l') }));
  recovery.listed(rows({ id: 'c_idle', activeTurnId: 't_new' }, { id: 'c_ended' }, { id: 'c_live' }));
  assert.deepEqual(asked, ['record c_live']);
});

test('a stale room on screen is read once, whether or not the list named it', () => {
  show(roomOf('c_1'));
  recovery.listed(rows({ id: 'c_1' }));
  assert.deepEqual(asked, [], 'a fresh idle room was read');
  shown.histStale = true;
  recovery.listed(rows({ id: 'c_1' }));
  recovery.listed(rows());
  assert.deepEqual(asked, ['refresh c_1', 'refresh c_1']);
});

test('a finished turn whose history never landed opens the room again, but not while it settles', () => {
  const r = show(roomOf('c_1', { live: liveTurn('t_1', { terminal: {} }), settling: true }));
  recovery.reconnected();
  recovery.listed(rows({ id: 'c_1' }));
  assert.deepEqual(asked, []);
  r.settling = false;
  recovery.listed(rows({ id: 'c_1' }));
  assert.deepEqual(asked, ['open c_1']);
});

test('a reconnect continues each running turn from its own last frame and marks the rest stale', () => {
  const live = show(roomOf('c_live', { live: liveTurn('t_1', { lastSeq: 41 }) }));
  const other = roomOf('c_other', { live: liveTurn('t_2', { lastSeq: 7 }) });
  const idle = roomOf('c_idle', { catalogAt: 9 });
  rooms.push(other, idle);
  const kept = live.live;
  recovery.reconnected();
  assert.deepEqual(asked, ['follow c_live t_1 41', 'follow c_other t_2 7'], 'a running turn was reread or restarted');
  assert.equal(live.live, kept, 'the live copy was replaced');
  assert.ok(!live.infoStale && !live.histStale);
  assert.ok(idle.infoStale && idle.histStale && idle.ctxStale);
  assert.equal(idle.catalogAt, 0);
});

test('a reconnect reads the room on screen only when it was never loaded', () => {
  const r = show(roomOf('c_1'));
  recovery.reconnected();
  assert.deepEqual(asked, []);
  Object.assign(r, { infoStatus: 'loading', hist: { status: 'loading' } });
  recovery.reconnected();
  assert.deepEqual(asked, ['open c_1']);
});

test('a wake is one pass: it confirms a running turn, or reads the waiting queue', async () => {
  const r = show(roomOf('c_1', { live: liveTurn('t_1') }));
  recovery.wake();
  recovery.wake();
  await wait(280);
  assert.deepEqual(asked, ['awake', 'record c_1']);
  asked.length = 0;
  r.live = null;
  recovery.wake();
  await wait(280);
  assert.deepEqual(asked, ['awake', 'queue c_1']);
});

test('a turn is confirmable only while nothing else owns its end', () => {
  const live = liveTurn('t_1');
  assert.equal(needsLiveConfirmation(roomOf('c', { live })), true);
  assert.equal(needsLiveConfirmation(roomOf('c', { live, pendingOpen: {} })), false);
  assert.equal(needsLiveConfirmation(roomOf('c', { live, settling: true })), false);
  assert.equal(needsLiveConfirmation(roomOf('c', { live: liveTurn('t_1', { terminal: {} }) })), false);
  assert.equal(needsLiveConfirmation(null), false);
});

test('a read answers for the turn it asked about, and for nothing newer', () => {
  const r = roomOf('c_1', { live: liveTurn('t_1') });
  const mark = liveMark(r);
  assert.equal(sameMark(mark, r), true);
  r.live.lastSeq++;
  assert.equal(sameMark(mark, r), false, 'a newer frame');
  r.live.lastSeq--;
  r.activityVersion++;
  assert.equal(sameMark(mark, r), false, 'an activity notice');
  r.activityVersion--;
  r.live = liveTurn('t_2');
  assert.equal(sameMark(mark, r), false, 'another turn');
});

test('a record names its turn, a turn it cannot name, or none', () => {
  assert.deepEqual(recordTurn({ activeTurnId: 't_1', activeTurnKind: 'send' }), { id: 't_1', kind: 'send' });
  assert.equal(recordTurn({ turnActive: true }).id, '');
  assert.equal(recordTurn({}), null);
});
