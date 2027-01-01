// Model picker recents/pins are client prefs: a recent is the route the
// server's terminal frame validated — recorded from the frame's binding,
// never from the request, a queue accept, an open, or a queued terminal —
// and a pin is a whole catalog-row binding key. Same model id on two
// providers or an agent stays independent entries; the released bare-id
// models.recent/models.pinned lists are carried into these keys once, by
// migrateLegacyPrefs, when a complete catalog can name the route each id
// meant.
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM } from './dom.mjs';
installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import {
  RECENT_LIMIT, PREF_RECENT_BINDINGS, PREF_PINNED_BINDINGS, PREF_RECENT_LEGACY, PREF_PINNED_LEGACY,
  bindingKey, legacyBindingKey, migrateLegacyPrefs, recentBindingKeys, pinnedBindingKeys,
  recordRecentBinding, togglePinnedBinding,
} from '../lib/model-prefs.js';

const chat = await import('../lib/chat.js');

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');

// key is the stored preference identity: JSON [runtime, runtimeId, model, service].
const key = (runtime, rid, model, service) =>
  JSON.stringify([runtime, rid, model, service ?? (runtime === 'agent' ? 'unknown' : 'other')]);
// binding is the terminal frame's payload shape for one route.
const binding = (runtime, rid, modelId, service) =>
  ({ runtime, ...(runtime === 'agent' ? { agentId: rid } : { providerId: rid }), modelId, service: service ?? (runtime === 'agent' ? 'unknown' : 'other') });

function serveThread(id, { messages = [], info = {} } = {}, extra = {}) {
  mockApi({
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}/inputs`]: { data: [] },
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
    ...extra,
  });
}

const opened = (cmd, conversationId, turnId = 't1') =>
  ws.serve({ type: 'turn.opened', requestId: cmd.requestId, conversationId, turnId, seq: 0 });
const terminal = (cmd, type, conversationId, payload, turnId = 't1') =>
  ws.serve({ type, requestId: cmd.requestId, conversationId, turnId, seq: 1, payload });

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.newProjectId = '';
  state.prefs = {};
  ws.sent.length = 0;
  chat.navigate('#/');
});

// ---------- the prefs helpers ----------

test('P1 bindingKey is the JSON quadruple with the picker row id and service', () => {
  assert.equal(bindingKey('harness', 'p1', 'gpt-5', 'openai_api'), '["harness","p1","gpt-5","openai_api"]');
  assert.equal(bindingKey('agent', 'a1', 'swe-2', 'unknown'), '["agent","a1","swe-2","unknown"]');
  // A composite id stores its row id, never the bracket form.
  assert.equal(bindingKey('agent', 'a1', 'm[x]', 'unknown'), '["agent","a1","m","unknown"]');
  // Anything outside the contract is not a key.
  for (const bad of [
    bindingKey('studio', 'p1', 'm', 'other'), bindingKey('', 'p1', 'm', 'other'), bindingKey('harness', '', 'm', 'other'),
    bindingKey('harness', 'p1', '', 'other'), bindingKey('harness', null, 'm', 'other'), bindingKey('agent', 'a1', null, 'unknown'),
    bindingKey('harness', 'p1', 'm'), bindingKey('harness', 'p1', 'm', ''),
    bindingKey('harness', 'p1', 'm', 'bogus'), bindingKey('agent', 'a1', 'm', 'openai_api'),
  ]) assert.equal(bad, '', 'an invalid binding produced a key');
});

test('P2 recents record newest-first, deduped, capped; same model on two routes stays two entries', () => {
  recordRecentBinding(binding('harness', 'p1', 'm1'));
  recordRecentBinding(binding('harness', 'p2', 'm1'));
  recordRecentBinding(binding('agent', 'a1', 'm1'));
  recordRecentBinding(binding('harness', 'p1', 'm2'));
  recordRecentBinding(binding('harness', 'p1', 'm1'));
  assert.deepEqual(recentBindingKeys(state.prefs), [
    key('harness', 'p1', 'm1'), key('harness', 'p1', 'm2'),
    key('agent', 'a1', 'm1'), key('harness', 'p2', 'm1'),
  ]);
  for (let i = 0; i < RECENT_LIMIT + 2; i++) recordRecentBinding(binding('harness', 'px', `n${i}`));
  assert.equal(recentBindingKeys(state.prefs).length, RECENT_LIMIT, 'the recents list overflowed its cap');
  assert.equal(recentBindingKeys(state.prefs)[0], key('harness', 'px', `n${RECENT_LIMIT + 1}`), 'the newest recent is not first');
});

test('P3 toggle pins and unpins a whole binding; other pins keep their order', () => {
  const kx = key('harness', 'p1', 'x');
  const ky = key('agent', 'a1', 'y');
  const kz = key('harness', 'p2', 'z');
  togglePinnedBinding(kx);
  togglePinnedBinding(ky);
  togglePinnedBinding(kz);
  assert.deepEqual(pinnedBindingKeys(state.prefs), [kx, ky, kz]);
  togglePinnedBinding(ky);
  assert.deepEqual(pinnedBindingKeys(state.prefs), [kx, kz]);
  togglePinnedBinding(ky);
  assert.deepEqual(pinnedBindingKeys(state.prefs), [kx, kz, ky], 'a re-pin appends at the end');
});

test('P4 empty or malformed bindings change nothing and write nothing', () => {
  const beforePrefs = state.prefs;
  for (const bad of [
    null, undefined, 42, {},
    { runtime: 'harness' }, { runtime: 'studio', providerId: 'p', modelId: 'm' },
    { runtime: 'agent', modelId: 'm' }, { providerId: 'p', modelId: 'm' },
    { runtime: 'harness', providerId: 'p' },
    // A terminal binding that names no service — or one outside the
    // closed set — is not recorded; the client never guesses it.
    { runtime: 'harness', providerId: 'p', modelId: 'm' },
    { runtime: 'harness', providerId: 'p', modelId: 'm', service: 'bogus' },
    { runtime: 'agent', agentId: 'a', modelId: 'm', service: 'chatgpt_plan' },
  ]) recordRecentBinding(bad);
  togglePinnedBinding('');
  togglePinnedBinding(undefined);
  togglePinnedBinding(null);
  togglePinnedBinding({});
  togglePinnedBinding('alpha');
  togglePinnedBinding('["harness","p1"]');
  togglePinnedBinding('["harness","p1","m"]');
  togglePinnedBinding('["harness","p1","m","bogus"]');
  togglePinnedBinding('["studio","p1","m","other"]');
  assert.equal(state.prefs, beforePrefs, 'setPref was never called — prefs identity is untouched');
  assert.deepEqual(recentBindingKeys(state.prefs), []);
  assert.deepEqual(pinnedBindingKeys(state.prefs), []);
});

test('P5 malformed stored values read as empty and never throw; legacy keys are ignored', () => {
  assert.deepEqual(recentBindingKeys({ [PREF_RECENT_BINDINGS]: 'oops' }), []);
  assert.deepEqual(recentBindingKeys({ [PREF_RECENT_BINDINGS]: 42 }), []);
  assert.deepEqual(recentBindingKeys({ [PREF_RECENT_BINDINGS]: [1, 'a'] }), []);
  assert.deepEqual(pinnedBindingKeys({ [PREF_PINNED_BINDINGS]: 'oops' }), []);
  assert.deepEqual(pinnedBindingKeys({ [PREF_PINNED_BINDINGS]: [null] }), []);
  assert.deepEqual(recentBindingKeys(undefined), []);
  assert.deepEqual(pinnedBindingKeys(null), []);
  // duplicates collapse on read, recents stay capped and newest-first
  const k1 = key('harness', 'p', 'a');
  const k2 = key('agent', 'g', 'b');
  assert.deepEqual(recentBindingKeys({ [PREF_RECENT_BINDINGS]: [k2, k1, k2, k1] }), [k2, k1]);
  assert.deepEqual(pinnedBindingKeys({ [PREF_PINNED_BINDINGS]: [k1, k2, k1] }), [k1, k2]);
  // Entries that are not binding quadruples never read back — including
  // the 3-element keys the unreleased slice wrote.
  assert.deepEqual(recentBindingKeys({ [PREF_RECENT_BINDINGS]: ['alpha', '["harness","p"]', '["harness","p","m"]', '["harness","p","m","bogus"]', k1] }), [k1]);
  // The pre-binding keys hold bare ids; the readers ignore them — only the
  // migration reads them, with a catalog in hand.
  const legacy = { 'models.recent': ['alpha', 'beta'], 'models.pinned': ['gamma'] };
  assert.deepEqual(recentBindingKeys(legacy), []);
  assert.deepEqual(pinnedBindingKeys(legacy), []);
});

// A catalog row fixture for the migration: the shape the picker builds —
// kind, runtime id, row id, and the server's service for a provider row.
const catalogRow = (kind, rid, id, service = 'other', extra = {}) => ({
  id, name: id, kind, service,
  ...(kind === 'agent' ? { agentId: rid, providerId: 'agent:' + rid } : { providerId: rid, agentId: '' }),
  ...extra,
});

test('P14 legacyBindingKey names the one route a bare id means, and answers nothing when two do', () => {
  const rows = [
    catalogRow('provider', 'p1', 'gpt-5', 'openai_api'),
    catalogRow('provider', 'p1', 'llama'),
    catalogRow('provider', 'p2', 'gpt-5', 'chatgpt_plan'),
    catalogRow('agent', 'a1', 'swe-2'),
    catalogRow('provider', 'p1', 'gpt-5-high', 'openai_api', { variantGroup: true, variantMembers: [{ id: 'gpt-5' }, { id: 'gpt-5-high' }] }),
  ];
  // A bare id only p1's llama answers resolves to that route.
  assert.equal(legacyBindingKey(rows, 'llama'), key('harness', 'p1', 'llama', 'other'));
  // Two routes answer gpt-5 — an API row and a plan row — so it names no
  // one route and is never guessed.
  assert.equal(legacyBindingKey(rows, 'gpt-5'), '', 'an ambiguous bare id produced a route');
  // An agent's own model resolves to the agent route, service unknown.
  assert.equal(legacyBindingKey(rows, 'swe-2'), key('agent', 'a1', 'swe-2'));
  // Nothing answers, or the id is unusable.
  for (const gone of ['ghost', '', null, undefined, 42]) assert.equal(legacyBindingKey(rows, gone), '');
  assert.equal(legacyBindingKey([], 'llama'), '');
  assert.equal(legacyBindingKey(null, 'llama'), '');
});

test('P15 migrateLegacyPrefs carries the released bare-id lists once, keeps newer keys first', () => {
  const rows = [
    catalogRow('provider', 'p1', 'llama'),
    catalogRow('provider', 'p1', 'gpt-5', 'openai_api'),
    catalogRow('provider', 'p2', 'gpt-5', 'chatgpt_plan'),
    catalogRow('agent', 'a1', 'swe-2'),
  ];
  const newer = key('harness', 'p1', 'fresh', 'other');
  state.prefs = {
    [PREF_RECENT_BINDINGS]: [newer],
    [PREF_RECENT_LEGACY]: ['swe-2', 'gpt-5', 'ghost', 'llama'],
    [PREF_PINNED_LEGACY]: ['llama', 'gpt-5'],
  };
  migrateLegacyPrefs(rows);
  // Newer keys stay in front, the legacy order follows, and the two ids
  // that name no single route (ambiguous gpt-5, unknown ghost) are dropped.
  assert.deepEqual(state.prefs[PREF_RECENT_BINDINGS], [
    newer, key('agent', 'a1', 'swe-2'), key('harness', 'p1', 'llama', 'other'),
  ]);
  assert.deepEqual(state.prefs[PREF_PINNED_BINDINGS], [key('harness', 'p1', 'llama', 'other')]);
  // Both legacy keys are spent — nothing reads them again.
  assert.equal(PREF_RECENT_LEGACY in state.prefs, false, 'the legacy recents key stayed');
  assert.equal(PREF_PINNED_LEGACY in state.prefs, false, 'the legacy pins key stayed');

  // A second pass has nothing left to do and writes nothing.
  const after = state.prefs;
  migrateLegacyPrefs(rows);
  assert.equal(state.prefs, after, 'a second migration rewrote prefs');

  // A fresh install stores none of the legacy keys: nothing is written.
  state.prefs = {};
  const empty = state.prefs;
  migrateLegacyPrefs(rows);
  assert.equal(state.prefs, empty, 'the migration wrote prefs with no legacy key stored');
});

test('P16 a malformed legacy list is dropped, never turned into a route', () => {
  const rows = [catalogRow('provider', 'p1', 'llama')];
  state.prefs = { [PREF_RECENT_LEGACY]: 'oops', [PREF_PINNED_LEGACY]: [1, 'llama'] };
  migrateLegacyPrefs(rows);
  assert.equal(PREF_RECENT_LEGACY in state.prefs, false, 'a malformed legacy recents key stayed');
  assert.equal(PREF_PINNED_LEGACY in state.prefs, false, 'a malformed legacy pins key stayed');
  // Neither list was an array of strings, so nothing was carried and no
  // binding key was written for a value the store never wrote.
  assert.deepEqual(recentBindingKeys(state.prefs), []);
  assert.deepEqual(pinnedBindingKeys(state.prefs), []);
  assert.equal(PREF_RECENT_BINDINGS in state.prefs, false, 'an empty recents list was written');
  assert.equal(PREF_PINNED_BINDINGS in state.prefs, false, 'an empty pins list was written');
});

// ---------- the terminal-frame hook ----------

test('P6 a send refused by the server records nothing', async () => {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-refused' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  assert.ok(cmd, 'the turn.send went out');
  ws.serve({ type: 'error', requestId: cmd.requestId, code: 'invalid', message: 'rejected' });
  await sleep(30);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'a refused send leaves recents empty');
  assert.equal(home.draft, 'hello', 'the refused send restored the draft');
});

test('P7 acceptance alone records nothing — only the terminal binding does', async () => {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-acc' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1');
  await sleep(30);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'turn.opened recorded a recent');

  // The dispatched route lands on the terminal — once, however often it replays.
  const bind = binding('harness', 'p', 'm-acc');
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, binding: bind });
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [key('harness', 'p', 'm-acc')]);
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, binding: bind });
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [key('harness', 'p', 'm-acc')], 'a replayed terminal duplicated the recent');
});

test('P8 the same model on two providers and an agent records three routes', async () => {
  for (const [i, sel] of [
    { runtime: 'harness', providerId: 'p1', modelId: 'shared' },
    { runtime: 'harness', providerId: 'p2', modelId: 'shared' },
    { runtime: 'agent', agentId: 'a1', modelId: 'shared' },
  ].entries()) {
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = sel;
    assert.equal(chat.submit(home, 'hi ' + i), true);
    const cmd = sentTurns().at(-1);
    const turnId = 't8' + (i + 1);
    opened(cmd, 'c_' + (i + 1), turnId);
    await sleep(20);
    const bind = binding(sel.runtime, sel.providerId || sel.agentId, 'shared');
    terminal(cmd, 'turn.completed', 'c_' + (i + 1), { userMessagePersisted: true, binding: bind }, turnId);
    await sleep(30);
  }
  assert.deepEqual(recentBindingKeys(state.prefs), [
    key('agent', 'a1', 'shared'), key('harness', 'p2', 'shared'), key('harness', 'p1', 'shared'),
  ]);
});

test('P9 a terminal without a binding records nothing — pre-dispatch failure and unbound completion', async () => {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-x' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1');
  await sleep(20);
  terminal(cmd, 'turn.failed', 'c_1', { status: 400, code: 'invalid', message: 'rejected', userMessagePersisted: false });
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'a pre-dispatch failure recorded a recent');

  // A completed turn whose frame carries no binding — an older server or a
  // kind that never dispatches a model — records nothing either.
  const home2 = chat.freshRoom();
  home2.draft = '';
  home2.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-y' };
  assert.equal(chat.submit(home2, 'again'), true);
  const cmd2 = sentTurns().at(-1);
  opened(cmd2, 'c_2');
  await sleep(20);
  terminal(cmd2, 'turn.completed', 'c_2', { userMessagePersisted: true });
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'an unbound terminal recorded a recent');
});

test('P10 a post-dispatch failure keeps the route it ran', async () => {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-f' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1', 't10');
  await sleep(20);
  terminal(cmd, 'turn.failed', 'c_1', {
    status: 502, code: 'upstream', message: 'overloaded', userMessagePersisted: true,
    binding: binding('harness', 'p', 'm-f'),
  }, 't10');
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [key('harness', 'p', 'm-f')]);
});

test('P11 a queue post and a queued terminal record nothing; the drained turn records once', async () => {
  serveThread('c_9', {
    messages: [{ id: 'm1', role: 'user', content: 'first' }],
    info: { runtime: 'harness', providerId: 'p', modelId: 'm-queue' },
  });
  chat.navigate('#/c/c_9');
  await sleep(40);
  const r = state.rooms.c_9;

  // A send the server defers to the durable queue ends on turn.queued —
  // accepted, but no dispatch, so no recent.
  assert.equal(chat.submit(r, 'deferred words'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_9', 't2');
  await sleep(20);
  ws.serve({
    type: 'turn.queued', requestId: cmd.requestId, conversationId: 'c_9', turnId: 't2', seq: 1,
    payload: { queued: true, inputId: 'in_q', userMessagePersisted: true },
  });
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'turn.queued recorded a recent');

  // The REST queue post's 2xx is an acceptance too — still no recent.
  assert.equal(chat.submit(r, 'queued words', [], [], '', true), true, 'the forced-queue submit was refused');
  await sleep(40);
  assert.deepEqual(recentBindingKeys(state.prefs), [], 'the accepted queue post recorded a recent');

  // The drain runs the input as its own server-initiated turn: the room
  // learns of it from conversation.activity, attaches, and the terminal
  // carries the dispatched binding — recorded once.
  ws.serve({
    type: 'conversation.activity', conversationId: 'c_9', turnId: 't3',
    payload: { state: 'opened', kind: 'send', origin: 'web', requestId: '', startedAt: Date.now() },
  });
  await sleep(30);
  assert.equal(state.rooms.c_9.live?.turnId, 't3', 'the room did not attach the drained turn');
  ws.serve({
    type: 'turn.completed', conversationId: 'c_9', turnId: 't3', seq: 1,
    payload: { userMessagePersisted: true, binding: binding('harness', 'p', 'm-queue') },
  });
  await sleep(50);
  assert.deepEqual(recentBindingKeys(state.prefs), [key('harness', 'p', 'm-queue')], 'the drained turn did not record its route');
});

test('P13 the same route under two services stays two entries; the frame\'s service is recorded verbatim', () => {
  recordRecentBinding(binding('harness', 'p1', 'm1', 'chatgpt_plan'));
  recordRecentBinding(binding('harness', 'p1', 'm1', 'openai_api'));
  assert.deepEqual(recentBindingKeys(state.prefs), [
    key('harness', 'p1', 'm1', 'openai_api'), key('harness', 'p1', 'm1', 'chatgpt_plan'),
  ]);
  // A terminal whose binding names no service records nothing.
  recordRecentBinding({ runtime: 'harness', providerId: 'p1', modelId: 'm1' });
  assert.equal(recentBindingKeys(state.prefs).length, 2, 'an unserved binding added a recent');
});

test('P12 recording writes the binding keys alone — the legacy lists are the migration\'s to consume', async () => {
  state.prefs = { 'models.recent': ['alpha'], 'models.pinned': ['beta'] };
  recordRecentBinding(binding('harness', 'p', 'm1'));
  togglePinnedBinding(key('harness', 'p', 'm2'));
  assert.deepEqual(state.prefs['models.recent'], ['alpha'], 'the legacy recents key was rewritten by a record');
  assert.deepEqual(state.prefs['models.pinned'], ['beta'], 'the legacy pins key was rewritten by a record');
  assert.equal(state.prefs[PREF_RECENT_BINDINGS].length, 1);
  assert.equal(state.prefs[PREF_PINNED_BINDINGS].length, 1);
});
