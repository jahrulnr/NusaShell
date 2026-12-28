// The message field is one DOM node for as long as its room is on screen.
// The drop overlay comes and goes beside it; when the overlay took over the
// field's node, the textarea was rebuilt with no height, and a cancelled drag
// left the draft invisible.
import { mockApi, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { dragMime } = await import('../lib/dnd.js');
const { Composer } = await import('../components/composer.js');

before(() => {
  mockApi();
  chat.start();
  sockets[0].open();
});

beforeEach(() => {
  state.rooms = {};
  chat.navigate('#/');
  mockApi();
});

const settle = () => new Promise((r) => setTimeout(r, 20));
const field = (host) => host.querySelector('textarea[aria-label="Message"]');

const withComposer = async (check) => {
  const room = chat.freshRoom();
  room.draft = 'a draft worth keeping';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Composer} room=${room} />`, host);
    await check(host);
  } finally {
    render(null, host);
    host.remove();
  }
};

// drag calls the box's own handler. The shim has no ondragover property, so
// Preact registers these handlers under their JSX names.
const drag = (host, type, extra = {}) => {
  let box = field(host);
  const e = { type, bubbles: true, preventDefault() {}, dataTransfer: { types: [dragMime('conversation')], files: [], getData: () => '' }, ...extra };
  while (box && !(box.getAttribute?.('class') || '').includes('rounded-2xl')) box = box.parentNode;
  box.dispatchEvent(e);
};

test('a drag that comes and goes keeps the message field', () => withComposer(async (host) => {
  const ta = field(host);
  drag(host, 'DragOver');
  await settle();
  assert.match(host.textContent, /Drop to mention/, 'the overlay is up');
  assert.equal(field(host), ta, 'the overlay took over the field');
  drag(host, 'DragLeave', { relatedTarget: null });
  await settle();
  assert.doesNotMatch(host.textContent, /Drop to mention/);
  assert.equal(field(host), ta);
}));
