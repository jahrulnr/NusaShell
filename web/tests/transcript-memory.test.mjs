import './env.mjs';
// The transcript keeps far rows as placeholders, then remounts the row the
// owner scrolls back to. The fake observer is controlled by the test because
// the DOM shim has no viewport or layout.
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

const { state, emit } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');
const { ChatView } = await import('../components/chat.js');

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

test('a far row is a placeholder and visible content remounts on intersection', async () => {
  const r = chat.room('c_recycle');
  Object.assign(r, {
    messages: Array.from({ length: 12 }, (_, i) => ({ id: 'u' + i, role: 'user', content: 'message ' + i })),
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
  });
  const scroller = { current: doc.createElement('div') };
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller} />`);
  try {
    await tick();
    const rows = [...host.querySelectorAll('[data-recycled-row]')];
    assert.equal(rows.length, 12, 'every item kept its outer row');
    assert.equal(host.querySelectorAll('[data-held]').length, 4, 'only the initial tail mounted');
    assert.equal(host.textContent.includes('message 0'), false, 'far content rendered while held');
    assert.ok(host.textContent.includes('message 11'), 'the tail did not render');

    const io = FakeIntersectionObserver.instances[0];
    io.fire(rows[0], true);
    await tick();
    assert.equal(host.querySelectorAll('[data-held]').length, 3, 'the intersecting row stayed held');
    assert.ok(host.textContent.includes('message 0'), 'the intersecting row did not remount');
  } finally { unmount(host); }
});

test('an idle sentinel offers one deliberate earlier-page load', async () => {
  const r = chat.room('c_sentinel');
  Object.assign(r, {
    messages: [{ id: 'u0', role: 'user', content: 'latest' }],
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: true, loadingEarlier: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const sentinel = [...host.querySelectorAll('div')].find((d) => d.getAttribute('aria-label') === 'Earlier messages');
    assert.ok(sentinel, 'the earlier-page sentinel is missing');
    assert.match(sentinel.textContent, /Load earlier messages/);
    assert.equal(sentinel.textContent.includes('Could not load earlier messages'), false);
  } finally { unmount(host); }
});

test('an open thread collapses to the deleting state while its delete is in flight', async () => {
  const r = chat.room('c_deleting');
  Object.assign(r, {
    messages: [{ id: 'u0', role: 'user', content: 'expensive transcript row' }],
    info: { runtime: 'harness', title: 'delete me' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
  });
  state.deleting = ['c_deleting'];
  const host = mount(html`<${ChatView} id="c_deleting" />`);
  try {
    await tick();
    assert.match(host.textContent, /Deleting thread…/, 'the delete wait did not collapse the transcript');
    assert.equal(host.textContent.includes('expensive transcript row'), false, 'transcript content was still mounted while deleting');

    state.deleting = [];
    emit();
    await tick();
    assert.ok(host.textContent.includes('expensive transcript row'), 'a failed delete did not restore the thread view');
  } finally {
    state.deleting = [];
    unmount(host);
  }
});
