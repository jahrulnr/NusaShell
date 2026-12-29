// parseDelimited reads RFC 4180 delimited text: quoted fields with ""
// escapes, delimiters and newlines inside quotes, CRLF or LF endings,
// TSV by tab. columnIsNumeric and compareCells drive the table's sort.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const { parseDelimited, delimiterFor, columnIsNumeric, compareCells } = await import('../lib/csv.js');

test('plain CSV rows', () => {
  assert.deepEqual(parseDelimited('a,b,c\n1,2,3\n'), [['a', 'b', 'c'], ['1', '2', '3']]);
});

test('no trailing newline still ends the last record', () => {
  assert.deepEqual(parseDelimited('a,b'), [['a', 'b']]);
  assert.deepEqual(parseDelimited(''), []);
});

test('quoted fields keep delimiters, newlines, and escaped quotes', () => {
  const rows = parseDelimited('name,note\n"a,b","say ""hi""\nthere"\n');
  assert.deepEqual(rows, [['name', 'note'], ['a,b', 'say "hi"\nthere']]);
});

test('a quote mid-field is literal; a leading quote opens quoting', () => {
  assert.deepEqual(parseDelimited('a"b,c\n'), [['a"b', 'c']]);
  assert.deepEqual(parseDelimited(' "a",b\n'), [[' "a"', 'b']]);
});

test('CRLF and lone CR end records; CRLF inside quotes is content', () => {
  assert.deepEqual(parseDelimited('a,b\r\nc,d\r'), [['a', 'b'], ['c', 'd']]);
  const rows = parseDelimited('"x\r\ny",z\n');
  assert.equal(rows[0][0], 'x\r\ny');
});

test('an unterminated quote still yields its field', () => {
  assert.deepEqual(parseDelimited('"abc,def'), [['abc,def']]);
});

test('TSV splits on tabs and keeps commas inside fields', () => {
  assert.deepEqual(parseDelimited('a\tb\n1,5\t2', '\t'), [['a', 'b'], ['1,5', '2']]);
  assert.equal(delimiterFor('data.tsv'), '\t');
  assert.equal(delimiterFor('data.csv'), ',');
  assert.equal(delimiterFor('data.txt'), ',');
});

test('ragged rows keep their own widths', () => {
  assert.deepEqual(parseDelimited('a,b,c\n1,2\n3,4,5,6\n'), [['a', 'b', 'c'], ['1', '2'], ['3', '4', '5', '6']]);
});

test('columnIsNumeric skips blanks and the header row', () => {
  const rows = [['n', 'x'], ['1', 'a'], ['2.5', 'b'], ['', 'c'], ['-3', 'd']];
  assert.equal(columnIsNumeric(rows, 0), true);
  assert.equal(columnIsNumeric(rows, 1), false);
  assert.equal(columnIsNumeric([['n'], ['x']], 0), false);
});

test('compareCells orders numbers numerically, text by code point', () => {
  assert.ok(compareCells('10', '9') > 0);
  assert.ok(compareCells('a', 'B') > 0); // 'a' > 'B' in code points
  assert.equal(compareCells('x', 'x'), 0);
  assert.ok(compareCells('', 'a') < 0);
});
