// A prompt taller than the transcript's clamp folds behind a fade with a Show
// more bar, and a short one draws neither. The shim has no layout, so a node's
// height is stubbed from its text (70 characters per 22px line): the fold is
// what is under test here, and the drawn clamp is checked in a browser.
import { sleep } from './env.mjs';
import { doc, Element, installDOM } from './dom.mjs';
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
globalThis.ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
};
globalThis.CSS = { highlights: undefined };
Object.defineProperty(Element.prototype, 'scrollHeight', {
  configurable: true,
  get() { return Math.ceil(this.textContent.length / 70) * 22; },
});

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const tick = () => sleep(10);
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

beforeEach(() => {
  state.rooms = {};
  state.deleting = [];
});

// A room whose transcript is ready to draw: held messages, no live turn.
const roomWith = (id, messages) => {
  const r = chat.room(id);
  Object.assign(r, {
    messages,
    live: null,
    info: { runtime: 'agent' },
    infoStatus: 'ready',
    queue: [],
    hist: { status: 'ready', items: [], more: false },
  });
  return r;
};
const transcript = (r) => html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`;
const bars = (host) => [...host.querySelectorAll('button')].filter((b) => /Show (more|less)/.test(b.textContent));
const clampBox = (host) => [...host.querySelectorAll('div')].find((d) => d.style.maxHeight);
const hasFade = (host) => [...host.querySelectorAll('div')].some((d) => (d.className || '').includes('from-raised'));

test('a long prompt folds behind a fade and a full-width Show more bar, and opens in place', async () => {
  const text = 'the report line '.repeat(60);
  const r = roomWith('c_fold', [{ id: 'm_long', role: 'user', content: text, createdAt: 1700000000000 }]);
  const host = mount(transcript(r));
  try {
    await tick();
    const [bar] = bars(host);
    assert.ok(bar, 'the Show more bar exists');
    assert.match(bar.textContent, /Show more/);
    assert.equal(bar.getAttribute('aria-expanded'), 'false');
    assert.ok((bar.className || '').includes('w-full'), 'the bar spans the bubble');
    assert.equal(clampBox(host)?.style.maxHeight, '176px', 'the text is held at the clamp');
    assert.ok(hasFade(host), 'the fade overlays the clamped text');
    bar.click();
    await tick();
    const open = bars(host)[0];
    assert.match(open.textContent, /Show less/);
    assert.equal(open.getAttribute('aria-expanded'), 'true');
    assert.equal(clampBox(host), undefined, 'the clamp is lifted');
    assert.equal(hasFade(host), false, 'no fade over the full text');
    open.click();
    await tick();
    assert.match(bars(host)[0].textContent, /Show more/);
    assert.equal(clampBox(host)?.style.maxHeight, '176px', 'and folds again');
  } finally { unmount(host); }
});

test('a short prompt draws no bar and no clamp', async () => {
  const r = roomWith('c_short', [{ id: 'm_short', role: 'user', content: 'quick question', createdAt: 1700000000000 }]);
  const host = mount(transcript(r));
  try {
    await tick();
    assert.ok(host.textContent.includes('quick question'));
    assert.equal(bars(host).length, 0, 'no Show more bar');
    assert.equal(clampBox(host), undefined, 'no clamp');
  } finally { unmount(host); }
});

test('a long relayed prompt folds inside its block the same way', async () => {
  const relay = {
    id: 'm_rl', role: 'user', userType: 'relay',
    relay: { id: 'c_SENDER', label: 'bobcat', title: 'BE room' },
    content: 'please look at the flaky test '.repeat(40),
    createdAt: 1700000000000,
  };
  const r = roomWith('c_relay', [relay]);
  const host = mount(transcript(r));
  try {
    await tick();
    assert.match(host.textContent, /@bobcat/, 'the block keeps its relay head');
    assert.equal(bars(host).length, 1, 'the block has its own Show more bar');
    assert.equal(clampBox(host)?.style.maxHeight, '176px');
  } finally { unmount(host); }
});

// The yardstick for a collection (web/AGENTS.md, Data growth): 5,000 rows mount
// only the start window, so the fold's bars are bounded by the row window.
test('a room of 5,000 long prompts mounts bars for its start window only', async () => {
  const messages = Array.from({ length: 5000 }, (_, i) => ({
    id: 'm_' + i, role: 'user', content: `prompt ${i} ` + 'report line '.repeat(60), createdAt: 1700000000000 + i,
  }));
  const r = roomWith('c_many', messages);
  const host = mount(transcript(r));
  try {
    await tick();
    assert.equal(host.querySelectorAll('[data-recycled-row]').length, 5000, 'all 5,000 rows are in the transcript');
    // START_ROWS in components/transcript.js is 8; nothing scrolls in this test.
    assert.ok(bars(host).length <= 8, `at most the start window mounts bars, got ${bars(host).length}`);
  } finally { unmount(host); }
});

test('an opened prompt stays open when its transcript is mounted again', async () => {
  const r = roomWith('c_keep', [{ id: 'm_keep', role: 'user', content: 'word '.repeat(200), createdAt: 1700000000000 }]);
  let host = mount(transcript(r));
  try {
    await tick();
    bars(host)[0].click();
    await tick();
  } finally { unmount(host); }
  host = mount(transcript(r));
  try {
    await tick();
    assert.match(bars(host)[0]?.textContent || '', /Show less/, 'the prompt is still open');
  } finally { unmount(host); }
});

// An opened prompt is one message's state: the next live message in the room
// starts closed, and a line that fits never draws the bar.
test('a short live prompt after an opened long one draws no bar', async () => {
  const r = roomWith('c_next', []);
  const live = (turnId, userText) => ({ turnId, userText, segments: [], phase: null, terminal: null });
  r.live = live('t_1', 'word '.repeat(200));
  const host = mount(transcript(r));
  try {
    await tick();
    bars(host)[0].click();
    await tick();
    assert.match(bars(host)[0].textContent, /Show less/);
    r.live = live('t_2', 'lanjut');
    render(transcript({ ...r }), host);
    await tick();
    assert.ok(host.textContent.includes('lanjut'));
    assert.equal(bars(host).length, 0, 'a one-line prompt has nothing to fold');
    r.live = live('t_3', 'other '.repeat(200));
    render(transcript({ ...r }), host);
    await tick();
    assert.match(bars(host)[0].textContent, /Show more/, 'the next long prompt starts folded');
  } finally { unmount(host); }
});
