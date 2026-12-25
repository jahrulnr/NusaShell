// File preview: a dialog over the app for a file a thread links, uploads,
// or the side pane lists. Text is read through a Range request so the
// server sends at most the window shown; media and PDFs load directly.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import hljs from '/vendor/highlight/highlight.min.mjs';
import { useStore, state, emit } from '../lib/store.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { baseName, fileLine } from '../lib/mdlinks.js';
import { diagramParts } from '../lib/mdchrome.js';
import { Icon } from './icons.js';
import { Player } from './player.js';
import { DiagramPreview } from './diagramview.js';
import { ZoomView } from './zoom.js';
import { TextEditor } from './texteditor.js';
import { cx, Dialog, Spinner, Button } from './ui.js';
import { askConfirm } from '../lib/store.js';
import { referenceInMessage } from '../lib/reference-target.js';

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

// openFileLink opens the local file a rendered Markdown link names, at the
// line its editor position points at, in the preview overlay. Every surface
// that renders Markdown delegates its file links here, so a click never
// leaves the app for a tab of raw text. A modified click keeps the
// browser's own handling.
export function openFileLink(ev) {
  const a = ev.target.closest?.('a[data-file]');
  if (!a || ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return false;
  const { path, line } = fileLine(a.dataset.file);
  if (!path) return false;
  ev.preventDefault();
  // The renderer built the href for the room the message belongs to; only
  // the position comes off it, so the file — not "file:line" — loads.
  const base = (a.getAttribute('href') || '').split('?')[0] || '/api/files';
  openPreview(`${base}?path=${encodeURIComponent(path)}`, baseName(path), line, a);
  return true;
}

const fmtSize = (n) => (n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MB' : Math.max(1, Math.ceil(n / 1024)) + ' KB');
const ext = (name) => (/\.([a-z0-9]+)$/i.exec(name)?.[1] || '').toLowerCase();
const LANG = { js: 'javascript', mjs: 'javascript', cjs: 'javascript', ts: 'typescript', tsx: 'typescript', jsx: 'javascript', py: 'python', rb: 'ruby', rs: 'rust', sh: 'bash', zsh: 'bash', yml: 'yaml', md: 'markdown', htm: 'xml', html: 'xml', svg: 'xml', vue: 'xml', h: 'c', hpp: 'cpp', cc: 'cpp', kt: 'kotlin', cs: 'csharp', ps1: 'powershell', toml: 'ini', conf: 'ini', env: 'ini', dockerfile: 'dockerfile', mod: 'go', sum: 'plaintext' };
function language(name) {
  const e = ext(name) || name.toLowerCase();
  const l = LANG[e] || e;
  return hljs.getLanguage(l) ? l : '';
}

function kindOf(name, type) {
  if (type.startsWith('image/')) return 'image';
  if (type.startsWith('video/')) return 'video';
  if (type.startsWith('audio/')) return 'audio';
  if (type === 'application/pdf') return 'pdf';
  if (ext(name) === 'md' || ext(name) === 'markdown') return 'markdown';
  return 'text';
}

function usePreview(p) {
  const [st, setSt] = useState({ status: 'loading' });
  useEffect(() => {
    if (!p) return;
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
        const kind = kindOf(p.name, type);
        if (kind === 'image' || kind === 'video' || kind === 'audio' || kind === 'pdf') {
          await res.body?.cancel();
          setSt({ status: 'ready', kind });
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
        setSt({ status: 'ready', kind: kind === 'markdown' && !truncated && !p.line ? 'markdown' : 'text', text, truncated, shown: body.byteLength, total });
      } catch (e) {
        if (ctl.signal.aborted && !(ctl.signal.reason instanceof DOMException && ctl.signal.reason.name === 'TimeoutError')) return;
        setSt({ status: 'error', error: ctl.signal.aborted ? 'The file took too long to load.' : e.message || 'Could not open the file.' });
      } finally { clearTimeout(timer); }
    })();
    return () => { clearTimeout(timer); ctl.abort(); };
  }, [p?.key]);
  return st;
}

function Code({ name, text, line, truncated }) {
  const ref = useRef();
  const rows = text.endsWith('\n') ? text.slice(0, -1).split('\n') : text.split('\n');
  const target = line > 0 && line <= rows.length ? line : 0;
  const beyond = line > 0 && line > rows.length;
  const lang = text.length <= 512 * 1024 ? language(name) : '';
  let lines = rows.map((r) => ({ __html: null, text: r }));
  if (lang) {
    // Highlight each line on its own: spans never straddle rows, at the
    // cost of multi-line constructs (block comments) losing some color.
    lines = rows.map((r) => {
      try { return { __html: hljs.highlight(r, { language: lang, ignoreIllegals: true }).value }; } catch { return { text: r }; }
    });
  }
  // After the dialog has opened: a child's effect runs before its parent's.
  useEffect(() => {
    const id = requestAnimationFrame(() => ref.current?.querySelector('[data-selected]')?.scrollIntoView({ block: 'center' }));
    return () => cancelAnimationFrame(id);
  }, [target, text]);
  const width = String(rows.length).length;
  return html`<div class="flex flex-col gap-2">
    ${beyond && html`<div class="text-[12.5px] text-muted">${truncated
      ? `Line ${line} is past the part of this file the preview loaded (${rows.length} lines).`
      : `Line ${line} is past the end of the file (${rows.length} lines).`}</div>`}
    <pre ref=${ref} class="text-[12.5px] leading-[1.55] font-mono overflow-auto"><code class="block min-w-max">${lines.map((l, i) => html`<div key=${i}
        class=${cx('flex border-l-2', i + 1 === target ? 'border-accent bg-[color-mix(in_srgb,var(--accent)_14%,transparent)]' : 'border-transparent')} data-selected=${i + 1 === target ? '1' : undefined}>
        <span class=${cx('select-none text-right pr-3 shrink-0', i + 1 === target ? 'text-accent font-semibold' : 'text-faint')} style=${{ width: width + 2 + 'ch' }}>${i + 1}</span>
        ${l.__html != null ? html`<span class="whitespace-pre" dangerouslySetInnerHTML=${{ __html: l.__html }}></span>` : html`<span class="whitespace-pre">${l.text}</span>`}
      </div>`)}</code></pre>
  </div>`;
}

function MarkdownDoc({ text, conversationId }) {
  const ref = useRef();
  useEffect(() => { renderInto(ref.current, text, { conversationId }); return () => disposeTree(ref.current); }, [text, conversationId]);
  // A linked file opens in this overlay first; a picture or video the
  // document shows inline opens on its own.
  const click = (e) => {
    if (openFileLink(e)) return;
    const b = e.target.closest?.('[data-media-url]');
    if (b) { openPreview(b.dataset.mediaUrl, b.dataset.mediaName, 0, b); return; }
    if (openDiagramLink(e)) return;
    handleCopyClick(e);
  };
  return html`<div ref=${ref} class="md" onClick=${click} onKeyDown=${openDiagramKey}></div>`;
}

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
  // A thread's file URL names the room, so a relative path the document
  // shows resolves in that room's workspace rather than nowhere.
  const conversationId = /\/api\/conversations\/([^/?#]+)\/files/.exec(p.url || '')?.[1] || '';
  // A file still being attached is a local blob: it downloads as it is.
  // A diagram preview has no URL — it is source the page already holds.
  const download = p.url ? (p.url.startsWith('blob:') ? p.url : p.url + (p.url.includes('?') ? '&' : '?') + 'download=1') : '';
  // A text or Markdown preview that is not truncated can be edited —
  // only files the Files pane opened carry an edit target.
  const canEdit = !!p.edit?.path && st.status === 'ready'
    && (st.kind === 'text' || st.kind === 'markdown') && !st.truncated;
  const shownText = savedText && savedText.key === p.key ? savedText.text : st.text;
  const body = editing && p.edit?.path
    ? html`<${TextEditor} path=${p.edit.path} name=${p.name} ctl=${editCtl}
        onExit=${() => setEditKey(null)} onSaved=${(t) => setSavedText({ key: p.key, text: t })}
        onEditState=${onEditState} />`
    : st.status === 'loading'
    ? html`<div class="flex items-center gap-2 text-muted text-[13px] py-8 justify-center"><${Spinner} /> Loading the file…</div>`
    : st.status === 'error'
      ? html`<div class="flex items-start gap-2 text-[13px] py-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${st.error}</span></div>`
      : st.kind === 'diagram' ? html`<${DiagramPreview} source=${p.source} />`
      : st.kind === 'image' ? html`<${ZoomView} label="Image" class="h-[62dvh]"><img src=${p.url} alt=${p.name} class="block max-w-none" /></${ZoomView}>`
      : st.kind === 'video' || st.kind === 'audio' ? html`<${Player} key=${p.url} kind=${st.kind} src=${p.url} />`
      : st.kind === 'pdf' ? html`<iframe src=${p.url} title=${p.name} class="w-full h-[70dvh] rounded-lg border border-line bg-white"></iframe>`
      : st.kind === 'markdown' ? html`<${MarkdownDoc} text=${shownText} conversationId=${conversationId} />`
      : html`<${Code} name=${p.name} text=${shownText} line=${p.line} truncated=${st.truncated} />`;
  const title = p.line > 0 && st.status === 'ready' && st.kind === 'text'
    ? html`<span class="inline-flex items-center gap-2">${p.name}<span class="text-[11px] font-normal text-muted border border-line rounded px-1.5 py-0.5">line ${p.line}</span></span>`
    : p.name;
  const footer = editing
    ? html`<span class="mr-auto text-[13px] text-muted min-w-0 truncate">${editState.status}</span>
      <${Button} kind="ghost" onClick=${() => void editCtl.current?.cancel?.()}>Cancel</${Button}>
      <${Button} kind="primary" disabled=${!editState.dirty || editState.saving}
        onClick=${() => void editCtl.current?.save?.()}>Save</${Button}>`
    : html`
      <div class="mr-auto flex items-center gap-2 min-w-0">
        ${(p.back || []).length > 0 && html`<button type="button" onClick=${() => void backOne()} title=${p.back.at(-1).name}
          class="h-8 pl-2 pr-2.5 sm:pr-3 inline-flex items-center gap-1.5 rounded-lg border border-line text-[13px] hover:bg-hover min-w-0 max-w-[16rem]">
          <${Icon} name="arrowLeft" size=${14} class="shrink-0" /><span class="truncate min-w-0">${p.back.at(-1).name}</span></button>`}
        ${st.truncated && html`<span class="text-xs text-faint truncate min-w-0">Showing the first ${fmtSize(st.shown)} of ${fmtSize(st.total)}.</span>`}
      </div>
      ${canEdit && html`<button type="button" aria-label="Edit" title="Edit" onClick=${() => setEditKey(p.key)}
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-[13px] hover:bg-hover shrink-0"><${Icon} name="pencil" size=${14} /><span class="hidden sm:inline">Edit</span></button>`}
      ${p.url && st.status !== 'error' && html`<a href=${p.url} target="_blank" rel="noopener" aria-label="Open original" title="Open original"
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-[13px] hover:bg-hover shrink-0"><${Icon} name="external" size=${14} /><span class="hidden sm:inline">Open original</span></a>`}
      ${p.candidate && html`<button type="button" aria-label="Reference in message" title="Reference in message" onClick=${() => { if (referenceInMessage(p.candidate)) close(); }}
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg border border-line text-[13px] hover:bg-hover shrink-0"><${Icon} name="message" size=${14} /><span class="hidden sm:inline">Reference in message</span></button>`}
      ${p.url && html`<a href=${download} download=${p.name} aria-label="Download" title="Download"
        class="h-8 w-8 sm:w-auto px-0 sm:px-3 inline-flex items-center justify-center gap-1.5 rounded-lg bg-fg text-bg text-[13px] hover:opacity-90 shrink-0"><${Icon} name="download" size=${14} /><span class="hidden sm:inline">Download</span></a>`}`;
  return html`<${Dialog} open=${true} onClose=${() => void requestClose()} backdrop=${true} title=${title} class="w-[min(1000px,calc(100vw-24px))]"
    contentClass=${editing ? 'h-[min(85dvh,900px)]' : ''} bodyClass=${editing ? 'flex flex-col' : ''}
    footer=${footer}>
    ${body}
  </${Dialog}>`;
}
