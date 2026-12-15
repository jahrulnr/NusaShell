// The one payload a drag inside the app carries. Each kind has its own MIME
// type, so a dragover can decide from dataTransfer.types alone: browsers hide
// the data until the drop.
export const DRAG_PREFIX = 'application/x-nusashell-drag+';
export const DRAG_KINDS = ['conversation', 'project', 'file', 'folder', 'ticket', 'browser_tab', 'skill', 'mcp', 'memory', 'automation'];
export const dragMime = (kind) => DRAG_PREFIX + kind;

// dragKind is the kind a drag carries, read from its types. It is the only
// thing a dragover may look at: getData is empty until the drop.
export function dragKind(dt) {
  const type = [...(dt?.types || [])].find((t) => t.startsWith(DRAG_PREFIX));
  return type ? type.slice(DRAG_PREFIX.length) : '';
}

// setDrag writes the candidate under its kind's own type. Only a thread may
// move as well as copy: it can change project, the rest only name a selection.
export function setDrag(e, candidate) {
  const { kind, id, name, detail, label, url } = candidate;
  e.dataTransfer.setData(dragMime(kind), JSON.stringify({ kind, id, name, detail, label, url }));
  e.dataTransfer.effectAllowed = kind === 'conversation' ? 'copyMove' : 'copy';
}

// readDrag is the candidate a drop carries, or null for a drag this app did not
// start and a payload that does not name one.
export function readDrag(dt) {
  const kind = dragKind(dt);
  if (!kind) return null;
  let c;
  try { c = JSON.parse(dt.getData(dragMime(kind))); } catch { return null; }
  if (c?.kind !== kind || !c.id) return null;
  const out = { kind, id: c.id, name: c.name || '', detail: c.detail || '' };
  if (c.label) out.label = c.label;
  if (c.url) out.url = c.url;
  return out;
}
