// The Board pane's kept slice, both directions: boardSlice turns the
// pane's live state into what the view document carries, and
// sanitizeBoardSlice is the pure restore check — a slice for another
// project or with wrongly-typed fields is dropped, never guessed at.
import { defaultFilters } from './board.js';

const isPlain = (v) => !!v && typeof v === 'object' && !Array.isArray(v);

// sanitizeBoardSlice reads a kept doc.panes.board for the project the pane
// is on. Null means "nothing to restore": not an object, or another
// project's slice — left alone, not migrated. A kept key must match its
// default's JS type: arrays hold strings only, scalars their own type;
// anything else, and any unknown key, is dropped. filters with no kept
// keys is dropped whole.
export function sanitizeBoardSlice(slice, projectId, defaults) {
  if (!isPlain(slice) || slice.projectId !== projectId) return null;
  const out = {};
  if (typeof slice.ticket === 'string' && slice.ticket) out.ticket = slice.ticket;
  if (isPlain(slice.filters)) {
    const kept = {};
    for (const [key, d] of Object.entries(defaults)) {
      const v = slice.filters[key];
      if (Array.isArray(d)) {
        if (Array.isArray(v) && v.every((x) => typeof x === 'string')) kept[key] = [...v];
      } else if (typeof d === 'string' ? typeof v === 'string' : typeof v === typeof d) {
        kept[key] = v;
      }
    }
    if (Object.keys(kept).length) out.filters = kept;
  }
  if (typeof slice.scroll === 'number' && Number.isFinite(slice.scroll) && slice.scroll >= 0) out.scroll = slice.scroll;
  return out;
}

// boardSlice is what the pane writes into r.panes.board's doc form: the
// open ticket's ref only while the detail view is up (the 'new' form is
// never kept), the complete filters only once they differ from the
// defaults, and the scroll only once there is one. Nothing to keep answers
// null so the document omits the slice rather than writing an empty one.
export function boardSlice(projectId, { view, filters, scrollTop } = {}) {
  const f = isPlain(filters) ? filters : defaultFilters();
  const changed = JSON.stringify(f) !== JSON.stringify(defaultFilters());
  const ticket = view?.name === 'ticket' && typeof view.ref === 'string' && view.ref ? view.ref : '';
  const scroll = typeof scrollTop === 'number' && Number.isFinite(scrollTop) && scrollTop > 0 ? scrollTop : 0;
  if (!ticket && !changed && !scroll) return null;
  const out = { projectId };
  if (ticket) out.ticket = ticket;
  if (changed) out.filters = { ...f };
  if (scroll) out.scroll = scroll;
  return out;
}
