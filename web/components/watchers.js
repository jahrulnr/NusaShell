// Watchers: NusaBoss's checks that run without a model — a command or a URL
// on a schedule — and wake it only when their condition holds. The list sits
// on the NusaBoss settings page; each one is edited in a dialog.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, ErrorBlock, Select, Toggle, relTime } from './ui.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

// STATUS is how each watcher state reads: the word and its tone.
const STATUS = {
  new: ['Not run yet', 'text-faint'],
  ok: ['OK', 'text-ok'],
  firing: ['Firing', 'text-bad'],
  broken: ['Cannot run', 'text-warn'],
  off: ['Off', 'text-faint'],
};

const FIRE_TEXT = { fail: 'when the check fails', match: 'when the output matches', change: 'when the output changes' };

// every reads a Go duration ("5m0s", "1h0m0s") the short way.
function every(d) {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/.exec(d || '');
  if (!m) return d;
  const [, h, min, s] = m;
  return [h && h !== '0' && `${h}h`, min && min !== '0' && `${min}m`, s && s !== '0' && `${s}s`].filter(Boolean).join(' ') || d;
}

function describe(w) {
  const fire = w.fireOn === 'match' ? `${FIRE_TEXT.match} /${w.pattern}/` : FIRE_TEXT[w.fireOn];
  return `Every ${every(w.every)} · fires ${fire} · ${w.wake === 'now' ? 'wakes NusaBoss at once' : 'waits for the heartbeat'}`;
}

export function Watchers() {
  const [list, setList] = useState({ status: 'loading', items: [] });
  const [busy, setBusy] = useState('');
  const [editing, setEditing] = useState(null);
  // Output shows by default while a watcher fires or cannot run; the owner
  // can open or close it either way.
  const [shown, setShown] = useState({});
  const load = async (quiet) => {
    try { const r = await api.watchers(); setList({ status: 'ready', items: r.data }); }
    catch (e) { if (!quiet) setList((l) => ({ ...l, status: 'error', error: errorText(e) })); }
  };
  // A check runs on the server's clock; keep the verdicts fresh while the
  // page is open, closely while one is running.
  const running = list.items.some((w) => w.running);
  useEffect(() => { load(); }, []);
  useEffect(() => { const t = setInterval(() => load(true), running ? 2_000 : 15_000); return () => clearInterval(t); }, [running]);
  const act = async (key, fn, done) => {
    setBusy(key);
    try { const r = await fn(); if (done) toast(typeof done === 'function' ? done(r) : done); await load(true); }
    catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };

  return html`<section data-watchers>
    <div class="flex items-end justify-between gap-4 mb-4">
      <div>
        <h2 class="text-[17px] font-semibold">Watchers</h2>
        <p class="text-muted text-[13px] mt-0.5">Your own checks — a command or a URL, run on a schedule without a model. NusaBoss is told only when one fires. You can also ask NusaBoss to add one.</p>
      </div>
      <${Button} kind="primary" class="shrink-0" onClick=${() => setEditing({ isNew: true })}><${Icon} name="plus" size=${14} /> Add watcher</${Button}>
    </div>
    ${list.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load watchers" message=${list.error} onRetry=${() => load()} />`}
    ${list.status === 'ready' && !list.items.length && html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
      <${Icon} name="eye" size=${22} class="text-faint mx-auto" />
      <p class="font-medium mt-2">No watchers yet</p>
      <p class="text-muted text-[13px] mt-1">Watch a site that must stay up, a service that must answer, or a file that should not change.</p>
      <${Button} class="mt-4" kind="primary" onClick=${() => setEditing({ isNew: true })}>Add watcher</${Button}>
    </div>`}
    <div class="flex flex-col gap-2">
      ${list.items.map((w) => {
        const [label, tone] = STATUS[w.running ? 'new' : w.status] || STATUS.new;
        const open = !!w.detail && (shown[w.id] ?? (w.status === 'firing' || w.status === 'broken'));
        const toggleOutput = () => setShown((x) => ({ ...x, [w.id]: !open }));
        return html`<div key=${w.id} data-watcher=${w.name} class=${cx('rounded-xl border bg-panel', w.status === 'firing' ? 'border-bad/40' : 'border-line')}>
          <div class="px-4 py-3 flex flex-col sm:flex-row sm:items-center gap-3">
            <button type="button" class="flex-1 min-w-0 text-left" onClick=${() => setEditing(w)} title="Edit this watcher">
              <div class="flex items-center gap-2 min-w-0">
                <span class="font-medium truncate">${w.name}</span>
                <span class=${cx('text-xs shrink-0', tone)}>${w.running ? 'Checking…' : label}</span>
              </div>
              <div class="text-xs text-muted truncate mt-0.5 font-mono">${w.check === 'url' ? 'GET ' : '$ '}${w.target}</div>
              <div class="text-xs text-faint truncate mt-0.5">${describe(w)}${w.lastRunAt ? ` · last run ${relTime(w.lastRunAt)}` : ''}</div>
            </button>
            <div class="flex items-center gap-1.5 shrink-0">
              <${Button} busy=${busy === 'run:' + w.id} disabled=${w.running} onClick=${() => act('run:' + w.id, () => api.runWatcher(w.id),
                (r) => `${r.name}: ${(STATUS[r.status] || STATUS.new)[0]}.`)}><${Icon} name="play" size=${13} /> Run now</${Button}>
              ${w.detail && html`<${Button} kind="ghost" aria-expanded=${open} onClick=${toggleOutput}>${open ? 'Hide output' : 'Output'}</${Button}>`}
              <${Toggle} checked=${w.enabled} disabled=${busy === 'toggle:' + w.id} label=${(w.enabled ? 'Turn off ' : 'Turn on ') + w.name}
                onChange=${(v) => act('toggle:' + w.id, () => api.updateWatcher(w.id, { enabled: v }))} />
            </div>
          </div>
          ${open && html`<div class="border-t border-line px-4 py-3">
            <div class="text-xs text-muted mb-1.5">${w.status === 'broken' ? 'Why it cannot run' : 'Last output'}${w.firingSince ? ` · firing since ${new Date(w.firingSince).toLocaleString()}` : ''}</div>
            <pre class="rawtext text-[12px] max-h-48 overflow-auto">${w.detail}</pre>
          </div>`}
        </div>`;
      })}
    </div>
    <${WatcherDialog} key=${editing ? editing.id || 'new' : 'closed'} watcher=${editing} onClose=${() => setEditing(null)} onSaved=${() => load(true)} />
  </section>`;
}

function WatcherDialog({ watcher: w, onClose, onSaved }) {
  const open = !!w;
  const isNew = !!w?.isNew;
  const [f, setF] = useState(() => ({
    name: w?.name || '', check: w?.check || 'url', target: w?.target || '', every: w?.every ? every(w.every).replace(/ /g, '') : '5m',
    fireOn: w?.fireOn || 'fail', pattern: w?.pattern || '', wake: w?.wake || 'heartbeat', note: w?.note || '',
  }));
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);

  const save = async () => {
    setErr('');
    const doc = { name: f.name.trim(), check: f.check, target: f.target.trim(), every: f.every.trim(), fireOn: f.fireOn,
      pattern: f.fireOn === 'match' ? f.pattern : '', wake: f.wake, note: f.note.trim() };
    setBusy('save');
    try {
      const saved = isNew ? await api.createWatcher(doc) : await api.updateWatcher(w.id, doc);
      toast(isNew ? `Added ${saved.name}. It runs in a few seconds.` : `Saved ${saved.name}.`);
      onSaved(); onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const remove = async () => {
    setBusy('delete'); setErr('');
    try { await api.deleteWatcher(w.id); toast(`Deleted ${w.name}.`); onSaved(); onClose(); }
    catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };

  const field = (label, body, hint) => html`<label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">${label}</span>${body}${hint && html`<span class="text-xs text-faint">${hint}</span>`}</label>`;
  const ready = f.name.trim() && f.target.trim() && f.every.trim() && (f.fireOn !== 'match' || f.pattern);

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'New watcher' : `Edit ${w?.name || ''}`}
    footer=${html`
      ${!isNew && (confirmDelete
        ? html`<span class="mr-auto flex items-center gap-2 text-[13px]">Delete it?
            <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>
            <${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}></span>`
        : html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`)}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!!busy || !ready} onClick=${save}>${isNew ? 'Add' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); if (ready) save(); }}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      ${field('Name', html`<input class=${cx(inputCls, 'font-mono')} value=${f.name} onInput=${(e) => set('name')(e.target.value.toLowerCase())} placeholder="site-up" />`,
        'Lowercase letters, digits and dashes. NusaBoss and the CLI call it by this name.')}
      <div class="flex flex-col gap-2 text-[13px]">
        <span class="text-muted">Check</span>
        <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Check">
          ${[['url', 'A URL'], ['command', 'A command']].map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${f.check === v}
            class=${cx('px-3 h-7 rounded-md', f.check === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')} onClick=${() => set('check')(v)}>${t}</button>`)}
        </div>
        <input class=${cx(inputCls, 'font-mono')} aria-label=${f.check === 'url' ? 'URL' : 'Command'} value=${f.target} onInput=${(e) => set('target')(e.target.value)}
          placeholder=${f.check === 'url' ? 'https://example.com/health' : 'systemctl is-active nginx'} />
        <span class="text-xs text-faint">${f.check === 'url'
          ? 'Fetched with GET; a 2xx or 3xx answer passes. 20 s timeout.'
          : 'Runs with /bin/sh in the NusaBoss workspace; exit 0 passes. 60 s timeout.'}</span>
      </div>
      <div class="grid sm:grid-cols-2 gap-4">
        ${field('Every', html`<input class=${cx(inputCls, 'font-mono')} value=${f.every} onInput=${(e) => set('every')(e.target.value)} placeholder="5m" />`, 'At least 1m, e.g. 5m, 30m, 1h.')}
        ${field('Fires', html`<${Select} label="Fires" value=${f.fireOn} onChange=${set('fireOn')} options=${[
          { value: 'fail', text: 'When the check fails' }, { value: 'match', text: 'When the output matches' }, { value: 'change', text: 'When the output changes' }]} />`,
          f.fireOn === 'change' ? 'The first run is the baseline.' : 'It clears on its own when the condition stops.')}
      </div>
      ${f.fireOn === 'match' && field('Pattern', html`<input class=${cx(inputCls, 'font-mono')} value=${f.pattern} onInput=${(e) => set('pattern')(e.target.value)} placeholder="HTTP 5\\d\\d|ERROR" />`,
        'A regular expression, matched against the output (a URL check starts with “HTTP <code>”).')}
      ${field('When it fires', html`<${Select} label="When it fires" value=${f.wake} onChange=${set('wake')} options=${[
        { value: 'heartbeat', text: 'Tell NusaBoss at the next heartbeat' }, { value: 'now', text: 'Wake NusaBoss at once (urgent)' }]} />`,
        f.wake === 'now' ? 'NusaBoss looks right away, even mid-task.' : 'Nothing runs until the heartbeat reads it.')}
      ${field('Note for NusaBoss', html`<textarea class=${cx(inputCls, 'h-20 py-2 resize-y')} value=${f.note} onInput=${(e) => set('note')(e.target.value)}
        placeholder="What it means when this fires, and what NusaBoss may do — e.g. restart the container once, then tell me."></textarea>`, 'Optional. NusaBoss reads it with the output.')}
    </form>
  </${Dialog}>`;
}
