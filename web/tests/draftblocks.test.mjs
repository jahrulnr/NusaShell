// draftblocks: the composer's drawn code boxes and quotes. draftBlocks
// answers the segments the layer draws (null when the draft holds neither),
// draftEdit the keystroke edits at a block's edge (null for the browser's
// own edit). Every case from the handoff is here, marked with | for the
// caret and \n written out.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { draftBlocks, draftEdit, DRAFT_BLOCK_LIMIT } from '../lib/draftblocks.js';

// marked pulls the caret out of the source; expected does the same.
const unmark = (s) => {
  const i = s.indexOf('|');
  assert.notEqual(i, -1, `no caret marker in ${JSON.stringify(s)}`);
  return [s.slice(0, i) + s.slice(i + 1), i];
};
const edit = (marked, inputType, data = null) => {
  const [text, pos] = unmark(marked);
  return draftEdit(text, pos, pos, inputType, data);
};
const expect = (result, marked) => {
  if (marked === null) { assert.equal(result, null); return; }
  const [text, pos] = unmark(marked);
  assert.ok(result, 'expected an edit, got null');
  assert.equal(result.text, text);
  assert.equal(result.start, pos);
  assert.equal(result.end, pos);
};
const BACK = 'deleteContentBackward';
const FWD = 'deleteContentForward';
const BRK = 'insertLineBreak';
const TXT = 'insertText';

// ---- insertText with a backtick: the closing fence is written for them --

test('three ticks on a fresh line become a closed box, caret in the body', () => {
  expect(edit('``|', TXT, '`'), '```\n|\n```\n');
  expect(edit('hi\n``|\nbye', TXT, '`'), 'hi\n```\n|\n```\nbye');
  expect(edit('  ``|', TXT, '`'), '  ```\n|\n  ```\n');
});

test('a fence that is not alone on its line stays native', () => {
  expect(edit('a ``|', TXT, '`'), null);
  expect(edit('``|x', TXT, '`'), null);
  expect(edit('> ``|', TXT, '`'), null);
});

test('the auto-close only stands for a real top-level box', () => {
  // Inside a list the same keystroke is the browser's own edit.
  expect(edit('- a\n  ``|', TXT, '`'), null);
  expect(edit('- a\n  ```\n  code\n  ``|', TXT, '`'), null);
  // A top-level line still closes.
  expect(edit('hi\n``|\nbye', TXT, '`'), 'hi\n```\n|\n```\nbye');
});

test('a closing fence typed inside a closed box over blank lines is dropped', () => {
  expect(edit('```\ncode\n``|\n```\n', TXT, '`'), '```\ncode\n```\n|');
  expect(edit('```\n``|\n```\n', TXT, '`'), '```\n\n```\n|');
});

test('a closing fence typed over a non-blank body line, or on an unclosed box, is native', () => {
  expect(edit('```\n``|\nmore\n```\n', TXT, '`'), null);
  expect(edit('```js\ncode\n``|', TXT, '`'), null);
});

// ---- line breaks --------------------------------------------------------

test('Enter on an opening line above an empty body enters the body', () => {
  expect(edit('```js|\n\n```\n', BRK), '```js\n|\n```\n');
});

test('Enter on a lone language name moves it up to the opening line', () => {
  expect(edit('```\njs|\n```\n', BRK), '```js\n|\n```\n');
  expect(edit('```\nfoo bar|\n```', BRK), null);
  expect(edit('```\nbanana|\n```', BRK), null);
  expect(edit('```\njs|\nx\n```', BRK), null);
  expect(edit('```py\njs|\n```', BRK), null);
});

test('Enter on an opening line with a non-empty body is native', () => {
  expect(edit('```|\ncode\n```', BRK), null);
});

test('Enter on a quote line continues the quote', () => {
  expect(edit('> a|', BRK), '> a\n> |');
  expect(edit('>a|', BRK), '>a\n> |');
  expect(edit('  > a|', BRK), '  > a\n  > |');
});

test('Enter mid-quote-line splits and continues', () => {
  expect(edit('> a|b', BRK), '> a\n> |b');
});

test('Enter on an empty quote line ends it', () => {
  expect(edit('> a\n> |', BRK), '> a\n\n|');
});

test('Enter on a lone empty quote line just drops the mark', () => {
  expect(edit('> |', BRK), '|');
  expect(edit('hi\n> |', BRK), 'hi\n|');
});

test('Enter outside a quote mark or inside code stays native', () => {
  expect(edit('|> a', BRK), null);
  expect(edit('> a\nlazy|', BRK), null);
  expect(edit('```\n> x|\n```', BRK), null);
});

test('Enter anywhere on a closing fence line goes below the box', () => {
  expect(edit('```\nx\n```|', BRK), '```\nx\n```\n|');
  expect(edit('```\nx\n```|\n', BRK), '```\nx\n```\n|');
  expect(edit('```\nx\n```|\nbye', BRK), '```\nx\n```\n|\nbye');
});

// ---- insertText of ordinary data ----------------------------------------

test('text on a closing fence line lands below the box', () => {
  expect(edit('```\nx\n```|', TXT, 'a'), '```\nx\n```\na|');
  expect(edit('```\nx\n```|\n', TXT, 'a'), '```\nx\n```\na|');
  expect(edit('```\nx\n```|\nbye', TXT, 'a'), '```\nx\n```\na|\nbye');
  expect(edit('```\nx\n|```', TXT, 'a'), '```\nx\n```\na|');
});

test('text before the end of the opening ticks lands right after them', () => {
  expect(edit('|```\nx\n```', TXT, 'j'), '```j|\nx\n```');
});

test('ordinary text elsewhere is native', () => {
  expect(edit('```|\n\n```\n', TXT, 'j'), null);
  expect(edit('hello|', TXT, 'a'), null);
});

// ---- backward deletes ----------------------------------------------------

test('Backspace in the opening fence unwraps the box', () => {
  expect(edit('```|\n\n```\n', BACK), '|');
  expect(edit('hi\n```|\n\n```\nbye', BACK), 'hi\n|\nbye');
  expect(edit('```|\nx\n```\n', BACK), '|x\n');
  expect(edit('```|js\nx\n```', BACK), '|x');
  expect(edit('```|\ncode', BACK), '|code');
});

test('Backspace after the info string is native', () => {
  expect(edit('```js|\nx\n```', BACK), null);
});

test('Backspace at the body start unwraps or steps back to the opening line', () => {
  expect(edit('```\n|x\n```', BACK), '|x');
  expect(edit('```js\n|x\n```', BACK), '```js|\nx\n```');
});

test('Backspace on a closing fence line moves the caret to the body end', () => {
  expect(edit('```\nx\n```|', BACK), '```\nx|\n```');
  expect(edit('```\nx\n|```', BACK), '```\nx|\n```');
});

test('Backspace at the line after a closing fence', () => {
  expect(edit('```\nx\n```\n|bye', BACK), '```\nx|\n```\nbye');
  expect(edit('```\nx\n```\n|', BACK), null);
});

test('Backspace at column 0 of an opening fence', () => {
  expect(edit('hi\n|```\nx\n```', BACK), 'hi|\n```\nx\n```');
  expect(edit('|```\nx\n```', BACK), null);
  expect(edit('hi\n\n|```\nx\n```', BACK), null);
});

test('Backspace right after a quote mark takes the mark', () => {
  expect(edit('> |abc', BACK), '|abc');
  expect(edit('> |', BACK), '|');
  expect(edit('>|', BACK), '|');
});

// ---- forward deletes -----------------------------------------------------

test('forward delete at block edges does nothing', () => {
  const t = '```\ncode\n```';
  // end of the opening line (pos 3)
  expect(edit('```|\ncode\n```', FWD), '```|\ncode\n```');
  // before the end of the opening ticks (pos 1)
  expect(edit('`|``\ncode\n```', FWD), '`|``\ncode\n```');
  // end of the body (pos 8: "code" ends at 8)
  expect(edit('```\ncode|\n```', FWD), '```\ncode|\n```');
  // anywhere in the closing fence line except its end (pos 9, 10, 11)
  expect(edit('```\ncode\n|```', FWD), '```\ncode\n|```');
  expect(edit('```\ncode\n``|`', FWD), '```\ncode\n``|`');
  void t;
});

test('forward delete at the end of a line above an opening fence', () => {
  expect(edit('hi|\n```\nx\n```', FWD), 'hi|\n```\nx\n```');
  expect(edit('|\n```\nx\n```', FWD), null);
  // at the end of the closing fence line the browser edits
  expect(edit('```\nx\n```|', FWD), null);
});

// ---- other input types ----------------------------------------------------

test('other input types are native', () => {
  expect(edit('``|', 'insertFromPaste', '`'), null);
  expect(edit('``|', 'historyUndo', null), null);
  expect(edit('> a|', 'deleteByCut', null), null);
  expect(edit('```\nx|\n```', 'insertReplacementText', 'y'), null);
});

test('a draft past the limit draws nothing and edits nothing', () => {
  assert.equal(DRAFT_BLOCK_LIMIT, 50000);
  const huge = 'x'.repeat(DRAFT_BLOCK_LIMIT + 1);
  assert.equal(draftBlocks(huge), null);
  assert.equal(draftBlocks('```\n' + huge + '\n```'), null);
  const [text, pos] = unmark('```\n' + 'x'.repeat(DRAFT_BLOCK_LIMIT) + '|\n```');
  assert.equal(draftEdit(text, pos, pos, BRK, null), null);
});

// ---- draftBlocks ----------------------------------------------------------

test('draftBlocks returns null for plain drafts and non-box blocks', () => {
  assert.equal(draftBlocks('just text\nmore'), null);
  assert.equal(draftBlocks(''), null);
  assert.equal(draftBlocks('    indented code\n    more'), null);
  assert.equal(draftBlocks('- ```\n  code\n  ```'), null);
  assert.equal(draftBlocks('a ``` inline\nb ``` more'), null);
  // A ">" line inside a fence is code body, not a quote.
  assert.deepEqual(draftBlocks('```\n> not a quote\n```'), [
    { kind: 'code', open: { mark: '```', info: '' }, body: '> not a quote', close: '```' },
  ]);
});

test('draftBlocks draws a fenced block with its open info and close', () => {
  assert.deepEqual(draftBlocks('hi\n```js\ncode\n```\nbye'), [
    { kind: 'plain', text: 'hi' },
    { kind: 'code', open: { mark: '```', info: 'js' }, body: 'code', close: '```' },
    { kind: 'plain', text: 'bye' },
  ]);
});

test('draftBlocks draws tildes, an unclosed fence, and an empty body', () => {
  assert.deepEqual(draftBlocks('~~~\nx'), [
    { kind: 'code', open: { mark: '~~~', info: '' }, body: 'x', close: null },
  ]);
  assert.deepEqual(draftBlocks('```\n```\n'), [
    { kind: 'code', open: { mark: '```', info: '' }, body: null, close: '```' },
    { kind: 'plain', text: '' },
  ]);
  assert.deepEqual(draftBlocks('```js\n\n```\n'), [
    { kind: 'code', open: { mark: '```', info: 'js' }, body: '', close: '```' },
    { kind: 'plain', text: '' },
  ]);
});

test('draftBlocks draws a quote with marked and continued lines', () => {
  assert.deepEqual(draftBlocks('> a\nlazy\n> b\n'), [
    { kind: 'quote', lines: [{ mark: '> ', text: 'a' }, { mark: '', text: 'lazy' }, { mark: '> ', text: 'b' }] },
    { kind: 'plain', text: '' },
  ]);
});

test('draftBlocks round-trips a spread of drafts line for line', () => {
  const drafts = [
    '> just a quote',
    '```\ncode\n```',
    '```js\nconst x = 1;\n```\n\nafter',
    '~~~py\nprint(1)\n~~~',
    '```\nunclosed\nbody\n',
    '> a\n> b\n> c',
    'hi\n\n> quote\n\n```\nx\n```\n\nend\n',
    '  > indented quote\n  > two',
    '```\n\n```\n',
    'a\n> b\n```\nc\n```\nd',
    '````\nfour ticks\n````',
    '> quote with ``` inside\nplain ``` too\n```\nreal\n```',
  ];
  const flatten = (segs) => segs.flatMap((s) => {
    if (s.kind === 'plain') return s.text.split('\n');
    if (s.kind === 'code') {
      const openLine = s.open.mark + s.open.info;
      const bodyLines = s.body === null ? [] : s.body.split('\n');
      return [openLine, ...bodyLines, ...(s.close === null ? [] : [s.close])];
    }
    return s.lines.map((l) => l.mark + l.text);
  });
  for (const d of drafts) {
    const segs = draftBlocks(d);
    assert.ok(segs, `no blocks drawn for ${JSON.stringify(d)}`);
    assert.equal(flatten(segs).join('\n'), d, `round-trip failed for ${JSON.stringify(d)}`);
  }
});
