// A thread's view, kept on the server: the unsent draft (its text, the
// references in it, the quotes riding above it, the files ready to go), the
// side pane, and the closed questions the owner dismissed, so a reload —
// or the same thread on another device — opens where the owner left it.
// The fresh room's view is the composer of a thread not started yet.
import { api } from './api.js';
import { state, subscribe, emit } from './store.js';
import { DISMISSED_MAX } from './turn.js';
import { liveReferences } from './references.js';
import { placeParams } from './place.js';
import { defaultFilters } from './board.js';
import { boardSlice, sanitizeBoardSlice } from './board-pane-state.js';

const SAVE_DELAY = 700;
// The side pane covers the whole screen below this width, so a pane left
// open on a desktop is not reopened over a phone's transcript.
const WIDE = '(min-width: 1024px)';
// A kept commit-message draft is cut here, at save time — the input is
// never refused, only what the view document carries is bounded.
export const PANE_MESSAGE_MAX = 4000;

// viewOf is what a room keeps: only what can be restored as it was.
// Uploading or failed files are left out — the bytes never reached the
// server, so another page could not send them.
export function viewOf(r) {
  const doc = {};
  if (r.draft) doc.draft = r.draft;
  const refs = liveReferences(r.draft, r.refs);
  if (refs.length) doc.refs = refs;
  if (r.quotes.length) doc.quotes = r.quotes.map(({ key, text, reply, from }) => ({ key, text, reply, from }));
  const files = r.files.filter((f) => f.status === 'ready').map((f) => (f.pickId
    ? { key: f.key, pickId: f.pickId, marker: f.marker, comment: f.comment, screenshot: f.screenshot, kind: f.kind, label: f.label, name: f.name }
    : { key: f.key, id: f.id, name: f.name, size: f.size, mediaType: f.mediaType }));
  if (files.length) doc.files = files;
  // A pane kept from a wide screen but not opened on this narrow one is
  // still kept, so a phone does not close it for the desktop.
  const pane = r.pane === undefined ? r.paneKept : r.pane;
  if (pane) doc.pane = pane;
  if (r.paneLast) doc.lastPane = r.paneLast;
  if (r.browserUrl) doc.browserUrl = r.browserUrl;
  // The side panes' kept slices (r.panes, WebUI-owned): a folder with its
  // dotfile toggle, a repository root with its commit-message draft. An
  // empty slice is omitted rather than written empty, so a room that never
  // opened those tabs keeps the document it had.
  const panes = {};
  const pf = r.panes?.files;
  if (pf && typeof pf === 'object' && typeof pf.path === 'string' && pf.path) {
    panes.files = { path: pf.path, hidden: pf.hidden === true };
  }
  const pg = r.panes?.git;
  if (pg && typeof pg === 'object') {
    const git = {};
    if (typeof pg.root === 'string' && pg.root) git.root = pg.root;
    if (typeof pg.message === 'string' && pg.message) git.message = pg.message.slice(0, PANE_MESSAGE_MAX);
    if (git.root !== undefined || git.message !== undefined) panes.git = git;
  }
  // The board slice is derived at write time: r.panes.board holds the
  // pane's live state and boardSlice decides what the document keeps —
  // nothing worth restoring answers null and the key is omitted.
  const bb = r.panes?.board;
  if (bb && typeof bb === 'object') {
    const board = boardSlice(bb.projectId, bb);
    if (board) panes.board = board;
  }
  if (panes.files || panes.git || panes.board) doc.panes = panes;
  // The closed questions the owner dismissed ride the same document, so a
  // reload or another device does not ask them again.
  if (r.dismissedAsks?.length) doc.dismissedAsks = r.dismissedAsks;
  return doc;
}

// applyView fills a room from a kept view. What the owner already did in
// this page wins: a draft typed before the view arrived is not replaced,
// and a pane they opened or closed stays as they set it.
export function applyView(r, doc, wide = true) {
  if (!doc || typeof doc !== 'object') return;
  if (!r.draft && !r.files.length && !r.quotes.length) {
    r.draft = typeof doc.draft === 'string' ? doc.draft : '';
    r.refs = Array.isArray(doc.refs) ? liveReferences(r.draft, doc.refs) : [];
    r.quotes = Array.isArray(doc.quotes) ? doc.quotes.filter((q) => q && typeof q.text === 'string') : [];
    r.files = Array.isArray(doc.files) ? doc.files.filter((f) => f && (f.id || f.pickId)).map((f) => ({ ...f, status: 'ready' })) : [];
    if (r.draft) r.caret = r.draft.length;
  }
  if (r.pane === undefined && typeof doc.pane === 'string') {
    if (wide) r.pane = doc.pane;
    else r.paneKept = doc.pane;
  }
  if (r.paneLast === undefined && typeof doc.lastPane === 'string') r.paneLast = doc.lastPane;
  if (!r.browserUrl && typeof doc.browserUrl === 'string') r.browserUrl = doc.browserUrl;
  // The panes slices restore on their own guard: once r.panes exists —
  // restored or written in this page — it always wins over the kept copy.
  if (r.panes === undefined && doc.panes && typeof doc.panes === 'object' && !Array.isArray(doc.panes)) {
    r.panes = paneSlices(doc.panes, paneProjectId(r));
  }
  // Dismissed questions merge rather than replace, outside the draft
  // guard: what this page already dismissed — or another device did —
  // unions with the kept ids, kept first and the room's own after, deduped
  // and bounded the way dismissAsk keeps them.
  if (Array.isArray(doc.dismissedAsks)) {
    const kept = doc.dismissedAsks.filter((x) => typeof x === 'string' && x !== '');
    r.dismissedAsks = [...new Set([...kept, ...(r.dismissedAsks || [])])].slice(-DISMISSED_MAX);
  }
}

// paneProjectId is the same rule components/sidepane.js applies for the
// board tab — the place's own project for a draft, else the thread's.
// Duplicated here because lib cannot import a component; placeParams is
// only asked when its own branches can answer (a bare test room has no
// sel to read).
function paneProjectId(r) {
  const params = r.id || state.newProjectId || r.sel ? placeParams(r) : {};
  return params.projectId ?? r.info?.projectId ?? '';
}

// paneSlices is the sanitized r.panes a kept view restores: only the known
// keys, only with the right types — path/root/message must be strings,
// hidden a boolean, and anything else is dropped rather than guessed at.
// The board slice comes back in the pane's live shape — project, view,
// filters, scrollTop — rebuilt from what sanitizeBoardSlice kept.
function paneSlices(panes, projectId) {
  const out = {};
  const f = panes.files;
  if (f && typeof f === 'object' && !Array.isArray(f) && typeof f.path === 'string' && f.path) {
    out.files = { path: f.path, hidden: f.hidden === true };
  }
  const g = panes.git;
  if (g && typeof g === 'object' && !Array.isArray(g)) {
    const git = {};
    if (typeof g.root === 'string') git.root = g.root;
    if (typeof g.message === 'string') git.message = g.message;
    if (git.root !== undefined || git.message !== undefined) out.git = git;
  }
  const b = panes.board;
  if (b && typeof b === 'object' && !Array.isArray(b)) {
    const s = sanitizeBoardSlice(b, projectId || b.projectId || '', defaultFilters());
    if (s) {
      out.board = {
        projectId: b.projectId,
        view: s.ticket ? { name: 'ticket', ref: s.ticket } : { name: 'list' },
        filters: { ...defaultFilters(), ...(s.filters || {}) },
        scrollTop: s.scroll || 0,
      };
    }
  }
  return out;
}

// loadView reads a room's kept view once per page. Saving starts only
// after it answered, so an empty room never overwrites what was kept.
export async function loadView(r) {
  if (r.view) return;
  r.view = { ready: false, sent: '', timer: 0 };
  try {
    const res = await api.view(r.id);
    applyView(r, res.view?.document, matchMedia(WIDE).matches);
    r.view.sent = JSON.stringify(res.view?.document || {});
  } catch { /* nothing kept, or unreachable: start from what is here */ }
  r.view.ready = true;
  // The dock waits on ready before it trusts dismissedAsks, so the flush
  // that follows must repaint — emit runs the subscribed sync with it.
  emit();
}

function save(r, keepalive = false) {
  const v = r.view;
  clearTimeout(v.timer);
  v.timer = 0;
  const doc = viewOf(r);
  const body = JSON.stringify(doc);
  if (body === v.sent) return;
  // A room that turned into a thread under way keeps its own view; the
  // fresh room's id is null.
  const id = r.id;
  v.sent = body;
  api.saveView(id, doc, keepalive).catch(() => {
    // A deleted thread answers 404 and needs no retry; anything else is
    // tried again on the next change.
    if (r.view === v && v.sent === body) v.sent = '';
  });
}

// keepView schedules a save for one room. The composer calls it for a
// keystroke or a drop, which repaint only the composer and tick no store.
export function keepView(r) {
  const v = r.view;
  if (!v?.ready || r.infoStatus === 'notfound' || v.timer) return;
  v.timer = setTimeout(() => save(r), SAVE_DELAY);
}

// sync schedules a save for every loaded room whose view changed.
function sync() {
  for (const r of Object.values(state.rooms)) {
    const v = r.view;
    if (!v?.ready || r.infoStatus === 'notfound') continue;
    if (JSON.stringify(viewOf(r)) === v.sent) { clearTimeout(v.timer); v.timer = 0; continue; }
    keepView(r);
  }
}

// flush sends every pending save now — the page is going away.
function flush() {
  for (const r of Object.values(state.rooms)) if (r.view?.timer) save(r, true);
}

export function startViews() {
  subscribe(sync);
  addEventListener('pagehide', flush);
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') flush(); });
}
