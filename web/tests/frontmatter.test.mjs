// A Markdown document's YAML header (a SKILL.md, a note's frontmatter) is not
// prose: it is read off the source and drawn as a table, and only the body
// after it goes through the Markdown profile. Anything that is not a YAML
// mapping — an unclosed fence, prose between two thematic breaks — stays one
// Markdown document, rendered the way it always was.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import './env.mjs';
import { installDOM } from './dom.mjs';
installDOM();
import { splitFrontmatter } from '../lib/frontmatter.js';
import { renderInto } from '../lib/markdown.js';

const SKILL = `---
name: article-writing
description: Use this skill whenever writing long-form content.
metadata:
  short-description: Long-form writing
---

# Humanized Article Writing

Body text.
`;

const render = (source) => {
  const root = document.createElement('div');
  renderInto(root, source);
  return root;
};

// ---------- the reader ----------

test('a YAML header answers its rows and leaves the body alone', () => {
  const fm = splitFrontmatter(SKILL);
  assert.deepEqual(fm.rows, [
    { key: 'name', value: 'article-writing' },
    { key: 'description', value: 'Use this skill whenever writing long-form content.' },
    { key: 'metadata.short-description', value: 'Long-form writing' },
  ]);
  assert.ok(fm.body.startsWith('\n# Humanized Article Writing'), 'the body is everything after the closing fence');
  assert.ok(fm.raw.startsWith('---\nname: article-writing'));
  assert.ok(fm.raw.endsWith('\n---'));
});

test('the header shapes: block scalars, lists, quotes, folded continuation', () => {
  const fm = splitFrontmatter([
    '---',
    'notes: |',
    '  line one',
    '  line two',
    '',
    '  after a blank',
    'folded: >-',
    '  a long sentence',
    '  wrapped by hand',
    'tags:',
    '  - alpha',
    '  - beta',
    'license: "MIT"',
    "owner: 'it''s me'",
    'plain: first line',
    '  and its continuation',
    'empty:',
    '# a comment line',
    '---',
    'body',
  ].join('\n'));
  const byKey = Object.fromEntries(fm.rows.map((r) => [r.key, r.value]));
  assert.equal(byKey.notes, 'line one\nline two\n\nafter a blank');
  assert.equal(byKey.folded, 'a long sentence wrapped by hand');
  assert.equal(byKey.tags, 'alpha, beta');
  assert.equal(byKey.license, 'MIT');
  assert.equal(byKey.owner, "it's me");
  assert.equal(byKey.plain, 'first line and its continuation');
  assert.equal(byKey.empty, '');
  assert.equal(byKey['# a comment line'], undefined, 'a comment is not a row');
});

test('a header that is not a YAML mapping is no header at all', () => {
  assert.equal(splitFrontmatter('---\nSome paragraph here.\n---\n\nBody'), null, 'prose between the fences');
  assert.equal(splitFrontmatter('---\nname: x\n\nno closing fence\n'), null, 'an unclosed fence');
  assert.equal(splitFrontmatter('---\n- a\n- b\n---\nbody'), null, 'a list is not a mapping');
  assert.equal(splitFrontmatter('---\n# Title\n\nText\n---\n\nmore'), null, 'two thematic breaks around Markdown');
  assert.equal(splitFrontmatter('---\n---\nbody'), null, 'an empty header');
  assert.equal(splitFrontmatter('\n---\nname: x\n---\n'), null, 'a fence that does not open the document');
  assert.equal(splitFrontmatter('# Just Markdown\n'), null);
});

test('what YAML refuses, the reader refuses — no table for a broken header', () => {
  const broken = {
    'a tab indent': '---\nname: x\nmetadata:\n\tshort: y\n---\nbody',
    'an unclosed quote': '---\ndescription: "never closed\n---\nbody',
    'a colon inside a plain value': '---\ndescription: see: this\n---\nbody',
    'an unbalanced flow list': '---\ntags: [alpha, beta\n---\nbody',
    'a bare scalar line': '---\nname: x\njust some words\n---\nbody',
  };
  for (const [what, source] of Object.entries(broken)) {
    assert.equal(splitFrontmatter(source), null, what);
    const root = render(source);
    assert.equal(root.querySelector('.md-frontmatter'), null, `${what}: no table`);
    assert.ok(String(root.textContent).includes('body'), `${what}: the document still renders`);
  }
});

test('a well-formed header with a comment, a flow list, and a nested map still reads', () => {
  const fm = splitFrontmatter([
    '---',
    'name: x            # the skill name',
    'tags: [alpha, beta]   # the tags',
    'metadata:',
    '  owner: me',
    '---',
    'body',
  ].join('\n'));
  assert.deepEqual(fm?.rows, [
    { key: 'name', value: 'x' },
    { key: 'tags', value: '[alpha, beta]' },
    { key: 'metadata.owner', value: 'me' },
  ]);
});

// ---------- what the owner sees ----------

test('SKILL.md shows its header as a table and its body as Markdown', () => {
  const root = render(SKILL);
  const table = root.querySelector('.md-table table.md-frontmatter');
  assert.ok(table, 'the header is a table inside the scrolling table box');
  const cells = table.querySelectorAll('tr').map((tr) => [tr.querySelector('th').textContent, tr.querySelector('td').textContent]);
  assert.deepEqual(cells, [
    ['name', 'article-writing'],
    ['description', 'Use this skill whenever writing long-form content.'],
    ['metadata.short-description', 'Long-form writing'],
  ]);
  assert.ok(root.querySelector('h1'), 'the heading after the header renders');
  assert.ok(String(root.textContent).includes('Body text.'));
  assert.equal(root.querySelector('h2'), null, 'the header lines no longer become a setext heading');
  assert.equal(root.querySelector('hr'), null, 'nor a horizontal rule');
});

test('a document that opens with a thematic break renders as Markdown, unchanged', () => {
  const root = render('---\n\nA plain paragraph.\n\n---\n\n## Later heading\n');
  assert.equal(root.querySelector('.md-frontmatter'), null, 'no header table');
  assert.ok(root.querySelector('h2'), 'the Markdown renders as it did');
  assert.ok(root.querySelector('hr'), 'the breaks are still rules');
});

test('a header value is text, never Markdown or markup', () => {
  const root = render('---\nname: <script>window.__pwned=1</script>\nnote: "**not bold** `<code>`"\n---\n\nbody\n');
  const table = root.querySelector('.md-frontmatter');
  assert.ok(table);
  assert.equal(table.querySelector('script'), null);
  assert.equal(table.querySelector('strong'), null, 'a value is not Markdown');
  assert.equal(table.querySelector('code'), null);
  assert.equal(table.querySelectorAll('td')[0].textContent, '<script>window.__pwned=1</script>');
  assert.equal(table.querySelectorAll('td')[1].textContent, '**not bold** `<code>`');
});

test('a message\u2019s own .md-frontmatter table is not the renderer\u2019s', () => {
  const root = render('<table class="md-frontmatter"><tbody><tr><td>forged</td></tr></tbody></table>\n');
  const table = root.querySelector('table');
  assert.ok(table, 'the element survives as a plain table');
  assert.equal(table.getAttribute('class'), null, 'the renderer\u2019s class is stripped from foreign markup');
  assert.equal(root.querySelector('.md-frontmatter'), null);
});

test('the header keeps its node while the body changes, and re-renders when the header does', () => {
  const root = document.createElement('div');
  renderInto(root, SKILL);
  const first = root.querySelector('.md-frontmatter');

  renderInto(root, SKILL.replace('Body text.', 'Body text, edited.'));
  assert.equal(root.querySelector('.md-frontmatter'), first, 'an unchanged header is not rebuilt');

  renderInto(root, SKILL.replace('article-writing', 'article-writing-2'));
  const next = root.querySelector('.md-frontmatter');
  assert.notEqual(next, first, 'a changed header is rebuilt');
  assert.equal(next.querySelector('td').textContent, 'article-writing-2');
  assert.equal(root.querySelectorAll('.md-frontmatter').length, 1, 'one header table, never two');
});

test('a header that stops being a header falls back to Markdown in the same pass', () => {
  const root = document.createElement('div');
  renderInto(root, SKILL);
  assert.ok(root.querySelector('.md-frontmatter'));
  renderInto(root, SKILL.replace('name: article-writing', 'this line is prose'));
  assert.equal(root.querySelector('.md-frontmatter'), null, 'the table is gone');
  assert.ok(root.querySelector('h1'), 'the body still renders');
  assert.ok(String(root.textContent).includes('this line is prose'), 'and the prose is on screen');
});
