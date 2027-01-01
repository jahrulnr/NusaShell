// TextEditor is the shared text editor: the Files pane preview's edit
// mode and the document page's Edit button both mount it. Without a
// source prop it reads and writes through GET/PUT /api/fs/text with a
// digest check; a host can inject { read, write, saveCopy } instead —
// read answers { text, revision }, write takes (text, revision) and
// answers { text, revision }, saveCopy takes the merged text and answers
// { path, revision }. Saves are revision-checked — a 409 file_changed
// offers loading the new version or saving anyway (or hands the host
// onConflict) — and mergeLineEndings puts the file's own line endings
// back on the way out.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, ApiError } from '../lib/api.js';
import { askConfirm } from '../lib/store.js';
import { mergeLineEndings, fileIndent } from '../lib/textfile.js';
import { noteFolderChanged, dirOf, fileErrorText } from '../lib/files.js';
import { Icon } from './icons.js';
import { Button, Spinner } from './ui.js';

// toLF is what the textarea shows: its value never carries \r.
const toLF = (text) => String(text || '').replace(/\r\n?/g, '\n');

// fsSource is the default: the app's own file API, digest named revision
// at the seam.
const fsSource = (path, container) => ({
  read: async () => {
    const t = await api.readText(path, container);
    return { text: t.text || '', revision: t.digest || '' };
  },
  write: async (text, revision) => {
    const r = await api.writeText(path, text, revision, container);
    return { text: r?.text ?? text, revision: r?.digest || '' };
  },
});

export function TextEditor({ path, name, ctl, onExit, onSaved, onEditState, source: sourceProp, confirm, onConflict, unloadGuard = true, container = '' }) {
  const source = useMemo(() => sourceProp || fsSource(path, container), [path, container, sourceProp]);
  const ask = confirm || askConfirm;
  const [st, setSt] = useState({ status: 'loading' });
  const [value, setValue] = useState('');
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [problem, setProblem] = useState(null); // { kind: 'conflict' | 'error', text }
  const orig = useRef({ text: '', revision: '' });
  const taRef = useRef(null);
  // flight covers a whole save sequence — the write, and for Save anyway
  // the re-read before it — so neither button can start a second one.
  const flight = useRef(false);

  useEffect(() => {
    let live = true;
    source.read().then((t) => {
      if (!live) return;
      orig.current = { text: t.text || '', revision: t.revision || '' };
      setValue(toLF(t.text));
      setSt({ status: 'ready' });
    }).catch((e) => { if (live) setSt({ status: 'error', error: fileErrorText(e, name) }); });
    return () => { live = false; };
  }, [source]);

  // Focus goes to the textarea once the file is ready, not to the
  // dialog's close button.
  useEffect(() => {
    if (st.status === 'ready') taRef.current?.focus();
  }, [st.status]);

  // dirty compares the textarea's \n view with the file's own text —
  // read through refs so a digest refresh mid-save cannot lie.
  const dirty = st.status === 'ready' && value !== toLF(orig.current.text);
  const statusText = saving ? 'Saving…' : dirty ? 'Unsaved changes' : saved ? 'Saved' : '';

  // write is the revision-checked half of a save; callers hold flight.
  const write = async () => {
    const merged = mergeLineEndings(orig.current.text, value);
    const res = await source.write(merged, orig.current.revision);
    orig.current = { text: res?.text ?? merged, revision: res?.revision ?? '' };
    setSaved(true);
    onSaved?.(merged);
    if (!sourceProp) noteFolderChanged([dirOf(path)], { container });
  };

  const fail = (e) => {
    if (e instanceof ApiError && e.status === 409 && e.code === 'file_changed') {
      if (onConflict) onConflict();
      else setProblem({ kind: 'conflict' });
    } else {
      setProblem({ kind: 'error', text: fileErrorText(e, name) });
    }
  };

  const save = async () => {
    if (flight.current || st.status !== 'ready' || value === toLF(orig.current.text)) return;
    flight.current = true;
    setSaving(true);
    setProblem(null);
    try {
      await write();
    } catch (e) {
      fail(e);
    } finally {
      flight.current = false;
      setSaving(false);
    }
  };

  // saveAnyway re-reads the revision — and the file — then saves over it.
  const saveAnyway = async () => {
    if (flight.current) return;
    flight.current = true;
    setSaving(true);
    setProblem(null);
    try {
      const t = await source.read();
      orig.current = { text: t.text || '', revision: t.revision || '' };
      await write();
    } catch (e) {
      fail(e);
    } finally {
      flight.current = false;
      setSaving(false);
    }
  };

  // loadNew asks before throwing the edits away, then takes the disk
  // version as the new base — and reports it, so leaving the editor shows
  // the loaded text rather than the stale preview. reloadDisk is the same
  // load without the question: the host's banner click is already the
  // owner's consent.
  const loadDisk = async (askFirst) => {
    if (flight.current) return;
    if (askFirst) {
      const ok = await ask({
        title: 'Discard your changes?',
        body: `“${name}” has changes that are not saved.`,
        confirm: 'Discard', danger: true, cancel: 'Keep editing',
      });
      if (!ok) return;
    }
    try {
      const t = await source.read();
      orig.current = { text: t.text || '', revision: t.revision || '' };
      setValue(toLF(t.text));
      setSaved(false);
      setProblem(null);
      onSaved?.(t.text || '');
    } catch (e) {
      setProblem({ kind: 'error', text: fileErrorText(e, name) });
    }
  };
  const loadNew = () => loadDisk(true);
  const reloadDisk = () => loadDisk(false);

  // saveCopy writes the edits beside the file through the source's own
  // copy path and answers the write — the host words the receipt.
  const saveCopy = async () => {
    if (flight.current || !source.saveCopy) return null;
    flight.current = true;
    setSaving(true);
    setProblem(null);
    try {
      const merged = mergeLineEndings(orig.current.text, value);
      const r = await source.saveCopy(merged);
      return r || null;
    } catch (e) {
      fail(e);
      return null;
    } finally {
      flight.current = false;
      setSaving(false);
    }
  };

  const cancel = async () => {
    if (dirty) {
      const ok = await ask({
        title: 'Discard your changes?',
        body: `“${name}” has changes that are not saved.`,
        confirm: 'Discard', danger: true, cancel: 'Keep editing',
      });
      if (!ok) return;
    }
    onExit();
  };

  // The footer's buttons and the dirty flag reach the preview through
  // ctl; onEditState mirrors them for the close guards — only when they
  // change, or the parent's setState would loop the render.
  const lastReport = useRef('');
  useEffect(() => {
    if (ctl) ctl.current = {
      save: () => void save(),
      cancel: () => void cancel(),
      reload: () => void reloadDisk(),
      saveCopy: () => saveCopy(),
    };
    const report = `${dirty}|${saving}|${statusText}`;
    if (report !== lastReport.current) {
      lastReport.current = report;
      onEditState?.({ dirty, saving, status: statusText });
    }
  });

  // Leaving the page with unsaved edits asks the browser to confirm —
  // unless the host guards exits itself: the document page's tabs are
  // refused server-side, and a beforeunload would also block its live
  // refresh reload.
  useEffect(() => {
    if (!dirty || !unloadGuard) return;
    const h = (e) => { e.preventDefault(); e.returnValue = ''; };
    window.addEventListener('beforeunload', h);
    return () => window.removeEventListener('beforeunload', h);
  }, [dirty, unloadGuard]);

  const onKeyDown = (ev) => {
    if ((ev.ctrlKey || ev.metaKey) && !ev.altKey && ev.key.toLowerCase() === 's') {
      ev.preventDefault();
      void save();
      return;
    }
    if (ev.key !== 'Tab') return;
    ev.preventDefault();
    const el = ev.currentTarget;
    if (ev.shiftKey) { el.blur(); return; }
    const indent = fileIndent(orig.current.text);
    // execCommand inserts like typing — the browser keeps its undo
    // history; the state splice is only the fallback for engines
    // without it.
    let inserted = false;
    try {
      inserted = typeof document.execCommand === 'function'
        && document.execCommand('insertText', false, indent);
    } catch { inserted = false; }
    if (inserted) return;
    const s = el.selectionStart ?? value.length;
    const e = el.selectionEnd ?? s;
    setValue(value.slice(0, s) + indent + value.slice(e));
    const at = s + indent.length;
    requestAnimationFrame(() => { el.selectionStart = el.selectionEnd = at; });
  };

  if (st.status === 'loading') {
    return html`<div class="flex items-center gap-2 text-muted text-sm py-8 justify-center"><${Spinner} /> Loading the file…</div>`;
  }
  if (st.status === 'error') {
    return html`<div class="flex items-start gap-2 text-sm py-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${st.error}</span></div>`;
  }
  return html`<div class="flex flex-col gap-2 flex-1 min-h-0">
    ${problem?.kind === 'conflict' && html`<div class="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-raised px-3 py-2 text-sm">
      <span class="grow basis-full sm:basis-0 min-w-0 text-muted">This file changed on disk while you were editing.</span>
      <${Button} kind="ghost" class="h-7 px-2 text-sm" onClick=${() => void loadNew()}>Load the new version</${Button}>
      <${Button} class="h-7 px-2 text-sm" onClick=${() => void saveAnyway()}>Save anyway</${Button}>
    </div>`}
    ${problem?.kind === 'error' && html`<div class="flex items-start gap-2 rounded-lg border border-line bg-raised px-3 py-2 text-sm text-bad">
      <${Icon} name="alert" size=${15} class="shrink-0 mt-0.5" /><span class="min-w-0">${problem.text}</span>
    </div>`}
    <textarea value=${value} aria-label=${'Edit ' + name} spellcheck=${false}
      class="w-full flex-1 min-h-0 resize-none bg-raised border border-line rounded-lg p-3 font-mono text-xs leading-[1.55] outline-none focus:border-accent"
      style=${{ whiteSpace: 'pre', overflow: 'auto' }}
      onInput=${(ev) => { setValue(ev.target.value); setSaved(false); }}
      onKeyDown=${onKeyDown} ref=${taRef} />
  </div>`;
}
