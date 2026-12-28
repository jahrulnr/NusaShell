// Message actions (#430): a user message's wrapper carries
// msg-with-actions and its action row msg-actions; the buttons are in the
// DOM without hover, each labelled, and Copy writes the message text to
// the clipboard. The stylesheet keeps the row over the bubble on
// hover-capable pointers and reachable by keyboard focus.
import { sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { readFileSync } from 'node:fs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

let clipWrites = [];
beforeEach(() => {
  state.rooms = {};
  state.deleting = [];
  clipWrites = [];
  // Node's built-in navigator is getter-only on globalThis; the clipboard
  // is a property on the object itself.
  const nav = globalThis.navigator || (globalThis.navigator = {});
  nav.clipboard = { writeText: async (text) => { clipWrites.push(text); } };
});

const mountUser = async (content = 'hello there') => {
  const r = chat.room('c_actions');
  Object.assign(r, {
    messages: [{ id: 'u1', role: 'user', content, editable: true }],
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  await until(() => host.querySelector('.msg-with-actions'), 'the user message did not render');
  return host;
};

test('a user message carries its labelled action row in the DOM, and Copy works', async () => {
  const host = await mountUser();
  try {
    const wrap = host.querySelector('.msg-with-actions');
    assert.ok(wrap, 'the user message lost its msg-with-actions wrapper');
    const row = wrap.querySelector('.msg-actions');
    assert.ok(row, 'the msg-actions row is missing');
    const buttons = [...row.querySelectorAll('button')];
    assert.ok(buttons.length >= 1, 'no action buttons rendered');
    for (const b of buttons) {
      assert.ok((b.getAttribute('aria-label') || '').length > 0, 'an action button has no aria-label');
    }
    const labels = buttons.map((b) => b.getAttribute('aria-label'));
    assert.ok(labels.includes('Copy message'), `the Copy action is missing: ${labels}`);
    assert.ok(labels.includes('Edit and regenerate'), `the Edit action is missing: ${labels}`);

    buttons.find((b) => b.getAttribute('aria-label') === 'Copy message').click();
    await until(() => clipWrites.length === 1, 'the copy never reached the clipboard');
    assert.equal(clipWrites[0], 'hello there');
  } finally { unmount(host); }
});

test('the stylesheet overlays the row on hover pointers and keeps a keyboard path', () => {
  const css = readFileSync(new URL('../styles/app.css', import.meta.url), 'utf8');
  const hover = css.indexOf('@media (hover: hover)');
  assert.ok(hover >= 0, 'the hover media block is gone');
  const block = css.slice(hover, css.indexOf('@media', hover + 10) === -1 ? undefined : css.indexOf('@media', hover + 10));
  assert.match(block, /\.msg-actions\s*\{[^}]*opacity:\s*0/, 'the hidden state left the hover block');
  assert.match(block, /\.msg-actions:focus-within\s*\{[^}]*opacity:\s*1/, 'keyboard focus no longer reveals the actions');
  assert.match(block, /\.msg-with-actions:hover > \.msg-actions/, 'the hover reveal rule is gone');
});
