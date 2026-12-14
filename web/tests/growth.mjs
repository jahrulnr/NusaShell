// Growth-test helpers for the windowed list and the paged controller:
// a fixture-row factory sized for the 5,000-item rule, a counter for the
// rows a WindowedList actually mounted, and a call-recording spy for
// fetchPage / onEndReached assertions.
import { createPagedCollection } from '../lib/paged.js';

export function fixtureRows(n, make) {
  const rows = new Array(n);
  for (let i = 0; i < n; i++) rows[i] = make(i);
  return rows;
}

export function mountedRowCount(root) {
  return root.querySelectorAll('[data-windowed-row]').length;
}

export function spy(fn) {
  const wrapped = (...args) => {
    wrapped.calls.push(args);
    return fn(...args);
  };
  wrapped.calls = [];
  return wrapped;
}

// flushPagedCache evicts every entry from the paged controller's bounded
// module-level LRU: each successful loadFirst writes its key, and past the
// 50-entry cap the least-recently-used entries — including any 'skills:'
// state a previous test left — are evicted. Component tests call it in
// beforeEach because node --test runs one file per process and the cache
// otherwise leaks rows, params, and paging position between mounts.
let flushSeq = 0;
export async function flushPagedCache() {
  for (let i = 0; i < 55; i++) {
    const ctl = createPagedCollection({
      key: 'test-flush-' + flushSeq++,
      paging: 'offset',
      pageSize: 1,
      keyOf: (row) => row,
      fetchPage: async () => ({ items: [], hasMore: false }),
    });
    await ctl.loadFirst({});
    ctl.dispose();
  }
}
