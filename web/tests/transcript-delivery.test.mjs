import './env.mjs';
// A reply a chat refused draws its loss on the transcript: one warn row per
// deliveryFailures entry, above the receipt mark, from the record alone.
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class FakeIntersectionObserver {
  static instances = [];
  constructor(call, options) {
    this.call = call;
    this.options = options;
    this.targets = new Set();
    FakeIntersectionObserver.instances.push(this);
  }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
  fire(target, isIntersecting) { this.call([{ target, isIntersecting }]); }
}
globalThis.IntersectionObserver = FakeIntersectionObserver;

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
class FakeResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeResizeObserver;
globalThis.CSS = { highlights: undefined };

const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const tick = () => new Promise((res) => setTimeout(res, 10));
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

beforeEach(() => {
  FakeIntersectionObserver.instances.length = 0;
  state.rooms = {};
  state.deleting = [];
});

test('a refused reply shows "Not delivered" rows from its record', async () => {
  const r = chat.room('c_delivery');
  Object.assign(r, {
    messages: [
      { id: 'u0', role: 'user', content: 'ping' },
      {
        id: 'm0', role: 'assistant', content: 'the reply',
        deliveryFailures: [
          { channel: 'telegram', chat: '42', reason: '429: too many requests' },
          { channel: 'whatsapp', reason: 'connection reset' },
        ],
      },
    ],
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const failed = host.querySelector('[data-delivery-failed]');
    assert.ok(failed, 'the refusal rows did not render');
    assert.match(failed.textContent, /Not delivered to Telegram — 429: too many requests/);
    assert.match(failed.textContent, /Not delivered to WhatsApp — connection reset/);
    assert.equal(host.textContent.includes('Delivered'), false, 'no receipt mark without a receipt');
    assert.equal(host.textContent.includes('Read'), false);
  } finally { unmount(host); }
});
