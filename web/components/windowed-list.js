// WindowedList: the shared windowed list for collections that can grow
// to thousands of rows (web/AGENTS.md → Data growth). It owns its scroll
// element — a focusable root with role list — mounts only the rows
// around the viewport plus overscan, pads the rest with spacers so the
// scroll extent stays correct, and measures row heights by keyOf so
// variable-height rows keep it. It knows nothing about paging:
// onEndReached/onStartReached report the mounted window's edges, edge-
// triggered, and the caller guards hasMore. `height` is required: a CSS
// px length for a fixed box, or '100%' for a flex child with a definite
// height and min-h-0 — the list scrolls inside itself, never as a trap
// inside a pane that also scrolls. Scroll position and the uncontrolled
// active key restore through restoreKey, a bounded LRU of { scrollTop,
// activeKey }; resetKey, when its value changes, returns the scroll to
// the top once — a new filter is a new target. Group headers are
// ordinary items the caller interleaves; isSelectable marks them so
// keyboard and activation skip them. Extra props land on the root
// element, so a caller can mark its scroller (data-scroll) without the
// list knowing why.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { createLru } from '../lib/lru.js';

const restoreStore = createLru(50);
const EMPTY = [];

// layoutOf is the windowed math: prefix[i] is row i's top offset,
// keyToIndex resolves a keyOf value to its row, total is the scroll
// extent. A height measured above 0 wins; anything else uses the
// estimate.
function layoutOf(list, keyOf, heights, estimate) {
  const prefix = new Array(list.length + 1);
  const keyToIndex = new Map();
  prefix[0] = 0;
  for (let i = 0; i < list.length; i++) {
    const k = keyOf(list[i]);
    keyToIndex.set(k, i);
    const h = heights.get(k);
    prefix[i + 1] = prefix[i] + (h > 0 ? h : estimate);
  }
  return { prefix, keyToIndex, total: prefix[list.length] };
}

export function WindowedList({
  items, keyOf, renderRow, height, estimateRowHeight = 44, overscan = 8,
  isSelectable = () => true, onEndReached, onStartReached, onActivate,
  activeKey, onActiveChange, ariaLabel, restoreKey, resetKey, onKeyDown: keys,
  focusOnActivate = false, ...rest
}) {
  const list = items || EMPTY;
  const rootRef = useRef(null);
  const heightsRef = useRef(null);
  if (!heightsRef.current) heightsRef.current = new Map();
  const anchorRef = useRef(null);
  const lastItemsRef = useRef(list);
  const prevEndRef = useRef(false);
  const prevStartRef = useRef(false);
  const prevActiveRef = useRef(-1);
  const mountedElsRef = useRef(new Map());
  const restoredRef = useRef(false);
  const prevResetRef = useRef(resetKey);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewH, setViewH] = useState(0);
  const [heightVersion, setHeightVersion] = useState(0);
  const [ownActive, setOwnActive] = useState(null);
  const controlled = activeKey !== undefined;
  const active = controlled ? activeKey : ownActive;

  // Prefix sums are memoized on the items identity and the measured
  // heights version: an unrelated re-render does no per-item work.
  const layout = useMemo(
    () => layoutOf(list, keyOf, heightsRef.current, estimateRowHeight),
    [list, heightVersion, estimateRowHeight, keyOf],
  );

  const propH = typeof height === 'string' && height.endsWith('px') ? parseFloat(height) || 0 : 0;
  const vh = viewH > 0 ? viewH : propH;

  // The mounted index range: the rows intersecting the viewport from the
  // prefix sums, widened by overscan on both sides and clamped.
  const view = useMemo(() => {
    const n = list.length;
    if (n === 0) return { start: 0, end: -1 };
    let a = 0;
    let b = n;
    while (a < b) {
      const m = (a + b) >> 1;
      if (layout.prefix[m + 1] <= scrollTop) a = m + 1;
      else b = m;
    }
    let c = a;
    let d = n;
    while (c < d) {
      const m = (c + d) >> 1;
      if (layout.prefix[m] < scrollTop + vh) c = m + 1;
      else d = m;
    }
    return { start: Math.max(0, a - overscan), end: Math.min(n - 1, c - 1 + overscan) };
  }, [layout, list.length, scrollTop, vh, overscan]);

  const saveRestore = (top, key) => {
    if (restoreKey) restoreStore.set(restoreKey, { scrollTop: top, activeKey: key });
  };

  const onScroll = () => {
    const root = rootRef.current;
    if (!root) return;
    setScrollTop(root.scrollTop);
    saveRestore(root.scrollTop, active);
  };

  const activate = (i) => {
    const item = list[i];
    if (item == null || !isSelectable(item)) return;
    const k = keyOf(item);
    if (!controlled) setOwnActive(k);
    onActiveChange?.(k);
    saveRestore(rootRef.current?.scrollTop ?? scrollTop, k);
  };

  const onRowClick = (i, ev) => {
    const item = list[i];
    if (item == null || !isSelectable(item)) return;
    // A click that landed in an editable or action control belongs to it,
    // not to the row — renaming must not open the file.
    if (ev?.target?.closest?.('input,textarea,select,[contenteditable],[data-act]')) return;
    activate(i);
    onActivate?.(item, i);
    // The row's own controls took the focus with the click; hand it back
    // to the list root so its keys keep working.
    if (focusOnActivate) rootRef.current?.focus({ preventScroll: true });
  };

  const onKeyDown = (e) => {
    // Keys from an editable or action control inside a row are its own;
    // a handled event is done.
    if (e.defaultPrevented) return;
    const t = e.target;
    if (t && t !== e.currentTarget && t.closest?.('input,textarea,select,[contenteditable],[data-act]')) return;
    // The caller's keys run first; returning true means it handled the
    // event and the list's own arrows/Enter stay out of it.
    if (keys?.(e) === true) return;
    const idx = active != null ? layout.keyToIndex.get(active) ?? -1 : -1;
    if (e.key === 'Enter') {
      if (idx >= 0) {
        e.preventDefault();
        onActivate?.(list[idx], idx);
      }
      return;
    }
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    e.preventDefault();
    const dir = e.key === 'ArrowDown' ? 1 : -1;
    let i = idx < 0 && dir < 0 ? list.length : idx;
    for (let n = 0; n < list.length; n++) {
      i += dir;
      if (i < 0 || i >= list.length) break;
      if (isSelectable(list[i])) {
        activate(i);
        return;
      }
    }
  };

  // The list can mount before it has a size (inside a dialog that is not
  // open yet, or a hidden tab) and can be resized without a render of its
  // own, so the viewport height follows the element.
  useEffect(() => {
    const root = rootRef.current;
    if (!root || typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(() => {
      if (root.clientHeight > 0) setViewH(root.clientHeight);
    });
    ro.observe(root);
    return () => ro.disconnect();
  }, []);

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!root) return;

    // A changed resetKey is a new target: the list starts at its top. The
    // scroll state update re-runs this effect, which then does the full
    // pass — measuring, anchoring, and edge reports — from zero.
    if (resetKey !== undefined && resetKey !== prevResetRef.current) {
      prevResetRef.current = resetKey;
      root.scrollTop = 0;
      setScrollTop(0);
      saveRestore(0, active);
      return;
    }

    // Measure the mounted rows; a changed height re-runs the layout.
    const els = root.querySelectorAll('[data-windowed-row]');
    const nextEls = new Map();
    let measured = false;
    for (const el of els) {
      const k = el.dataset.key;
      if (k != null) nextEls.set(k, el);
      const h = el.offsetHeight;
      if (h > 0 && heightsRef.current.get(k) !== h) {
        heightsRef.current.set(k, h);
        measured = true;
      }
    }
    mountedElsRef.current = nextEls;
    if (measured) setHeightVersion((v) => v + 1);

    const ch = root.clientHeight;
    if (ch > 0 && ch !== viewH) setViewH(ch);

    // Anchor: when the items change, the row that was first at or past
    // the scroll position keeps its offset, so rows prepended above it
    // do not move the view.
    let st = scrollTop;
    if (lastItemsRef.current !== list) {
      const a = anchorRef.current;
      lastItemsRef.current = list;
      if (a) {
        const idx = layout.keyToIndex.get(a.key);
        if (idx != null) {
          const target = layout.prefix[idx] - a.offset;
          if (Math.abs(target - st) > 0.01) {
            root.scrollTop = target;
            setScrollTop(target);
            st = target;
          }
        }
      }
    }

    // Restore once, after the first measurements: scroll position and,
    // when uncontrolled, the active key.
    if (restoreKey && !restoredRef.current) {
      restoredRef.current = true;
      const saved = restoreStore.get(restoreKey);
      if (saved) {
        if (saved.scrollTop != null) {
          root.scrollTop = saved.scrollTop;
          setScrollTop(saved.scrollTop);
          st = saved.scrollTop;
        }
        if (!controlled && saved.activeKey != null) {
          setOwnActive(saved.activeKey);
          onActiveChange?.(saved.activeKey);
        }
      }
    }

    // Record the anchor for the next items change: the first mounted
    // row whose top is at or past the scroll position, with its offset.
    anchorRef.current = null;
    for (let i = view.start, j = 0; i <= view.end && j < els.length; i++, j++) {
      if (layout.prefix[i] >= st) {
        anchorRef.current = { key: els[j].dataset.key, offset: layout.prefix[i] - st };
        break;
      }
    }

    // Window edge reports, edge-triggered: they fire when the mounted
    // range enters an edge zone on scroll or on items change.
    const n = list.length;
    const endHit = n > 0 && view.end >= n - overscan;
    const startHit = n > 0 && view.start <= overscan;
    if (endHit && !prevEndRef.current) onEndReached?.();
    if (startHit && !prevStartRef.current) onStartReached?.();
    prevEndRef.current = endHit;
    prevStartRef.current = startHit;

    // Keep the active row in view when it changes. A row outside the
    // mounted window has no element — scroll by the layout instead.
    const activeIdx = active != null ? layout.keyToIndex.get(active) ?? -1 : -1;
    if (activeIdx >= 0 && prevActiveRef.current !== activeIdx) {
      const el = mountedElsRef.current.get(active);
      if (el) {
        el.scrollIntoView?.({ block: 'nearest' });
      } else {
        const top = layout.prefix[activeIdx];
        const bottom = layout.prefix[activeIdx + 1];
        const view = vh > 0 ? vh : root.clientHeight;
        let target = st;
        if (top < st) target = top;
        else if (bottom > st + view) target = bottom - view;
        else target = top - Math.max(0, (view - (bottom - top)) / 2);
        if (target >= 0 && Math.abs(target - st) > 0.5) {
          root.scrollTop = target;
          setScrollTop(target);
          st = target;
          saveRestore(target, active);
        }
      }
    }
    prevActiveRef.current = activeIdx;
  });

  const rows = [];
  for (let i = view.start; i <= view.end; i++) {
    const item = list[i];
    const k = keyOf(item);
    rows.push(html`<div key=${k} role="listitem" data-windowed-row data-key=${k}
      data-active=${active != null && k === active ? 'true' : undefined}
      onClick=${(ev) => onRowClick(i, ev)}>${renderRow(item, i)}</div>`);
  }

  return html`<div class="windowed-list overflow-y-auto" role="list" aria-label=${ariaLabel} tabindex="0"
    ...${rest} ref=${rootRef} style=${{ height }} onScroll=${onScroll} onKeyDown=${onKeyDown}>
    <div aria-hidden="true" style=${{ height: layout.prefix[view.start] }}></div>
    ${rows}
    <div aria-hidden="true" style=${{ height: layout.total - layout.prefix[view.end + 1] }}></div>
  </div>`;
}
