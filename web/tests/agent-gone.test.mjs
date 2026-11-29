// B-144: the missing stored agent is its own card, triggered by the code —
// never by the sentence — and it never falls back to a provider.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// transcript.js pulls the Markdown renderer, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { FailedCard, Transcript } = await import('../components/transcript.js');
const { ModelPicker } = await import('../components/pickers.js');
const { Composer } = await import('../components/composer.js');

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');

function serveThread(id, { info = {} } = {}) {
  mockApi({
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
  });
}

function firstSend(text, sel = { runtime: 'agent', agentId: 'gone', modelId: '' }) {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = sel;
  assert.equal(chat.submit(home, text), true);
  return sentTurns().at(-1);
}

const opened = (cmd, conversationId, turnId = 't1') =>
  ws.serve({ type: 'turn.opened', requestId: cmd.requestId, conversationId, turnId, seq: 0, payload: { steerable: true } });
const terminal = (cmd, type, conversationId, payload, turnId = 't1') =>
  ws.serve({ type, requestId: cmd.requestId, conversationId, turnId, seq: 1, payload });

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const byText = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);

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
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('agent_unavailable on an existing room makes the card, and the room stays an agent room', async () => {
  mockApi({
    // The history ends with an answer: nothing in it is waiting to be retried,
    // which is exactly the state B-156 leaves after a refused send (F1).
    'GET /api/conversations/c_1/messages': { messages: [
      { id: 'm1', role: 'user', content: 'first' },
      { id: 'm2', role: 'assistant', content: 'an answer already stored' },
    ], effectiveStart: 0, total: 2 },
    'GET /api/conversations/c_1': { id: 'c_1', title: 'Thread', workspace: '', runtime: 'agent', agentId: 'gone', modelId: '', bindingStatus: 'missing_agent' },
    'GET /api/context': { estimate: 0, total: 0 },
  });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  assert.equal(chat.submit(r, 'hello'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1', 't2');
  await sleep(10);
  terminal(cmd, 'turn.failed', 'c_1', {
    status: 400, code: 'agent_unavailable', message: 'conversation agent unavailable', userMessagePersisted: false,
  }, 't2');
  await sleep(80);
  assert.equal(r.failed?.code, 'agent_unavailable', 'the code did not reach the card');
  assert.equal(r.info?.runtime, 'agent', 'the room fell out of the agent kind');
  // The draft came back because nothing was sent, and the picker still points
  // at the agent room's binding — no provider was adopted.
  assert.equal(r.draft, 'hello');
  assert.deepEqual([chat.selection(r).runtime, chat.selection(r).agentId], ['agent', 'gone']);
  // The card is the only place the failure is said: no generic error toast.
  assert.equal(state.toasts.some((t) => /agent unavailable/i.test(t.message || '')), false, 'a toast repeated the card');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false);

  // Nor a second one from the options refresh the header kicked off: with the
  // card up, a failed options read stays quiet.
  mockApi({ 'GET /api/conversations/c_1/agent-options': [404, { code: 'not_found', detail: 'agent helper not found' }] });
  r.agentOptions = { status: 'ready', list: [{ id: 'mode', category: 'mode', choices: [] }], error: null, at: 0, key: '', failures: 0 };
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(state.toasts.some((t) => /agent options/i.test(t.message || '')), false, 'a second toast announced the same loss');

  // And the card reaches the screen: the transcript's own gate, not just the
  // component, has to let a missing-agent card through a room with history.
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.ok(host.querySelector('[data-agent-gone]'), 'the transcript gate swallowed the card in a room that has history');
  } finally { render(null, host); host.remove(); }
});

test('the card is the design sentence, with Choose an agent and Dismiss, and no Retry', () => {
  const r = chat.room('c_card');
  r.id = 'c_card';
  r.failed = { status: 400, code: 'agent_unavailable', message: 'conversation agent unavailable' };
  const host = mount(html`<${FailedCard} room=${r} />`);
  try {
    const card = host.querySelector('[data-agent-gone]');
    assert.ok(card, 'the missing-agent card did not render');
    assert.match(card.textContent, /This room's agent is gone\. Your message did not reach an agent, and no model stands in for it\./);
    // The withdrawn wording is gone from the card and from the screen state it
    // replaced: what the owner needs to know is where the message got to.
    assert.equal(card.textContent.includes('Nothing was sent'), false, 'the withdrawn sentence is back');
    assert.ok(byText(host, 'Choose an agent'));
    assert.ok(byText(host, 'Dismiss'));
    assert.equal(byText(host, 'Retry'), undefined, 'the card offered a retry on the dead binding');
    assert.equal(card.textContent.includes('Turn failed'), false, 'the generic failure card was drawn');
    assert.equal(card.textContent.includes('agent_unavailable'), false, 'the machine code was shown');
    byText(host, 'Dismiss').click();
    assert.equal(r.failed, null, 'Dismiss did not close the card');
  } finally { render(null, host); host.remove(); }
});

test('every other 400 keeps the ordinary failure card', () => {
  const r = chat.room('c_other');
  r.id = 'c_other';
  r.failed = { status: 400, code: 'invalid_argument', message: 'model not in catalog' };
  const host = mount(html`<${FailedCard} room=${r} />`);
  try {
    assert.equal(host.querySelector('[data-agent-gone]'), null, 'a different 400 got the missing-agent card');
    assert.match(host.textContent, /Turn failed/);
    assert.match(host.textContent, /model not in catalog/);
  } finally { render(null, host); host.remove(); }
});

test('a line the server did store keeps its bubble, and the card still stands (accept-then-fail race)', async () => {
  // B-156 refuses the send before writing, but an agent deleted between accept
  // and resolve still leaves the owner's line in history. The card does not
  // read the receipt: it says where the message went, which is true either way.
  mockApi({
    'GET /api/conversations/c_race/messages': { messages: [{ id: 'm9', role: 'user', content: 'stored' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_race': { id: 'c_race', title: 'Thread', workspace: '', runtime: 'agent', agentId: 'gone', modelId: '', bindingStatus: 'missing_agent' },
    'GET /api/context': { estimate: 0, total: 0 },
  });
  chat.navigate('#/c/c_race');
  await sleep(40);
  const r = state.rooms.c_race;
  assert.equal(chat.submit(r, 'stored'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_race', 't9');
  await sleep(10);
  terminal(cmd, 'turn.failed', 'c_race', {
    status: 400, code: 'agent_unavailable', message: 'conversation agent unavailable', userMessagePersisted: true,
  }, 't9');
  await sleep(80);
  assert.equal(r.failed?.code, 'agent_unavailable', 'the card depended on the receipt');
  assert.equal(r.draft, '', 'a stored line was put back in the draft as if it had been lost');
  const host = mount(html`<${FailedCard} room=${r} />`);
  try {
    assert.match(host.textContent, /Your message did not reach an agent/);
  } finally { render(null, host); host.remove(); }
});

test('only the missing-agent code bypasses the transcript gate', () => {
  // The gate exists because a Retry needs a waiting prompt. If it were opened
  // for every failure, a provider error would grow a card the retry rules do
  // not back; if it is opened for this code alone, nothing else moves.
  const history = [
    { id: 'u1', role: 'user', content: 'first question' },
    { id: 'a1', role: 'assistant', content: 'an answer already stored' },
  ];
  const r = chat.room('c_gate');
  r.id = 'c_gate';
  r.messages = history;
  r.failed = { status: 502, code: 'upstream_error', message: 'provider failed at the wire' };
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.equal(host.querySelector('[data-agent-gone]'), null, 'a provider failure got the missing-agent card');
  } finally { render(null, host); host.remove(); }
});

test('the composer does not repeat the card sentence while the card stands', async () => {
  // Both lines open with "This room's agent is gone." The card speaks while it
  // is up; the standing line returns when the card is dismissed, because the
  // room still cannot send until an agent is chosen.
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  mockApi({ 'GET /api/conversations/c_line/links': { data: [] } });
  const r = chat.room('c_line');
  r.id = 'c_line';
  r.info = { id: 'c_line', runtime: 'agent', agentId: 'gone', modelId: '', bindingStatus: 'missing_agent' };
  r.failed = { status: 400, code: 'agent_unavailable', message: 'conversation agent unavailable' };
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await sleep(40);
    assert.equal(host.querySelector('[data-binding-line]'), null, 'the standing sentence repeated the card over the field');
    r.failed = null;
    render(html`<${Composer} room=${r} />`, host);
    await sleep(20);
    const line = host.querySelector('[data-binding-line]');
    assert.ok(line, 'dismissing the card lost the room state');
    assert.equal(line.textContent, "This room's agent is gone. A provider model cannot stand in for an agent, and nothing will run until you choose one.");
    // Neither surface claims the room cannot send: a send is accepted, it just
    // does not run. That is why S5 lost its "cannot send" wording.
    assert.equal(host.textContent.includes('cannot send'), false, 'the withdrawn claim is back');
    assert.equal(host.textContent.includes('Nothing was sent'), false, 'the withdrawn S9 wording is back');
  } finally { render(null, host); host.remove(); }
});

test('Choose an agent opens the one picker, and a pick clears the card', async () => {
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  mockApi({ 'GET /api/agents/devin/models': { status: 'unknown', reason: 'no catalog yet' } });
  const r = chat.room('c_choose');
  r.id = 'c_choose';
  r.info = { id: 'c_choose', runtime: 'agent', agentId: 'gone', modelId: '', bindingStatus: 'missing_agent' };
  r.failed = { status: 400, code: 'agent_unavailable', message: 'conversation agent unavailable' };
  const host = mount(html`<div><${ModelPicker} room=${r} /><${FailedCard} room=${r} /></div>`);
  try {
    await sleep(20);
    byText(host, 'Choose an agent').click();
    await sleep(40);
    const panel = doc.querySelector('[role="dialog"]');
    assert.ok(panel, 'Choose an agent opened no picker');
    assert.match(panel.textContent, /Devin/, 'the picker did not list the agents');
    // A pick is the rebind; the card about the old agent stops applying.
    chat.setSelection(r, { runtime: 'agent', agentId: 'devin', providerId: '', modelId: '', effort: 'default', upstream: '' });
    assert.equal(r.failed, null, 'the missing-agent card survived the rebind');
  } finally { render(null, host); host.remove(); }
});
