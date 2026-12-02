import { test } from 'node:test';
import assert from 'node:assert/strict';
import './env.mjs';
import { installDOM } from './dom.mjs';
installDOM();
import { mentionIndex, mentionThread } from '../lib/mentions.js';
import { renderInto, renderUserInto } from '../lib/markdown.js';

const LIST = [
  { id: 'c_cat', label: 'cat', title: 'Build notes' },
  { id: 'c_dog', label: 'dog' },
  { id: 'c_none', label: '' },
];
const index = mentionIndex(LIST, null);

test('mentionIndex resolves a label to its thread and says nothing for a stranger', () => {
  assert.equal(index.href('cat'), '#/c/c_cat');
  assert.equal(index.href('dog'), '#/c/c_dog');
  assert.equal(index.href('nope'), '');
  // A thread with no label has no name to mention.
  assert.equal(index.href(''), '');
});

test('mentionIndex includes the room\'s own label, so a deep link names its neighbours', () => {
  const idx = mentionIndex([{ id: 'c_dog', label: 'dog' }], { id: 'c_fox', label: 'fox' });
  assert.equal(idx.href('fox'), '#/c/c_fox');
  assert.equal(idx.href('dog'), '#/c/c_dog');
});

test('the key is stable for the same list, and moves when a label changes', () => {
  assert.equal(mentionIndex(LIST, null).key, index.key);
  const renamed = [{ id: 'c_cat', label: 'tiger' }, LIST[1]];
  const next = mentionIndex(renamed, null);
  assert.notEqual(next.key, index.key);
  assert.equal(next.href('tiger'), '#/c/c_cat');
  assert.equal(next.href('cat'), '');
});

test('a known label links once; code, an existing link, a chip, and a stranger stay text', () => {
  const root = document.createElement('div');
  root.innerHTML = '<p>cek @cat, see <code>@cat</code> and <a href="https://x.y">@cat</a>, <span class="useref">@cat</span>, @nope, mail@cat.</p>';
  const before = root.textContent;
  mentionThread(root, index.href);
  assert.equal(root.textContent, before, 'the visible text is what it was');
  const links = root.querySelectorAll('a.mention');
  assert.equal(links.length, 1);
  assert.equal(links[0].getAttribute('href'), '#/c/c_cat');
  assert.equal(links[0].getAttribute('data-thread'), 'c_cat');
  assert.equal(links[0].getAttribute('title'), 'Open the thread @cat');
  assert.equal(links[0].textContent, '@cat');
  assert.equal(root.querySelector('code').textContent, '@cat');
  assert.equal(root.querySelector('code').querySelector('a'), null);
});

test('a thread\'s own mark is not linked a second time', () => {
  const root = document.createElement('div');
  root.innerHTML = '<p><a class="mention" data-thread="c_cat" href="#/c/c_cat">@cat</a></p>';
  mentionThread(root, index.href);
  assert.equal(root.querySelectorAll('a.mention').length, 1);
});

test('a mention needs a boundary before its @, and the run ends at its last letter or digit', () => {
  const root = document.createElement('div');
  root.innerHTML = '<p>(@cat) [@dog] "@cat" ./x/@cat a@cat @Cat @cat-x and @cat- done</p>';
  const before = root.textContent;
  mentionThread(root, index.href);
  assert.equal(root.textContent, before);
  // (@cat) [@dog] "@cat" link. ./x/@cat, a@cat, @Cat, and @cat-x (no such label) do not.
  // The trailing hyphen of "@cat-" is not part of the label, so it links and keeps its dash.
  assert.deepEqual(root.querySelectorAll('a.mention').map((a) => a.textContent), ['@cat', '@dog', '@cat', '@cat']);
  assert.match(root.textContent, /@cat- done/);
});

test('renderInto links a mention in prose once, and leaves its code span literal', () => {
  const root = document.createElement('div');
  renderInto(root, 'cek @cat and `@cat`', { conversationId: 'c_dog', mention: index });
  const links = root.querySelectorAll('a.mention');
  assert.equal(links.length, 1);
  assert.equal(links[0].getAttribute('data-thread'), 'c_cat');
  assert.equal(root.querySelector('code').textContent, '@cat');
});

test('a changed mention key builds the block again; the same key keeps it', () => {
  const root = document.createElement('div');
  const text = 'cek @cat';
  renderInto(root, text, { conversationId: 'c_dog', mention: index });
  const block = root.children[0];
  renderInto(root, text, { conversationId: 'c_dog', mention: index });
  assert.equal(root.children[0], block, 'the same key keeps the block');
  const moved = mentionIndex([{ id: 'c_cat2', label: 'cat' }], null);
  renderInto(root, text, { conversationId: 'c_dog', mention: moved });
  assert.notEqual(root.children[0], block, 'a changed key builds the block again');
  assert.equal(root.querySelector('a.mention').getAttribute('data-thread'), 'c_cat2');
});

test('the owner\'s bubble links a typed mention, and keeps a selected thread as its own chip', () => {
  const text = 'cek @cat and @dog';
  const refs = [{ kind: 'conversation', id: 'c_cat', label: '@cat', start: 4, end: 8 }];
  const root = document.createElement('div');
  renderUserInto(root, text, refs, { conversationId: 'c_fox', mention: index });
  // The chip for the selection, and a link for the typed @dog: two mentions, one chip.
  const links = root.querySelectorAll('a.mention');
  assert.deepEqual(links.map((a) => a.getAttribute('data-thread')), ['c_cat', 'c_dog']);
  assert.equal(root.querySelector('a.useref.mention').textContent, '@cat');
  // The block's trailing newline is markup's, not the owner's: the words are what shows.
  assert.equal(root.textContent.trim(), text);
});
