// Model combos: the words for a member that did not answer, the places a
// combo cannot run, the thread's switch line (live, replayed, and stored),
// the selection a room on a combo shows, and the editor.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { Combos } from '../components/combos.js';
import { ModelPicker, sideLabel } from '../components/pickers.js';
import { rolePicker, ROLES } from '../components/models.js';
import { rolePatch } from '../lib/settings.js';
import { boundTo, comboAway, comboAwayText, comboOf, dropIndex, memberBadges, moveMember, reasonText, switchText } from '../lib/combos.js';
import { applyFrame, historyItems, liveSegments, snapshotSegments } from '../lib/turn.js';
import { sideBody, sideEffort } from '../lib/fusions.js';

installDOM();

const member = (providerId, modelId, skips = {}) => ({ providerId, modelId, skips });
const COMBO = { id: 'combo_1', name: 'Always answers', description: '', mode: 'ordered', refused: {}, updatedAt: '2027-01-02T00:00:00Z',
  members: [member('or', 'big'), { agentId: 'claude', modelId: 'opus', options: [{ id: 'mode', value: 'plan' }], skips: { remote: 'agent_place', localOnly: 'not_local' } }, { ...member('or', 'small'), effort: 'high' }] };
const AGENTS_ONLY = { ...COMBO, id: 'combo_2', name: 'Agents only', members: [COMBO.members[1]],
  refused: { remote: 'Only agents are left.', localOnly: 'No model runs on this computer.' } };

before(() => {
  mockApi({
    'GET /api/context': { estimate: 0, total: 0 },
    'GET /api/approval-rules': { data: [] },
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/agents/claude/models': { status: 'known', data: [] },
  });
  chat.start();
  sockets[0].open();
});

beforeEach(() => {
  Object.getPrototypeOf(doc.createElement('div')).onsubmit = null;
  doc.body.innerHTML = '';
  calls.length = 0;
  state.rooms = {};
  state.toasts = [];
  state.prefs = {};
  state.agentModels = {};
  state.fusions = { items: [], status: 'ready', error: null };
  state.combos = { items: [COMBO, AGENTS_ONLY], status: 'ready', error: null };
  state.agents = { items: [{ id: 'claude', name: 'Claude Code' }], status: 'ready', error: null };
  state.providers = { items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'big', name: 'Big' }, { id: 'small', name: 'Small' }] }], status: 'ready', error: null };
  mockApi({
    'GET /api/combos': () => ({ items: state.combos.items }),
    'PUT /api/combos/combo_1': (call) => ({ ...COMBO, ...call.body }),
    'POST /api/combos': (call) => ({ ...COMBO, id: 'combo_new', ...call.body }),
  });
});

const mount = async (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  await sleep(40);
  return host;
};
const room = (info = {}, sel = {}) => ({
  id: 'c_1', sel, info: { runtime: 'harness', providerId: 'or', modelId: 'small', ...info },
  catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
  agentOptions: { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null },
});
const buttonNamed = (root, label) => [...root.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || b.textContent.trim()) === label);
const names = (host) => [...host.querySelectorAll('[data-combo-member]')].map((li) => li.querySelector('.truncate').textContent);

const RECORD = { from: { providerId: 'or', modelId: 'big' }, to: { agentId: 'claude', modelId: 'opus' },
  combo: { id: 'combo_1', name: 'Always answers', passed: [{ providerId: 'or', modelId: 'big', reason: 'rate_limited' }, { providerId: 'gone', modelId: 'x', reason: 'missing_provider' }] } };

test('the switch line names who took over and why the others did not answer', () => {
  assert.equal(switchText(RECORD, state), 'Switched to Claude Code · opus: Big is at its rate limit, x has lost its provider.');
  assert.equal(switchText({ to: RECORD.to, combo: { passed: [] } }, state), '', 'nobody was passed over');
  assert.equal(reasonText('a_reason_from_a_newer_server'), 'could not answer');
});

test('a combo is refused only where none of its models can run, in the server\'s words', () => {
  assert.equal(comboAway(COMBO, { remote: true, localOnly: true }), '');
  assert.equal(comboAway(AGENTS_ONLY), '');
  assert.equal(comboAway(AGENTS_ONLY, { remote: true }), 'ssh');
  assert.equal(comboAway(AGENTS_ONLY, { moving: true }), 'ssh_move');
  assert.equal(comboAwayText(AGENTS_ONLY, comboAway(AGENTS_ONLY, { localOnly: true })), 'No model runs on this computer.');
  assert.equal(comboAway({ refused: { here: 'All gone.' } }), 'combo_empty');
  assert.deepEqual(memberBadges(COMBO.members[1]).map((b) => b.text), ['Not on SSH or Docker', 'Not in local-only projects']);
  assert.deepEqual(memberBadges({ skips: { here: 'missing_model', localOnly: 'missing_model' } }).map((b) => b.text), ['No longer offered'], 'one broken everywhere says it once');
});

test('a row drops past every row whose middle it crossed', () => {
  const rects = [0, 50, 100, 150].map((top) => ({ top, height: 40 }));
  assert.equal(dropIndex(rects, 0, 0), 0);
  assert.equal(dropIndex(rects, 0, 49), 0);
  assert.equal(dropIndex(rects, 0, 51), 1);
  assert.equal(dropIndex(rects, 0, 900), 3);
  assert.equal(dropIndex(rects, 3, -101), 1);
  assert.deepEqual(moveMember(['a', 'b', 'c', 'd'], 3, 1), ['a', 'd', 'b', 'c']);
  assert.deepEqual(moveMember(['a', 'b'], 1, 2), ['a', 'b']);
});

test('the live switch becomes the stored line without showing twice', () => {
  const t = { turnId: 't', n: 0, lastSeq: 0, segments: [] };
  applyFrame(t, { type: 'turn.switched', seq: 1, payload: { recordId: 'm_2', bindingFallback: RECORD } });
  applyFrame(t, { type: 'turn.delta', seq: 2, payload: { text: 'Hello' } });
  assert.deepEqual(t.segments.map((s) => s.kind), ['fallback', 'text']);

  const hist = historyItems([{ id: 'm_1', role: 'user', content: 'Hi' }, { id: 'm_2', role: 'user', userType: 'system', content: 'x', bindingFallback: RECORD }]);
  const live = liveSegments(t, hist);
  assert.equal(live[0], hist.find((x) => x.id === 'm_2'), 'the stored row is drawn where the live one sits');

  snapshotSegments(t, [{ kind: 'text', text: 'Half an ans' }, { kind: 'switched', recordId: 'm_2', bindingFallback: RECORD }]);
  assert.deepEqual(t.segments.map((s) => [s.kind, s.fallback?.combo?.id]), [['text', undefined], ['fallback', 'combo_1']]);
});

test('a room on a combo shows the combo, and its last member once the combo is deleted', () => {
  const r = room({ comboId: 'combo_1', effort: 'high' });
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId, chat.selection(r).runtime], ['combo', 'combo_1', 'harness']);
  const served = room({ comboId: 'combo_1', runtime: 'agent', agentId: 'claude', providerId: '', modelId: 'opus' });
  assert.equal(chat.selection(served).runtime, 'harness', 'an agent that served last does not make it an agent room');
  state.combos.items = [];
  assert.equal(chat.selection(r).modelId, 'small');
  assert.equal(chat.selection(served).agentId, 'claude');
  assert.equal(comboOf(boundTo({ comboId: 'combo_9' })), 'combo_9');
});

test('picking a combo for a room stores the pair alone: effort belongs to its models', async () => {
  const r = room();
  state.rooms = { c_1: r };
  mockApi({
    'PATCH /api/conversations/c_1': { id: 'c_1', runtime: 'harness', comboId: 'combo_1', providerId: 'or', modelId: 'small' },
    'GET /api/conversations/c_1/commands': { data: [] },
  });
  const host = await mount(html`<${ModelPicker} room=${r} />`);
  host.querySelector('button[aria-haspopup="dialog"]').click();
  await sleep(40);
  const rows = [...doc.querySelectorAll('[data-combo-row]')];
  assert.match(rows[0].textContent, /Always answers.*In order: Big, Claude Code · opus, Small/);
  rows[0].click();
  await sleep(40);
  const patch = calls.find((c) => c.method === 'PATCH');
  assert.deepEqual(patch.body, { providerId: 'combo', modelId: 'combo_1' });
  assert.equal(r.sel.providerId, undefined, 'the room carries the pick now');
  render(null, host);
});

test('on an SSH machine a combo of agents alone is listed and cannot be picked', async () => {
  const r = room({ environment: 'ssh', environmentTargetId: 's1' });
  const host = await mount(html`<${ModelPicker} room=${r} />`);
  host.querySelector('button[aria-haspopup="dialog"]').click();
  await sleep(40);
  const [mixed, agents] = doc.querySelectorAll('[data-combo-row]');
  assert.deepEqual([mixed.hasAttribute('disabled'), agents.hasAttribute('disabled')], [false, true]);
  assert.match(agents.textContent, /Runs on this computer only/);
  render(null, host);
});

test('the editor reorders by keyboard, saves the order, and keeps each model\'s own settings', async () => {
  const host = await mount(html`<${Combos} arg="combo_1" />`);
  assert.deepEqual(names(host), ['Big', 'Claude Code · opus', 'Small']);
  const grip = buttonNamed(host, 'Move Small, 3 of 3');
  grip.dispatchEvent(Object.assign(new Ev('keydown', { bubbles: true }), { key: 'Home' }));
  await sleep(40);
  assert.deepEqual(names(host), ['Small', 'Big', 'Claude Code · opus']);
  assert.match(host.querySelector('[role="status"]').textContent, /Small is now 1 of 3/);
  [...host.querySelectorAll('[role="radio"]')].find((b) => b.textContent.includes('Random')).click();
  await sleep(20);
  assert.match(host.textContent, /loses the prompt cache/);
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
  await sleep(40);
  const put = calls.find((c) => c.method === 'PUT');
  assert.equal(put.body.mode, 'random');
  assert.equal(put.body.updatedAt, COMBO.updatedAt);
  assert.deepEqual(put.body.members, [
    { providerId: 'or', modelId: 'small', effort: 'high' },
    { providerId: 'or', modelId: 'big', effort: '' },
    { agentId: 'claude', modelId: 'opus', options: [{ id: 'mode', value: 'plan' }] },
  ]);
  render(null, host);
});

test('the editor refuses an empty combo and a model listed twice', async () => {
  const host = await mount(html`<${Combos} arg="new" />`);
  const submit = () => host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
  const add = async (name) => {
    buttonNamed(host, 'Add a model').click();
    await sleep(40);
    [...doc.querySelectorAll('[data-model-row]')].find((b) => b.textContent.includes(name)).click();
    await sleep(40);
  };
  submit();
  await sleep(20);
  assert.match(host.querySelector('[role="alert"]').textContent, /name/);
  await add('Big');
  await add('Big');
  assert.match(host.querySelector('[role="alert"]').textContent, /already in this combo/);
  assert.deepEqual(names(host), ['Big']);
  assert.equal(doc.querySelectorAll('[data-combo-row]').length, 0, 'a combo is not offered as a member');
  assert.equal(calls.some((c) => c.method === 'POST'), false);
  render(null, host);
});

test('a chat role takes a combo and a role for other work does not', () => {
  const role = (id) => ROLES.find((r) => r.id === id);
  const groups = (id) => rolePicker(role(id), state.providers.items, [], null, undefined, false, state.combos).map((o) => o.label);
  assert.ok(['threads', 'chat', 'utility'].every((id) => groups(id).includes('Combos')));
  assert.ok(['guard', 'embedding', 'vision', 'image'].every((id) => !groups(id).includes('Combos')));
  const patch = rolePatch(role('chat'), { provider: 'combo', model: 'combo_1' });
  assert.equal(patch['models.chat.effort'], '', 'a combo takes no effort of its own');
  const gone = rolePicker(role('chat'), [], [], { provider: 'combo', model: 'combo_9' }, undefined, false, state.combos);
  assert.equal(gone.at(-1).text, 'Deleted combo');
});

test('a fusion side names its combo and stores no effort for it', () => {
  const side = { providerId: 'combo', modelId: 'combo_1' };
  assert.equal(sideLabel(state, side), 'Always answers');
  assert.equal(sideEffort(side), 'Each model its own');
  assert.deepEqual(sideBody(side), { providerId: 'combo', modelId: 'combo_1', effort: '' });
});
