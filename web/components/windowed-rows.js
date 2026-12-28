// WindowedRows: the windowed list for a section of a pane that already
// scrolls, such as the sidebar's Threads below Projects. WindowedList owns
// its scroller; this one reads its place in the caller's `scroller` ref and
// mounts only the rows around the visible part, with spacers for the rest.
//
// A row can stay mounted outside the window. The row that holds focus stays
// with its two neighbours, so Tab goes to the next row and not to wherever
// the window is. The row being dragged stays until the drag ends, because
// removing a drag's source ends it without a dragend.
//
// The browser's scroll anchoring keeps the view still when rows above it
// change, as it does for a list that mounts everything. `heights` is the
// caller's Map of measured heights by key: kept across an unmount, a scroll
// position restored afterwards lands on the same row.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { layoutOf, rowsBetween } from '../lib/window-layout.js';

const OVERSCAN = 10;
// The window moves in steps, so most scroll events change nothing.
const STEP = 8;
// Before the pane has a size, the first rows stand in for a screenful.
const FIRST = 32;

const keyAt = (el) => el?.closest?.('[data-windowed-row]')?.dataset.windowedRow ?? null;

export function WindowedRows({ rows, keyOf, estimateOf, renderRow, scroller, heights, class: cls }) {
  const root = useRef(null);
  const dragged = useRef(null);
  const [range, setRange] = useState({ start: 0, end: FIRST });
  const [measured, setMeasured] = useState(0);
  const layout = useMemo(() => layoutOf(rows, keyOf, heights, estimateOf), [rows, keyOf, heights, estimateOf, measured]);

  const place = () => {
    const pane = scroller.current;
    // A folded or hidden pane has no size: the window waits for it to return.
    if (!pane || !root.current || !(pane.clientHeight > 0)) return;
    const top = pane.getBoundingClientRect().top - root.current.getBoundingClientRect().top;
    const { first, last } = rowsBetween(layout.prefix, top, top + pane.clientHeight);
    const start = Math.max(0, Math.floor((first - OVERSCAN) / STEP) * STEP);
    const end = Math.ceil((last + 1 + OVERSCAN) / STEP) * STEP;
    setRange((r) => (r.start === start && r.end === end ? r : { start, end }));
  };
  const placeNow = useRef(place);
  placeNow.current = place;

  useEffect(() => {
    const pane = scroller.current;
    if (!pane) return undefined;
    const move = () => placeNow.current();
    pane.addEventListener('scroll', move, { passive: true });
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(move);
    ro?.observe(pane);
    return () => { pane.removeEventListener('scroll', move); ro?.disconnect(); };
  }, []);

  // Rows entering above the focused one can make Preact move its element, and
  // a moved element loses focus. It is given back before the owner's next key,
  // through the row's link first: a button that shows only while its row holds
  // focus cannot take it on its own.
  const held = root.current?.contains(document.activeElement) ? document.activeElement : null;
  useLayoutEffect(() => {
    if (!held?.isConnected || document.activeElement === held) return;
    held.closest('[data-windowed-row]')?.querySelector('a[href]')?.focus({ preventScroll: true });
    held.focus({ preventScroll: true });
  });

  // Every render may have moved this section (a project above it folds) or
  // changed a row's height, and neither sends a scroll event.
  useLayoutEffect(() => {
    let changed = false;
    for (const el of root.current.children) {
      const key = el.dataset.windowedRow;
      const h = key ? el.offsetHeight : 0;
      if (h > 0 && heights.get(key) !== h) { heights.set(key, h); changed = true; }
    }
    if (changed) setMeasured((v) => v + 1);
    placeNow.current();
  });

  const mounted = new Set();
  for (let i = range.start; i < Math.min(range.end, rows.length); i++) mounted.add(i);
  const at = held ? layout.keyToIndex.get(keyAt(held)) : undefined;
  if (at !== undefined) for (const i of [at - 1, at, at + 1]) if (rows[i]) mounted.add(i);
  const from = layout.keyToIndex.get(dragged.current);
  if (from !== undefined) mounted.add(from);

  const out = [];
  let next = 0;
  const skipTo = (i) => {
    if (i > next) out.push(html`<li key=${'gap:' + next} aria-hidden="true" style=${{ height: layout.prefix[i] - layout.prefix[next] + 'px' }}></li>`);
  };
  for (const i of [...mounted].sort((a, b) => a - b)) {
    skipTo(i);
    const key = keyOf(rows[i]);
    out.push(html`<li key=${key} data-windowed-row=${key}>${renderRow(rows[i])}</li>`);
    next = i + 1;
  }
  skipTo(rows.length);

  return html`<ul ref=${root} class=${cls}
    onDragStart=${(e) => { dragged.current = keyAt(e.target); }}
    onDragEnd=${() => { dragged.current = null; }}>${out}</ul>`;
}
