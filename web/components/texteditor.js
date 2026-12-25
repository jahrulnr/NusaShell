// TextEditor is the Files pane preview's edit mode: a plain monospace
// textarea over GET/PUT /api/fs/text. Saves are digest-checked — a 409
// file_changed offers loading the new version or saving anyway — and
// mergeLineEndings puts the file's own line endings back on the way out.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, ApiError } from '../lib/api.js';
import { askConfirm } from '../lib/store.js';
import { mergeLineEndings, fileIndent } from '../lib/textfile.js';
import { noteFolderChanged, dirOf, fileErrorText } from '../lib/files.js';
import { Icon } from './icons.js';
import { Button, Spinner, cx } from './ui.js';

// toLF is what the textarea shows: its value never carries \r.
const toLF = (text) => String(text || '').replace(/\r\n?/g, '\n');

export function TextEditor({ path, name, ctl, onExit, onSaved, onEditState }) {
  const [st, setSt] = useState({ status: 'loading' });
  const [value, setValue] = useState('');
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [problem, setProblem] = useState(null); // { kind: 'conflict' | 'error', text }
  const orig = useRef({ text: '', digest: '' });
  const taRef = useRef(null);
  // flight covers a whole save sequence — the write, and for Save anyway
  // the re-read before it — so neither button can start a second one.
  const flight = useRef(false);

  useEffect(() => {
    let live = true;
    api.readText(path).then((t) => {
      if (!live) return;
      orig.current = { text: t.text || '', digest: t.digest || '' };
      setValue(toLF(t.text));
      setSt({ status: 'ready' });
    }).catch((e) => { if (live) setSt({ status: 'error', error: fileErrorText(e, name) }); });
    return () => { live = false; };
  }, [path]);

  // Focus goes to the textarea once the file is ready, not to the
  // dialog's close button.
  useEffect(() => {
    if (st.status === 'ready') taRef.current?.focus();
  }, [st.status]);

  // dirty compares the textarea's \n view with the file's own text —
  // read through refs so a digest refresh mid-save cannot lie.
  const dirty = st.status === 'ready' && value !== toLF(orig.current.text);
  const statusText = saving ? 'Saving…' : dirty ? 'Unsaved changes' : saved ? 'Saved' : '';

  // write is the digest-checked PUT half of a save; callers hold flight.
  const write = async () => {
    const merged = mergeLineEndings(orig.current.text, value);
    const res = await api.writeText(path, merged, orig.current.digest);
    orig.current = { text: res?.text ?? merged, digest: res?.digest ?? '' };
    setSaved(true);
    onSaved?.(merged);
    noteFolderChanged([dirOf(path)]);
  };

  const fail = (e) => {
    if (e instanceof ApiError && e.status === 409 && e.code === 'file_changed') {
      setProblem({ kind: 'conflict' });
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

  // saveAnyway re-reads the digest — and the file — then saves over it.
  const saveAnyway = async () => {
    if (flight.current) return;
    flight.current = true;
    setSaving(true);
    setProblem(null);
    try {
      const t = await api.readText(path);
      orig.current = { text: t.text || '', digest: t.digest || '' };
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
  // the loaded text rather than the stale preview.
  const loadNew = async () => {
    if (flight.current) return;
    const ok = await askConfirm({
      title: 'Discard your changes?',
      body: `“${name}” has changes that are not saved.`,
      confirm: 'Discard', danger: true,
    });
    if (!ok) return;
    try {
      const t = await api.readText(path);
      orig.current = { text: t.text || '', digest: t.digest || '' };
      setValue(toLF(t.text));
      setSaved(false);
      setProblem(null);
      onSaved?.(t.text || '');
    } catch (e) {
      setProblem({ kind: 'error', text: fileErrorText(e, name) });
    }
  };

  const cancel = async () => {
    if (dirty) {
      const ok = await askConfirm({
        title: 'Discard your changes?',
        body: `“${name}” has changes that are not saved.`,
        confirm: 'Discard', danger: true,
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
    if (ctl) ctl.current = { save: () => void save(), cancel: () => void cancel() };
    const report = `${dirty}|${saving}|${statusText}`;
    if (report !== lastReport.current) {
      lastReport.current = report;
      onEditState?.({ dirty, saving, status: statusText });
    }
  });

  // Leaving the page with unsaved edits asks the browser to confirm.
  useEffect(() => {
    if (!dirty) return;
    const h = (e) => { e.preventDefault(); e.returnValue = ''; };
    window.addEventListener('beforeunload', h);
    return () => window.removeEventListener('beforeunload', h);
  }, [dirty]);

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
    return html`<div class="flex items-center gap-2 text-muted text-[13px] py-8 justify-center"><${Spinner} /> Loading the file…</div>`;
  }
  if (st.status === 'error') {
    return html`<div class="flex items-start gap-2 text-[13px] py-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${st.error}</span></div>`;
  }
  return html`<div class="flex flex-col gap-2 flex-1 min-h-0">
    ${problem?.kind === 'conflict' && html`<div class="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-raised px-3 py-2 text-[13px]">
      <span class="grow basis-full sm:basis-0 min-w-0 text-muted">This file changed on disk while you were editing.</span>
      <${Button} kind="ghost" class="h-7 px-2 text-[13px]" onClick=${() => void loadNew()}>Load the new version</${Button}>
      <${Button} class="h-7 px-2 text-[13px]" onClick=${() => void saveAnyway()}>Save anyway</${Button}>
    </div>`}
    ${problem?.kind === 'error' && html`<div class="flex items-start gap-2 rounded-lg border border-line bg-raised px-3 py-2 text-[13px] text-bad">
      <${Icon} name="alert" size=${15} class="shrink-0 mt-0.5" /><span class="min-w-0">${problem.text}</span>
    </div>`}
    <textarea value=${value} aria-label=${'Edit ' + name} spellcheck=${false}
      class=${cx('w-full flex-1 min-h-0 resize-none bg-raised border border-line rounded-lg p-3 font-mono text-[12.5px] leading-[1.55] outline-none focus:border-accent')}
      style=${{ whiteSpace: 'pre', overflow: 'auto' }}
      onInput=${(ev) => { setValue(ev.target.value); setSaved(false); }}
      onKeyDown=${onKeyDown} ref=${taRef} />
  </div>`;
}
