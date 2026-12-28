// applyEdit is the editor's one write path: toolbar actions and list
// continuation replace only the span that changed, so a long document keeps
// its scroll position instead of jumping to the top.
import './register.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { applyEdit, dropReferenceText } from '../components/mdeditor.js';
import { wrap, continueList } from '../lib/mdedit.js';

// fakeExecCommand records the call and plays the edit back on the element,
// the way the browser's editing command does.
function fakeExecCommand(calls) {
  return (cmd, _ui, arg) => {
    const el = doc.activeElement;
    calls.push({ cmd, arg, start: el.selectionStart, end: el.selectionEnd });
    if (cmd === 'insertText') {
      el.value = el.value.slice(0, el.selectionStart) + arg + el.value.slice(el.selectionEnd);
      el.setSelectionRange(el.selectionStart + arg.length, el.selectionStart + arg.length);
    } else if (cmd === 'delete') {
      el.value = el.value.slice(0, el.selectionStart) + el.value.slice(el.selectionEnd);
      el.setSelectionRange(el.selectionStart, el.selectionStart);
    }
    return true;
  };
}

function field(value, start, end) {
  const el = doc.createElement('textarea');
  el.value = value;
  el.setSelectionRange(start, end);
  doc.body.appendChild(el);
  return el;
}

test('list continuation replaces only the inserted span', () => {
  const calls = [];
  doc.execCommand = fakeExecCommand(calls);
  try {
    const el = field('a\n- b', 5, 5);
    const next = continueList(el.value, 5, 5);
    applyEdit(el, next, () => {});
    assert.equal(calls.length, 1);
    assert.equal(calls[0].cmd, 'insertText');
    assert.equal(calls[0].arg, '\n- ', 'only the continuation text is inserted');
    assert.deepEqual([calls[0].start, calls[0].end], [5, 5], 'the caret range, not the whole text');
    assert.equal(el.value, 'a\n- b\n- ');
    assert.equal(el.selectionStart, 8);
    assert.equal(el.selectionEnd, 8);
  } finally { delete doc.execCommand; }
});

test('ending a list deletes only the empty marker', () => {
  const calls = [];
  doc.execCommand = fakeExecCommand(calls);
  try {
    const el = field('- a\n- ', 6, 6);
    const next = continueList(el.value, 6, 6);
    applyEdit(el, next, () => {});
    assert.equal(calls.length, 1);
    assert.equal(calls[0].cmd, 'delete');
    assert.deepEqual([calls[0].start, calls[0].end], [4, 6], 'only the "- " marker is selected');
    assert.equal(el.value, '- a\n');
    assert.equal(el.selectionStart, 4);
  } finally { delete doc.execCommand; }
});

test('a toolbar wrap sends only the changed middle to execCommand', () => {
  const calls = [];
  doc.execCommand = fakeExecCommand(calls);
  try {
    const el = field('make this loud', 5, 9);
    const next = wrap(el.value, 5, 9, '**');
    applyEdit(el, next, () => {});
    assert.equal(calls.length, 1);
    assert.equal(calls[0].cmd, 'insertText');
    assert.equal(calls[0].arg, '**this**', 'the markers plus the word, not the document');
    assert.deepEqual([calls[0].start, calls[0].end], [5, 9], 'the selected word is the replaced span');
    assert.equal(el.value, 'make **this** loud');
    assert.equal(el.value.slice(el.selectionStart, el.selectionEnd), 'this');
  } finally { delete doc.execCommand; }
});

test('without execCommand the value is set and scrollTop is preserved', () => {
  const el = field('x\n- a', 5, 5);
  el.scrollTop = 42;
  const next = continueList(el.value, 5, 5);
  applyEdit(el, next, () => {});
  assert.equal(el.value, 'x\n- a\n- ');
  assert.equal(el.scrollTop, 42, 'the fallback write keeps the scroll position');
  assert.equal(el.selectionStart, 8);
});

test('a dropped selection lands as text that names the thing: one undo step, spaced from its neighbours', () => {
  // A tab is a Markdown link, so the reader still has its address.
  const tab = field('look:', 5, 5);
  let wrote = '';
  dropReferenceText(tab, { kind: 'browser_tab', label: 'Alpha', url: 'https://x.test/' }, (v) => { wrote = v; });
  assert.equal(tab.value, 'look: [Alpha](https://x.test/)');
  assert.equal(wrote, tab.value, 'the editor was not told the new text');
  assert.equal(tab.selectionStart, tab.value.length, 'the caret did not land after what was written');

  // A file is its whole path; between two spaces nothing is added.
  const file = field('see  now', 4, 4);
  dropReferenceText(file, { kind: 'file', id: '/w/a b.md', name: 'a b.md', detail: 'a b.md' }, () => {});
  assert.equal(file.value, 'see `/w/a b.md` now');

  // Every entry of a multi-row drag follows, one space apart.
  const many = field('', 0, 0);
  dropReferenceText(many, {
    kind: 'file', id: '/w/a.md', name: 'a.md', detail: 'a.md',
    also: [{ kind: 'folder', id: '/w/sub', name: 'sub', detail: 'sub' }],
  }, () => {});
  assert.equal(many.value, '`/w/a.md` `/w/sub`');

  // A selection with nothing to say writes nothing at all.
  const empty = field('keep', 4, 4);
  let calls = 0;
  dropReferenceText(empty, { kind: 'conversation', id: 'c_1', name: '' }, () => { calls++; });
  assert.equal(empty.value, 'keep');
  assert.equal(calls, 0, 'an empty reference wrote something');

  // With execCommand the whole run is one insertText, the way the toolbar edits.
  const calls2 = [];
  doc.execCommand = fakeExecCommand(calls2);
  try {
    const el = field('a', 1, 1);
    dropReferenceText(el, { kind: 'ticket', id: 'tk_1', name: '#12', detail: 'Fix it' }, () => {});
    assert.equal(calls2.length, 1, 'the drop was more than one edit');
    assert.equal(calls2[0].arg, ' #12');
    assert.equal(el.value, 'a #12');
  } finally { delete doc.execCommand; }
});

test('MdEditor takes every drag kind: a tab lands as its link, a file as its path', async () => {
  const { MdEditor } = await import('../components/mdeditor.js');
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  class FakeTransfer {
    constructor() { this.store = new Map(); }
    get types() { return [...this.store.keys()]; }
    setData(type, value) { this.store.set(type, String(value)); }
    getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
  }
  const { setDrag } = await import('../lib/dnd.js');
  let value = 'note:';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${MdEditor} value=${value} onInput=${(v) => { value = v; }} />`, host);
  const area = host.querySelector('textarea');
  // The shim's textarea has no value until one is written to it; a browser's
  // always holds the text.
  area.value = value;
  const drop = (candidate) => {
    const dt = new FakeTransfer();
    setDrag({ dataTransfer: dt }, candidate);
    const over = new Ev('DragOver', { bubbles: true });
    over.dataTransfer = dt;
    area.dispatchEvent(over);
    const dropped = new Ev('Drop', { bubbles: true });
    dropped.dataTransfer = dt;
    area.dispatchEvent(dropped);
    return over;
  };
  try {
    area.setSelectionRange(5, 5);
    const over = drop({ kind: 'browser_tab', id: 't1', label: 'Alpha', url: 'https://x.test/' });
    assert.equal(over.defaultPrevented, true, 'the editor refused a dragged tab');
    assert.equal(value, 'note: [Alpha](https://x.test/)');
    // A file beside the link gets the space it needs.
    area.setSelectionRange(value.length, value.length);
    drop({ kind: 'file', id: '/w/a b.md', name: 'a b.md', detail: 'a b.md' });
    assert.equal(value, 'note: [Alpha](https://x.test/) `/w/a b.md`');
  } finally {
    render(null, host);
    host.remove();
  }
});
