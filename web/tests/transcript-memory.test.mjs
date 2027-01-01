import { calls, mockApi, sleep } from './env.mjs';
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

const tick = () => sleep(10);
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

test('earlier pages load by themselves while the top is near, a few per move, in a 5,000-message run', async () => {
  // Every message is one tool call, so all of them fold into one row and no
  // page ever pushes the sentinel away.
  const all = Array.from({ length: 5000 }, (_, i) => ({
    id: 'a' + i, role: 'assistant', parts: [{ kind: 'tool_call', toolCallId: 't' + i }],
    toolCalls: [{ id: 't' + i, name: 'exec', input: '{}', output: 'ok', status: 'settled' }],
  }));
  mockApi({
    'GET /api/conversations/': (call) => {
      const q = new URL(call.url, 'http://localhost').searchParams;
      const start = Number(q.get('start'));
      return { messages: all.slice(start, start + Number(q.get('limit'))), effectiveStart: start, total: all.length };
    },
  });
  const starts = () => calls.filter((c) => c.url.includes('/messages?')).map((c) => Number(new URL(c.url, 'http://localhost').searchParams.get('start')));
  const r = chat.room('c_fill');
  Object.assign(r, { messages: all.slice(4940), info: { runtime: 'harness' }, infoStatus: 'ready', queue: [] });
  Object.assign(r.hist, { status: 'ready', more: true, start: 4940, total: 5000 });
  const scroller = doc.createElement('div');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const draw = () => render(html`<${Transcript} room=${r} scroller=${{ current: scroller }} />`, host);
  // settle answers every observer watching the sentinel the way a browser
  // does: once, right after observe().
  const answered = new Set();
  const settle = async (near) => {
    for (let i = 0; i < 12; i++) {
      draw();
      await tick();
      for (const io of FakeIntersectionObserver.instances) {
        const el = [...io.targets].find((t) => t.getAttribute('aria-label') === 'Earlier messages');
        if (el && !answered.has(io)) { answered.add(io); io.fire(el, near); }
      }
      await tick();
    }
  };
  try {
    await settle(true);
    assert.deepEqual(starts(), [4880, 4820, 4760, 4700, 4640], 'it stops by itself, not at the whole history');

    const up = { type: 'wheel', deltaY: -40 };
    scroller.dispatchEvent(up);
    await settle(true);
    assert.equal(starts().length, 10, 'moving up loads the next few without a click');
    assert.equal(new Set(starts()).size, 10, 'no page is read twice');
    assert.equal(host.querySelectorAll('[data-recycled-row]').length, 1, 'the run is still one row');

    scroller.dispatchEvent(up);
    await settle(false);
    assert.equal(starts().length, 11, 'once the top is far, nothing more loads');
  } finally { unmount(host); }
});

// readerRoom lays three rows out in a 200px viewport over the DOM shim. Like a
// browser, it cuts the scroll back when the content ends above it. lineTop is
// where message n stands on the screen.
function readerRoom(id, heights) {
  const r = chat.room(id);
  Object.assign(r, {
    messages: [0, 1, 2].map((i) => ({ id: id + i, role: 'user', content: 'message ' + i })),
    info: { runtime: 'harness' }, infoStatus: 'ready', queue: [],
  });
  Object.assign(r.hist, { status: 'ready', more: false, start: 0 });
  const Real = globalThis.ResizeObserver;
  let resized;
  globalThis.ResizeObserver = class { constructor(fn) { resized = fn; } observe() {} unobserve() {} disconnect() {} };
  const scroller = doc.createElement('div');
  const inner = doc.createElement('div');
  scroller.appendChild(inner);
  doc.body.appendChild(scroller);
  const total = () => heights.reduce((a, b) => a + b, 0);
  const place = (i) => heights.slice(0, i).reduce((a, b) => a + b, 0);
  const draw = (away) => render(html`<${Transcript} room=${r} scroller=${{ current: scroller }} away=${away} />`, inner);
  return {
    scroller,
    draw,
    // open starts at the bottom, following, then leaves it for start.
    async open(start) {
      let at = Infinity;
      draw(false);
      await tick();
      const cut = () => { at = Math.max(0, Math.min(at, total() - 200)); return at; };
      Object.defineProperties(scroller, {
        scrollTop: { configurable: true, get: cut, set: (v) => { at = v; cut(); } },
        scrollHeight: { configurable: true, get: total },
        clientHeight: { configurable: true, get: () => 200 },
      });
      scroller.getBoundingClientRect = () => ({ top: 0, bottom: 200, height: 200 });
      [...inner.querySelectorAll('[data-row-key]')].forEach((row, i) => {
        row.getBoundingClientRect = () => {
          const top = place(i) - scroller.scrollTop;
          return { top, bottom: top + heights[i], height: heights[i] };
        };
      });
      scroller.dispatchEvent({ type: 'scroll' });
      draw(true);
      scroller.scrollTop = start;
      scroller.dispatchEvent({ type: 'scroll' });
    },
    lineTop: (i) => place(i) - scroller.scrollTop,
    resized: () => resized(),
    scrolled: () => scroller.dispatchEvent({ type: 'scroll' }),
    close() {
      render(null, inner);
      scroller.remove();
      globalThis.ResizeObserver = Real;
    },
  };
}

test('the line being read stays put when a held row above it is drawn at its real height', async () => {
  const heights = [900, 100, 400];
  const view = readerRoom('c_keep', heights);
  const { scroller } = view;
  try {
    await view.open(900);
    heights[0] = 300;
    view.resized();
    assert.equal(scroller.scrollTop, 300, 'message 1 is still at the top edge');

    view.draw(false);
    heights[0] = 500;
    view.resized();
    assert.equal(scroller.scrollTop, 300, 'a reader at the bottom is left to follow');
  } finally { view.close(); }
});

test('a row drawn while the reader scrolls does not pull the line with it', async () => {
  const heights = [900, 400, 600];
  const view = readerRoom('c_moving', heights);
  const { scroller } = view;
  try {
    await view.open(1200);
    const before = view.lineTop(1);
    // One frame of a scroll: the reader moves up 40px, the row above is drawn
    // 300px shorter than it was held, and the scroll event comes before the
    // resize is reported.
    scroller.scrollTop -= 40;
    heights[0] = 600;
    view.scrolled();
    assert.equal(view.lineTop(1), before + 40, 'the line moved by what the reader scrolled');
    view.resized();
    assert.equal(view.lineTop(1), before + 40, 'the resize that follows moves nothing more');

    scroller.scrollTop -= 40;
    heights[0] = 850;
    view.scrolled();
    assert.equal(view.lineTop(1), before + 80, 'a row that turns out taller is answered the same way');
  } finally { view.close(); }
});

test('the line stays put when the content gets too short for the scroll', async () => {
  const heights = [900, 400, 100];
  const view = readerRoom('c_cut', heights);
  try {
    // 100px above the bottom; the row above then loses 300px, and the browser
    // cuts the scroll back by 200 of them.
    await view.open(1100);
    const before = view.lineTop(1);
    heights[0] = 600;
    view.scrolled();
    assert.equal(view.lineTop(1), before);
  } finally { view.close(); }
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
