// WindowedList against the Node DOM shim: no layout, so offsetHeight is
// 0 and the estimate path drives the window; scroll position is assigned
// to scrollTop and announced with a scroll event.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc, Ev } from './dom.mjs';
import { sleep } from './env.mjs';
import { fixtureRows, mountedRowCount, spy } from './growth.mjs';

installDOM();
const { html, render, h } = await import('/vendor/preact/htm-preact.mjs');
const { WindowedList } = await import('../components/windowed-list.js');

const settle = () => sleep(20);
const keyOf = (item) => item.id;
const rowText = (item) => html`<span>${item.id}</span>`;

// htm has no prop spread, so mount goes through h() to merge the
// per-test props with the shared ones.
function mount(props, items) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(h(WindowedList, { items, keyOf, renderRow: rowText, height: '600px', ...props }), host);
  return host;
}
const rootOf = (host) => host.querySelector('.windowed-list');
const scrollTo = (root, top) => {
  root.scrollTop = top;
  root.dispatchEvent(new Ev('scroll'));
};
const press = (root, key) => {
  const e = new Ev('keydown', { bubbles: true });
  e.key = key;
  root.dispatchEvent(e);
};
const activeRow = (host) => host.querySelector('[data-active="true"]');

test('W1 a 5,000-row list mounts a bounded window at the top and deep inside', async () => {
  const items = fixtureRows(5000, (i) => ({ id: `r${i}` }));
  const host = mount({}, items);
  await settle();
  const root = rootOf(host);
  assert.ok(mountedRowCount(root) <= 40, `top: ${mountedRowCount(root)} rows`);
  scrollTo(root, 100000);
  await settle();
  assert.ok(mountedRowCount(root) <= 40, `deep: ${mountedRowCount(root)} rows`);
  render(null, host);
});

test('W2 scrolling to the bottom reports onEndReached and mounts the last row once', async () => {
  const items = fixtureRows(200, (i) => ({ id: `r${i}` }));
  const onEndReached = spy(() => {});
  const host = mount({ onEndReached }, items);
  await settle();
  const root = rootOf(host);
  onEndReached.calls.length = 0;
  scrollTo(root, 999999);
  await settle();
  assert.ok(onEndReached.calls.length >= 1, 'onEndReached fired');
  const keys = [...root.querySelectorAll('[data-windowed-row]')].map((el) => el.dataset.key);
  assert.equal(keys.at(-1), 'r199', 'the last item is mounted');
  assert.equal(new Set(keys).size, keys.length, 'no key mounted twice');
  render(null, host);
});

test('W3 onStartReached fires at the top of the list', async () => {
  const items = fixtureRows(200, (i) => ({ id: `r${i}` }));
  const onStartReached = spy(() => {});
  const host = mount({ onStartReached }, items);
  await settle();
  const root = rootOf(host);
  onStartReached.calls.length = 0;
  scrollTo(root, 5000);
  await settle();
  onStartReached.calls.length = 0;
  scrollTo(root, 0);
  await settle();
  assert.ok(onStartReached.calls.length >= 1, 'onStartReached fired at scrollTop 0');
  render(null, host);
});

test('W4 prepending rows keeps the anchored row at its scroll offset', async () => {
  const items = fixtureRows(100, (i) => ({ id: `k${i}` }));
  const host = mount({ estimateRowHeight: 10 }, items);
  await settle();
  const root = rootOf(host);
  scrollTo(root, 500); // row k50 sits exactly at the top: 50 × 10
  await settle();
  const prepended = fixtureRows(50, (i) => ({ id: `n${i}` })).concat(items);
  render(html`<${WindowedList} items=${prepended} keyOf=${keyOf} renderRow=${rowText}
    height="600px" estimateRowHeight=${10} />`, host);
  await settle();
  assert.equal(root.scrollTop, 1000, 'scrollTop moved by exactly 50 × estimateRowHeight');
  render(null, host);
});

test('W5 arrow keys skip headers and Enter activates the row', async () => {
  const items = [
    { id: 'h1', header: true },
    { id: 'A' },
    { id: 'h2', header: true },
    { id: 'B' },
  ];
  const onActivate = spy(() => {});
  const host = mount({ isSelectable: (item) => !item.header, onActivate }, items);
  await settle();
  const root = rootOf(host);
  press(root, 'ArrowDown');
  await settle();
  assert.equal(activeRow(host)?.dataset.key, 'A', 'ArrowDown lands on A, past the header');
  press(root, 'ArrowDown');
  await settle();
  assert.equal(activeRow(host)?.dataset.key, 'B', 'ArrowDown skips the second header');
  press(root, 'Enter');
  await settle();
  assert.deepEqual(onActivate.calls[0]?.[0], items[3], 'Enter activates B');
  assert.equal(onActivate.calls[0]?.[1], 3, 'Enter passes the index of B');
  render(null, host);
});

test('W6 a controlled activeKey drives the data-active row', async () => {
  const items = fixtureRows(20, (i) => ({ id: `k${i}` }));
  const host = mount({ activeKey: 'k3' }, items);
  await settle();
  assert.equal(activeRow(host)?.dataset.key, 'k3');
  render(html`<${WindowedList} items=${items} keyOf=${keyOf} renderRow=${rowText}
    height="600px" activeKey="k7" />`, host);
  await settle();
  assert.equal(activeRow(host)?.dataset.key, 'k7', 'data-active follows the prop');
  render(null, host);
});

test('W7 restoreKey restores scrollTop and the uncontrolled active key', async () => {
  const items = fixtureRows(20, (i) => ({ id: `k${i}` }));
  const host = mount({ restoreKey: 'r1' }, items);
  await settle();
  const root = rootOf(host);
  root.querySelector('[data-key="k7"]').click();
  await settle();
  scrollTo(root, 500);
  await settle();
  render(null, host);

  const host2 = mount({ restoreKey: 'r1' }, items);
  await settle();
  const root2 = rootOf(host2);
  assert.equal(root2.scrollTop, 500, 'scrollTop restored');
  assert.equal(activeRow(host2)?.dataset.key, 'k7', 'active key restored');
  render(null, host2);

  const noK7 = fixtureRows(20, (i) => ({ id: `x${i}` }));
  const host3 = mount({ restoreKey: 'r1' }, noK7);
  await settle();
  assert.equal(activeRow(host3), null, 'a key missing from items leaves no active row');
  render(null, host3);
});

test('W8 height accepts a px length or 100%', async () => {
  const items = fixtureRows(10, (i) => ({ id: `k${i}` }));
  const host = mount({}, items);
  render(html`<${WindowedList} items=${items} keyOf=${keyOf} renderRow=${rowText} height="100%" />`, host);
  await settle();
  assert.equal(rootOf(host).style.height, '100%');
  render(html`<${WindowedList} items=${items} keyOf=${keyOf} renderRow=${rowText} height="600px" />`, host);
  await settle();
  assert.equal(rootOf(host).style.height, '600px');
  render(null, host);
});

test('W9 the restore store is bounded: the oldest key is not restored', async () => {
  const items = fixtureRows(10, (i) => ({ id: `k${i}` }));
  for (let i = 0; i < 51; i++) {
    const host = mount({ restoreKey: `w9-${i}` }, items);
    await settle();
    const root = rootOf(host);
    scrollTo(root, 500);
    await settle();
    render(null, host);
  }
  const evicted = mount({ restoreKey: 'w9-0' }, items);
  await settle();
  assert.equal(rootOf(evicted).scrollTop, 0, 'the first restoreKey was evicted');
  render(null, evicted);
  const kept = mount({ restoreKey: 'w9-50' }, items);
  await settle();
  assert.equal(rootOf(kept).scrollTop, 500, 'a recent restoreKey still restores');
  render(null, kept);
});

test('W10 an unrelated re-render does not rescan the items', async () => {
  const items = fixtureRows(5000, (i) => ({ id: `r${i}` }));
  let calls = 0;
  const countedKeyOf = (item) => {
    calls++;
    return item.id;
  };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WindowedList} items=${items} keyOf=${countedKeyOf} renderRow=${rowText}
    height="600px" ariaLabel="first" />`, host);
  await settle();
  calls = 0;
  render(html`<${WindowedList} items=${items} keyOf=${countedKeyOf} renderRow=${rowText}
    height="600px" ariaLabel="second" />`, host);
  await settle();
  const mounted = mountedRowCount(rootOf(host));
  assert.ok(calls <= mounted, `keyOf ran ${calls} times for ${mounted} mounted rows`);
  render(null, host);
});

test('W9 activating a mounted row calls scrollIntoView with block nearest', async () => {
  const items = fixtureRows(50, (i) => ({ id: `r${i}` }));
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  const seen = [];
  const prev = proto.scrollIntoView;
  proto.scrollIntoView = function scrollIntoView(opts) { seen.push([this.dataset?.key, opts]); };
  try {
    const host = mount({}, items);
    await settle();
    const row = host.querySelector('[data-windowed-row]');
    assert.ok(row, 'no row mounted');
    row.dispatchEvent(new Ev('click', { bubbles: true }));
    await settle();
    assert.ok(seen.length >= 1, 'scrollIntoView was not called for the activated row');
    assert.deepEqual(seen[0][1], { block: 'nearest' });
    render(null, host);
  } finally {
    proto.scrollIntoView = prev;
  }
});

// The viewport height follows the element through a ResizeObserver: a
// list mounted at zero size — inside a dialog that is not open yet —
// fills once the observer reports, a grown box mounts more rows, and
// unmount disconnects.
class FakeRO {
  static instances = [];
  constructor(cb) { this.cb = cb; this.targets = new Set(); this.disconnected = false; FakeRO.instances.push(this); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.disconnected = true; this.targets.clear(); }
  fire() { this.cb([], this); }
}
globalThis.ResizeObserver = FakeRO;

const sizedRoot = (root, holder) => {
  Object.defineProperty(root, 'clientHeight', { get: () => holder.h, configurable: true });
};

test('W12 a list mounted at zero height fills when the observer reports', async () => {
  const items = fixtureRows(500, (i) => ({ id: `r${i}` }));
  const host = mount({ height: '100%', estimateRowHeight: 40 }, items);
  await settle();
  const root = rootOf(host);
  const ro = FakeRO.instances.at(-1);
  assert.ok(ro.targets.has(root), 'the observer watches the list root');
  assert.equal(mountedRowCount(root), 8, 'unmeasured: overscan rows only');

  const holder = { h: 0 };
  sizedRoot(root, holder);
  holder.h = 400;
  ro.fire();
  await settle();
  // 400 px at 40 px rows covers 10 rows; overscan adds 8 below.
  assert.equal(mountedRowCount(root), 18, 'the reported height mounted its rows plus overscan');
  render(null, host);
});

test('W13 a grown list mounts more rows', async () => {
  const items = fixtureRows(500, (i) => ({ id: `r${i}` }));
  const host = mount({ height: '100%', estimateRowHeight: 40 }, items);
  await settle();
  const root = rootOf(host);
  const ro = FakeRO.instances.at(-1);
  const holder = { h: 0 };
  sizedRoot(root, holder);
  holder.h = 200;
  ro.fire();
  await settle();
  const small = mountedRowCount(root);
  holder.h = 400;
  ro.fire();
  await settle();
  const large = mountedRowCount(root);
  assert.ok(large > small, `200px mounted ${small}, 400px mounted ${large}`);
  render(null, host);
});

test('W14 unmount disconnects the observer', async () => {
  const items = fixtureRows(50, (i) => ({ id: `r${i}` }));
  const host = mount({}, items);
  await settle();
  const ro = FakeRO.instances.at(-1);
  assert.ok(!ro.disconnected, 'connected while mounted');
  render(null, host);
  await settle();
  assert.ok(ro.disconnected, 'disconnect ran on unmount');
});
