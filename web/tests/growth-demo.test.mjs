// G1: the reference demo for the data-growth toolkit — a paged
// controller feeding a WindowedList. loadFirst runs, then three
// loadNext calls are driven by onEndReached as the owner scrolls to the
// bottom; the fetch offsets are exactly 0, 50, 100, 150 once each, and
// the mounted row count stays bounded at every step.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc, Ev } from './dom.mjs';
import { sleep } from './env.mjs';
import { fixtureRows, mountedRowCount, spy } from './growth.mjs';
import { createPagedCollection } from '../lib/paged.js';

installDOM();
const { html, render, useEffect, useState } = await import('/vendor/preact/htm-preact.mjs');
const { WindowedList } = await import('../components/windowed-list.js');

const settle = () => sleep(30);
const keyOf = (item) => item.id;

function Demo({ collection }) {
  const [snap, setSnap] = useState(() => collection.getState());
  useEffect(() => collection.subscribe(() => setSnap(collection.getState())), [collection]);
  return html`<${WindowedList}
    items=${snap.rows} keyOf=${keyOf} height="600px"
    renderRow=${(item) => html`<span>${item.id}</span>`}
    onEndReached=${() => collection.loadNext()} />`;
}

test('G1 a paged collection + windowed list fetch each page once and stay bounded', async () => {
  const all = fixtureRows(5000, (i) => ({ id: `r${i}` }));
  const fetchPage = spy(async ({ offset = 0, limit }) => {
    const items = all.slice(offset, offset + limit);
    return { items, hasMore: offset + items.length < all.length, nextCursor: undefined };
  });
  const collection = createPagedCollection({
    key: 'growth-demo:g1', paging: 'offset', pageSize: 50, keyOf, fetchPage,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Demo} collection=${collection} />`, host);
  const root = () => host.querySelector('.windowed-list');

  // Let the passive effect subscribe before the first notify, or the
  // loadFirst snapshot is missed and the list stays empty.
  await settle();
  await collection.loadFirst();
  await settle();
  assert.ok(mountedRowCount(root()) <= 40, `after loadFirst: ${mountedRowCount(root())} rows`);

  for (let page = 0; page < 3; page++) {
    // Leave the end zone, then re-enter it: onEndReached is edge-
    // triggered, so each scroll cycle drives exactly one loadNext.
    root().scrollTop = 0;
    root().dispatchEvent(new Ev('scroll'));
    await settle();
    root().scrollTop = 1e9;
    root().dispatchEvent(new Ev('scroll'));
    await settle();
    await settle();
    assert.ok(mountedRowCount(root()) <= 40, `after page ${page + 2}: ${mountedRowCount(root())} rows`);
  }

  assert.deepEqual(fetchPage.calls.map((c) => c[0].offset), [0, 50, 100, 150]);
  collection.dispose();
  render(null, host);
});
