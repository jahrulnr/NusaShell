// The server owns a tool row's label: `description` is what the call does, one
// bounded line. It reaches the segment from a live frame, from a resync
// snapshot, and from history; the row renders it as-is, keeps the local summary
// only as the fallback for a segment without one, and leaves a room tool's own
// rendering alone.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc } from './dom.mjs';
installDOM();
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { newTurn, applyFrame, snapshotSegments, historyItems } = await import('../lib/turn.js');
const { ToolRow } = await import('../components/toolcard.js');

const turn = () => newTurn({ turnId: 't1', requestId: 'r1', conversationId: 'c1', kind: 'send' });
const frame = (type, payload, seq) => ({ type, payload, seq });
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const toolSegment = (turnObj) => turnObj.segments.find((s) => s.kind === 'tool');

test('a live turn.tool_call segment carries the description', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec', description: 'Ran go test ./...' }, 0));
  assert.equal(toolSegment(t).description, 'Ran go test ./...');
  // A frame without one (an older peer) leaves the segment as it was.
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 1));
  assert.equal(toolSegment(t).description, 'Ran go test ./...');
  // A later frame that carries one replaces it: an agent update can change
  // the title and input it was derived from.
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'read', description: 'Read /x/y.go' }, 2));
  assert.equal(toolSegment(t).description, 'Read /x/y.go');
  assert.equal(t.segments.filter((s) => s.kind === 'tool').length, 1, 'the same call stays one row');
});

test('a resync snapshot segment carries the description', () => {
  const t = turn();
  snapshotSegments(t, [{ kind: 'tool', callId: 'a', name: 'exec', description: 'Ran go test ./...', status: 'streaming' }]);
  assert.equal(toolSegment(t).description, 'Ran go test ./...');
});

test('a history tool call carries the description', () => {
  const items = historyItems([{
    id: 'm1', role: 'assistant', content: '', parts: [{ kind: 'tool_call', toolCallId: 'call-1' }],
    toolCalls: [{ id: 'call-1', name: 'read_file', status: 'completed', input: '{"path":"/x"}', description: 'Read /x' }],
  }]);
  const row = items.find((s) => s.kind === 'tool');
  assert.ok(row, 'history produced a tool row');
  assert.equal(row.description, 'Read /x');
});

test('the row renders the server description and hides the local summary', () => {
  const host = mount(html`<${ToolRow} item=${{ id: 'a', kind: 'tool', name: 'exec', input: '{"command":"go test ./..."}', output: '', status: 'success', description: 'Run the unit tests' }} />`);
  try {
    const label = host.querySelector('button[aria-expanded]').textContent.replace(/\s+/g, ' ').trim();
    assert.ok(label.includes('Run the unit tests'), `row label = ${label}`);
    assert.equal(label.includes('go test ./...'), false, 'the local detail is not repeated under the description');
    // No tooltip: it covered the chat with what the row already says, and the
    // whole command is in the card one click away.
    assert.equal(host.querySelector('.tool-row [title="Run the unit tests"]'), null);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a row without a description keeps the verb-and-detail fallback', () => {
  const host = mount(html`<${ToolRow} item=${{ id: 'b', kind: 'tool', name: 'exec', input: '{"command":"go test ./..."}', output: '', status: 'success' }} />`);
  try {
    const label = host.querySelector('button[aria-expanded]').textContent.replace(/\s+/g, ' ').trim();
    assert.ok(label.includes('Ran') && label.includes('go test ./...'), `row label = ${label}`);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a room tool keeps its own rendering even when the server describes it', () => {
  const host = mount(html`<${ToolRow} item=${{ id: 'c', kind: 'tool', name: 'conversation_read', input: '{"conversationId":"c_other"}', output: 'read it', status: 'success', description: 'Read a thread' }} />`);
  try {
    const label = host.querySelector('button[aria-expanded]').textContent.replace(/\s+/g, ' ').trim();
    assert.equal(label.includes('Read a thread'), false, 'a room tool is not relabeled by the description');
    assert.ok(label.includes('Read'), `row label = ${label}`);
  } finally {
    render(null, host);
    host.remove();
  }
});
