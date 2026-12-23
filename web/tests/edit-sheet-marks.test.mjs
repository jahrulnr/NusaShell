// The edit sheet's marks row: it says the marks stay with the message, and
// shows nothing for a message without any.
import './env.mjs';
import { doc, Ev, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class NoopObserver { observe() {} unobserve() {} disconnect() {} }
globalThis.IntersectionObserver = NoopObserver;
globalThis.ResizeObserver = NoopObserver;
globalThis.CSS = { highlights: undefined };

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const tick = () => new Promise((res) => setTimeout(res, 10));
const NOTE = 'Marks stay with this message.';

beforeEach(() => { state.rooms = {}; state.deleting = []; });

// editSheetText opens the edit sheet of a user message and returns its text.
async function editSheetText(annotations) {
  const r = chat.room('c_marks');
  Object.assign(r, {
    messages: [{ id: 'u0', role: 'user', content: 'look here', annotations }],
    info: { runtime: 'harness' }, infoStatus: 'ready', queue: [], hist: { items: [], more: false },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`, host);
  try {
    await tick();
    [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Edit and regenerate').dispatchEvent(new Ev('click', { bubbles: true }));
    await tick();
    const area = host.querySelector('textarea');
    assert.ok(area, 'the edit sheet did not open');
    return area.parentNode.textContent;
  } finally {
    render(null, host);
    host.remove();
  }
}

test('editing a message with marks says they stay', async () => {
  const text = await editSheetText([{ marker: 1, comment: 'this button', descriptor: { kind: 'element', selector: '#go' } }]);
  assert.ok(text.includes(NOTE), text);
});

test('editing a message without marks shows no marks row', async () => {
  for (const none of [undefined, []]) {
    const text = await editSheetText(none);
    assert.equal(text.includes(NOTE), false, text);
    assert.equal(text.includes('0'), false, 'an empty mark list drew its length');
  }
});
