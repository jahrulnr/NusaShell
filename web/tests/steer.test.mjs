// The composer offers a steer only when the live turn declares steerable.
// Deriving that offer from kind === 'send' fails these two renders.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { mockApi, sleep } from './env.mjs';
import { before, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Composer } = await import('../components/composer.js');
const { room } = await import('../lib/chat.js');
const { emit } = await import('../lib/store.js');

before(() => {
  mockApi({ 'GET /api/commands': { data: [] } });
});

function label(host) {
  return [...host.querySelectorAll('button')].map((b) => b.getAttribute('aria-label'));
}

async function mount(live) {
  const r = room('c_steer_' + (live?.kind || 'idle') + '_' + String(live?.steerable));
  r.id = r.key;
  r.draft = 'hello';
  r.live = live;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(20);
  return host;
}

test('a running send with no declaration offers the queue, not a steer', async () => {
  const host = await mount({ turnId: 't1', kind: 'send', terminal: false });
  try {
    const labels = label(host);
    assert.ok(labels.includes('Add to queue'), 'the primary action queues');
    assert.equal(labels.includes('Steer'), false, 'kind send does not offer a steer');
    assert.equal(labels.includes('More send options'), false);
    assert.ok((host.querySelector('textarea')?.getAttribute('placeholder') || '').includes('Queue'), 'queue words only on the non-steer path');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('false and an empty flag offer the queue as well', async () => {
  for (const steerable of [false, '']) {
    const host = await mount({ turnId: 't1', kind: 'send', terminal: false, steerable });
    try {
      const labels = label(host);
      assert.ok(labels.includes('Add to queue'), String(steerable));
      assert.equal(labels.includes('Steer'), false);
    } finally {
      render(null, host);
      host.remove();
    }
  }
});

test('only steerable true offers Steer, with steer words — not queue — on the primary path', async () => {
  const host = await mount({ turnId: 't1', kind: 'edit', terminal: false, steerable: true });
  try {
    const labels = label(host);
    assert.ok(labels.includes('Steer'), 'the declaration is what offers the steer');
    assert.equal(labels.includes('Add to queue'), false, 'queue is only Cmd/Ctrl+Enter, not the primary label');
    assert.equal(host.querySelector('textarea')?.getAttribute('placeholder'), 'Steer this turn…');
    assert.ok(labels.includes('More send options'), 'the menu keeps the queue path');
  } finally {
    render(null, host);
    host.remove();
  }
});

// The auto-grow used to reset the editor's height to 'auto' on every
// keystroke so it could read scrollHeight; that collapse let the browser
// clamp the transcript scroller and nothing repinned until the next delta.
// The height now comes from a hidden mirror textarea, so only the final
// height is ever written to the editor.
test('composer height is measured on a hidden mirror and written only on change', async () => {
  const prevHeight = globalThis.innerHeight;
  globalThis.innerHeight = 500; // the 40% cap is 200px
  const r = room('c_grow_measure');
  r.id = r.key;
  r.draft = 'one line';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(40);
  try {
    const editor = host.querySelector('textarea[aria-label="Message"]');
    const mirror = host.querySelector('textarea.composer-measure');
    assert.ok(editor && mirror, 'the editor and its measurement mirror both render');
    assert.notEqual(editor, mirror);
    const kids = [...editor.parentNode.childNodes];
    assert.ok(kids.indexOf(editor) < kids.indexOf(mirror), 'the mirror follows the editor');
    assert.equal(mirror.getAttribute('aria-hidden'), 'true');
    assert.ok(mirror.getAttribute('tabIndex') === '-1' || mirror.getAttribute('tabindex') === '-1', 'the mirror is out of the tab order');
    assert.ok(mirror.getAttribute('readOnly') != null || mirror.hasAttribute('readonly'), 'the mirror cannot be edited');

    // The mirror is the measuring surface: its scrollHeight drives the
    // editor's style.height, and the mirror itself is never styled.
    let content = 100;
    Object.defineProperty(mirror, 'scrollHeight', { get: () => content, configurable: true });
    const writes = [];
    let height;
    Object.defineProperty(editor.style, 'height', {
      configurable: true,
      get: () => height,
      set: (v) => { writes.push(v); height = v; },
    });
    // The shim keeps `value` as an attribute where a browser keeps the
    // property; setting it here is what typing does to the real element.
    const type = async (draft) => { editor.value = draft; r.draft = draft; emit(); await sleep(40); };

    await type('one line!');
    assert.deepEqual(writes, ['100px'], 'growing writes the measured height once');

    await type('one line?');
    assert.deepEqual(writes, ['100px'], 'a same-height draft writes nothing');

    content = 60;
    await type('short');
    assert.deepEqual(writes, ['100px', '60px'], 'shrinking writes the smaller height');

    content = 5000;
    await type('a much longer draft that wraps onto many lines');
    assert.deepEqual(writes, ['100px', '60px', '200px'], 'the viewport cap clamps the height');

    assert.equal(mirror.style.height, undefined, 'the mirror is never the styled element');
    assert.equal(mirror.value, r.draft, 'the mirror tracks the draft it measures');
    assert.equal(editor.value, r.draft);
  } finally {
    globalThis.innerHeight = prevHeight;
    render(null, host);
    host.remove();
  }
});
