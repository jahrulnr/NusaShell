// A persisted activity prefix and the live journal's tail are one work group
// while the turn runs; non-work rows and terminal turns keep their boundaries.
import { Element, installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { Transcript } = await import('../components/transcript.js');
const { joinLiveWork } = await import('../lib/turn.js');
Object.defineProperty(Element.prototype, 'scrollHeight', { configurable: true, get() { return 1000; } });
globalThis.ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

const calls = (prefix, n) => Array.from({ length: n }, (_, i) => ({
  id: `${prefix}-c${i}`,
  name: 'exec',
  input: JSON.stringify({ command: `printf ${prefix}-${i}` }),
  output: 'ok',
  status: 'settled',
}));
const liveTools = (prefix, n) => calls(prefix, n).map((call, i) => ({
  id: `${prefix}-segment-${i}`,
  kind: 'tool',
  callId: call.id,
  name: call.name,
  input: call.input,
  output: call.output,
  status: 'success',
}));
const messages = ({ historyCount, text = 'Earlier response', includeUser = true }) => [
  ...(includeUser ? [{ id: 'u1', role: 'user', userType: 'origin', content: 'Run the tools' }] : []),
  ...(text ? [{ id: 'a-text', role: 'assistant', content: text, parts: [{ kind: 'text', text }] }] : []),
  { id: 'a-tools', role: 'assistant', toolCalls: calls('history', historyCount) },
];
const roomForTranscript = (history, segments, { terminal = false } = {}) => ({
  id: 'c_live_work',
  key: 'c_live_work',
  messages: history,
  live: segments ? {
    turnId: 't_live_work',
    kind: 'send',
    terminal: terminal ? { type: 'turn.completed' } : null,
    segments,
  } : null,
  pendingOpen: null,
  settling: false,
  failed: null,
  hist: { status: 'ready', more: false, earlierError: null, loadingEarlier: false },
  sel: { workspace: '' },
  info: { workspace: '' },
});
const mountTranscript = (room) => {
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  render(html`<${Transcript} room=${room} scroller=${scroller} />`, host);
  return host;
};
const buttons = (root) => [...root.querySelectorAll('button')];
const labelledButtons = (root) => buttons(root).map((button) => button.getAttribute('aria-label') || button.textContent.trim()).filter(Boolean);
const workRow = (host, text) => buttons(host).find((button) => button.textContent.includes(text));
const activity = (id, itemIds) => ({ kind: 'activity', id, items: itemIds.map((itemId) => ({ kind: 'tool', id: itemId })) });

test('joinLiveWork keeps the history group id and item order when two activities touch', () => {
  const historyGroup = activity('g:history-first', ['h1', 'h2']);
  const liveFirst = activity('g:live-first', ['l1', 'l2']);
  const liveNext = { kind: 'text', id: 'live-text', text: 'after work' };
  const result = joinLiveWork([{ kind: 'text', id: 'before', text: 'before' }, historyGroup], [liveFirst, liveNext]);

  assert.deepEqual(result.items, [{ kind: 'text', id: 'before', text: 'before' }]);
  assert.equal(result.liveGroups[0].id, historyGroup.id, 'the history key is retained');
  assert.deepEqual(result.liveGroups[0].items.map((item) => item.id), ['h1', 'h2', 'l1', 'l2']);
  assert.equal(result.liveGroups[1], liveNext);
});

test('joinLiveWork returns the exact array references when history ends in text', () => {
  const history = [{ kind: 'text', id: 'a', text: 'not work' }];
  const live = [activity('g:live', ['l1'])];
  const result = joinLiveWork(history, live);
  assert.equal(result.items, history);
  assert.equal(result.liveGroups, live);
});

test('a running turn joins the history work prefix and live tail as one Working group without copy', () => {
  const host = mountTranscript(roomForTranscript(messages({ historyCount: 15 }), liveTools('live', 2)));
  try {
    assert.ok(workRow(host, 'Working · 17 steps'), 'history and live tools are one active group');
    assert.equal(buttons(host).filter((button) => button.getAttribute('aria-label') === 'Copy response').length, 0, 'the unfinished turn has no response-copy button');
  } finally { render(null, host); host.remove(); }
});

test('the work row stays one live row between two steps', async () => {
  const room = { ...roomForTranscript(messages({ historyCount: 3 }), liveTools('live', 1)), workHeads: new Map() };
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  const draw = () => render(html`<${Transcript} room=${room} scroller=${scroller} />`, host);
  try {
    draw();
    const row = workRow(host, 'Working · 4 steps');
    assert.ok(row);
    // The step settles into history and the next one has not started.
    room.messages = messages({ historyCount: 4 });
    room.live = { ...room.live, segments: [] };
    draw();
    assert.equal(workRow(host, 'Used '), undefined, 'running work never reads as finished');
    assert.equal(workRow(host, 'Working · 4 steps'), row, 'the row was not remounted');
  } finally { render(null, host); host.remove(); }
});

test('a new turn does not take over the work of the turn before its prompt', () => {
  const room = roomForTranscript(messages({ historyCount: 3 }), []);
  room.live.userText = 'Next question';
  const host = mountTranscript(room);
  try {
    assert.ok(workRow(host, 'Used 3 tools'));
    assert.equal(workRow(host, 'Working · '), undefined);
  } finally { render(null, host); host.remove(); }
});

test('a live text row keeps history and live activities separate', () => {
  const segments = [
    { id: 'live-text', kind: 'text', text: 'A real assistant sentence' },
    ...liveTools('live', 2),
  ];
  const host = mountTranscript(roomForTranscript(messages({ historyCount: 3, text: '' }), segments));
  try {
    assert.ok(workRow(host, 'Used 3 tools'), 'the history group remains intact');
    assert.ok(workRow(host, 'Working · 2 steps'), 'the live group remains after the text');
    assert.ok(host.textContent.includes('A real assistant sentence'), 'the separating text still renders');
  } finally { render(null, host); host.remove(); }
});

test('a live steer before a tool prevents history/live work merging', () => {
  const segments = [
    { id: 'live-steer', kind: 'steer', text: 'Please also inspect this', attachments: [] },
    ...liveTools('live', 1),
  ];
  const host = mountTranscript(roomForTranscript(messages({ historyCount: 3 }), segments));
  try {
    assert.ok(workRow(host, 'Used 3 tools'));
    assert.ok(workRow(host, 'Working · 1 step'));
    assert.ok(host.textContent.includes('Please also inspect this'));
  } finally { render(null, host); host.remove(); }
});

test('a terminal live turn keeps its pre-change render unchanged', () => {
  // Captured before the implementation: terminal output is not merged and the
  // history group keeps its one Copy response control.
  const host = mountTranscript(roomForTranscript(messages({ historyCount: 3 }), liveTools('live', 2), { terminal: true }));
  try {
    assert.deepEqual({
      text: host.textContent,
      buttons: labelledButtons(host),
    }, {
      text: 'Run the tools\nEarlier response\nUsed 3 toolsUsed 2 tools',
      buttons: ['Copy message', 'Used 3 tools', 'Copy response', 'Good answer', 'Bad answer', 'Used 2 tools'],
    });
  } finally { render(null, host); host.remove(); }
});

test('settled history draws one Used group and one Copy response at the end', () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Run the tools' },
    { id: 'a-text', role: 'assistant', content: 'Earlier response', parts: [{ kind: 'text', text: 'Earlier response' }] },
    { id: 'a-tools', role: 'assistant', toolCalls: calls('history', 17) },
  ], null));
  try {
    assert.ok(workRow(host, 'Used 17 tools'));
    assert.equal(buttons(host).filter((button) => button.getAttribute('aria-label') === 'Copy response').length, 1);
  } finally { render(null, host); host.remove(); }
});

test('the reply buttons keep one distance from whatever the turn ended with', () => {
  const user = { id: 'u1', role: 'user', userType: 'origin', content: 'Run the tools' };
  const said = (id, text) => ({ id, role: 'assistant', content: text, parts: [{ kind: 'text', text }] });
  const text = said('a-text', 'Answer');
  const tools = { id: 'a-tools', role: 'assistant', toolCalls: calls('history', 3) };
  const row = (history, quiet = false) => {
    const host = mountTranscript(roomForTranscript(history, null));
    try {
      assert.equal(!!host.querySelector('[data-quiet-reply]'), quiet);
      return buttons(host).find((button) => button.getAttribute('aria-label') === 'Copy response').parentNode.className;
    } finally { render(null, host); host.remove(); }
  };
  const afterText = row([user, text]);
  assert.match(afterText, /(^| )mt-1( |$)/);
  assert.ok(!afterText.includes('-mt-'), `the row overlaps the item above it: ${afterText}`);
  assert.equal(row([user, text, tools]), afterText);
  assert.equal(row([user, text, tools, said('a-quiet', 'HEARTBEAT_OK')], true), afterText);
});

test('a stored call without a result reads as running while its turn runs', () => {
  const waiting = { kind: 'tool', id: 'm1:t', name: 'critic', status: 'pending', output: '' };
  const done = { kind: 'tool', id: 'm1:d', name: 'exec', status: 'settled', output: 'ok' };
  const history = [{ kind: 'activity', id: 'work', items: [done, waiting] }];

  const between = joinLiveWork(history, []).liveGroups[0];
  assert.equal(between.id, 'work');
  assert.deepEqual(between.items.map((x) => x.status), ['settled', 'requested']);

  const joined = joinLiveWork(history, [{ kind: 'activity', id: 'live', items: [{ kind: 'reasoning', id: 'r' }] }]).liveGroups[0];
  assert.deepEqual(joined.items.map((x) => x.status), ['settled', 'requested', undefined]);

  // A text answer after the work ends that reach: an old call stays as it was.
  const past = [...history, { kind: 'text', id: 'x', text: 'done' }];
  assert.equal(joinLiveWork(past, []).items, past);
  assert.equal(waiting.status, 'pending');
});
