// Backup & restore — the backup panel. The page renders the server's
// preflight (what a selection would hold, which threads are running,
// whether credentials ride along) and the job's progress; sizes, busy
// threads, and the sealed/plain outcome are the server's answers, never
// computed here. The optional password goes to POST /api/backup once: it
// is never stored, never put in a URL, and the fields clear when the popup
// closes.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { toast } from '../lib/store.js';
import { errorText } from '../lib/api.js';
import { BACKUP_CATEGORIES, CATEGORY_LABELS, preflight, startBackup, progress, cancelBackup, downloadHref, restoreState, restoreUpload, restoreUnlock, restoreDelete, restoreConfirm, restoreConfirmProgress, restoreClearResult, settleRestore, importPreview, importConfirm } from '../lib/backup.js';
import { cx, Button, Checkbox, Dialog, ErrorBlock, Spinner, Toggle } from './ui.js';
import { Icon } from './icons.js';

const POLL_MS = 1000;
const CATEGORY_LABEL = CATEGORY_LABELS;
const BUSY_COPY = 'A backup is already waiting for download. Download it or discard it first.';
const MISMATCH_COPY = 'The passwords do not match.';
const EMPTY_NOTE = 'Choose at least one category.';
const FALLBACK_ERROR = 'The backup did not finish. Try again.';

const card = 'rounded-xl border border-line bg-panel divide-y divide-line';
const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';
const downloadCls = 'inline-flex items-center justify-center gap-1.5 h-8 px-3 rounded-lg bg-accent text-accent-fg text-[13px] font-medium hover:brightness-110';

const fmtSize = (n) => (n < 1024 ? `${n} B` : n < 1 << 20 ? `${(n / 1024).toFixed(1)} KB` : n < 1 << 30 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${(n / (1 << 30)).toFixed(1)} GB`);

// sizeText renders one preflight category row's size. `size` is the
// contract's byte estimate; `units` is its snapshot-unit count, so a
// numeric count reads as ". N units". A string units is a unit label:
// 'bytes' takes the human format, anything else prints raw. A missing
// units shows the size alone.
const sizeText = (c) => {
  if (!c || typeof c.size !== 'number') return '';
  if (typeof c.units === 'string' && c.units !== 'bytes') return `${c.size} ${c.units}`;
  const size = fmtSize(c.size);
  return typeof c.units === 'number' && c.units > 0 ? `${size} · ${c.units} ${c.units === 1 ? 'unit' : 'units'}` : size;
};

const mapPhase = (state) => (state === 'running' || state === 'succeeded' || state === 'failed' || state === 'canceled' ? state : 'idle');

export function BackupPage() {
  const [picked, setPicked] = useState(() => new Set(BACKUP_CATEGORIES));
  const [sizes, setSizes] = useState(null);
  const [sizesError, setSizesError] = useState('');
  const [sizesLoading, setSizesLoading] = useState(true);
  const [sizesNonce, setSizesNonce] = useState(0);
  const [job, setJob] = useState(null);
  const [phase, setPhase] = useState('loading');
  const [popup, setPopup] = useState(null); // { cats, preflight } | null
  const [pw, setPw] = useState('');
  const [pw2, setPw2] = useState('');
  const [pwErr, setPwErr] = useState('');
  const [popupErr, setPopupErr] = useState('');
  const [busy, setBusy] = useState('');
  const seq = useRef(0);

  const selected = () => BACKUP_CATEGORIES.filter((c) => picked.has(c));

  // The panel's per-category sizes follow the selection; the latest
  // request wins so a fast toggle never lands a stale answer.
  useEffect(() => {
    const list = selected();
    const mine = ++seq.current;
    if (!list.length) { setSizes(null); setSizesError(''); setSizesLoading(false); return; }
    setSizesLoading(true);
    preflight(list)
      .then((pf) => { if (seq.current === mine) { setSizes(pf); setSizesError(''); setSizesLoading(false); } })
      .catch((e) => { if (seq.current === mine) { setSizes(null); setSizesError(errorText(e)); setSizesLoading(false); } });
  }, [picked, sizesNonce]);

  // On open, adopt whatever job the server already holds — a ready archive
  // from before, or one still running.
  useEffect(() => {
    let live = true;
    progress()
      .then((p) => { if (live) { setJob(p); setPhase(mapPhase(p?.state)); } })
      .catch(() => { if (live) setPhase('idle'); });
    return () => { live = false; };
  }, []);

  const syncJob = async () => {
    try {
      const p = await progress();
      setJob(p);
      setPhase(mapPhase(p?.state));
      return p;
    } catch { return null; }
  };

  // While the job runs, read its progress once a second and stop on any
  // terminal state — succeeded, failed, canceled, or idle.
  useEffect(() => {
    if (phase !== 'running') return;
    const t = setInterval(async () => {
      try {
        const p = await progress();
        setJob(p);
        const next = mapPhase(p?.state);
        if (next !== 'running') { setPhase(next); setSizesNonce((n) => n + 1); }
      } catch { /* a dropped read is not a failed backup; the next tick retries */ }
    }, POLL_MS);
    return () => clearInterval(t);
  }, [phase]);

  const toggleCat = (c, on) => setPicked((prev) => {
    const next = new Set(prev);
    if (on) next.add(c); else next.delete(c);
    return next;
  });

  // The popup is built from a fresh preflight so its warnings describe
  // the threads running right now, not the panel's earlier read. An empty
  // selection opens it without a request — the server would refuse one.
  const openPopup = async () => {
    setPopupErr('');
    const list = selected();
    if (!list.length) { setPopup({ cats: [], preflight: null }); return; }
    setBusy('preflight');
    try {
      const pf = await preflight(list);
      setPopup({ cats: list, preflight: pf });
    } catch (e) {
      toast(errorText(e), 'error');
    } finally { setBusy(''); }
  };

  const closePopup = () => {
    setPopup(null);
    setPw(''); setPw2(''); setPwErr(''); setPopupErr('');
  };

  const continueBackup = async () => {
    if (pw !== pw2) { setPwErr(MISMATCH_COPY); return; }
    setBusy('start'); setPopupErr('');
    try {
      const p = await startBackup({ categories: popup.cats, password: pw || undefined });
      setJob(p);
      const next = mapPhase(p?.state);
      setPhase(next);
      closePopup();
      if (next !== 'running') setSizesNonce((n) => n + 1);
    } catch (e) {
      if (e?.status === 409 && e?.code === 'backup_busy') {
        setPopupErr(BUSY_COPY);
        syncJob();
      } else {
        setPopupErr(errorText(e));
      }
    } finally { setBusy(''); }
  };

  // Cancel on a running job and Backup again on a finished one are the
  // same server call: DELETE /api/backup cancels and/or discards, then
  // the panel reads the idle state back.
  const discardJob = async () => {
    setBusy('discard');
    try { await cancelBackup(); } catch (e) { toast(errorText(e), 'error'); }
    await syncJob();
    setSizesNonce((n) => n + 1);
    setBusy('');
  };

  const pct = job?.unitsTotal ? Math.round((job.unitsDone / job.unitsTotal) * 100) : null;
  const sizeFor = (c) => sizeText((sizes?.categories || []).find((x) => x.category === c));
  const runningThreads = (popup?.preflight?.busyThreads || []).filter((b) => b.running);
  const credentialsNote = popup?.preflight?.includesCredentials === true;

  return html`<div class="flex flex-col gap-8">
    <div>
      <h2 class="text-[17px] font-semibold">Backup & restore</h2>
      <p class="text-muted text-[13px] mt-0.5">Save this install to a file, or restore one.</p>
    </div>
    ${phase === 'loading' && html`<div class="flex items-center gap-2 text-muted text-[13px]"><${Spinner} /> Loading…</div>`}
    ${phase === 'idle' && html`<section class="flex flex-col gap-3">
      <div class=${card}>
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div class="text-[13px] font-medium">Create a backup</div>
          <span class="inline-flex items-center gap-2 text-[13px]"><${Toggle} checked=${picked.size === BACKUP_CATEGORIES.length} onChange=${(on) => setPicked(on ? new Set(BACKUP_CATEGORIES) : new Set())} label="Full backup" />Full backup</span>
        </div>
        <div class="px-4 py-3 flex flex-col gap-2.5" aria-label="Backup categories">
          ${BACKUP_CATEGORIES.map((c) => html`<div key=${c} class="flex items-center justify-between gap-3">
            <${Checkbox} checked=${picked.has(c)} onChange=${(on) => toggleCat(c, on)} class="min-w-0">${CATEGORY_LABEL[c]}</${Checkbox}>
            <span class="text-xs text-faint tabular-nums shrink-0">${sizesLoading ? '' : sizeFor(c)}</span>
          </div>`)}
        </div>
        <div class="px-4 py-3.5 flex items-center justify-end gap-3">
          <${Button} kind="primary" onClick=${openPopup} busy=${busy === 'preflight'} disabled=${!!busy && busy !== 'preflight'}>Create backup…</${Button}>
        </div>
      </div>
      ${sizesLoading && html`<div class="text-xs text-faint">Sizing the selection…</div>`}
      ${sizesError && html`<${ErrorBlock} title="Could not size the selection" message=${sizesError} onRetry=${() => setSizesNonce((n) => n + 1)} />`}
    </section>`}
    ${phase === 'running' && html`<section class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      <div class="h-1.5 rounded-full bg-line overflow-hidden"><div class="h-full bg-accent transition-all" style=${{ width: (pct ?? 5) + '%' }}></div></div>
      <div class="text-xs text-muted" role="status">Backing up…${job?.phase ? ' ' + job.phase : ''}${pct != null ? ' · ' + pct + '%' : ''}</div>
      <div><${Button} onClick=${discardJob} busy=${busy === 'discard'}>Cancel</${Button}></div>
    </div></section>`}
    ${phase === 'succeeded' && html`<section class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      <div class="text-[13px] font-medium">Backup ready</div>
      <div class="text-[13px] break-all">${job?.fileName || 'Backup archive'}</div>
      <div class="text-xs text-muted">${typeof job?.fileSize === 'number' ? fmtSize(job.fileSize) : ''}</div>
      <div class="flex items-center gap-2">
        <a class=${downloadCls} href=${downloadHref()} download=${job?.fileName || ''}><${Icon} name="download" size=${14} /> Download backup</a>
        <${Button} onClick=${discardJob} busy=${busy === 'discard'}>Backup again</${Button}>
      </div>
    </div></section>`}
    ${(phase === 'failed' || phase === 'canceled') && html`<section class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      <div class="text-[13px] font-medium">${phase === 'failed' ? 'Backup failed' : 'Backup canceled'}</div>
      <div class="text-[13px] text-muted">${job?.error?.trim() ? job.error : phase === 'failed' ? FALLBACK_ERROR : 'The backup was canceled.'}</div>
      <div><${Button} onClick=${discardJob} busy=${busy === 'discard'}>Backup again</${Button}></div>
    </div></section>`}
    <${Dialog} open=${!!popup} onClose=${closePopup} title="Create this backup?"
      footer=${html`<${Button} onClick=${closePopup}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${continueBackup} busy=${busy === 'start'} disabled=${!(popup?.cats?.length) || (!!busy && busy !== 'start')}>Continue</${Button}>`}>
      <div class="flex flex-col gap-4">
        ${runningThreads.length > 0 && html`<div class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2.5 text-[13px]">
          <div>These threads are running. Anything they write after the backup starts is not in the archive.</div>
          <ul class="mt-1.5 flex flex-col gap-0.5 text-muted">${runningThreads.map((t) => html`<li key=${t.conversationId}>${t.title || t.conversationId}</li>`)}</ul>
        </div>`}
        ${credentialsNote && html`<div class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2.5 text-[13px]">
          This file will hold every API key and session. Anyone with the file can use them unless you set a password.
        </div>`}
        <div class="flex flex-col gap-3">
          <label class="flex flex-col gap-1 text-[13px]">
            <span class="font-medium">Password (optional)</span>
            <input type="password" class=${inputCls} autocomplete="off" value=${pw}
              onInput=${(e) => { setPw(e.target.value); setPwErr(''); }} />
          </label>
          <label class="flex flex-col gap-1 text-[13px]">
            <span class="font-medium">Repeat password</span>
            <input type="password" class=${inputCls} autocomplete="off" value=${pw2}
              onInput=${(e) => { setPw2(e.target.value); setPwErr(''); }} />
          </label>
          <div class="text-xs text-muted">With a password the file is .nsbak and it can only be restored in NusaShell. Without one it is a plain .zip.</div>
          ${!(popup?.cats?.length) && html`<div class="text-xs text-muted">${EMPTY_NOTE}</div>`}
          ${pwErr && html`<div class="text-xs text-bad" role="alert">${pwErr}</div>`}
          ${popupErr && html`<div class="text-xs text-bad break-words" role="alert">${popupErr}</div>`}
        </div>
      </div>
    </${Dialog}>
    <${RestoreSection} />
    <${ChatImportSection} />
  </div>`;
}

// ---- restore (Import & restart) ----

const RESTORE_BUSY = 'Another upload or restore is running. Wait for it to finish.';
const MODE_LABEL = { replace: 'Replace this install', extend: 'Add to this install' };
const MODE_CONSEQUENCE = {
  replace: 'The current data moves to a pre-restore folder, then NusaShell restarts.',
  extend: 'Adds the selected categories to this install, then NusaShell restarts.',
};

// phaseFor reads the server's restore state into the panel's stage. The
// client never guesses: intake.state, confirm.state, and lastResult are
// the only witnesses.
const restorePhase = (v) => (v?.confirm?.state === 'running' ? 'applying'
  : v?.lastResult ? 'result'
  : { ready: 'ready', locked: 'locked', invalid: 'invalid', uploading: 'uploading' }[v?.intake?.state] || 'choose');

export function RestoreSection({ probe = settleRestore } = {}) {
  const [view, setView] = useState(null);
  const [phase, setPhase] = useState('loading');
  const [pw, setPw] = useState('');
  const [pwErr, setPwErr] = useState('');
  const [mode, setMode] = useState('');
  const [cats, setCats] = useState(() => new Set());
  const [askPw, setAskPw] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [prog, setProg] = useState(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState('');
  const fileRef = useRef();
  const live = useRef(true);

  const refresh = async () => {
    const v = await restoreState();
    if (!live.current) return v;
    setView(v);
    setPhase((p) => (['applying', 'restarting', 'stuck'].includes(p) ? p : restorePhase(v)));
    return v;
  };

  useEffect(() => {
    live.current = true;
    refresh().catch(() => { if (live.current) { setPhase('choose'); setErr('Could not read the restore state.'); } });
    return () => { live.current = false; };
  }, []);

  // While an upload is in flight the intake's bytesReceived is the live
  // read; the POST's own answer lands the final state.
  useEffect(() => {
    if (phase !== 'uploading') return;
    const t = setInterval(() => { refresh().catch(() => {}); }, 1000);
    return () => clearInterval(t);
  }, [phase]);

  const pick = async (e) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setPhase('uploading'); setErr(''); setProg(null); setPw(''); setPwErr(''); setAskPw(false); setMode(''); setCats(new Set());
    const poll = setInterval(() => { refresh().catch(() => {}); }, 1000);
    try {
      await restoreUpload(file);
      clearInterval(poll);
      const v = await refresh();
      const next = restorePhase(v);
      setPhase(next);
      // Seed the mode and extend categories from the server's preview.
      const p = v?.preview;
      if (p?.modes?.length) {
        setMode(p.modes[0]);
        setCats(new Set((p.archive?.categories || []).map((c) => c.category)));
      }
    } catch (ex) {
      clearInterval(poll);
      // The upload may have landed before the connection dropped: adopt
      // whatever the server actually staged before calling it a failure.
      try { const v = await refresh(); setPhase(restorePhase(v)); } catch { setPhase('choose'); }
      setErr(ex?.status === 409 ? RESTORE_BUSY : errorText(ex));
    }
  };

  const unlock = async () => {
    setBusy('unlock'); setPwErr('');
    try {
      await restoreUnlock(pw);
      setPw('');
      const v = await refresh();
      const p = v?.preview;
      if (p?.modes?.length) { setMode(p.modes[0]); setCats(new Set((p.archive?.categories || []).map((c) => c.category))); }
    } catch (ex) { setPwErr(errorText(ex)); }
    setBusy('');
  };

  const discard = async () => {
    setBusy('discard');
    try { await restoreDelete(); } catch (ex) { setErr(errorText(ex)); }
    try { const v = await refresh(); setPhase(restorePhase(v)); } catch { setPhase('choose'); }
    setBusy('');
  };

  const runSettle = async () => {
    const out = await probe({
      progress: restoreConfirmProgress,
      sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
      reload: () => location.reload(),
      onProgress: (p) => {
        if (!live.current) return;
        setProg(p);
        if (p?.phase === 'restart' || p?.restart) setPhase('restarting');
      },
    });
    if (out.outcome === 'failed') {
      setErr(out.error || 'The restore did not finish.');
      try { const v = await refresh(); setPhase(restorePhase(v)); } catch { setPhase('choose'); }
    } else if (out.outcome === 'timeout') {
      setPhase('stuck');
    }
  };

  const doConfirm = async () => {
    setConfirmOpen(false);
    setBusy('confirm'); setErr('');
    const body = { mode };
    if (mode === 'extend') body.categories = [...cats];
    if (view?.preview?.login?.outcome === 'ask' && askPw) body.restoreOwnerPassword = true;
    try {
      const p = await restoreConfirm(body);
      setProg(p);
      setPhase('applying');
      runSettle();
    } catch (ex) {
      if (ex?.status === 409) {
        setErr(RESTORE_BUSY);
        setPhase('ready');
      } else {
        setErr(errorText(ex));
        try { const v = await refresh(); setPhase(restorePhase(v)); } catch { setPhase('choose'); }
      }
    } finally { setBusy(''); }
  };

  const clearResult = async () => {
    setBusy('clear');
    try { await restoreClearResult(); } catch (ex) { setErr(errorText(ex)); }
    try { const v = await restoreState(); setView(v); setPhase(restorePhase(v)); } catch { setPhase('choose'); }
    setBusy('');
  };

  const p = view?.preview;
  const intake = view?.intake;
  const result = view?.lastResult;
  const pct = intake?.size ? Math.round((intake.bytesReceived / intake.size) * 100) : null;
  const extendCats = p?.archive?.categories || [];
  const canConfirm = mode === 'replace' || (mode === 'extend' && cats.size > 0);

  return html`<section class="flex flex-col gap-3">
    <input ref=${fileRef} type="file" accept=".zip,.nsbak" class="hidden" onChange=${pick} />
    <div>
      <h3 class="text-[14px] font-semibold">Import & restart</h3>
      <p class="text-xs text-muted mt-0.5">Restore this install from a backup file. NusaShell restarts to apply it.</p>
    </div>
    ${phase === 'loading' && html`<div class="flex items-center gap-2 text-muted text-[13px]"><${Spinner} /> Loading…</div>`}
    ${phase === 'choose' && html`<div class=${card}>
      <div class="px-4 py-3.5 flex items-center justify-between gap-4">
        <div class="text-[13px] font-medium">Restore a backup</div>
        <${Button} onClick=${() => fileRef.current?.click()}><${Icon} name="folderUp" size=${14} /> Choose backup file…</${Button}>
      </div>
    </div>`}
    ${phase === 'uploading' && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-2">
      <div class="text-[13px]">Uploading ${intake?.name || 'backup'}…${pct != null ? ' ' + pct + '%' : ''}</div>
      <div class="h-1.5 rounded-full bg-line overflow-hidden"><div class="h-full bg-accent transition-all" style=${{ width: (pct ?? 5) + '%' }}></div></div>
    </div></div>`}
    ${phase === 'locked' && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      <div class="text-[13px] font-medium">This backup is encrypted.</div>
      <label class="flex flex-col gap-1 text-[13px] max-w-xs">
        <span class="font-medium">Password</span>
        <input type="password" class=${inputCls} autocomplete="off" value=${pw} onInput=${(e) => { setPw(e.target.value); setPwErr(''); }} />
      </label>
      ${pwErr && html`<div class="text-xs text-bad" role="alert">${pwErr}</div>`}
      <div class="flex items-center gap-2">
        <${Button} kind="primary" onClick=${unlock} busy=${busy === 'unlock'}>Unlock</${Button}>
        <${Button} onClick=${() => fileRef.current?.click()}>Choose another file…</${Button}>
      </div>
    </div></div>`}
    ${phase === 'invalid' && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      <div class="text-[13px] text-muted">${intake?.reason?.detail || 'This file is not a valid NusaShell backup.'}</div>
      <div class="flex items-center gap-2">
        <${Button} onClick=${() => fileRef.current?.click()}>Choose another file…</${Button}>
        <${Button} onClick=${discard} busy=${busy === 'discard'}>Discard</${Button}>
      </div>
    </div></div>`}
    ${phase === 'ready' && p && html`<div class=${card}>
      <div class="px-4 py-3.5 flex flex-col gap-1">
        <div class="text-[13px] font-medium break-all">${p.archive?.name || 'Backup archive'}</div>
        <div class="text-xs text-muted">${typeof p.archive?.size === 'number' ? fmtSize(p.archive.size) : ''}</div>
      </div>
      <div class="px-4 py-3 flex flex-col gap-2 text-[13px]">
        ${p.modes?.length > 1 && html`<div class="flex flex-col gap-1.5" role="radiogroup" aria-label="Restore mode">
          ${p.modes.map((m) => html`<button key=${m} type="button" role="radio" aria-checked=${mode === m}
            onClick=${() => setMode(m)}
            class=${cx('text-left rounded-lg border px-3 py-2', mode === m ? 'border-accent bg-hover' : 'border-line')}>${MODE_LABEL[m] || m}</button>`)}
        </div>`}
        ${p.modes?.length === 1 && html`<div class="text-[13px] font-medium">${MODE_LABEL[p.modes[0]] || p.modes[0]}</div>`}
        ${mode && html`<div class="text-xs text-muted">${MODE_CONSEQUENCE[mode]}</div>`}
        ${p.threads?.overwritten?.length > 0 && html`<div>
          <div class="text-xs font-medium text-muted mb-1">Will be replaced:</div>
          <ul class="flex flex-col gap-0.5 text-muted">${p.threads.overwritten.map((t) => html`<li key=${t.id}>${t.title || t.id}</li>`)}</ul>
        </div>`}
        ${p.threads?.removed?.length > 0 && html`<div>
          <div class="text-xs font-medium text-muted mb-1">Not in this backup — kept:</div>
          <ul class="flex flex-col gap-0.5 text-muted">${p.threads.removed.map((t) => html`<li key=${t.id}>${t.title || t.id}</li>`)}</ul>
        </div>`}
        ${p.threads?.added > 0 && html`<div class="text-xs text-muted">${p.threads.added} thread${p.threads.added === 1 ? '' : 's'} will be added.</div>`}
        ${p.collisions?.length > 0 && html`<div>
          <div class="text-xs font-medium text-muted mb-1">Renames:</div>
          <ul class="flex flex-col gap-0.5 text-muted">${p.collisions.map((c, i) => html`<li key=${i}>${c.old} → ${c.new}</li>`)}</ul>
        </div>`}
        ${p.missingPaths?.length > 0 && html`<div>
          <div class="text-xs font-medium text-muted mb-1">Paths not on this machine:</div>
          <ul class="flex flex-col gap-0.5 text-muted">${p.missingPaths.map((path) => html`<li key=${path} class="break-all">${path}</li>`)}</ul>
        </div>`}
        ${p.interrupted?.length > 0 && html`<div class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-[13px]">
          <div class="font-medium">The restart interrupts these threads:</div>
          <ul class="mt-1 flex flex-col gap-0.5 text-muted">${p.interrupted.map((t) => html`<li key=${t.conversationId}>${t.title || t.conversationId}</li>`)}</ul>
        </div>`}
        ${p.archive?.includesCredentials && html`<div class="text-xs text-muted">Includes API keys and sessions.</div>`}
        ${p.login?.outcome === 'ask' && html`<div class="flex flex-col gap-1">
          <${Checkbox} checked=${askPw} onChange=${setAskPw}>Restore the NusaShell password from this backup</${Checkbox}>
          <div class="text-xs text-muted">You must know that password to log in after the restart.</div>
        </div>`}
        ${p.login?.outcome === 'kept' && html`<div class="text-xs text-muted">Your current password and login stay as they are.</div>`}
        ${mode === 'extend' && extendCats.length > 0 && html`<div class="flex flex-col gap-1.5">
          <div class="text-xs font-medium">Categories to add</div>
          <div class="flex flex-col gap-1">${extendCats.map((c) => html`<div key=${c.category}>
            <${Checkbox} checked=${cats.has(c.category)} onChange=${(on) => setCats((prev) => { const n = new Set(prev); if (on) n.add(c.category); else n.delete(c.category); return n; })}>${CATEGORY_LABEL[c.category] || c.category}</${Checkbox}>
          </div>`)}</div>
          ${cats.size === 0 && html`<div class="text-xs text-muted">Choose at least one category.</div>`}
        </div>`}
      </div>
      <div class="px-4 py-3.5 flex items-center justify-end gap-2">
        <${Button} onClick=${discard} busy=${busy === 'discard'}>Discard</${Button}>
        <${Button} kind="primary" disabled=${!canConfirm || !!busy} onClick=${() => setConfirmOpen(true)}>Restore and restart</${Button}>
      </div>
    </div>`}
    ${phase === 'applying' && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-2">
      <div class="text-[13px]">Applying the restore…${prog?.phase ? ' ' + prog.phase : ''}</div>
      <div class="h-1.5 rounded-full bg-line overflow-hidden"><div class="h-full bg-accent transition-all" style=${{ width: (prog?.filesTotal ? Math.round((prog.filesDone / prog.filesTotal) * 100) : 5) + '%' }}></div></div>
    </div></div>`}
    ${phase === 'restarting' && html`<div class=${card}><div class="px-4 py-4 text-[13px]">Restarting NusaShell…</div></div>`}
    ${phase === 'stuck' && html`<div class=${card}><div class="px-4 py-4 flex items-center justify-between gap-3">
      <span class="text-[13px] text-muted">NusaShell has not come back yet.</span>
      <${Button} onClick=${() => location.reload()}>Reload page</${Button}>
    </div></div>`}
    ${phase === 'result' && result && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-3">
      ${result.rolledBack || result.state === 'failed'
        ? html`<div class="text-[13px] text-muted">The restore did not complete and was rolled back.${result.error ? ' ' + result.error : ''}</div>`
        : html`<div class="text-[13px] font-medium">Restore complete.</div>`}
      ${result.state !== 'failed' && !result.rolledBack && html`<div class="flex flex-col gap-1">
        ${result.counts && Object.entries(result.counts).map(([k, n]) => html`<div key=${k} class="text-xs text-muted">${k}: ${n}</div>`)}
        ${result.login === 'kept' && html`<div class="text-xs text-muted">Your current password and login were kept.</div>`}
        ${result.login === 'restored' && html`<div class="text-xs text-muted">The password from this backup is now in use.</div>`}
      </div>`}
      <div><${Button} onClick=${clearResult} busy=${busy === 'clear'}>Choose another file…</${Button}></div>
    </div></div>`}
    ${err && phase !== 'locked' && html`<div class="text-xs text-bad" role="alert">${err}</div>`}
    <${Dialog} open=${confirmOpen} onClose=${() => setConfirmOpen(false)} title="Restore this backup?"
      footer=${html`<${Button} onClick=${() => setConfirmOpen(false)}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${doConfirm} disabled=${!canConfirm}>Restore and restart</${Button}>`}>
      <div class="text-[13px] text-muted">${MODE_CONSEQUENCE[mode]}</div>
    </${Dialog}>
  </section>`;
}

// ---- chat import ----

const IMPORT_BUSY = 'This thread is running. Try again when it is idle.';
const IMPORT_STALE = 'The thread changed after the preview. Preview the file again.';
const IMPORT_PROTECTED = 'This thread belongs to a live role and cannot be replaced.';
const IMPORT_BAD_STATE = 'Preview the file again before importing.';

function ChatImportSection() {
  const [bytes, setBytes] = useState(null);
  const [preview, setPreview] = useState(null);
  const [result, setResult] = useState(null);
  const [phase, setPhase] = useState('choose'); // choose|preview|done
  const [err, setErr] = useState('');
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [busy, setBusy] = useState('');
  const fileRef = useRef();

  const pick = async (e) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setBytes(null); setPreview(null); setResult(null); setErr(''); setPhase('choose');
    try {
      const buf = await file.arrayBuffer();
      setBytes(buf);
      setPhase('preview');
      const pv = await importPreview(buf);
      setPreview(pv);
    } catch (ex) {
      setBytes(null);
      setPhase('choose');
      setErr(errorText(ex));
    }
  };

  const doImport = async () => {
    setConfirmOpen(false);
    setBusy('import'); setErr('');
    try {
      const res = await importConfirm(bytes, preview.state);
      setResult(res);
      setPhase('done');
    } catch (ex) {
      const code = ex?.code;
      setErr(code === 'conversation_import_busy' ? IMPORT_BUSY
        : code === 'conversation_import_stale' ? IMPORT_STALE
        : code === 'conversation_import_protected' ? IMPORT_PROTECTED
        : code === 'conversation_import_bad_state' && (ex?.status === 428 || ex?.status === 400) ? IMPORT_BAD_STATE
        : errorText(ex));
    } finally { setBusy(''); }
  };

  const startImport = () => {
    if (preview?.willOverwrite) setConfirmOpen(true);
    else doImport();
  };

  return html`<section class="flex flex-col gap-3">
    <input ref=${fileRef} type="file" accept=".json,application/json" class="hidden" onChange=${pick} />
    <div>
      <h3 class="text-[14px] font-semibold">Import a chat</h3>
      <p class="text-xs text-muted mt-0.5">Import a thread exported with Export as JSON.</p>
    </div>
    ${phase === 'choose' && html`<div class=${card}>
      <div class="px-4 py-3.5 flex items-center justify-between gap-4">
        <div class="text-[13px] font-medium">Import an exported thread</div>
        <${Button} onClick=${() => fileRef.current?.click()}>Choose exported chat…</${Button}>
      </div>
    </div>`}
    ${phase === 'preview' && !preview && html`<div class="flex items-center gap-2 text-muted text-[13px]"><${Spinner} /> Reading the export…</div>`}
    ${phase === 'preview' && preview && html`<div class=${card}>
      <div class="px-4 py-3.5 flex flex-col gap-2 text-[13px]">
        <div class="font-medium break-all">${preview.title}</div>
        ${preview.willOverwrite && html`<div class="font-medium">This replaces the thread '${preview.title}'.</div>`}
        ${preview.noOp && html`<div class="text-muted">This thread is already identical. Nothing to import.</div>`}
        ${preview.warnings?.map((w, i) => html`<div key=${i} class="text-muted">${w}</div>`)}
        ${preview.renames?.map((r, i) => html`<div key=${i} class="text-muted">Renamed: ${r.from} → ${r.to}</div>`)}
        ${preview.fallbacks?.map((f, i) => html`<div key=${i} class="text-muted">${f.field} is set to ${f.to} because ${f.from} is not available.</div>`)}
        ${preview.missingUploads > 0 && html`<div class="text-muted">${preview.missingUploads} upload${preview.missingUploads === 1 ? '' : 's'} ${preview.missingUploads === 1 ? 'is' : 'are'} missing on this install and will show as unavailable.</div>`}
      </div>
      <div class="px-4 py-3.5 flex items-center justify-end gap-2">
        <${Button} onClick=${() => fileRef.current?.click()}>Choose another file…</${Button}>
        <${Button} kind="primary" disabled=${preview.noOp || !!busy} onClick=${startImport}>Import chat</${Button}>
      </div>
    </div>`}
    ${phase === 'done' && result && html`<div class=${card}><div class="px-4 py-4 flex flex-col gap-2 text-[13px]">
      <div class="font-medium">Imported '${result.title}'.</div>
      <div class="text-muted">${result.overwritten ? 'The stored content was replaced.' : 'Nothing was replaced.'}</div>
      <div><${Button} onClick=${() => { setPhase('choose'); setPreview(null); setResult(null); setBytes(null); }}>Import another file…</${Button}></div>
    </div></div>`}
    ${err && html`<div class="text-xs text-bad" role="alert">${err}</div>`}
    ${phase === 'choose' && html`<div class="text-xs text-faint">Nothing selected.</div>`}
    <${Dialog} open=${confirmOpen} onClose=${() => setConfirmOpen(false)} title="Replace this thread?"
      footer=${html`<${Button} onClick=${() => setConfirmOpen(false)}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${doImport} busy=${busy === 'import'}>Import chat</${Button}>`}>
      <div class="text-[13px] text-muted">This replaces the stored content of '${preview?.title}'.</div>
    </${Dialog}>
  </section>`;
}
