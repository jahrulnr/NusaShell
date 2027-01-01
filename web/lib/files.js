// The Files pane's controller: the server-paged listing, the clipboard
// shared by every room, the upload queue, and the file actions. No
// component logic lives here — the pane subscribes to snapshots and
// renders what they say.
//
// Listing pages are 500 rows through api.list; the controller never
// refetches an earlier page, drops answers from a superseded generation,
// deduplicates rows by path, and refreshes by rereading from offset 0 up
// to the rows already held, swapping once. The clipboard, the upload
// queue, and the running action are module state so they survive the
// pane closing and the room changing; the upload queue keeps draining
// either way.
//
// noteFolderChanged is the one "this folder changed" signal: every live
// listing watches, and a file action — create, rename, transfer, delete,
// an upload landing, the editor saving — refreshes every mounted pane
// showing a touched folder. While the upload queue runs the refreshes
// are throttled to one a second; the queue's end sends a final one.
import { api, ApiError, errorText } from './api.js';
import { askConfirm, askNameConflict, emit, toast } from './store.js';

const PAGE = 500;
const CHUNK = 500;

const freshListing = (over = {}) => ({
  status: 'idle', asked: '', path: '', parent: '', roots: [],
  entries: [], total: 0, hasMore: false, nextOffset: 0,
  error: '', pageError: '', loading: false, loadingMore: false, refreshing: false,
  hidden: false, query: '',
  ...over,
});

// Every live listing registers a watcher so noteFolderChanged can find
// the panes showing a folder an action touched.
const folderWatchers = new Set();
// noteFolderChanged refreshes the listings showing any of dirs. Only an
// upload-completion signal ({ upload: true }) throttles — to one refresh
// a second per listing while the queue runs — so a create, rename,
// transfer, delete, or editor save is never swallowed by an upload; the
// queue's end sends a final signal that is the throttled uploads'
// trailing edge, so the last upload always shows.
// container names the one the folders are in, '' for this computer.
export function noteFolderChanged(dirs, { final = false, skip = null, upload = false, container = '' } = {}) {
  const set = new Set((dirs || []).filter(Boolean));
  if (!set.size) return;
  const now = Date.now();
  for (const w of [...folderWatchers]) {
    if (skip && w.owner === skip) continue;
    if (w.container !== container || !set.has(w.path())) continue;
    if (upload && !final && now - w.at < 1000) continue;
    w.at = now;
    w.refresh();
  }
}

// createFileListing is one pane's listing. open() starts a folder (or a
// new filter set) from page 0; loadMore() appends the next page when the
// windowed list reports its end; refresh() quietly rereads from offset 0
// up to the loaded row count and swaps once; loadAll() pages to the end
// for select-all.
export function createFileListing(container = '') {
  const listeners = new Set();
  const pending = new Set();
  let disposed = false;
  let gen = 0;
  let st = freshListing();
  let moreFlight = null;

  const notify = () => { for (const fn of [...listeners]) fn(); };
  const subscribe = (fn) => { listeners.add(fn); return () => listeners.delete(fn); };
  const snapshot = () => st;

  const fetchPage = async (offset, limit = PAGE) => {
    const ac = new AbortController();
    pending.add(ac);
    try {
      return await api.list(st.path || st.asked, {
        q: st.query, hidden: st.hidden, offset, limit, signal: ac.signal, container,
      });
    } finally {
      pending.delete(ac);
    }
  };

  const abortPending = () => {
    gen++;
    for (const ac of pending) ac.abort();
    pending.clear();
  };

  const open = (path, { hidden, query } = {}) => {
    abortPending();
    st = freshListing({
      status: 'loading', asked: path, loading: true,
      hidden: hidden ?? st.hidden, query: query ?? '',
    });
    notify();
    void loadFirst();
  };

  const loadFirst = async () => {
    const g = gen;
    try {
      const res = await fetchPage(0);
      if (g !== gen || disposed) return;
      st = {
        ...st, status: 'ready', loading: false, path: res.path, parent: res.parent,
        roots: res.roots || [], entries: res.entries || [], total: res.total ?? 0,
        hasMore: !!res.hasMore, nextOffset: (res.entries || []).length,
        error: '', pageError: '',
      };
    } catch (e) {
      if (g !== gen || disposed || e?.name === 'AbortError') return;
      st = { ...st, status: 'error', loading: false, error: errorText(e) };
    }
    notify();
  };

  const loadMore = () => {
    if (st.status !== 'ready' || !st.hasMore || st.loadingMore) return moreFlight || Promise.resolve();
    const g = gen;
    st = { ...st, loadingMore: true, pageError: '' };
    notify();
    moreFlight = (async () => {
      try {
        const res = await fetchPage(st.nextOffset);
        if (g !== gen || disposed) return;
        const got = res.entries || [];
        // Offset paging over a folder that changed mid-scroll can hand
        // the same path twice; rows are keyed by path, so a repeat is
        // dropped — the offset still advances by what the server sent.
        const seen = new Set(st.entries.map((e) => e.path));
        const fresh = got.filter((e) => !seen.has(e.path) && seen.add(e.path));
        st = {
          ...st, loadingMore: false,
          entries: st.entries.concat(fresh),
          total: res.total ?? st.total, hasMore: !!res.hasMore,
          nextOffset: st.nextOffset + got.length,
        };
      } catch (e) {
        if (g !== gen || disposed) return;
        if (e?.name === 'AbortError') { st = { ...st, loadingMore: false }; notify(); return; }
        st = { ...st, loadingMore: false, pageError: errorText(e) };
      }
      notify();
    })().finally(() => { moreFlight = null; });
    return moreFlight;
  };

  // refresh rereads from offset 0 until it covers the rows already held
  // (or the folder ends), then swaps once — scroll, selection, and the
  // active row survive because rows are keyed by path. An empty folder
  // still reads its first page so new files appear. A page that was in
  // flight when the refresh started is asked for again after the swap,
  // and a failed refresh only replaces the folder on a 404/403 — any
  // other failure keeps the rows and toasts.
  const refresh = async () => {
    if (st.status !== 'ready') {
      if (st.asked && st.status !== 'idle') open(st.asked, { hidden: st.hidden, query: st.query });
      return;
    }
    const g = ++gen;
    const interrupted = st.loadingMore;
    for (const ac of pending) ac.abort();
    pending.clear();
    // At least one full page: a refresh that only rereads the rows held
    // can leave a shrunken-then-regrown folder's tail unloaded with no
    // scrollbar to reach it.
    const want = Math.max(st.entries.length, PAGE);
    st = { ...st, refreshing: true, loadingMore: false };
    notify();
    const fresh = [];
    const seenRefresh = new Set();
    let offset = 0;
    let last = null;
    try {
      for (;;) {
        const remaining = want - fresh.length;
        const limit = remaining > 0 ? Math.min(PAGE, remaining) : (fresh.length === 0 ? PAGE : 0);
        if (limit === 0) break;
        const res = await fetchPage(offset, limit);
        if (g !== gen || disposed) return;
        last = res;
        const got = res.entries || [];
        // Pages of a folder that changed mid-refresh can repeat a path —
        // rows are keyed by path, so a repeat is dropped.
        for (const e of got) {
          if (!seenRefresh.has(e.path)) { seenRefresh.add(e.path); fresh.push(e); }
        }
        offset += got.length;
        if (!res.hasMore || fresh.length >= want || got.length === 0) break;
      }
    } catch (e) {
      if (g !== gen || disposed || e?.name === 'AbortError') return;
      if (e?.status === 404 || e?.status === 403) {
        st = { ...st, refreshing: false, status: 'error', error: errorText(e) };
      } else {
        st = { ...st, refreshing: false };
        toast(errorText(e), 'error');
      }
      notify();
      return;
    }
    if (g !== gen || disposed || !last) return;
    st = {
      ...st, refreshing: false, loadingMore: false,
      path: last.path || st.path, parent: last.parent ?? st.parent, roots: last.roots || st.roots,
      entries: fresh, total: last.total ?? st.total, hasMore: !!last.hasMore,
      nextOffset: offset, error: '', pageError: '',
    };
    notify();
    if (interrupted && st.hasMore) void loadMore();
  };

  // setHidden and setQuery change a server filter: the rows already held
  // stay up until the reread lands, so typing never flashes a skeleton.
  // An unchanged value is a no-op — mounting a pane or landing on a
  // folder must not reread what is already asked.
  const setHidden = (hidden) => {
    if (st.status === 'idle') return;
    hidden = !!hidden;
    if (st.hidden === hidden) return;
    st.hidden = hidden;
    void refresh();
  };
  const setQuery = (query) => {
    if (st.status === 'idle') return;
    if (st.query === query) return;
    st.query = query;
    void refresh();
  };

  // loadAll pages to the end — select-all's "Selecting…" state. It waits
  // for a page already in flight instead of answering half-loaded. A
  // page that fails toasts and answers null (select nothing); a folder
  // or filter that changed meanwhile drops the result the same way.
  const loadAll = async () => {
    const g = gen;
    const p = st.path, q = st.query, h = st.hidden;
    for (;;) {
      if (st.status !== 'ready') return null;
      if (st.pageError) { toast(st.pageError, 'error'); return null; }
      if (st.loadingMore) { await moreFlight; continue; }
      if (!st.hasMore) break;
      const before = st.entries.length;
      await loadMore();
      if (st.entries.length === before && !st.loadingMore && !st.pageError) break;
    }
    if (g !== gen || st.path !== p || st.query !== q || st.hidden !== h) return null;
    return st.entries;
  };

  const dispose = () => { disposed = true; abortPending(); folderWatchers.delete(watcher); listeners.clear(); };

  // Named handle, not api — the module import of the same name is what
  // fetchPage calls.
  const handle = { subscribe, snapshot, open, loadMore, refresh, setHidden, setQuery, loadAll, dispose };
  // The watcher answers the folder this listing shows — nothing while it
  // is still loading its first page, so a signal cannot restart it.
  const watcher = {
    owner: handle, at: 0,
    path: () => (st.status === 'ready' ? st.path : st.status === 'error' ? st.asked : ''),
    container,
    refresh: () => { void refresh(); },
  };
  folderWatchers.add(watcher);

  return handle;
}

// ---------- clipboard (shared by every room's pane) ----------

const fileUi = {
  clipboard: { action: '', paths: [], kinds: {}, from: '', container: '' },
  uploads: { items: [], active: false },
  // action is the transfer or delete in flight — { verb, count, ac } —
  // what the work bar's Cancel aborts.
  action: null,
};
const uiListeners = new Set();
const notifyUi = () => { for (const fn of [...uiListeners]) fn(); };
export const subscribeFiles = (fn) => { uiListeners.add(fn); return () => uiListeners.delete(fn); };
// A fresh object per snapshot: the pane's setState must see a new
// reference or Preact can skip the render and the bars never update.
export const filesSnapshot = () => ({ ...fileUi });

export function setClipboard(action, paths, kinds = {}, from = '', container = '') {
  fileUi.clipboard = { action, paths: [...paths], kinds: { ...kinds }, from, container };
  notifyUi();
}
export function clearClipboard() {
  fileUi.clipboard = { action: '', paths: [], kinds: {}, from: '', container: '' };
  notifyUi();
}
// dropClipboardPaths forgets clipboard entries the server says are gone.
export function dropClipboardPaths(gone) {
  const c = fileUi.clipboard;
  if (!c.paths.length) return;
  const drop = new Set(gone);
  const paths = c.paths.filter((p) => !drop.has(p));
  if (paths.length !== c.paths.length) {
    fileUi.clipboard = { ...c, paths, kinds: Object.fromEntries(Object.entries(c.kinds).filter(([p]) => !drop.has(p))) };
    notifyUi();
  }
}

export const baseName = (p) => String(p || '').split(/[\\/]/).pop() || p;
export const dirName = (p) => baseName(String(p || '').replace(/[\\/]+$/, '')) || p;
// dirOf is the folder a path sits in — what noteFolderChanged watches.
// The root survives: '/x' is '/', 'C:\x' is 'C:\'.
export const dirOf = (path) => {
  const s = String(path || '').replace(/[\\/]+$/, '');
  const i = Math.max(s.lastIndexOf('/'), s.lastIndexOf('\\'));
  if (i < 0) return '';
  if (i === 0) return s[0];
  if (i === 2 && /^[A-Za-z]:$/.test(s.slice(0, 2))) return s.slice(0, 3);
  return s.slice(0, i);
};
export const fmtSize = (n) => (n == null ? '' : n < 1024 ? n + ' B' : n < 1 << 20 ? (n / 1024).toFixed(1) + ' KB' : (n / (1 << 20)).toFixed(1) + ' MB');

// DROPPED_FOLDER_TEXT is what a drop holding a directory says: the folder
// itself cannot come in, the files inside it can. Every drop target that
// takes OS files says the same thing.
export const DROPPED_FOLDER_TEXT = "Folders can't be uploaded. Drop the files inside instead.";

// collectDropped reads an OS file drop: real files become upload pairs,
// directories are skipped and reported so the caller can say why.
export function collectDropped(dt) {
  const files = [];
  let skippedDir = false;
  const items = [...(dt?.items || [])];
  if (items.length) {
    for (const it of items) {
      if (it.kind === 'string') continue;
      const entry = it.webkitGetAsEntry?.();
      if (entry?.isDirectory) { skippedDir = true; continue; }
      const f = it.getAsFile?.();
      if (f) files.push({ name: f.name, file: f });
    }
  } else {
    for (const f of [...(dt?.files || [])]) files.push({ name: f.name, file: f });
  }
  return { files, skippedDir };
}

// ---------- running action (transfer / delete) ----------

const setAction = (verb, count, ac) => { fileUi.action = { verb, count, ac }; notifyUi(); };
const clearAction = () => { if (fileUi.action) { fileUi.action = null; notifyUi(); } };
// cancelFileAction is the work bar's Cancel: the request's AbortError
// ends the action, and the touched folders refresh either way.
export function cancelFileAction() { fileUi.action?.ac?.abort(); }

// busyAction refuses a second transfer or delete while one runs: the
// action slot is global, so a second would overwrite the first's Cancel.
// Uploads have their own queue and are not blocked.
export function busyAction() {
  if (!fileUi.action) return false;
  toast('Wait for the current file action to finish.');
  return true;
}

// fileErrorText words a file failure for the owner — an ApiError or a
// FileResult { code, detail, path } — by the server's stable code, never
// by matching its text. name defaults to the failure path's base name.
export function fileErrorText(e, name) {
  const label = name || baseName(e?.path || '') || 'this item';
  switch (e?.code) {
    case 'name_exists': return `“${label}” already exists here.`;
    case 'access_denied': return `You do not have permission to do this with “${label}”.`;
    case 'not_found': return `“${label}” no longer exists.`;
    case 'no_space': return 'The disk is full.';
    case 'protected_path': return `“${label}” is protected and cannot be changed here.`;
    case 'unsupported_file': return `“${label}” is not a regular file or folder.`;
    case 'not_text': return `“${label}” is not a text file.`;
    case 'folder_conflict': return "A folder can't be replaced. Use Keep both, or rename one of them.";
    case 'source_kept': return `“${label}” was copied, but the original could not be removed.`;
    default:
      if (typeof e === 'string') return e;
      return e?.detail || e?.message || 'Something went wrong.';
  }
}

// openFileInBrowser sends the file to the thread's browser as a document
// tab and brings the Browser pane forward — the same open a link in the
// thread gets. Only a saved thread has a browser, so a draft room answers
// false without a request.
export async function openFileInBrowser(r, path) {
  if (!r?.id || !path) return false;
  try {
    await api.newBrowserTab(r.id, null, true, path);
  } catch (e) {
    toast(errorText(e), 'error');
    return false;
  }
  r.pane = 'browser';
  r.paneLast = 'browser';
  emit();
  return true;
}

// conflictInfo words the 409 the same for transfers and uploads.
function conflictInfo({ kind, paths, dir, kinds, more }) {
  const one = paths.length === 1;
  const allFolders = !!kinds && paths.every((p) => kinds[p] === 'folder');
  return {
    kind,
    title: one ? `“${baseName(paths[0])}” already exists` : 'Some names already exist',
    body: one ? `“${dirName(dir)}” already has something with this name.` : `“${dirName(dir)}” already has some of these names.`,
    canReplace: !allFolders,
    multiple: !one,
    more: !!more,
  };
}

// ---------- transfers (copy / move / paste / drag) ----------

// transferChunked runs a transfer in 500-path chunks, one after another,
// stopping at the first failure. onConflict starts 'fail' — the server's
// precheck answers 409 before anything moves — and a name_exists answer
// upgrades it for this and every remaining chunk.
// Answers { done, failed, cancelled, usedConflict } or throws the
// request-level ApiError that is not a conflict.
async function transferChunked(action, paths, dir, kinds, signal, container) {
  const done = [];
  let failed = null;
  let cancelled = false;
  let answer = null;
  for (let i = 0; i < paths.length && !cancelled && !failed; i += CHUNK) {
    if (signal?.aborted) { cancelled = true; break; }
    const chunk = paths.slice(i, i + CHUNK);
    for (;;) {
      try {
        const res = await api.transferEntries(action, chunk, dir, answer || 'fail', { signal, container });
        done.push(...(res.done || []));
        failed = res.failed || null;
        break;
      } catch (e) {
        // A cancel ends the action but keeps what already landed; the
        // aborted chunk's own result is unknown, so both folders
        // refresh either way.
        if (e?.name === 'AbortError' || signal?.aborted) { cancelled = true; break; }
        if (e instanceof ApiError && e.status === 409 && e.code === 'name_exists' && !answer) {
          const r = await askNameConflict(conflictInfo({ kind: 'transfer', paths, dir, kinds }));
          // A cancel that landed while the question was open must not
          // send the chunk anyway.
          if (signal?.aborted || r.choice === 'cancel') { cancelled = true; break; }
          answer = r.choice;
          continue;
        }
        if (e instanceof ApiError && e.code === 'folder_conflict') {
          failed = { path: chunk[0], code: 'folder_conflict' };
          break;
        }
        throw e;
      }
    }
  }
  return { done, failed, cancelled, usedConflict: !!answer };
}

const reportTransfer = ({ done, failed }, total) => {
  if (failed) {
    const text = fileErrorText(failed);
    toast(done.length ? `Done with ${done.length} of ${total}. ${text}` : text, 'error');
  }
};

// moveEntries copies or moves paths into dir and reports. A move into
// the folder it came from is a no-op. A move earns the toast with Undo —
// the result paths go back to srcDir with onConflict fail — counting
// only the entries whose path actually changed, and never after a
// conflict answer renamed or replaced something, where undo cannot
// promise the old names back.
export async function moveEntries({ action, paths, dir, srcDir, kinds, container = '' }) {
  if (action === 'move' && srcDir && srcDir === dir) {
    return { done: [], failed: null, cancelled: false, noOp: true };
  }
  if (busyAction()) return { done: [], failed: null, cancelled: true, refused: true };
  const ac = new AbortController();
  setAction(action === 'copy' ? 'copy' : 'move', paths.length, ac);
  let res;
  try {
    res = await transferChunked(action, paths, dir, kinds, ac.signal, container);
  } catch (e) {
    clearAction();
    noteFolderChanged([srcDir, dir].filter(Boolean), { container });
    throw e;
  }
  clearAction();
  noteFolderChanged([srcDir, dir].filter(Boolean), { container });
  if (res.cancelled) return res;
  reportTransfer(res, paths.length);
  if (action === 'move') {
    // done is a prefix of paths in order, so index i pairs a result with
    // its source; only a result whose path differs is a real move.
    const changed = res.done.filter((d, i) => d.path !== paths[i]);
    if (changed.length && !res.usedConflict) {
      const label = changed.length === 1 ? `“${changed[0].name}”` : `${changed.length} items`;
      const back = changed.map((d) => d.path);
      toast(`Moved ${label} to “${dirName(dir)}”.`, 'info', 8000, {
        label: 'Undo',
        run: () => {
          void transferChunked('move', back, srcDir, null, null, container)
            .then((u) => { reportTransfer(u, back.length); noteFolderChanged([srcDir, dir].filter(Boolean), { container }); })
            .catch((e) => toast(fileErrorText(e), 'error'));
        },
      });
    }
  }
  return res;
}

// pasteClipboard transfers the shared clipboard into dir: a cut empties
// it, a copy keeps it for the next paste. The server consumes sources in
// order and done is a prefix, so what a partial move leaves starts at
// the first source that did not land — the failed path stays unless it
// is gone for good, and a copy drops a source that answers not_found.
// A container and this computer are two machines: nothing is pasted from one
// into the other.
export async function pasteClipboard(dir, container = '') {
  const c = fileUi.clipboard;
  if (!c.paths.length) return null;
  if (c.container !== container) {
    toast('These files are on another machine. Download them there and upload them here.', 'error');
    return null;
  }
  const action = c.action === 'move' ? 'move' : 'copy';
  const res = await moveEntries({ action, paths: c.paths, dir, srcDir: c.from || dir, kinds: c.kinds, container });
  // A cancelled or refused move still drops what landed: done is a
  // prefix of the asked paths, so the clipboard keeps exactly the rest.
  if (!res || res.noOp) return res;
  if (action === 'copy') {
    if (res.failed?.code === 'not_found' && res.failed.path) dropClipboardPaths([res.failed.path]);
    return res;
  }
  const rest = c.paths.slice(res.done.length);
  // not_found is gone for good; source_kept already landed its copy at
  // the destination — pasting it again would make a second one.
  const drop = res.failed?.code === 'not_found' || res.failed?.code === 'source_kept' ? res.failed.path : '';
  const keep = rest.filter((p) => p !== drop);
  if (keep.length === c.paths.length) return res;
  if (!keep.length) { clearClipboard(); return res; }
  fileUi.clipboard = {
    ...c, paths: keep,
    kinds: Object.fromEntries(Object.entries(c.kinds).filter(([p]) => keep.includes(p))),
  };
  notifyUi();
  return res;
}

// ---------- delete ----------

// deletePass trashes paths — or removes them for good when permanent —
// in chunks, stopping at the first failure. It reports, it does not
// toast: the caller speaks once for the whole action.
async function deletePass(paths, permanent, signal, container) {
  const done = [];
  let failed = null;
  let cancelled = false;
  for (let i = 0; i < paths.length && !failed && !cancelled; i += CHUNK) {
    if (signal?.aborted) { cancelled = true; break; }
    const chunk = paths.slice(i, i + CHUNK);
    try {
      const res = await api.deleteEntries(chunk, permanent, { signal, container });
      done.push(...(res.done || []));
      failed = res.failed || null;
    } catch (e) {
      if (e?.name === 'AbortError') { cancelled = true; break; }
      failed = { path: chunk[0], code: e?.code || 'internal', detail: errorText(e) };
    }
  }
  return { done, failed, cancelled };
}

// deleteFiles trashes paths in chunks. A trash_unavailable answer asks
// the permanent question for what is left; gone paths leave the
// clipboard. Only done paths and not_found failures count as gone — a
// refused or failed path stays. One report, one folder-change signal.
export async function deleteFiles(paths, { permanent = false, container = '' } = {}) {
  if (busyAction()) return { done: [], failed: null, cancelled: true, refused: true };
  const ac = new AbortController();
  setAction('delete', paths.length, ac);
  const res = await deletePass(paths, permanent, ac.signal, container);
  if (!res.cancelled && !permanent && res.failed?.code === 'trash_unavailable') {
    const landed = new Set(res.done.map((d) => d.path));
    const left = paths.filter((p) => !landed.has(p));
    const one = left.length === 1;
    const ok = await askConfirm({
      title: one ? `Delete “${baseName(left[0])}” permanently?` : `Delete ${left.length} items permanently?`,
      body: 'There is no trash for this place. This cannot be undone.',
      confirm: 'Delete permanently', danger: true,
    });
    // A cancel that landed while the question was open ends the action.
    if (ac.signal.aborted) {
      res.cancelled = true;
      res.failed = null;
    } else if (ok && left.length) {
      const res2 = await deletePass(left, true, ac.signal, container);
      res.done.push(...res2.done);
      res.failed = res2.failed;
      res.cancelled = res2.cancelled;
    } else if (!ok) {
      res.failed = null;
    }
  }
  clearAction();
  noteFolderChanged([...new Set(paths.map(dirOf))], { container });
  // Done paths and not_found failures are gone either way — a cancelled
  // action still drops them from the clipboard.
  const gone = res.done.map((d) => d.path);
  if (res.failed?.code === 'not_found' && res.failed.path) gone.push(res.failed.path);
  dropClipboardPaths(gone);
  if (res.cancelled) return { done: res.done, failed: null, cancelled: true };
  if (res.failed) {
    const text = fileErrorText(res.failed);
    toast(res.done.length ? `Done with ${res.done.length} of ${paths.length}. ${text}` : text, 'error');
  }
  return { done: res.done, failed: res.failed };
}

// ---------- upload queue ----------

// One upload at a time; the queue lives here so it drains on when the
// pane closes or the room changes. beforeunload guards the page while
// anything is queued or in flight.
const uploads = { items: [], active: false };
fileUi.uploads = uploads;
let uploadBatch = 0;

if (typeof window !== 'undefined') {
  window.addEventListener('beforeunload', (e) => {
    if (uploads.items.length || fileUi.action) { e.preventDefault(); e.returnValue = ''; }
  });
}

let progressAt = 0;
const notifyProgress = () => {
  const now = Date.now();
  if (now - progressAt < 100) return;
  progressAt = now;
  notifyUi();
};

// enqueueUploads queues { name, file } pairs into dir — one call is one
// batch, which is what "do the same for the rest" scopes to.
export function enqueueUploads(dir, files, container = '') {
  const batch = ++uploadBatch;
  let id = 0;
  for (const f of files) {
    uploads.items.push({ id: ++id, batch, dir, container, name: f.name, file: f.file, progress: 0, status: 'queued', ac: null });
  }
  notifyUi();
  void pumpUploads();
}

async function pumpUploads() {
  if (uploads.active) return;
  uploads.active = true;
  notifyUi();
  const touched = new Map(); // container → folders
  // remembered is the conflict answer "do the same for the rest" gave —
  // it applies only inside the batch that was dropped together.
  let remembered = null;
  let rememberedBatch = null;
  try {
    for (;;) {
      const item = uploads.items.find((i) => i.status === 'queued');
      if (!item) break;
      if (item.batch !== rememberedBatch) { remembered = null; rememberedBatch = item.batch; }
      item.status = 'uploading';
      item.ac = new AbortController();
      const waiting = uploads.items.filter((i) => i.status === 'queued' && i.batch === item.batch).length;
      let choice = remembered || 'fail';
      let done = false;
      for (;;) {
        // A cancel that landed while the conflict question was open
        // must not upload anyway.
        if (item.ac.signal.aborted) break;
        try {
          await api.uploadEntry(item.dir, item.name, choice, item.file, {
            onProgress: (p) => { item.progress = p; notifyProgress(); },
            signal: item.ac.signal, container: item.container,
          });
          uploads.items = uploads.items.filter((i) => i !== item);
          if (!touched.has(item.container)) touched.set(item.container, new Set());
          touched.get(item.container).add(item.dir);
          // Only upload landings throttle; every other folder signal
          // goes out at once.
          noteFolderChanged([item.dir], { upload: true, container: item.container });
          notifyUi();
          done = true;
          break;
        } catch (e) {
          if (e?.name === 'AbortError') break;
          if (e instanceof ApiError && e.status === 409 && e.code === 'name_exists' && choice === 'fail') {
            const r = await askNameConflict(conflictInfo({
              kind: 'upload', paths: [item.dir + '/' + item.name], dir: item.dir, more: waiting > 0,
            }));
            if (item.ac.signal.aborted) break;
            if (r.choice === 'cancel') {
              uploads.items = uploads.items.filter((i) => i !== item);
              notifyUi();
              done = true;
              break;
            }
            choice = r.choice;
            if (r.all) remembered = r.choice;
            continue;
          }
          if (e instanceof ApiError && e.code === 'folder_conflict') {
            toast(fileErrorText(e), 'error');
          } else {
            toast(`Could not upload “${item.name}”: ${fileErrorText(e, item.name)}`, 'error');
          }
          uploads.items = uploads.items.filter((i) => i !== item);
          notifyUi();
          done = true;
          break;
        }
      }
      // An abort drops this file and the pump keeps going: files queued
      // since the cancel still upload.
      uploads.items = uploads.items.filter((i) => i !== item);
      item.ac = null;
      notifyUi();
      if (!done) continue;
    }
  } finally {
    uploads.active = false;
    for (const i of uploads.items) i.ac?.abort();
    notifyUi();
    for (const [container, dirs] of touched) noteFolderChanged([...dirs], { final: true, container });
  }
}

// cancelUploads aborts the file in flight and drops the rest; the
// in-flight request's AbortError ends it, and files queued after still
// drain on the next pump.
export function cancelUploads() {
  for (const i of uploads.items) i.ac?.abort();
  uploads.items = [];
  notifyUi();
}
