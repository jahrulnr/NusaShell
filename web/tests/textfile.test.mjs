// mergeLineEndings puts the file's own line endings back on the way out
// of the textarea, which only ever sees \n: unchanged lines keep their
// ending byte for byte, changed and new lines take the file's most
// common one. fileIndent picks the Tab key's indent.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const { mergeLineEndings, fileIndent } = await import('../lib/textfile.js');

test('LF stays LF', () => {
  assert.equal(mergeLineEndings('a\nb\nc', 'a\nB\nc'), 'a\nB\nc');
});

test('CRLF stays CRLF — one edited line changes only its own bytes', () => {
  const orig = 'one\r\ntwo\r\nthree\r\n';
  const merged = mergeLineEndings(orig, 'one\nTWO\nthree\n');
  assert.equal(merged, 'one\r\nTWO\r\nthree\r\n');
  // The untouched lines kept \r\n; only "TWO" took the common ending.
  assert.equal(merged.split('\r\n').length, 4);
});

test('mixed endings: unchanged lines keep theirs, new lines take the majority', () => {
  const orig = 'a\r\nb\nc\r\nd'; // two CRLF, one LF, no trailing newline
  const merged = mergeLineEndings(orig, 'a\nB\nc\nd\ne');
  assert.equal(merged, 'a\r\nB\r\nc\r\nd\r\ne');
});

test('no trailing newline stays without one', () => {
  assert.equal(mergeLineEndings('a\nb', 'a\nc'), 'a\nc');
  assert.equal(mergeLineEndings('a\nb\n', 'a\nc\n'), 'a\nc\n');
});

test('BOM is kept', () => {
  // The textarea sees \n only; the BOM rides inside the first line.
  assert.equal(mergeLineEndings('﻿a\r\nb', '﻿a\nB'), '﻿a\r\nB');
});

test('empty file and empty result', () => {
  assert.equal(mergeLineEndings('', ''), '');
  assert.equal(mergeLineEndings('', 'x'), 'x');
  assert.equal(mergeLineEndings('x', ''), '');
});

test('a brand-new last line takes the file ending when the edit ends with a newline', () => {
  const orig = 'a\r\nb\r\n';
  assert.equal(mergeLineEndings(orig, 'a\nb\nc\n'), 'a\r\nb\r\nc\r\n');
  // Without a trailing newline in the edit, the last line gets none.
  assert.equal(mergeLineEndings(orig, 'a\nb\nc'), 'a\r\nb\r\nc');
});

test('fileIndent: tab file gets a tab', () => {
  assert.equal(fileIndent('\tfoo\n\t\tbar\n'), '\t');
});

test('fileIndent: spaces file gets the common indent width', () => {
  assert.equal(fileIndent('    a\n      b\n  c\n'), '  ');
  assert.equal(fileIndent('    a\n    b\n'), '    ');
});

test('fileIndent: unknown or unindented gets a tab', () => {
  assert.equal(fileIndent('a\nb\n'), '\t');
  assert.equal(fileIndent(''), '\t');
});
