// The arithmetic of a windowed list, shared by windowed-list.js (owns its
// scroller) and windowed-rows.js (lives in a pane that scrolls).

// layoutOf places every row: prefix[i] is row i's top offset, keyToIndex
// resolves a keyOf value to its row, total is the full height. A height
// measured above 0 wins; anything else uses estimateOf(row).
export function layoutOf(list, keyOf, heights, estimateOf) {
  const prefix = new Array(list.length + 1);
  const keyToIndex = new Map();
  prefix[0] = 0;
  for (let i = 0; i < list.length; i++) {
    const k = keyOf(list[i]);
    keyToIndex.set(k, i);
    const h = heights.get(k);
    prefix[i + 1] = prefix[i] + (h > 0 ? h : estimateOf(list[i]));
  }
  return { prefix, keyToIndex, total: prefix[list.length] };
}

// rowsBetween answers the first and last row that intersect top..bottom.
// last is before first when none does: an empty list, or a view past an end.
export function rowsBetween(prefix, top, bottom) {
  const n = prefix.length - 1;
  let a = 0;
  let b = n;
  while (a < b) {
    const m = (a + b) >> 1;
    if (prefix[m + 1] <= top) a = m + 1;
    else b = m;
  }
  let c = a;
  let d = n;
  while (c < d) {
    const m = (c + d) >> 1;
    if (prefix[m] < bottom) c = m + 1;
    else d = m;
  }
  return { first: a, last: c - 1 };
}
