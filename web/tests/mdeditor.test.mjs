// applyEdit is the editor's one write path: toolbar actions and list
// continuation replace only the span that changed, so a long document keeps
// its scroll position instead of jumping to the top.
import './register.mjs';
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { applyEdit } from '../components/mdeditor.js';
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
