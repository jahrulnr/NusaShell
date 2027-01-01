// One running command can be stopped from its own row while the turn goes on.
// The row offers Stop only once the server says the call runs, keeps it
// through a resync, and settles on the server's result, never on the click.
import { calls, mockApi, sleep } from './env.mjs';
import { Element, doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
Object.defineProperty(Element.prototype, 'scrollHeight', { configurable: true, get() { return 1000; } });
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { newTurn, applyFrame, snapshotSegments } = await import('../lib/turn.js');
const { Transcript } = await import('../components/transcript.js');

const room = (live) => ({
  id: 'c1', key: 'c1', messages: [{ id: 'u1', role: 'user', userType: 'origin', content: 'Run it' }], live,
  pendingOpen: null, settling: false, failed: null,
  hist: { status: 'ready', more: false, earlierError: null, loadingEarlier: false },
  sel: { workspace: '' }, info: { workspace: '' },
});
const turn = () => newTurn({ turnId: 't1', requestId: 'r1', conversationId: 'c1', kind: 'send' });
const callFrame = (callId, name, description) => ({ type: 'turn.tool_call', payload: { callId, name, description } });
const started = (callId) => ({ type: 'turn.tool_started', payload: { callId } });
const view = (live) => {
  const r = room(live);
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  const draw = () => render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
  draw();
  return { host, draw, done: () => { render(null, host); host.remove(); } };
};
const stops = (host) => [...host.querySelectorAll('button')].filter((b) => b.getAttribute('title')?.startsWith('Stop this command'));

beforeEach(() => { state.toasts = []; });

test('Stop shows from the start of the command to its result, and only on that row', () => {
  const t = turn();
  applyFrame(t, callFrame('a', 'exec', 'sleep 100'));
  applyFrame(t, callFrame('b', 'read_file', 'x'));
  const v = view(t);
  try {
    assert.equal(stops(v.host).length, 0, 'a call that has not started offered Stop');
    applyFrame(t, started('a'));
    v.draw();
    // The group is folded and "b" is its newest step: the running command is
    // the row in view, or its Stop could not be reached.
    assert.deepEqual(stops(v.host).map((b) => b.getAttribute('aria-label')), ['Stop sleep 100']);
    applyFrame(t, { type: 'turn.tool_result', payload: { callId: 'a', status: 'failed', output: '(interrupted by user after 3.0s — partial output above)' } });
    v.draw();
    assert.equal(stops(v.host).length, 0, 'a finished command still offered Stop');
  } finally { v.done(); }
});

test('a resync snapshot keeps Stop on the running command', () => {
  const t = turn();
  snapshotSegments(t, [{ kind: 'tool', callId: 'a', name: 'exec', input: '{"command":"make"}', status: 'streaming', stoppable: true }]);
  const v = view(t);
  try { assert.equal(stops(v.host).length, 1); } finally { v.done(); }
});

test('the click names the call once; the row waits for the result', async () => {
  mockApi({ 'POST /api/conversations/c1/commands/stop': [204] });
  const t = turn();
  applyFrame(t, callFrame('a', 'exec', 'sleep 100'));
  applyFrame(t, started('a'));
  const v = view(t);
  try {
    stops(v.host)[0].click();
    await sleep(20);
    v.draw();
    assert.equal(stops(v.host)[0].textContent, 'Stopping…');
    assert.notEqual(stops(v.host)[0].getAttribute('disabled'), null, 'a second stop could be sent');
    assert.deepEqual(calls.map((c) => [c.method, c.url, c.body]), [['POST', '/api/conversations/c1/commands/stop', { callId: 'a' }]]);
    assert.equal(state.toasts.length, 0);
  } finally { v.done(); }
});

test('a command that ended meanwhile is no failure; a refusal is told and can be retried', async () => {
  for (const [status, toasts] of [[404, 0], [500, 1]]) {
    state.toasts = [];
    mockApi({ 'POST /api/conversations/c1/commands/stop': [status, { code: 'x', detail: 'boom' }] });
    const t = turn();
    applyFrame(t, callFrame('a', 'exec', 'sleep 100'));
    applyFrame(t, started('a'));
    const v = view(t);
    try {
      stops(v.host)[0].click();
      await sleep(20);
      v.draw();
      assert.equal(state.toasts.length, toasts, `toasts after ${status}`);
      assert.equal(stops(v.host)[0].textContent, 'Stop');
    } finally { v.done(); }
  }
});
