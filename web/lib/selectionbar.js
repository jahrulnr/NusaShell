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
