// Where the selection reply bar goes for one selection. The card is fixed to
// the viewport, so this is pure viewport arithmetic: nothing here reads the
// DOM, which is what makes the pathological cases testable without layout.
//
// The failure it exists to prevent: a width measured before the card's width
// class applied. A `position: fixed` box with `width: auto` shrink-fits to one
// unwrapped quote line — thousands of pixels wide — and the old horizontal
// clamp inverted, so the card landed at a large negative `left`. Here a
// measurement that cannot be this card is refused, and the limits can never
// cross.
export const SELECTION_EDGE = 8;
export const SELECTION_GAP = 8;

// selectionPlacement answers {top, left}, or null when w/h cannot describe the
// card (not positive, or larger than the viewport allows). sel is the
// selection's box and area the transcript column's (null means the viewport);
// w/h are the card's measured box, vw/vh the viewport, coarse the pointer.
export function selectionPlacement({ sel, area, w, h, vw, vh, edge = SELECTION_EDGE, gap = SELECTION_GAP, coarse = false }) {
  if (!(vw > 0) || !(vh > 0) || !(w > 0) || !(h > 0)) return null;
  if (w > vw - 2 * edge || h > vh - 2 * edge) return null;
  const ceiling = Math.max(area?.top ?? 0, 0) + 4;
  const above = sel.top - h - gap;
  const below = sel.bottom + gap;
  const fitsAbove = above >= ceiling;
  const fitsBelow = below + h <= vh - edge;
  let top = coarse ? (fitsBelow || !fitsAbove ? below : above) : (fitsAbove || !fitsBelow ? above : below);
  const topLimit = Math.max(ceiling, vh - h - edge);
  top = Math.min(Math.max(top, ceiling), topLimit);
  const lo = Math.max(area?.left ?? 0, 0) + edge;
  const hi = Math.min(area?.right ?? vw, vw) - w - edge;
  const [minX, maxX] = hi >= lo ? [lo, hi] : [edge, vw - w - edge];
  const left = Math.min(Math.max((sel.left + sel.right) / 2 - w / 2, minX), Math.max(minX, maxX));
  return { top, left: Math.min(Math.max(left, edge), vw - w - edge) };
}

// A passage is kept as text and a place in its message, not only as DOM nodes:
// the transcript redraws a message while the card over it is open (a new ticket,
// a renamed thread, a finished turn), and a redraw empties the range.

// markPassage answers { host, start, raw } for a range inside host: raw is the
// range's own text, start is how many characters of host come before it.
export function markPassage(host, range) {
  const before = range.cloneRange();
  before.selectNodeContents(host);
  before.setEnd(range.startContainer, range.startOffset);
  return { host, start: before.toString().length, raw: range.toString() };
}

// passageIn answers where raw sits in text: at start when it is still there,
// else the nearest other place, or -1.
export function passageIn(text, start, raw) {
  if (text.startsWith(raw, start)) return start;
  let best = -1;
  for (let at = text.indexOf(raw); at >= 0; at = text.indexOf(raw, at + 1)) {
    if (best < 0 || Math.abs(at - start) < Math.abs(best - start)) best = at;
  }
  return best;
}

// findPassage looks a passage up again after a redraw, as { host, start } or
// null. When the message itself was replaced, another one counts only with the
// same text at the same place, newest first: the same words elsewhere are not
// the passage the owner picked.
export function findPassage(root, { host, start, raw }) {
  if (host.isConnected) {
    const at = passageIn(host.textContent, start, raw);
    return at < 0 ? null : { host, start: at };
  }
  const next = [...root.querySelectorAll('[data-quote]')].reverse().find((h) => h.textContent.startsWith(raw, start));
  return next ? { host: next, start } : null;
}

// passageRange is the DOM range over `length` characters of host from start.
export function passageRange(host, start, length) {
  const range = document.createRange();
  const walker = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
  let at = 0;
  let opened = false;
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const end = at + n.data.length;
    if (!opened && start < end) { range.setStart(n, start - at); opened = true; }
    if (opened && start + length <= end) { range.setEnd(n, start + length - at); return range; }
    at = end;
  }
  return null;
}
