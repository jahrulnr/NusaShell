// The one payload a drag inside the app carries. Each kind has its own MIME
// type, so a dragover can decide from dataTransfer.types alone: browsers hide
// the data until the drop.
export const DRAG_PREFIX = 'application/x-nusashell-drag+';
export const DRAG_KINDS = ['conversation', 'project', 'file', 'folder', 'ticket', 'browser_tab', 'skill', 'mcp', 'memory', 'automation'];
export const dragMime = (kind) => DRAG_PREFIX + kind;
// DRAG_MAX is how many items one drop may carry. Past it the drop inserts
// nothing: the folder is the drag that names many at once.
export const DRAG_MAX = 20;
// DRAG_MAX_TEXT is what a drop past the cap says.
export const DRAG_MAX_TEXT = `Drop at most ${DRAG_MAX} items at once. For more, drop their folder.`;

// dragKind is the kind a drag carries, read from its types. It is the only
// thing a dragover may look at: getData is empty until the drop.
export function dragKind(dt) {
  const type = [...(dt?.types || [])].find((t) => t.startsWith(DRAG_PREFIX));
  return type ? type.slice(DRAG_PREFIX.length) : '';
}

// setDrag writes the candidate under its kind's own type. A thread may
// move as well as copy (it changes project), and so may a Files pane row
// (it moves inside the filesystem — notePaneDrag runs before this on
// dragstart); every other drag only names a selection. also carries the
// rest of a multi-row drag — each entry keeps only kind, id, name and
// detail — and rides the payload only when there are some.
export function setDrag(e, candidate, also = []) {
  const { kind, id, name, detail, label, url } = candidate;
  const payload = { kind, id, name, detail, label, url };
  const rest = (also || []).filter((c) => c && c.id)
    .map((c) => ({ kind: c.kind, id: c.id, name: c.name || '', detail: c.detail || '' }));
  if (rest.length) payload.also = rest;
  e.dataTransfer.setData(dragMime(kind), JSON.stringify(payload));
  const movable = kind === 'conversation' || ((kind === 'file' || kind === 'folder') && !!paneDragInfo());
  e.dataTransfer.effectAllowed = movable ? 'copyMove' : 'copy';
}

// readDrag is the candidate a drop carries, or null for a drag this app did not
// start and a payload that does not name one. also is the rest of a
// multi-row drag: only files and folders with an id survive, since that is
// the one drag a surface offers several of.
export function readDrag(dt) {
  const kind = dragKind(dt);
  if (!kind) return null;
  let c;
  try { c = JSON.parse(dt.getData(dragMime(kind))); } catch { return null; }
  if (c?.kind !== kind || !c.id) return null;
  const out = { kind, id: c.id, name: c.name || '', detail: c.detail || '' };
  if (c.label) out.label = c.label;
  if (c.url) out.url = c.url;
  const also = (Array.isArray(c.also) ? c.also : [])
    .filter((x) => x && (x.kind === 'file' || x.kind === 'folder') && x.id)
    .map((x) => ({ kind: x.kind, id: x.id, name: x.name || '', detail: x.detail || '' }));
  if (also.length) out.also = also;
  return out;
}

// A file or folder drag that started inside a Files pane records every
// path it carries here — the row's own selection — so a drop on a folder
// row can move them all while the composer still gets the one candidate
// setDrag wrote. Module state, set on dragstart and cleared on dragend;
// only a drag that started in a pane counts.
let paneDrag = null;
export function notePaneDrag(info) { paneDrag = info; }
export function clearPaneDrag() { paneDrag = null; }
export function paneDragInfo() { return paneDrag; }
