import { test } from 'node:test';
import assert from 'node:assert/strict';
import { DRAG_PREFIX, DRAG_KINDS, dragKind, dragMime, readDrag, setDrag } from '../lib/dnd.js';

// A DataTransfer as a drag handler sees it: the types are listed, the data is
// kept per type, and a drop reads what the dragstart wrote.
class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; this.dropEffect = 'none'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const dragging = (candidate) => {
  const e = { dataTransfer: new FakeTransfer() };
  setDrag(e, candidate);
  return e.dataTransfer;
};

test('a drag writes its candidate under the kind\'s own type', () => {
  const dt = dragging({ kind: 'conversation', id: 'c_1', name: 'otter', detail: 'Build notes' });
  assert.equal(DRAG_PREFIX, 'application/x-nusashell-drag+');
  assert.deepEqual(dt.types, [dragMime('conversation')]);
  assert.deepEqual(JSON.parse(dt.getData(dragMime('conversation'))), { kind: 'conversation', id: 'c_1', name: 'otter', detail: 'Build notes' });
});

test('dragKind reads the kind from the types, and never from the data', () => {
  assert.equal(dragKind(dragging({ kind: 'folder', id: '/w/a/src', name: 'src', detail: 'src' })), 'folder');
  // A dragover sees the types only: the data must not be read there.
  const hidden = { types: ['text/plain', dragMime('file')], getData() { throw new Error('dragover must not read the data'); } };
  assert.equal(dragKind(hidden), 'file');
  assert.equal(dragKind({ types: ['text/plain', 'Files'] }), '');
  assert.equal(dragKind(undefined), '');
});

test('readDrag returns the candidate a drop carries, and null for anything else', () => {
  const project = { kind: 'project', id: 'p_1', name: 'alpha', detail: 'Alpha' };
  assert.deepEqual(readDrag(dragging(project)), project);
  // A foreign drag: no app type on it.
  assert.equal(readDrag({ types: ['text/plain'], getData: () => 'hello' }), null);
  const malformed = new FakeTransfer();
  malformed.setData(dragMime('file'), '{not json');
  assert.equal(readDrag(malformed), null);
  const noKind = new FakeTransfer();
  noKind.setData(dragMime('file'), JSON.stringify({ id: '/w/a/notes.md', name: 'notes.md' }));
  assert.equal(readDrag(noKind), null);
  const noId = new FakeTransfer();
  noId.setData(dragMime('file'), JSON.stringify({ kind: 'file', name: 'notes.md' }));
  assert.equal(readDrag(noId), null);
});

test('a thread may move as well as copy; every other kind only copies', () => {
  const thread = { dataTransfer: new FakeTransfer() };
  setDrag(thread, { kind: 'conversation', id: 'c_1', name: 'otter', detail: '' });
  assert.equal(thread.dataTransfer.effectAllowed, 'copyMove');
  for (const kind of ['project', 'file', 'folder']) {
    const e = { dataTransfer: new FakeTransfer() };
    setDrag(e, { kind, id: 'x', name: 'x', detail: 'x' });
    assert.equal(e.dataTransfer.effectAllowed, 'copy', kind);
  }
});

test('DRAG_KINDS names every reference kind a surface can drag', () => {
  assert.deepEqual(DRAG_KINDS, ['conversation', 'project', 'file', 'folder', 'ticket', 'browser_tab', 'skill', 'mcp', 'memory', 'automation']);
});

test('a memory or automation candidate round-trips through readDrag', () => {
  for (const [kind, id] of [['memory', 'm_1'], ['automation', 'a_1']]) {
    const c = { kind, id, name: 'deploy-notes', detail: 'Nightly deploy notes' };
    const dt = dragging(c);
    assert.equal(dragKind(dt), kind);
    assert.deepEqual(readDrag(dt), c);
  }
});

test('a dragged ticket drops into the draft as its board ref', async () => {
  const { ticketCandidate } = await import('../lib/board.js');
  const { insertReference } = await import('../lib/references.js');
  const c = ticketCandidate({ id: 'tk_ABC', ref: '#12', title: 'Fix the heartbeat' });
  const e = { dataTransfer: new FakeTransfer() };
  setDrag(e, c);
  assert.equal(dragKind(e.dataTransfer), 'ticket');
  assert.ok(DRAG_KINDS.includes('ticket'), 'the composer accepts a ticket drop');
  const dropped = readDrag(e.dataTransfer);
  assert.deepEqual(dropped, { kind: 'ticket', id: 'tk_ABC', name: '#12', detail: 'Fix the heartbeat' });
  const next = insertReference('look at', 7, dropped, []);
  assert.equal(next.text, 'look at #12');
  assert.deepEqual(next.refs, [{ kind: 'ticket', id: 'tk_ABC', label: '#12', start: 8, end: 11 }]);
});
