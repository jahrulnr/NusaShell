// Thread search: the sidebar's query goes to the server, which owns title
// matching and ranking (GET /api/conversations?q=). Answers live in their
// own slice — state.threadSearch — and never merge into the paged
// unfiltered list (state.convs). A newer query makes an older response
// stale: the slice's q is the generation check, so a late answer for a
// query the owner already replaced drops instead of overwriting.
import { state, emit, toast } from './store.js';
import { api, errorText } from './api.js';

const PAGE = 30;
let timer;

const trimmed = (q) => String(q || '').trim();

// searchThreadsSoon is the input's debounce: 250 ms of quiet before the
// request fires. An empty trimmed query resets the slice at once — clearing
// restores the unfiltered list without waiting.
export function searchThreadsSoon(q) {
  clearTimeout(timer);
  const query = trimmed(q);
  if (!query) { resetThreadSearch(); return; }
  timer = setTimeout(() => searchThreads(query), 250);
}

export function resetThreadSearch() {
  clearTimeout(timer);
  const s = state.threadSearch;
  if (s.status === 'idle' && !s.rows.length && !s.q) return;
  Object.assign(s, { q: '', status: 'idle', rows: [], total: 0, hasMore: false, more: false, error: null });
  emit();
}

// searchThreads asks for one page of matches; more appends the next page at
// the offset the held rows already cover, with the same query.
export async function searchThreads(q, more = false) {
  const query = trimmed(q);
  const s = state.threadSearch;
  if (!query) { resetThreadSearch(); return; }
  if (more) {
    if (s.more || !s.hasMore) return;
    s.more = true;
  } else {
    Object.assign(s, { q: query, status: 'loading', rows: [], total: 0, hasMore: false, error: null });
  }
  emit();
  try {
    const page = await api.conversations(more ? s.rows.length : 0, PAGE, { q: query });
    if (s.q !== query) return;
    const rows = more ? [...s.rows, ...page.data.filter((x) => !s.rows.some((y) => y.id === x.id))] : page.data;
    Object.assign(s, { rows, total: page.page.total, hasMore: rows.length < page.page.total, status: 'ready', error: null });
    emit();
  } catch (err) {
    if (s.q !== query) return;
    if (more) toast(errorText(err), 'error');
    else Object.assign(s, { status: 'error', error: errorText(err) });
    emit();
  } finally {
    if (s.q === query) { s.more = false; emit(); }
  }
}
