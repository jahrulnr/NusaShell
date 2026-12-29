// DocPage is the document page's body: it reads the listener's /_ns API,
// renders the shared viewers (or the CSV table, the office and
// unsupported notes), subscribes to the file's change stream and
// refreshes in place — scroll, zoom, sort, and find all survive because
// nothing remounts — and hosts the TextEditor with the document's own
// read/write/saveCopy source. Live changes never replace unsaved edits:
// they raise the changed-on-disk banner instead.
import { html, useCallback, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { docMeta, docText, docPutText, docDirty, docFileURL, docFileText, docFileAll, watchDoc } from '../lib/docfile.js';
import { fileErrorText } from '../lib/files.js';
import { baseName } from '../lib/mdlinks.js';
import { ApiError } from '../lib/api.js';
import { Viewer } from './viewers.js';
import { CsvTable } from './csvtable.js';
import { TextEditor } from './texteditor.js';
import { Button, Dialog, Spinner } from './ui.js';
import { Icon } from './icons.js';

const TEXT_CAP = 1 << 20;    // text-kind display cap — the /_ns/text limit
const TABLE_CAP = 32 << 20;  // a table past 32 MiB gets the too-large note
const EDIT_CAP = 1 << 20;    // editing opens only to 1 MiB
const TEXT_KINDS = new Set(['text', 'markdown', 'diagram']);

const fmtSize = (n) => (n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MB' : Math.max(1, Math.ceil(n / 1024)) + ' KB');

// loadContent reads what the kind needs: media kinds take the byte
// URL, the table the whole text, text kinds the editable pair with a
// capped byte read as the oversized fallback.
async function loadContent(m) {
  const kind = m.kind;
  if (kind === 'office') return { status: 'ready', kind: 'office' };
  if (kind === 'unsupported' || kind === 'html') return { status: 'ready', kind: 'unsupported' };
  if (kind === 'table') {
    if (m.size > TABLE_CAP) return { status: 'ready', kind: 'tooLarge' };
    return { status: 'ready', kind: 'table', text: await docFileAll() };
  }
  if (kind === 'image' || kind === 'video' || kind === 'audio' || kind === 'pdf') {
    return { status: 'ready', kind, url: docFileURL(m.version) };
  }
  try {
    const t = await docText();
    return { status: 'ready', kind, text: t.text || '', revision: t.revision || '', truncated: false, total: (t.text || '').length };
  } catch (e) {
    // Over the editable cap the text endpoint refuses; the byte stream
    // still answers a capped window.
    if (e instanceof ApiError && (e.status === 413 || e.code === 'not_text')) {
      const f = await docFileText(TEXT_CAP);
      // A Markdown or diagram source cut at the cap cannot render — it
      // shows as highlighted text, the preview's own rule.
      const shown = f.truncated && (kind === 'markdown' || kind === 'diagram') ? 'text' : kind;
      return { status: 'ready', kind: shown, text: f.text, truncated: f.truncated, shown: f.shown, total: f.total };
    }
    throw e;
  }
}

export function DocPage() {
  const [meta, setMeta] = useState(null);
  const [view, setView] = useState({ status: 'loading' });
  const [editing, setEditing] = useState(false);
  const [editState, setEditState] = useState({ dirty: false, saving: false, status: '' });
  const [banner, setBanner] = useState(''); // '' | 'unsaved' | 'saved'
  const [confirmQ, setConfirmQ] = useState(null);
  const [notice, setNotice] = useState('');
  const noticeTimer = useRef(0);

  const versionRef = useRef('');
  const metaRef = useRef(null);
  const editingRef = useRef(false);
  const savedRevRef = useRef('');
  const savedTextRef = useRef('');
  const bannerVerRef = useRef('');
  const dirtyRef = useRef(false);
  const dirtyPostRef = useRef(false);
  const loadSeq = useRef(0);
  const editCtl = useRef({});
  metaRef.current = meta;
  editingRef.current = editing;

  // refresh rereads the content for the version the stream reported and
  // keeps the scroller where it was — the container never remounts.
  const refresh = useCallback(async (m) => {
    const seq = ++loadSeq.current;
    try {
      const next = await loadContent(m);
      if (seq !== loadSeq.current) return;
      setView(next);
    } catch (e) {
      if (seq !== loadSeq.current) return;
      setView(e instanceof ApiError && e.status === 404 && e.code === 'not_found'
        ? { status: 'gone' }
        : { status: 'error', error: fileErrorText(e, m?.name) });
    }
  }, []);

  // onChange runs once, from the stream effect — everything it needs
  // arrives through refs so no render's closure goes stale.
  const onChange = useCallback(async (v) => {
    const m = metaRef.current;
    if (!v || v === versionRef.current || !m) return;
    versionRef.current = v;
    const next = { ...m, version: v };
    metaRef.current = next;
    setMeta(next);
    // Unsaved edits are never replaced: the disk change raises the
    // banner and the refresh waits for the owner's choice.
    if (editingRef.current && dirtyRef.current) {
      setBanner('unsaved');
      return;
    }
    await refresh(next);
    // A change after the owner's own save gets its own banner, once per
    // version — the revision probe tells our write from a foreign one.
    if (savedRevRef.current && (TEXT_KINDS.has(next.kind) || next.kind === 'table')) {
      try {
        const t = await docText();
        if (t.revision !== savedRevRef.current && bannerVerRef.current !== v) {
          bannerVerRef.current = v;
          setBanner('saved');
        }
      } catch { /* the probe is advisory */ }
    }
  }, [refresh]);
  const onGone = useCallback(() => {
    // The file's return reports a change even at the version last held
    // — the remembered one must not dedupe it away.
    versionRef.current = '';
    setView({ status: 'gone' });
  }, []);

  // The receipt a copy save owes the owner — this page has no toast
  // host, so it flashes its own pill and clears itself.
  const flash = (msg) => {
    setNotice(msg);
    clearTimeout(noticeTimer.current);
    noticeTimer.current = setTimeout(() => setNotice(''), 3500);
  };

  // First load: meta, then the kind's content, then the stream.
  useEffect(() => {
    let dead = false;
    (async () => {
      try {
        const m = await docMeta();
        if (dead) return;
        document.title = m.name || 'Document';
        versionRef.current = m.version || '';
        setMeta(m);
        // A fresh page carries no edits: clear any dirty mark an older
        // visit left so guarded exits stay open.
        void docDirty(false).catch(() => {});
        await refresh(m);
      } catch (e) {
        if (dead) return;
        setView(e instanceof ApiError && e.status === 404 && e.code === 'not_found'
          ? { status: 'gone' }
          : { status: 'error', error: fileErrorText(e) });
      }
    })();
    return () => { dead = true; };
  }, [refresh]);

  useEffect(() => watchDoc(onChange, onGone), [onChange, onGone]);

  // data-ready tells the smoke harness the page drew — or failed.
  useEffect(() => {
    if (view.status === 'ready') document.documentElement.dataset.ready = '1';
    else if (view.status === 'gone' || view.status === 'error') document.documentElement.dataset.ready = 'error';
  }, [view.status]);

  // A save or a reload clears the dirty editor; the disk version then
  // refreshes underneath and the unsaved banner retires.
  useEffect(() => {
    if (editState.dirty || banner !== 'unsaved') return;
    setBanner('');
    if (meta) void refresh(meta);
  }, [editState.dirty, banner, meta, refresh]);

  // The editor's source: the document endpoints, with the last save's
  // revision and text remembered for the changed-after-save banner.
  const editSource = useMemo(() => ({
    read: async () => {
      const t = await docText();
      return { text: t.text || '', revision: t.revision || '' };
    },
    write: async (text, revision) => {
      const r = await docPutText(text, revision, false);
      savedRevRef.current = r.revision || '';
      savedTextRef.current = text;
      setBanner('');
      return { revision: r.revision || '' };
    },
    saveCopy: async (text) => {
      const r = await docPutText(text, '', true);
      return { path: r.path || '', revision: r.revision || '' };
    },
  }), []);

  const ask = (opts) => new Promise((resolve) => setConfirmQ({ ...opts, resolve }));

  const onEditState = (es) => {
    dirtyRef.current = !!es.dirty;
    setEditState(es);
    if (!!es.dirty !== dirtyPostRef.current) {
      dirtyPostRef.current = !!es.dirty;
      void docDirty(!!es.dirty).catch(() => {});
    }
  };

  // Leaving the editor — saved or discarded — clears the dirty mark and
  // reloads the view from the file, so a Cancel → Discard never leaves
  // the tab guarded or the view stale.
  const exitEdit = () => {
    setEditing(false);
    setEditState({ dirty: false, saving: false, status: '' });
    dirtyRef.current = false;
    if (dirtyPostRef.current) {
      dirtyPostRef.current = false;
      void docDirty(false).catch(() => {});
    }
    const m = metaRef.current;
    if (m) void refresh(m);
  };

  const canEdit = !!meta?.editable && meta.size <= EDIT_CAP;
  const showEdit = canEdit && !editing && view.status === 'ready'
    && (TEXT_KINDS.has(view.kind) || view.kind === 'table');

  const reload = () => void editCtl.current?.reload?.();
  const saveCopyEdits = async () => {
    const r = await editCtl.current?.saveCopy?.();
    if (r?.path) flash(`Saved as ${baseName(r.path)}.`);
  };
  // The saved-version copy: the text the owner last wrote, not whatever
  // the refreshed view now shows.
  const saveMyVersion = async () => {
    if (!savedTextRef.current) return;
    try {
      const r = await docPutText(savedTextRef.current, '', true);
      if (r?.path) {
        flash(`Saved as ${baseName(r.path)}.`);
        setBanner('');
      }
    } catch (e) {
      flash(fileErrorText(e, meta?.name));
    }
  };

  const answerConfirm = (yes) => {
    const q = confirmQ;
    setConfirmQ(null);
    q?.resolve(yes);
  };

  const viewer = () => {
    if (view.status === 'loading') {
      return html`<div class="flex items-center gap-2 text-muted text-sm justify-center py-16"><${Spinner} /> Loading the file…</div>`;
    }
    if (view.status === 'gone') {
      return html`<div class="flex items-start gap-2 text-sm text-muted justify-center py-16 px-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>This file was moved or deleted.</span></div>`;
    }
    if (view.status === 'error') {
      return html`<div class="flex items-start gap-2 text-sm text-muted justify-center py-16 px-6"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>${view.error}</span></div>`;
    }
    switch (view.kind) {
      case 'office':
        return html`<div class="flex items-start gap-2 text-sm text-muted justify-center py-16 px-6 max-w-xl"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>This Word, Excel, or PowerPoint file has no viewer here yet. Use Download in the toolbar to open it.</span></div>`;
      case 'unsupported':
        return html`<div class="flex items-start gap-2 text-sm text-muted justify-center py-16 px-6 max-w-xl"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>There is no viewer for this kind of file. Use Download in the toolbar to open it.</span></div>`;
      case 'tooLarge':
        return html`<div class="flex items-start gap-2 text-sm text-muted justify-center py-16 px-6 max-w-xl"><${Icon} name="alert" size=${16} class="text-warn shrink-0 mt-0.5" /><span>This file is too large to show as a table. Use Download in the toolbar to open it.</span></div>`;
      case 'table':
        return html`<${CsvTable} text=${view.text} name=${meta.name} />`;
      case 'image':
      case 'video':
      case 'audio':
      case 'pdf':
        return html`<div class="flex-1 min-h-0 p-3 flex flex-col">
          <${Viewer} kind=${view.kind} name=${meta.name} url=${view.url}
            class=${view.kind === 'image' ? 'h-full' : view.kind === 'pdf' ? 'h-full w-full rounded-lg border border-line bg-white' : undefined} />
        </div>`;
      case 'markdown':
      case 'diagram':
      case 'text':
      default:
        return html`<div class="flex-1 overflow-auto px-5 py-4">
          ${view.truncated && html`<div class="text-xs text-faint mb-3">Showing the first ${fmtSize(view.shown ?? TEXT_CAP)} of ${fmtSize(view.total)}.</div>`}
          <${Viewer} kind=${TEXT_KINDS.has(view.kind) ? view.kind : 'text'} name=${meta.name} text=${view.text} source=${view.text} />
        </div>`;
    }
  };

  return html`<div class="h-full flex flex-col min-h-0 bg-bg text-fg">
    <header class="flex items-center gap-3 px-4 h-12 border-b border-line shrink-0">
      <div class="min-w-0 flex-1">
        <div class="text-sm font-medium truncate">${meta?.name || 'Document'}</div>
        ${meta?.path && html`<div class="text-2xs text-faint truncate">${meta.path}</div>`}
      </div>
      ${showEdit && html`<${Button} onClick=${() => setEditing(true)}><${Icon} name="pencil" size=${14} /> Edit</${Button}>`}
    </header>
    ${banner === 'unsaved' && html`<div class="flex flex-wrap items-center gap-2 border-b border-line bg-raised px-4 py-2 text-sm shrink-0">
      <span class="grow basis-full sm:basis-0 min-w-0 text-muted">This file changed on disk. Your edits are not saved.</span>
      <${Button} kind="ghost" class="h-7 px-2 text-sm" onClick=${reload}>Reload</${Button}>
      <${Button} class="h-7 px-2 text-sm" onClick=${() => void saveCopyEdits()}>Save a copy</${Button}>
    </div>`}
    ${banner === 'saved' && html`<div class="flex flex-wrap items-center gap-2 border-b border-line bg-raised px-4 py-2 text-sm shrink-0">
      <span class="grow basis-full sm:basis-0 min-w-0 text-muted">This file changed after you saved it.</span>
      <${Button} class="h-7 px-2 text-sm" onClick=${() => void saveMyVersion()}>Save my version as a copy</${Button}>
      <${Button} kind="ghost" class="h-7 px-2 text-sm" onClick=${() => setBanner('')}>Dismiss</${Button}>
    </div>`}
    <div class="flex-1 min-h-0 flex flex-col">
      ${editing && meta
        ? html`<div class="flex-1 min-h-0 flex flex-col px-4 py-3">
            <${TextEditor} path=${meta.path} name=${meta.name} ctl=${editCtl} source=${editSource}
              confirm=${ask} onExit=${exitEdit} onEditState=${onEditState}
              unloadGuard=${false}
              onConflict=${() => setBanner('unsaved')} />
            <div class="flex items-center gap-2 pt-3 shrink-0">
              <span class="mr-auto text-sm text-muted min-w-0 truncate">${editState.status}</span>
              <${Button} kind="ghost" onClick=${() => void editCtl.current?.cancel?.()}>Cancel</${Button}>
              <${Button} kind="primary" disabled=${!editState.dirty || editState.saving}
                onClick=${() => void editCtl.current?.save?.()}>Save</${Button}>
            </div>
          </div>`
        : html`<div class="flex-1 min-h-0 flex flex-col">${viewer()}</div>`}
    </div>
    ${notice && html`<div role="status" class="fixed bottom-4 right-4 z-50 rounded-lg bg-fg text-bg px-3 py-2 text-sm shadow-pop">${notice}</div>`}
    ${confirmQ && html`<${Dialog} open=${true} onClose=${() => answerConfirm(false)} backdrop=${true}
      title=${confirmQ.title} class="w-[min(440px,calc(100vw-24px))]"
      footer=${html`<${Button} kind="ghost" autofocus onClick=${() => answerConfirm(false)}>${confirmQ.cancel || 'Cancel'}</${Button}>
        <${Button} kind=${confirmQ.danger === false ? 'primary' : 'danger'} onClick=${() => answerConfirm(true)}>${confirmQ.confirm}</${Button}>`}>
      ${confirmQ.body && html`<p class="text-muted">${confirmQ.body}</p>`}
    </${Dialog}>`}
  </div>`;
}
