// File preview: a dialog over the app for a file a thread links, uploads,
// or the side pane lists. Text is read through a Range request so the
// server sends at most the window shown; media and PDFs load directly.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, state, emit, toast, currentRoomId } from '../lib/store.js';
import { baseName, fileLine } from '../lib/mdlinks.js';
import { request, errorText } from '../lib/api.js';
import { room, freshRoom, navigate } from '../lib/chat.js';
import { placeParams } from '../lib/place.js';
import { diagramParts } from '../lib/mdchrome.js';
import { Icon } from './icons.js';
import { TextEditor } from './texteditor.js';
import { Viewer } from './viewers.js';
import { CsvTable } from './csvtable.js';
import { Dialog, Spinner, Button } from './ui.js';
import { askConfirm } from '../lib/store.js';
import { referenceInMessage } from '../lib/reference-target.js';
import { openFileInBrowser } from '../lib/files.js';

const CAP = 1024 * 1024; // text window, 1 MB
const LINE_CAP = 8 * 1024 * 1024; // larger window when jumping to a line

// previewSnapshot is the back-stack entry for a preview: everything the
// entry needs to reopen, minus the live key, stack, and trigger element.
function previewSnapshot(p) {
  const { key, back, trigger, ...rest } = p;
  return rest;
}

// openPreview shows a file; url serves it, line (1-based) is highlighted,
// trigger is the element focus returns to when the overlay closes, and
// candidate — the reference the file can be mentioned as — adds the
// footer's "Reference in message" action. edit — { path, now } — marks
// the file as editable at that absolute path (the Files pane passes it;
// now opens the editor directly, for a file just created). A preview
// opened over another one keeps it, so Back returns to it.
export function openPreview(url, name, line = 0, trigger = null, candidate = null, edit = null) {
  const prev = state.preview;
  const back = prev ? [...(prev.back || []), previewSnapshot(prev)] : [];
  state.preview = { url, name: name || url.split('/').pop() || 'File', line, key: Date.now(), back, trigger, candidate, edit };
  emit();
}

// openDiagram shows a rendered diagram's source in the same overlay: the
// popup mounts a fresh full-size diagram with the shared zoom and
// copy-as-image. trigger is the element focus returns to on close.
export function openDiagram(source, trigger = null) {
  const prev = state.preview;
  const back = prev ? [...(prev.back || []), previewSnapshot(prev)] : [];
  state.preview = { kind: 'diagram', source, name: 'Diagram', key: Date.now(), back, trigger };
  emit();
}

// diagramTarget resolves a click or key on a rendered diagram's canvas to
// its source, or null. The canvas must be the renderer's own — the chrome
// strip already removed foreign lookalikes — and Pele's own zoom controls
// are not open targets.
function diagramTarget(ev) {
  const canvas = ev.target.closest?.('.diagram .canvas');
  if (!canvas || ev.target.closest?.('.pele-zoom')) return null;
  const box = canvas.closest('[data-diagram]');
  const parts = box && diagramParts(box);
  return parts?.canvas === canvas ? parts : null;
}

// openDiagramLink opens the diagram a click landed on; openDiagramKey does
// the same for Enter or Space on the focused canvas. Both answer whether
// they consumed the event, like the other delegated openers.
export function openDiagramLink(ev) {
  if (ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return false;
  const parts = diagramTarget(ev);
  if (!parts) return false;
  ev.preventDefault();
  openDiagram(parts.source, ev.target.closest('.diagram .canvas'));
  return true;
}
export function openDiagramKey(ev) {
  if (ev.key !== 'Enter' && ev.key !== ' ') return false;
  const parts = diagramTarget(ev);
  if (!parts) return false;
  ev.preventDefault();
  openDiagram(parts.source, ev.target.closest('.diagram .canvas'));
  return true;
}

// linkSeq numbers the file-link reads this page has out: a newer click
// owns the outcome, so a slow resolve never lands over it.
let linkSeq = 0;

// linkPlace reads where a file link's resolve request goes and which
// room's Files tab a folder answer belongs to. The href's own place wins
// — a thread's files route or a place query — and a link naming no place
// uses the room or draft the owner is composing in. room is true only
// when the href named a conversation: that is the one destination a click
// navigates to.
function linkPlace(a) {
  const href = a.getAttribute('href') || '';
  const [base, query = ''] = href.split('?');
  const params = new URLSearchParams(query);
  params.set('resolve', '1');
  const conv = /\/api\/conversations\/([^/?]+)\/files$/.exec(base)?.[1] || params.get('conversationId') || '';
  const placed = conv || ['projectId', 'workspace', 'environmentTargetId'].some((k) => params.has(k));
  if (!placed) {
    const r = currentRoomId() ? room(currentRoomId()) : freshRoom();
    for (const [k, v] of Object.entries(placeParams(r))) if (v) params.set(k, v);
  }
  return {
    url: base + '?' + params.toString(),
    key: conv || currentRoomId() || freshRoom().key,
    room: !!conv,
  };
}

// openFolderLink spends a resolved folder on its room: r.filesNav is the
// one pending navigation FilesPane consumes — this room's own record, so
// another room's link cannot land here — and the Files tab is armed
// unless the owner already chose another tab while the read was out. A
// link that named its room navigates there when it is not the one on
// screen.
function openFolderLink(target, path, paneBefore, dest) {
  target.filesNav = { path };
  if (target.pane === paneBefore) {
    target.pane = 'files';
    target.paneLast = 'files';
  }
  emit();
  if (dest.room && dest.key !== currentRoomId()) navigate('#/c/' + encodeURIComponent(dest.key));
}

// openFileLink opens the local file a rendered Markdown link names, at the
// line its editor position points at, in the preview overlay — or, when
// the path resolves to a folder inside the place's folders, the Files tab
// at that folder. Every surface that renders Markdown delegates its file
// links here, so a click never leaves the app for a tab of raw text. The
// kind is the server's answer (resolve=1 on the same file read); a file
// keeps the preview exactly as the href always opened it and a folder
// never opens one. A modified click keeps the browser's own handling.
export function openFileLink(ev) {
  const a = ev.target.closest?.('a[data-file]');
  if (!a || ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return false;
  const { path, line } = fileLine(a.dataset.file);
  if (!path) return false;
  ev.preventDefault();
  const seq = ++linkSeq;
  // The route object is the click's frame of reference: a navigation while
  // the resolve is out drops its answer entirely — a pinned link only ever
  // navigates from the view the owner clicked in.
  const routeAtClick = state.route;
  const dest = linkPlace(a);
  const target = room(dest.key);
  const paneBefore = target.pane;
  request('GET', dest.url).then((lp) => {
    if (seq !== linkSeq || state.route !== routeAtClick) return;
    if (lp?.kind === 'folder') {
      openFolderLink(target, lp.path, paneBefore, dest);
      return;
    }
    if (lp?.kind !== 'file') {
      toast('Could not open link: unexpected response', 'error');
      return;
    }
    // The preview keeps the resolve URL's place — its query minus resolve
    // and from, with the path swapped for the absolute one the server
    // answered, so links inside the opened document resolve from its own
    // folder. The line survives only when the suffix named a position on
    // this same file; a fragment-stripped or renamed answer starts at 0.
    const base = dest.url.split('?')[0];
    const params = new URLSearchParams(dest.url.split('?')[1] || '');
    params.delete('resolve');
    params.delete('from');
    params.set('path', lp.path);
    const name = baseName(lp.path);
    openPreview(`${base}?${params.toString()}`, name, name === baseName(a.dataset.file) ? 0 : line, a);
  }).catch((err) => {
    if (seq !== linkSeq || state.route !== routeAtClick) return;
    toast('Could not open link: ' + errorText(err), 'error');
  });
  return true;
}

const fmtSize = (n) => (n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MB' : Math.max(1, Math.ceil(n / 1024)) + ' KB');
const ext = (name) => (/\.([a-z0-9]+)$/i.exec(name)?.[1] || '').toLowerCase();

function kindOf(name, type) {
  if (type.startsWith('image/')) return 'image';
  if (type.startsWith('video/')) return 'video';
  if (type.startsWith('audio/')) return 'audio';
  if (type === 'application/pdf') return 'pdf';
  if (ext(name) === 'md' || ext(name) === 'markdown') return 'markdown';
  return 'text';
}

// headerKind maps the file routes' X-Viewer-Kind — the one viewer rule
// the document page shares — onto the preview's kinds. HTML reads as its
// text source; office and unsupported have no viewer here, only the
// download the footer already offers.
const HEADER_KIND = {
  image: 'image', video: 'video', audio: 'audio', pdf: 'pdf',
  markdown: 'markdown', diagram: 'diagram', table: 'table',
  html: 'text', text: 'text', office: 'office', unsupported: 'unsupported',
};
const OFFICE_TEXT = 'This Word, Excel, or PowerPoint file has no viewer here yet. Download it to open it.';
const UNSUPPORTED_TEXT = 'There is no viewer for this kind of file. Download it to open it.';
// An HTML document runs its own scripts on the document host — they can
// read sibling files (dot files excepted) and send them anywhere, so the
// action's tooltip says so before the owner clicks.
const HTML_OPEN_TITLE = "Runs the page's scripts, which can read other files in this folder and send them online.";

function usePreview(p) {
  const [held, setHeld] = useState({ status: 'loading' });
  useEffect(() => {
    if (!p) return;
    const setSt = (next) => setHeld({ ...next, key: p.key });
    // A diagram preview carries its source; there is nothing to fetch.
    if (p.kind === 'diagram') { setSt({ status: 'ready', kind: 'diagram' }); return; }
    setSt({ status: 'loading' });
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(new DOMException('timeout', 'TimeoutError')), 20_000);
    const cap = p.line > 0 ? LINE_CAP : CAP;
    (async () => {
      try {
        const res = await fetch(p.url, { signal: ctl.signal, headers: { Range: `bytes=0-${cap - 1}` } });
        if (!res.ok) {
          let msg = `Could not open the file (HTTP ${res.status}).`;
          try { const d = await res.json(); msg = d.detail || d.title || msg; } catch { /* not JSON */ }
          throw new Error(msg);
        }
        const type = (res.headers.get('content-type') || '').split(';')[0].trim();
        // The file routes name the viewer the document page would pick;
        // a blob: or other body keeps the content-type check.
        const vk = res.headers.get('x-viewer-kind');
        const kind = vk ? (HEADER_KIND[vk] || 'text') : kindOf(p.name, type);
        if (kind === 'image' || kind === 'video' || kind === 'audio' || kind === 'pdf' || kind === 'office' || kind === 'unsupported') {
          await res.body?.cancel();
          setSt({ status: 'ready', kind, viewer: vk || undefined });
          return;
        }
        const total = Number((res.headers.get('content-range') || '').split('/')[1] || res.headers.get('content-length') || 0);
        const buf = await res.arrayBuffer();
        const body = buf.byteLength > cap ? buf.slice(0, cap) : buf;
        const truncated = buf.byteLength > cap || total > body.byteLength;
        let text;
        try { text = new TextDecoder('utf-8', { fatal: !truncated }).decode(body); }
        catch { throw new Error('This file is not text, so there is no preview. Download it instead.'); }
        if (/\u0000/.test(text.slice(0, 4096))) throw new Error('This file is not text, so there is no preview. Download it instead.');
        // A cut Markdown or diagram document reads as plain source; a
        // table keeps its window and the truncated note says so.
        const view = kind === 'markdown' && !truncated && !p.line ? 'markdown'
          : kind === 'diagram' && !truncated && !p.line ? 'diagram' : kind === 'table' ? 'table' : 'text';
        setSt({ status: 'ready', kind: view, viewer: vk || undefined, text, source: view === 'diagram' ? text : undefined, truncated, shown: body.byteLength, total });
      } catch (e) {
        if (ctl.signal.aborted && !(ctl.signal.reason instanceof DOMException && ctl.signal.reason.name === 'TimeoutError')) return;
        setSt({ status: 'error', error: ctl.signal.aborted ? 'The file took too long to load.' : e.message || 'Could not open the file.' });
      } finally { clearTimeout(timer); }
    })();
    return () => { clearTimeout(timer); ctl.abort(); };
  }, [p?.key]);
  // The held answer belongs to the preview that read it: a replaced preview
  // never shows the previous file's text under its own address.
  return held.key === p?.key ? held : { status: 'loading' };
}

// markdownActivate is the preview's claim on rendered-Markdown clicks:
// file links open in the overlay (or the Files tab for folders), inline
// media opens its own preview, and diagram canvases open their source.
// Everything else — copy buttons included — falls through to the viewer.
const markdownActivate = (e) => {
  if (openFileLink(e)) return true;
  const b = e.target.closest?.('[data-media-url]');
  if (b) { openPreview(b.dataset.mediaUrl, b.dataset.mediaName, 0, b); return true; }
  if (openDiagramLink(e)) return true;
  return false;
};

export function FilePreview() {
  const s = useStore();
  const p = s.preview;
  const st = usePreview(p);
  // edit is the Files pane's edit target; editing swaps the body for the
  // text editor and the footer for status + Cancel + Save. The flag is
  // keyed by the preview's key: a replaced preview never mounts with the
  // previous file's editing state.
  const [editKey, setEditKey] = useState(() => (p?.edit?.now ? p.key : null));
  const editing = !!p && editKey === p.key;
  const [editState, setEditState] = useState({ dirty: false, saving: false, status: '' });
  const [savedText, setSavedText] = useState(null);
  const editCtl = useRef({});
  const dirtyRef = useRef(false);
  useEffect(() => {
    setEditKey(p?.edit?.now ? p.key : null);
    setEditState({ dirty: false, saving: false, status: '' });
    setSavedText(null);
    dirtyRef.current = false;
  }, [p?.key]);
  const onEditState = (es) => { dirtyRef.current = es.dirty; setEditState(es); };
  // Focus returns to the element that opened the overlay — the diagram
  // canvas, the media button, the file link — once the dialog is gone.
  const trigRef = useRef(null);
  useEffect(() => { trigRef.current = p?.trigger || null; }, [p]);
  const wasOpen = useRef(false);
  useEffect(() => {
    if (p) { wasOpen.current = true; return; }
    if (!wasOpen.current) return;
    wasOpen.current = false;
    const t = trigRef.current;
    trigRef.current = null;
    const later = globalThis.requestAnimationFrame || ((f) => setTimeout(f, 0));
    later(() => { if (t && t.isConnected !== false) t.focus?.({ preventScroll: true }); });
  }, [p]);
  const close = () => { state.preview = null; emit(); };
  // Every way out of the editor — Cancel handled inside it, close, Back,
  // Escape, backdrop — asks before throwing unsaved edits away.
  const discardGuard = async () => {
    if (!editing || !dirtyRef.current) return true;
    return askConfirm({
      title: 'Discard your changes?',
      body: `“${p?.name || 'This file'}” has changes that are not saved.`,
      confirm: 'Discard', danger: true,
    });
  };
  const requestClose = async () => { if (await discardGuard()) close(); };
  const backOne = async () => {
    if (!(await discardGuard())) return;
    const prev = p.back?.[p.back.length - 1];
    state.preview = prev ? { ...prev, key: Date.now(), back: (p.back || []).slice(0, -1) } : null;
    emit();
  };
  if (!p) return null;
  // A file still being attached is a local blob: it downloads as it is.
  // A diagram preview has no URL — it is source the page already holds.
  const download = p.url ? (p.url.startsWith('blob:') ? p.url : p.url + (p.url.includes('?') ? '&' : '?') + 'download=1') : '';
  // A text or Markdown preview that is not truncated can be edited —
  // only files the Files pane opened carry an edit target.
  const canEdit = !!p.edit?.path && st.status === 'ready'
    && (st.kind === 'text' || st.kind === 'markdown') && !st.truncated;
  const shownText = savedText && savedText.key === p.key ? savedText.text : st.text;
  // docTarget is what "Open in browser" needs: the preview URL's
  // conversation files route names the thread, its path parameter — or
  // the Files pane's edit target — the file. A draft's place-scoped URL
  // names no thread, so the action stays away until the first send.
  const docTarget = (() => {
    if (!p.url || p.url.startsWith('blob:')) return null;
    const [base, query = ''] = p.url.split('?');
    const params = new URLSearchParams(query);
    const conv = /\/api\/conversations\/([^/]+)\/files$/.exec(base)?.[1] || params.get('conversationId') || '';
    const path = p.edit?.path || params.get('path') || '';
    if (!conv || !path || p.edit?.container) return null;
    // state.rooms, not room(): a lookup must not mint a room for a
    // conversation the owner never opened.
    const r = state.rooms[conv];
    return r?.id ? { room: r, path } : null;
  })();
  const body = editing && p.edit?.path
    ? html`<${TextEditor} path=${p.edit.path} container=${p.edit.container || ''} name=${p.name} ctl=${editCtl}
        onExit=${() => setEditKey(null)} onSaved=${(t) => setSavedText({ key: p.key, text: t })}
        onEditState=${onEditState} />`
    : st.status === 'loading'
    ? html`<div class="flex items-center gap-2 text-muted text-sm py-8 justify-center"><${Spinner} /> Loading the file…</div>`
    : st.status === 'error'
      ? html`<div class="flex items-start gap-2 text-sm py-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${st.error}</span></div>`
    : st.kind === 'table'
      ? html`<div class="h-[min(70dvh,640px)] flex flex-col min-h-0"><${CsvTable} text=${shownText} name=${p.name} /></div>`
    : st.kind === 'office' || st.kind === 'unsupported'
      ? html`<div class="flex items-start gap-2 text-sm py-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${st.kind === 'office' ? OFFICE_TEXT : UNSUPPORTED_TEXT}</span></div>`
      : html`<${Viewer} kind=${st.kind} name=${p.name} url=${p.url} text=${shownText}
          source=${p.source ?? st.source} line=${p.line} truncated=${st.truncated}
          docURL=${p.url} onActivate=${markdownActivate} onKeyDown=${openDiagramKey} />`;
  const title = p.line > 0 && st.status === 'ready' && st.kind === 'text'
    ? html`<span class="inline-flex items-center gap-2">${p.name}<span class="text-2xs font-normal text-muted border border-line rounded px-1.5 py-0.5">line ${p.line}</span></span>`
    : p.name;
  const footer = editing
    ? html`<span class="mr-auto text-sm text-muted min-w-0 truncate">${editState.status}</span>
      <${Button} kind="ghost" onClick=${() => void editCtl.current?.cancel?.()}>Cancel</${Button}>
      <${Button} kind="primary" disabled=${!editState.dirty || editState.saving}
        onClick=${() => void editCtl.current?.save?.()}>Save</${Button}>`
    : html`
      <div class="mr-auto flex items-center gap-2 min-w-0">
        ${(p.back || []).length > 0 && html`<button type="button" onClick=${() => void backOne()} title=${p.back.at(-1).name}
          class="h-8 pl-2 pr-2.5 sm:pr-3 inline-flex items-center gap-1.5 rounded-lg border border-line text-sm hover:bg-hover min-w-0 max-w-[16rem]">
          <${Icon} name="arrowLeft" size=${14} class="shrink-0" /><span class="truncate min-w-0">${p.back.at(-1).name}</span></button>`}
        ${st.truncated && html`<span class="text-xs text-faint truncate min-w-0">Showing the first ${fmtSize(st.shown)} of ${fmtSize(st.total)}.</span>`}
      </div>
      ${canEdit && html`<button type="button" aria-label="Edit" title="Edit" onClick=${() => setEditKey(p.key)}
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-sm hover:bg-hover shrink-0"><${Icon} name="pencil" size=${14} /><span class="hidden sm:inline">Edit</span></button>`}
      ${p.url && st.status !== 'error' && html`<a href=${p.url} target="_blank" rel="noopener" aria-label="Open original" title="Open original"
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-sm hover:bg-hover shrink-0"><${Icon} name="external" size=${14} /><span class="hidden sm:inline">Open original</span></a>`}
      ${p.candidate && html`<button type="button" aria-label="Reference in message" title="Reference in message" onClick=${() => { if (referenceInMessage(p.candidate)) close(); }}
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-sm hover:bg-hover shrink-0"><${Icon} name="message" size=${14} /><span class="hidden sm:inline">Reference in message</span></button>`}
      ${docTarget && html`<button type="button" aria-label="Open in browser" title=${st.viewer === 'html' ? HTML_OPEN_TITLE : 'Open in browser'} onClick=${() => void openFileInBrowser(docTarget.room, docTarget.path)}
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-sm hover:bg-hover shrink-0"><${Icon} name="globe" size=${14} /><span class="hidden sm:inline">Open in browser</span></button>`}
      ${p.url && html`<a href=${download} download=${p.name} aria-label="Download" title="Download"
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg bg-fg text-bg text-sm hover:opacity-90 shrink-0"><${Icon} name="download" size=${14} /><span class="hidden sm:inline">Download</span></a>`}`;
  return html`<${Dialog} open=${true} onClose=${() => void requestClose()} backdrop=${true} title=${title} class="w-[min(1000px,calc(100vw-24px))]"
    contentClass=${editing ? 'h-[min(85dvh,900px)]' : ''} bodyClass=${editing ? 'flex flex-col' : ''}
    footer=${footer}>
    ${body}
  </${Dialog}>`;
}
