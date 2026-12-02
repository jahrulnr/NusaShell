import { test } from 'node:test';
import assert from 'node:assert/strict';
import './env.mjs';
import { Marked } from '/vendor/marked/marked.esm.js';
import { lexUser, markedUser, userMarked, withRefSentinels, applyRefHighlights, stripRefSentinels, literalTags } from '../lib/usermark.js';
import { referencesFromStored } from '../lib/references.js';
import { installDOM } from './dom.mjs';

installDOM();

// markedUser is the owner-typed profile: GFM with single-newline breaks,
// no footnote extraction, no diagram mounting. parse() yields the
// pre-sanitize HTML string — enough to assert the profile's shape in
// Node, where the sanitize/DOM tail needs a real document.
const parse = (src) => markedUser.parse(src);

const ref = (kind, id, label, start, end) => ({ kind, id, label, start, end });
const enc = new TextEncoder();
const byteRefs = (text, spans) => spans.map(([kind, id, label]) => {
  const start = enc.encode(text.slice(0, text.indexOf(label))).length;
  return { kind, id, label, start, end: start + enc.encode(label).length };
});

test('bold, italic, code, and a link render', () => {
  const html = parse('**bold** and _it_ and `c` and [x](https://a.b)');
  assert.match(html, /<strong>bold<\/strong>/);
  assert.match(html, /<em>it<\/em>/);
  assert.match(html, /<code>c<\/code>/);
  assert.match(html, /<a href="https:\/\/a\.b">x<\/a>/);
});

test('a single newline becomes a line break (breaks: true)', () => {
  assert.match(parse('first\nsecond'), /first<br ?\/?>\s*second|first\s*<br[^>]*>second/);
});

test('a typed footnote definition stays literal text', () => {
  const html = parse('see [^a]\n\n[^a]: the note');
  assert.match(html, /\[\^a\]/);
  assert.doesNotMatch(html, /md-fnref|md-footnotes|<sup/);
});

test('a mermaid fence stays a code block — never a mounted diagram', () => {
  const html = parse('```mermaid\ngraph TD;\nA-->B;\n```');
  assert.match(html, /class="codeblock"/);
  assert.match(html, /data-lang="mermaid"/);
  assert.doesNotMatch(html, /data-diagram/);
});

// The relayed message behind B-092: prose, a fenced block with a blank line
// and long lines inside it, then prose. The owner saw it render as bare mono
// text with its header and background gone.
const FENCED = 'ada di sini:\n\n```\nB-088 — kontrol ikut tergulir. Di pickers.js:153, flex-1 min-h-0 overflow-y-auto membungkus semua isi setelah pencarian.\n\nB-089 — mengiklankan yang server tidak sediakan.\n```\n\nini tadi dari pa';

test('a fenced block in a typed message is a code block between two paragraphs', () => {
  // A whole-message fallback would lex to one paragraph; the fence must not reach it.
  const types = markedUser.lexer(FENCED).filter((t) => t.type !== 'space').map((t) => t.type);
  assert.deepEqual(types, ['paragraph', 'code', 'paragraph']);
});

test('the code block carries the render pass nonce on each piece of its chrome', () => {
  // stripForeignChrome keeps only what carries the pass nonce; without these
  // marks the block's class, copy button, and language are stripped.
  const html = userMarked('ns1x').parse(FENCED);
  assert.match(html, /<div class="codeblock" data-ns="ns1x"><header>/);
  assert.match(html, /<button type="button" class="copybtn" data-copy data-ns="ns1x">Copy<\/button>/);
  assert.match(html, /<code data-lang="" data-ns="ns1x">/);
});

test('a local picture in a typed message carries the pass nonce', () => {
  assert.match(userMarked('ns1x').parse('![](~/Pictures/cat.jpg)'), /class="md-media"[^>]*data-ns="ns1x"/);
});

test('the lexer profile writes no pass mark', () => {
  assert.doesNotMatch(parse(FENCED), /data-ns/);
});

test('a lexer that throws makes the message one plain paragraph, and the console names it', (t) => {
  const warnings = [];
  t.mock.method(console, 'warn', (...args) => warnings.push(args));
  const out = lexUser(FENCED, { lexer() { throw new Error('forced'); } });
  assert.equal(out.fallback, true);
  assert.deepEqual(out.tokens.map((x) => x.type), ['paragraph']);
  assert.equal(out.tokens[0].raw, FENCED);
  assert.equal(warnings.length, 1);
  assert.match(String(warnings[0][0]), /fell back to plain text/);
});

test('a lexer that works is not marked as a fallback', (t) => {
  const warnings = [];
  t.mock.method(console, 'warn', (...args) => warnings.push(args));
  const out = lexUser(FENCED);
  assert.equal(out.fallback, false);
  assert.deepEqual(out.tokens.filter((x) => x.type !== 'space').map((x) => x.type), ['paragraph', 'code', 'paragraph']);
  assert.equal(warnings.length, 0);
});

test('raw HTML an owner types is shown, never parsed', () => {
  // Typed text is the source of truth: a pasted element is text on screen,
  // escaped before the sanitizer ever sees it.
  const html = parse('<script>alert(1)</script>');
  assert.doesNotMatch(html, /<script>/);
  assert.match(html, /&lt;script&gt;alert\(1\)&lt;\/script&gt;/);
});

test('sentinels wrap each label in a copy of the source', () => {
  const src = 'hi @one and ./f.go bye';
  const refs = [ref('conversation', 'c1', '@one', 3, 7), ref('file', 'f1', './f.go', 12, 18)];
  const out = withRefSentinels(src, refs);
  assert.equal(out, 'hi \uE0000\uE001@one\uE0000\uE002 and \uE0001\uE001./f.go\uE0001\uE002 bye');
  assert.equal(src, 'hi @one and ./f.go bye', 'source is a copy, never the raw text');
});

test('sentinels survive the parse beside and inside markdown', () => {
  const out = parse(withRefSentinels('**b** @x `code @y`', [ref('conversation', 'c', '@x', 6, 8), ref('conversation', 'd', '@y', 15, 17)]));
  assert.match(out, /\uE0000\uE001@x\uE0000\uE002/);
  assert.match(out, /<code>code \uE0001\uE001@y\uE0001\uE002<\/code>/);
});

test('an emoji label lines up with its stored byte offsets', () => {
  const text = 'ask about @🧠proj now';
  const shown = referencesFromStored(text, byteRefs(text, [['project', 'p1', '@🧠proj']]));
  assert.equal(shown.length, 1);
  assert.equal(withRefSentinels(text, shown), 'ask about \uE0000\uE001@🧠proj\uE0000\uE002 now');
});

// Typed text is never markup: an angle-bracket word stays on screen as typed
// instead of becoming an element the sanitizer drops (B: "~/.memory/<projek>/"
// rendered as "~/.memory//").
test('a typed tag stays literal text in an owner message', () => {
  const inline = parse('cek board di ~/.memory/<projek>/ deh');
  assert.match(inline, /~\/\.memory\/&lt;projek&gt;\/ deh/);
  assert.doesNotMatch(inline, /<projek>/);
  // A tag on its own line is a paragraph of text, not an HTML block: the
  // lines around it keep their breaks and the words inside stay markdown.
  const block = parse('<lead_handoff>\nship **it**\n</lead_handoff>');
  assert.match(block, /&lt;lead_handoff&gt;<br[^>]*>\s*ship <strong>it<\/strong><br[^>]*>\s*&lt;\/lead_handoff&gt;/);
  // Even an element the sanitizer would allow is typed text here.
  assert.match(parse('press <kbd>Esc</kbd>'), /&lt;kbd&gt;Esc&lt;\/kbd&gt;/);
  // An autolink is still a link: it is not a tag.
  assert.match(parse('<https://a.b>'), /<a href="https:\/\/a\.b">/);
});

// The assistant profile keeps the elements the sanitizer allows as markup and
// shows any other tag as written.
test('literalTags keeps allowed elements and shows the rest as text', () => {
  const md = new Marked({ gfm: true });
  md.use({ tokenizer: literalTags((name) => name === 'kbd' || name === 'details' || name === 'summary') });
  assert.match(md.parse('press <kbd>Esc</kbd>'), /<kbd>Esc<\/kbd>/);
  assert.match(md.parse('edit ~/.memory/<project>/board.md'), /&lt;project&gt;\/board\.md/);
  assert.match(md.parse('<details>\n<summary>more</summary>\n\nbody\n</details>'), /<details>/);
  assert.match(md.parse('<lead_handoff>\nbrief\n</lead_handoff>'), /<p>&lt;lead_handoff&gt;\nbrief\n&lt;\/lead_handoff&gt;<\/p>/);
});

test('overlapping and out-of-range refs produce no sentinel', () => {
  const src = 'ab @x cd';
  const out = withRefSentinels(src, [
    ref('conversation', 'a', '@x', 3, 5),
    ref('file', 'b', 'x c', 4, 7),   // overlaps the first — skipped
    ref('file', 'c', 'zz', 90, 92),  // out of range — skipped
  ]);
  assert.equal(out, 'ab \uE0000\uE001@x\uE0000\uE002 cd');
});

test('sentinels inside a link target percent-encode into the href', () => {
  // The label in a URL stays the typed text; the highlight pass strips
  // both the literal and the percent-encoded mark shapes from the
  // attribute so the href keeps what the user wrote.
  const out = parse(withRefSentinels('[see](@t)', [ref('conversation', 'c', '@t', 6, 8)]));
  assert.match(out, /%EE%80%800%EE%80%81@t%EE%80%800%EE%80%82/);
});

test('applyRefHighlights needs a document — exported for the DOM pass', () => {
  assert.equal(typeof applyRefHighlights, 'function');
  assert.doesNotThrow(() => applyRefHighlights({ querySelectorAll: () => [] }, []));
});

test('a thread reference is a link to its thread; a file reference stays a span', () => {
  const text = 'hi @cat and ./f.go';
  const refs = [ref('conversation', 'c_cat', '@cat', 3, 7), ref('file', '/w/f.go', './f.go', 12, 18)];
  const root = document.createElement('div');
  root.innerHTML = '<p>' + withRefSentinels(text, refs) + '</p>';
  applyRefHighlights(root, refs);
  // The ref carries the id, so the link resolves even when the list lost the label.
  const link = root.querySelector('a.useref.mention');
  assert.equal(link.getAttribute('href'), '#/c/c_cat');
  assert.equal(link.getAttribute('data-thread'), 'c_cat');
  assert.equal(link.textContent, '@cat');
  const span = root.querySelector('span.useref');
  assert.equal(span.textContent, './f.go');
  assert.equal(span.getAttribute('data-thread'), null);
  assert.equal(root.textContent, text, 'the typed text is what shows, sentinels stripped');
});

test('stripRefSentinels leaves the label as typed', () => {
  const marked = withRefSentinels('sip, si @cat udah selesai', [{ start: 8, end: 12, kind: 'conversation', id: 'c_1' }]);
  assert.notEqual(marked, 'sip, si @cat udah selesai');
  assert.equal(stripRefSentinels(marked), 'sip, si @cat udah selesai');
  assert.equal(stripRefSentinels('https://x.test/%EE%80%800%EE%80%81a%EE%80%800%EE%80%82'), 'https://x.test/a');
});
