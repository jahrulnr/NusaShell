// The actor-status revalidation contract behind #542: refreshActorStatus
// batches conversation ids (at most 100 per request, at most 2 in flight)
// with per-id generations — a newer pass supersedes only the ids it
// re-asked — noteActorWire lands each accepted read's wire flags in the
// same map so fresh server truth is authoritative, a failed request or an
// absent id decides nothing, and actor rows render the latest word — the
// wire's `removed` flag only until the server answers.
import { installDOM } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { calls, mockApi, sleep } from './env.mjs';

const { state } = await import('../lib/store.js');
const { refreshActorStatus, noteActorWire, actorLabel, actorHref } = await import('../lib/board.js');

// actor mirrors the wire's tri-state: removed true/false is a definitive
// answer, undefined omits the field — a lookup the server could not decide.
const actor = (id, name, removed) => ({ kind: 'thread', id, name, ...(removed === undefined ? {} : { removed }) });
const actorCalls = () => calls.filter((c) => c.method === 'POST' && c.url.includes('/tickets/actor-status'));

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail('timed out waiting for ' + what);
}

test('actor-status batches 5,000 ids — at most 100 per request, at most 2 in flight', async () => {
  state.actorStatus = {};
  const ids = Array.from({ length: 5000 }, (_, i) => 'c_' + i);
  ids.push('c_0', 'c_1', 'c_0'); // duplicates collapse before batching
  let inFlight = 0;
  let maxInFlight = 0;
  let answered = 0;
  const sizes = [];
  mockApi({
    'POST /api/projects/p1/tickets/actor-status': async (call) => {
      inFlight++;
      maxInFlight = Math.max(maxInFlight, inFlight);
      sizes.push(call.body.ids.length);
      await sleep(5);
      inFlight--;
      answered++;
      return { removed: {} };
    },
  });
  refreshActorStatus('p1', ids);
  await until('every batch answered', () => answered === 50);
  assert.equal(sizes.length, 50, '5,000 distinct ids make 50 requests');
  assert.ok(sizes.every((n) => n > 0 && n <= 100), 'no request exceeds 100 ids');
  assert.equal(sizes.reduce((a, b) => a + b, 0), 5000, 'duplicates were not sent twice');
  assert.ok(maxInFlight <= 2, `max in-flight was ${maxInFlight}`);
});

test('a newer actor-status pass supersedes an older in-flight answer', async () => {
  state.actorStatus = {};
  let call = 0;
  let releaseFirst;
  const firstGate = new Promise((resolve) => { releaseFirst = resolve; });
  mockApi({
    'POST /api/projects/p1/tickets/actor-status': async () => {
      call++;
      if (call === 1) {
        await firstGate;
        return { removed: { c_x: true } };
      }
      return { removed: { c_x: false } };
    },
  });
  refreshActorStatus('p1', ['c_x']); // pass 1 — its request stalls
  await until('the first request sent', () => actorCalls().length === 1);
  refreshActorStatus('p1', ['c_x']); // pass 2 — answers immediately
  await until('the newer answer lands', () => state.actorStatus.c_x === false);
  releaseFirst(); // pass 1's stale "removed" arrives late
  await sleep(30);
  assert.equal(state.actorStatus.c_x, false, 'the older pass never overwrites the newer answer');
});

test('a newer pass supersedes only the ids it re-asked — unrelated in-flight answers still land', async () => {
  state.actorStatus = {};
  let call = 0;
  let releaseFirst;
  const firstGate = new Promise((resolve) => { releaseFirst = resolve; });
  mockApi({
    'POST /api/projects/p1/tickets/actor-status': async (_c) => {
      call++;
      if (call === 1) {
        await firstGate;
        // The sweep's late answer: c_a stale-true, c_b still valid.
        return { removed: { c_a: true, c_b: true } };
      }
      return { removed: { c_a: false } };
    },
  });
  refreshActorStatus('p1', ['c_a', 'c_b']); // sweep — its request stalls
  await until('the sweep request sent', () => actorCalls().length === 1);
  refreshActorStatus('p1', ['c_a']); // a notice re-asks only c_a
  await until('the notice answer lands', () => state.actorStatus.c_a === false);
  releaseFirst(); // the sweep's stale c_a arrives late; c_b was never re-asked
  await until('the sweep answer lands', () => state.actorStatus.c_b === true);
  assert.equal(state.actorStatus.c_a, false, 'the stale sweep answer cannot overwrite the newer c_a');
  assert.equal(state.actorStatus.c_b, true, 'the unrelated c_b still converges');
});

test('a fresh read\'s wire flags are authoritative and outrank in-flight probes', async () => {
  state.actorStatus = {};
  let releaseProbe;
  const probeGate = new Promise((resolve) => { releaseProbe = resolve; });
  mockApi({
    'POST /api/projects/p1/tickets/actor-status': async () => {
      await probeGate;
      return { removed: { c_x: false } }; // stale: says live
    },
  });
  refreshActorStatus('p1', ['c_x']); // probe in flight — will answer "live"
  await until('the probe sent', () => actorCalls().length === 1);
  // A fresh read lands meanwhile and its wire says the room is gone.
  noteActorWire([actor('c_x', '@sample', true)]);
  assert.equal(state.actorStatus.c_x, true, 'the wire flag lands immediately');
  assert.equal(actorLabel(actor('c_x', '@sample', true), []), 'sample - room removed');
  releaseProbe(); // the older probe answer arrives late
  await sleep(30);
  assert.equal(state.actorStatus.c_x, true, 'the stale probe cannot overwrite the fresher read');

  // An absent flag — the server's lookup could not decide — is not a
  // "live" answer: the known removal stands, and the read does not
  // invalidate probes still allowed to speak for the id.
  noteActorWire([actor('c_x', '@sample')]);
  assert.equal(state.actorStatus.c_x, true, 'an absent flag keeps the known removal');
  refreshActorStatus('p1', ['c_x']); // the mock answers false immediately
  await until('the probe answer lands', () => state.actorStatus.c_x === false);

  // Definitive wire answers still write both ways.
  noteActorWire([actor('c_x', '@sample', true)]);
  assert.equal(state.actorStatus.c_x, true, 'a wire true records "removed"');
  noteActorWire([actor('c_x', '@sample', false)]);
  assert.equal(state.actorStatus.c_x, false, 'a definitive false records "not removed"');
  assert.equal(actorLabel(actor('c_x', '@sample', true), []), '@sample', 'the row is live again');
  assert.equal(actorHref(actor('c_x', '@sample', true)), '#/c/c_x');
});

test('noteActorWire ignores non-thread and id-less actors', () => {
  state.actorStatus = { c_keep: true };
  noteActorWire([
    { kind: 'owner', name: 'You', removed: true },
    { kind: 'thread', name: '@noid', removed: true },
    { kind: 'user', id: 'u_1', removed: true },
    null,
  ]);
  assert.deepEqual(state.actorStatus, { c_keep: true }, 'nothing tracked, nothing written');
});

test('a failed read and an absent id keep the previous answer', async () => {
  state.actorStatus = { c_x: true, c_y: false };
  let call = 0;
  mockApi({
    'POST /api/projects/p1/tickets/actor-status': async () => {
      call++;
      if (call === 1) return [500, { code: 'boom', detail: 'store down' }];
      // c_x determined live; c_y's lookup failed — the contract leaves it absent.
      return { removed: { c_x: false } };
    },
  });
  refreshActorStatus('p1', ['c_x', 'c_y']);
  await until('the failed read answered', () => call === 1);
  await sleep(30);
  assert.deepEqual(state.actorStatus, { c_x: true, c_y: false }, 'a failed request changes nothing');
  refreshActorStatus('p1', ['c_x', 'c_y']);
  await until('the second read lands', () => state.actorStatus.c_x === false);
  assert.equal(state.actorStatus.c_y, false, 'an absent id keeps its previous answer');
});

test('actor rows render the latest word — the wire flag until the server answers, then the answer wins', () => {
  state.actorStatus = {};
  const gone = actor('c_gone', '@sample', true);
  assert.equal(actorLabel(gone, []), 'sample - room removed');
  assert.equal(actorHref(gone), null);

  // An authoritative false clears even the wire's removed flag — a
  // re-created room is live again, and it links by id.
  state.actorStatus = { c_gone: false };
  assert.equal(actorLabel(gone, []), '@sample');
  assert.equal(actorHref(gone), '#/c/c_gone');

  // An authoritative true marks a room the wire never flagged.
  state.actorStatus = { c_new: true };
  assert.equal(actorLabel(actor('c_new', '@sample'), []), 'sample - room removed');
  assert.equal(actorHref(actor('c_new', '@sample')), null);

  // No answer anywhere: the stored snapshot and its link stand.
  state.actorStatus = {};
  const live = actor('c_live', '@sample');
  assert.equal(actorLabel(live, []), '@sample');
  assert.equal(actorHref(live), '#/c/c_live');
});

test('actor-status ignores empty and malformed input', async () => {
  state.actorStatus = {};
  mockApi({ 'POST /api/projects/p1/tickets/actor-status': { removed: {} } });
  refreshActorStatus('p1', []);
  refreshActorStatus('p1', [null, '', 42, '  ']);
  refreshActorStatus('', ['c_x']);
  refreshActorStatus(null, ['c_x']);
  await sleep(30);
  assert.equal(actorCalls().length, 0, 'nothing to ask means no request');
});
