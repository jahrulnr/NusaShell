// Automations: a prompt sent to an agent or a model on a schedule, or when
// an outside service calls its webhook. Each run
// is a turn in a thread — a new one per run, or one the automation keeps —
// and its reply can also go to a WhatsApp or Telegram chat.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast, askConfirm, same } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { onResourceChange } from '../lib/freshness.js';
import { navigate, loadFusions } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, ErrorBlock, EmptyState, Field, IconButton, PageHeader, Popover, Select, Spinner, TextArea, TextInput, Toggle, relTime } from './ui.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import { EnhanceButton } from './enhance.js';
import { DateTimeField, NumberField, TimeField } from './fields.js';
import { ModelPicker } from './pickers.js';
import { OptionSearch } from './option-search.js';

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const pad = (n) => String(n).padStart(2, '0');

// AutoRefMenu is the hover "more" an automation card carries for its one
// action — the same popover the Files rows use. The button hides until the
// wrapper is hovered; the popover stays a sibling so an open menu does not
// vanish on pointer leave.
function AutoRefMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="absolute -top-1 -end-1">
    <${IconButton} icon="more" size=${13} label=${'Automation actions: ' + name}
      class="size-5 rounded-full border border-line bg-panel text-faint shadow-sm invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Automation actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

// ---- time zones: datetime-local values are wall-clock times in `zone` ----

function zoned(ms, zone) {
  try {
    const p = Object.fromEntries(new Intl.DateTimeFormat('en-CA', { timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(new Date(ms)).map((x) => [x.type, x.value]));
    return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`;
  } catch { return ''; }
}

const WALL = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/;
const wallUTC = (m) => Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5]);

// fromZoned turns a wall-clock time in zone into an instant. It walks the
// zone offset a few times, so it settles across DST changes.
function fromZoned(value, zone) {
  const m = WALL.exec(value || '');
  if (!m) throw new Error('Pick a date and time.');
  const want = wallUTC(m);
  let t = want;
  for (let i = 0; i < 3; i++) {
    const got = WALL.exec(zoned(t, zone));
    if (!got) throw new Error(`Unknown time zone “${zone}”.`);
    t += want - wallUTC(got);
  }
  if (zoned(t, zone) !== value) throw new Error('That time does not exist in this time zone (a clock change skips it).');
  return new Date(t).toISOString();
}

function showTime(iso, zone) {
  if (!iso) return '';
  try { return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: zone }).format(new Date(iso)); }
  catch { return new Date(iso).toLocaleString(); }
}

// ---- cron presets ----

function parseCron(expr) {
  const f = (expr || '').trim().split(/\s+/);
  if (f.length !== 5) return { preset: 'custom' };
  const [mi, h, dom, mon, dow] = f;
  const num = (x) => /^\d+$/.test(x);
  const time = num(h) && num(mi) ? `${pad(h)}:${pad(mi)}` : '';
  let m;
  if ((m = /^\*\/(\d+)$/.exec(mi)) && h === '*' && dom === '*' && mon === '*' && dow === '*') return { preset: 'minutes', every: +m[1] };
  if (num(mi) && h === '*' && dom === '*' && mon === '*' && dow === '*') return { preset: 'hourly', minute: +mi };
  if (time && dom === '*' && mon === '*' && dow === '*') return { preset: 'daily', time };
  if (time && dom === '*' && mon === '*' && dow === '1-5') return { preset: 'weekdays', time };
  if (time && dom === '*' && mon === '*' && /^[0-6]$/.test(dow)) return { preset: 'weekly', time, day: +dow };
  if (time && num(dom) && mon === '*' && dow === '*') return { preset: 'monthly', time, date: +dom };
  return { preset: 'custom' };
}

function buildCron(c) {
  const [h, mi] = (c.time || '09:00').split(':').map(Number);
  switch (c.preset) {
    case 'minutes': return `*/${c.every} * * * *`;
    case 'hourly': return `${c.minute} * * * *`;
    case 'daily': return `${mi} ${h} * * *`;
    case 'weekdays': return `${mi} ${h} * * 1-5`;
    case 'weekly': return `${mi} ${h} * * ${c.day}`;
    case 'monthly': return `${mi} ${h} ${c.date} * *`;
    default: return (c.cron || '').trim();
  }
}

function describe(a) {
  if (a.schedule === 'webhook') return 'Webhook · ' + (a.events?.length ? a.events.join(', ') : 'every event');
  if (a.schedule === 'once') return 'Once · ' + showTime(a.runAt, a.timezone);
  const c = parseCron(a.cron);
  switch (c.preset) {
    case 'minutes': return c.every === 1 ? 'Every minute' : `Every ${c.every} minutes`;
    case 'hourly': return `Every hour at :${pad(c.minute)}`;
    case 'daily': return `Every day at ${c.time}`;
    case 'weekdays': return `Weekdays at ${c.time}`;
    case 'weekly': return `${DAYS[c.day]}s at ${c.time}`;
    case 'monthly': return `Monthly on day ${c.date} at ${c.time}`;
    default: return `Cron ${a.cron}`;
  }
}

// ---- runtimes ----

const runtimeState = (a) => (a?.fusionId
  ? { runtime: 'fusion', fusionId: a.fusionId, agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '' }
  : a?.agentId
    ? { runtime: 'agent', agentId: a.agentId, providerId: '', modelId: a.modelId || '', effort: 'default', upstream: '' }
    : a?.providerId
      ? { runtime: 'harness', agentId: '', providerId: a.providerId, modelId: a.modelId || '', effort: 'default', upstream: '' }
      : null);

function runtimeName(s, a) {
  if (a.fusionId) {
    const f = s.fusions.items.find((x) => x.id === a.fusionId);
    if (s.fusions.status === 'ready') return f ? `${f.name} (Fusion)` : `${a.fusionId} (no longer offered)`;
    return `${a.fusionId} (Fusion)`;
  }
  if (a.agentId) {
    const ag = s.agents.items.find((x) => x.id === a.agentId);
    return `${ag?.name || a.agentId}${a.modelId ? ' · ' + a.modelId : ''} (ACP)`;
  }
  const g = s.providers.items.find((x) => x.id === a.providerId);
  const m = g?.models.find((x) => x.id === a.modelId);
  return `${m?.name || a.modelId} (API)`;
}

const chatKey = (c) => (c ? `${c.channel}:${c.chatId}:${c.thread || ''}` : '');
const chatRowText = (c) => `${c.display || c.chatId} · ${c.channel === 'whatsapp' ? 'WhatsApp' : c.channel === 'telegram' ? 'Telegram' : c.channel}${c.group ? ' group' : ''}`;

// checkWhenOptions are the "Run when" choices per check kind; a stored TCP
// check with match keeps its third option.
const CHECK_WHEN = {
  url: [
    { value: 'change', text: 'The answer changed' },
    { value: 'match', text: 'The answer matches a pattern' },
    { value: 'fail', text: 'It answers with an error' },
  ],
  tcp: [
    { value: 'change', text: 'It opens or closes' },
    { value: 'fail', text: 'The connection is refused' },
  ],
};
function checkWhenOptions(kind, when) {
  if (kind === 'tcp' && when === 'match') {
    return [CHECK_WHEN.tcp[0], CHECK_WHEN.tcp[1], { value: 'match', text: 'The result matches a pattern' }];
  }
  return CHECK_WHEN[kind] || [];
}

function state(a) {
  if (!a.enabled) return ['Paused', 'text-faint'];
  if (a.expired) return ['Expired', 'text-faint'];
  if (!a.nextRunAt) return [a.schedule === 'webhook' ? 'Active' : 'Done', a.schedule === 'webhook' ? 'text-ok' : 'text-faint'];
  return ['Active', 'text-ok'];
}

const RUN_STYLE = { running: 'text-accent', completed: 'text-ok', failed: 'text-bad', cancelled: 'text-faint', interrupted: 'text-warn' };

// checkStateLine is the card's one-line report of where the pre-run check
// stood after its last look.
function checkStateLine(st) {
  if (!st) return '';
  const at = st.checkedAt ? ` · ${relTime(st.checkedAt)}` : '';
  switch (st.status) {
    case 'new': return 'Check: not run yet';
    case 'idle': return `Check: nothing new${at}`;
    case 'started': return `Check: started a run${at}`;
    case 'broken': return `Check could not look: ${st.detail}${at}`;
    default: return '';
  }
}

function CopyButton({ text, label = 'Copy' }) {
  const [done, setDone] = useState(false);
  return html`<${Button} kind="ghost" onClick=${() => navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}>
    <${Icon} name=${done ? 'check' : 'copy'} size=${13} /> ${done ? 'Copied' : label}</${Button}>`;
}

// ---- list ----

export function Automations({ arg }) {
  const s = useStore();
  const [list, setList] = useState({ status: 'loading', items: [], zone: '', sandbox: null });
  const [open, setOpen] = useState(null);
  const [busy, setBusy] = useState('');
  const loadSequence = useRef(0);
  const load = async (quiet) => {
    const seq = ++loadSequence.current;
    if (!quiet) setList((l) => ({ ...l, status: l.items.length ? 'ready' : 'loading' }));
    try { const r = await api.automations(); if (seq !== loadSequence.current) return; setList((l) => (l.status === 'ready' && same(l.items, r.data) && l.zone === r.timezone && same(l.sandbox, r.sandbox) ? l : { status: 'ready', items: r.data, zone: r.timezone, sandbox: r.sandbox })); }
    catch (e) { if (seq !== loadSequence.current) return; setList((l) => (quiet && l.status === 'ready' ? l : { ...l, status: 'error', error: errorText(e) })); }
  };
  // Server writes announce themselves as resource.changed; a notice or a
  // reconnect re-reads the list quietly — no polling.
  useEffect(() => {
    load();
    const off = onResourceChange('automation', () => load(true));
    return () => { ++loadSequence.current; off(); };
  }, []);
  // The edit dialog keeps the first projection it was given: a remote
  // delete or refetch must not pull the row out from under an open form.
  const editRef = useRef({ id: null, row: null });
  if (editRef.current.id !== arg) editRef.current = { id: arg, row: null };
  if (arg && arg !== 'new') {
    const found = list.items.find((x) => x.id === arg);
    if (found && !editRef.current.row) editRef.current.row = found;
  }
  const editing = arg === 'new' ? { isNew: true } : editRef.current.row || null;
  const close = () => navigate('#/settings/automations');
  const act = async (key, fn, done) => {
    setBusy(key);
    try { await fn(); if (done) toast(done); await load(true); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };

  return html`<div>
    <${PageHeader} title="Automations" desc="Send a prompt to an agent or model on a schedule, or when an outside service calls its webhook. Times follow each automation’s time zone."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/automations/new')}><${Icon} name="plus" size=${14} /> New automation</${Button}>`} />
    ${list.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[76px] rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load automations" message=${list.error} onRetry=${() => load()} />`}
    ${list.status === 'ready' && !list.items.length && html`<${EmptyState} icon="clock" title="No automations yet"
      desc="Ask for a morning summary, a nightly check, or a one-off reminder."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/automations/new')}>New automation</${Button}>`} />`}
    <div class="flex flex-col gap-2">
      ${list.items.map((a) => {
        const [label, tone] = state(a);
        const last = a.lastRun;
        const card = html`<div class="rounded-xl border border-line bg-panel">
          <div class="px-4 py-3 flex flex-col sm:flex-row sm:items-center gap-3">
            <button type="button" class="flex-1 min-w-0 text-left" onClick=${() => navigate('#/settings/automations/' + encodeURIComponent(a.id))}>
              <div class="flex items-center gap-2"><span class="font-medium truncate">${a.name}</span><span class=${cx('text-xs', tone)}>${label}</span></div>
              <div class="text-xs text-muted truncate mt-0.5">${describe(a)} · ${runtimeName(s, a)}</div>
              <div class="text-xs text-faint truncate mt-0.5">
                ${a.schedule === 'webhook' && a.enabled && !a.expired ? 'Waits for events' : ''}
                ${a.schedule !== 'webhook' && a.enabled && a.nextRunAt && !a.expired ? `Next ${showTime(a.nextRunAt, a.timezone)}` : ''}
                ${last && html`${(a.enabled && (a.nextRunAt || a.schedule === 'webhook') && !a.expired) ? ' · ' : ''}Last run <span class=${RUN_STYLE[last.status]}>${last.status}</span>${last.skipped ? ' (skipped)' : ''}${last.quiet ? ' (quiet)' : ''} ${relTime(last.startedAt)}`}
                ${a.notify && ' · reply goes to a chat'}${a.next && ' · chains on success'}
              </div>
              ${a.check && a.checkState && html`<div class=${cx('text-xs truncate mt-0.5', a.checkState.status === 'broken' ? 'text-warn' : 'text-faint')}
                title=${a.checkState.status === 'broken' ? a.checkState.detail : undefined}>${checkStateLine(a.checkState)}</div>`}
            </button>
            <div class="flex items-center gap-1.5 shrink-0">
              <${Button} busy=${busy === 'run:' + a.id} onClick=${() => act('run:' + a.id, () => api.runAutomation(a.id), `Started ${a.name}.`)}><${Icon} name="play" size=${13} /> Run now</${Button}>
              ${a.schedule === 'webhook' && html`<${Button} kind="ghost" aria-expanded=${open === 'connect:' + a.id} onClick=${() => setOpen(open === 'connect:' + a.id ? null : 'connect:' + a.id)}>Connect</${Button}>`}
              <${Button} kind="ghost" busy=${busy === 'pause:' + a.id} onClick=${() => act('pause:' + a.id, () => api.enableAutomation(a.id, !a.enabled))}>
                <${Icon} name=${a.enabled ? 'pause' : 'play'} size=${13} /> ${a.enabled ? 'Pause' : 'Resume'}</${Button}>
              <${Button} kind="ghost" aria-expanded=${open === 'history:' + a.id} onClick=${() => setOpen(open === 'history:' + a.id ? null : 'history:' + a.id)}>History</${Button}>
            </div>
          </div>
          ${open === 'history:' + a.id && html`<${History} auto=${a} />`}
          ${open === 'connect:' + a.id && html`<${Connect} auto=${a} />`}
        </div>`;
        // Global pages offer the action only — no drag, the composer is not
        // on screen here; referenceInMessage routes to the last thread.
        const candidate = a.id ? { kind: 'automation', id: a.id, name: a.name } : null;
        return candidate
          ? html`<${ReferenceSource} key=${a.id} candidate=${candidate} drag=${false}>${card}<${AutoRefMenu} name=${a.name} candidate=${candidate} /></${ReferenceSource}>`
          : html`<div key=${a.id}>${card}</div>`;
      })}
    </div>
    ${arg && list.status === 'ready' && !editing && html`<${ErrorBlock} class="mt-4" title="Automation not found" message=${`No automation with id “${arg}”.`} />`}
    <${AutomationDialog} key=${(arg || '') + (editing ? ':1' : ':0')} auto=${editing} automations=${list.items} zone=${list.zone} sandbox=${list.sandbox} onClose=${close} onSaved=${(savedId, connect) => { if (connect) setOpen('connect:' + savedId); load(true); }} />
  </div>`;
}

function Connect({ auto: a }) {
  const url = location.origin + a.webhookPath;
  const curl = `curl -X POST ${url} -H 'Authorization: Bearer $SECRET' -H 'Content-Type: application/json' -H 'X-Event-Type: deploy.finished' -d '{"status":"ok"}'`;
  const [secret, setSecret] = useState({ status: 'loading', value: '', error: '', revealed: false, rotating: false });
  const load = async () => {
    setSecret((x) => ({ ...x, status: 'loading', error: '' }));
    try { const r = await api.automationWebhookSecret(a.id); setSecret((x) => ({ ...x, status: 'ready', value: r.secret })); }
    catch (e) { setSecret((x) => ({ ...x, status: 'error', error: errorText(e) })); }
  };
  useEffect(() => { load(); }, [a.id]);
  const rotate = async () => {
    if (!await askConfirm({ title: 'Rotate the webhook secret?', body: 'Senders using the current secret will be refused until you update them.', confirm: 'Rotate', danger: true })) return;
    setSecret((x) => ({ ...x, rotating: true }));
    try {
      const r = await api.rotateAutomationWebhookSecret(a.id);
      setSecret((x) => ({ ...x, status: 'ready', value: r.secret, revealed: true, rotating: false }));
    } catch (e) { toast(errorText(e), 'error'); setSecret((x) => ({ ...x, rotating: false })); }
  };
  return html`<div class="border-t border-line px-4 py-3 flex flex-col gap-4 text-sm">
    <div class="grid gap-3 lg:grid-cols-2">
      <div>
        <div class="text-muted mb-1">Webhook URL</div>
        <div class="flex gap-2"><${TextInput} readonly class="font-mono text-xs" value=${url} onFocus=${(e) => e.target.select()} /><${CopyButton} text=${url} label="Copy" /></div>
      </div>
      <div>
        <div class="text-muted mb-1">Secret</div>
        ${secret.status === 'loading' && html`<div class="flex items-center gap-2 h-8 text-muted"><${Spinner} size=${12} /> Loading secret…</div>`}
        ${secret.status === 'error' && html`<div class="flex items-center gap-2 flex-wrap"><span class="text-bad text-xs">${secret.error}</span><${Button} kind="ghost" onClick=${load}>Retry</${Button}></div>`}
        ${secret.status === 'ready' && html`<div class="flex gap-2 flex-wrap items-center">
          <${TextInput} readonly full=${false} class="font-mono text-xs w-64 max-w-full" type=${secret.revealed ? 'text' : 'password'} value=${secret.revealed ? secret.value : '••••••••'} />
          <${Button} kind="ghost" onClick=${() => setSecret((x) => ({ ...x, revealed: !x.revealed }))}>${secret.revealed ? 'Hide' : 'Reveal'}</${Button}>
          <${CopyButton} text=${secret.value} label="Copy" />
          <${Button} kind="ghost" busy=${secret.rotating} onClick=${rotate}>Rotate</${Button}>
        </div>`}
      </div>
    </div>
    <div class="grid gap-3 lg:grid-cols-2 text-xs text-muted">
      <div class="rounded-lg bg-raised border border-line p-3"><div class="font-medium text-fg mb-1">GitHub</div>Repository Settings → Webhooks → Add webhook: Payload URL = the URL above, Content type = application/json, Secret = the secret above, then pick events.</div>
      <div class="rounded-lg bg-raised border border-line p-3"><div class="font-medium text-fg mb-1">Other services</div><pre class="whitespace-pre-wrap break-all font-mono text-2xs">${curl}</pre><div class="mt-2"><${CopyButton} text=${curl} label="Copy curl" /></div></div>
    </div>
  </div>`;
}

function History({ auto: a }) {
  const [runs, setRuns] = useState({ status: 'loading', items: [] });
  const loadSequence = useRef(0);
  const load = async () => {
    const seq = ++loadSequence.current;
    try { const r = await api.automationRuns(a.id); if (seq !== loadSequence.current) return; setRuns((x) => (x.status === 'ready' && same(x.items, r.data) ? x : { status: 'ready', items: r.data })); }
    catch (e) { if (seq !== loadSequence.current) return; setRuns((x) => (x.items.length ? x : { status: 'error', items: [], error: errorText(e) })); }
  };
  // A run start or finish is an automation notice naming this row; a broad
  // notice or reconnect re-reads too. A failed read keeps the rows shown.
  useEffect(() => {
    load();
    const off = onResourceChange('automation', ({ all, changes }) => {
      if (all || changes.some((p) => !p.id || p.id === a.id)) return load();
    });
    return () => { ++loadSequence.current; off(); };
  }, [a.id]);
  return html`<div class="border-t border-line px-4 py-2">
    ${runs.status === 'loading' && html`<div class="flex items-center gap-2 py-2 text-muted text-sm"><${Spinner} size=${12} /> Loading runs…</div>`}
    ${runs.status === 'error' && html`<p class="py-2 text-bad text-xs">${runs.error}</p>`}
    ${runs.status === 'ready' && !runs.items.length && html`<p class="py-2 text-muted text-sm">${a.schedule === 'webhook' ? 'No runs yet. Send a test event, or Run now to try the prompt without a payload.' : 'No runs yet. Run now to try it.'}</p>`}
    ${runs.items.map((r) => html`<div key=${r.id} class="flex items-start gap-3 py-2 text-sm border-b border-line last:border-0">
      <span class=${cx('w-20 shrink-0 flex items-center gap-1.5', RUN_STYLE[r.status])}>${r.status === 'running' && html`<${Spinner} size=${11} />`}${r.status}</span>
      <div class="flex-1 min-w-0">
        <div>${showTime(r.startedAt, a.timezone)}${r.event && html` <span class="text-faint font-mono text-xs">${r.event}</span>`}${r.endedAt ? html` <span class="text-faint">· ${Math.max(1, Math.round((new Date(r.endedAt) - new Date(r.startedAt)) / 1000))}s</span>` : ''}
          ${r.skipped && html` <span class="text-warn text-xs">skipped</span>`}${r.quiet && html` <span class="text-faint text-xs">quiet</span>`}
          ${(r.causeRunId || r.nextRunId) && html` <span class="text-faint text-xs" title=${r.causeRunId ? `chained from ${r.causeRunId}` : `chained into ${r.nextRunId}`}>chained</span>`}</div>
        ${r.note && html`<div class="text-xs text-muted mt-0.5 break-words">${r.note}</div>`}
      </div>
      ${r.conversationId && html`<a class="text-xs text-accent hover:underline shrink-0" href=${'#/c/' + encodeURIComponent(r.conversationId)}>Open thread</a>`}
    </div>`)}
  </div>`;
}

// ---- editor ----

function AutomationDialog({ auto: a, automations = [], zone: serverZone, sandbox = null, onClose, onSaved }) {
  const s = useStore();
  const open = !!a;
  const isNew = !!a?.isNew;
  const tz = a?.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || serverZone || 'UTC';
  const parsed = a?.schedule === 'cron' ? parseCron(a.cron) : { preset: 'daily' };
  const [f, setF] = useState(() => ({
    name: a?.name || '', prompt: a?.prompt || '', runtime: runtimeState(a),
    schedule: a?.schedule || 'cron', zone: tz,
    runAt: a?.runAt ? zoned(Date.parse(a.runAt), tz) : zoned(Date.now() + 3600_000, tz),
    preset: parsed.preset, every: parsed.every || 15, minute: parsed.minute ?? 0, time: parsed.time || '09:00',
    day: parsed.day ?? 1, date: parsed.date || 1, cron: a?.cron || '0 9 * * *', events: (a?.events || []).join(', '),
    thread: a?.thread || 'new', projectId: a?.projectId || '', notify: chatKey(a?.notify),
    next: a?.next || '', gate: a?.gate?.when || 'always', quiet: !!a?.quiet, sandboxed: !!a?.sandboxed,
    checkKind: a?.check?.kind || '', checkTarget: a?.check?.target || '',
    checkWhen: a?.check?.when || 'change', checkPattern: a?.check?.pattern || '',
    expires: a?.expiresAt ? zoned(Date.parse(a.expiresAt), tz) : '', enabled: a ? a.enabled !== false : true,
  }));
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const [chatQuery, setChatQuery] = useState('');
  const [chatList, setChatList] = useState({ status: 'idle', items: [], total: 0, hasMore: false });
  const [pickedChat, setPickedChat] = useState(null);
  const [chatKeyStatus, setChatKeyStatus] = useState(f.notify ? 'loading' : 'idle');
  const [chatsEmpty, setChatsEmpty] = useState(null);
  const chatSeq = useRef(0);
  const chatTimer = useRef(0);
  const notifyRef = useRef(f.notify);
  notifyRef.current = f.notify;
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  const promptArea = useRef(null);
  // The dialog opens with no list request: a saved notify key resolves
  // once through ?key= so the trigger can name the chat. The list itself
  // waits for the picker to open.
  useEffect(() => {
    if (!open) return;
    setChatQuery('');
    setChatList({ status: 'idle', items: [], total: 0, hasMore: false });
    setPickedChat(null);
    setChatsEmpty(null);
    setChatKeyStatus('idle');
    if (!f.notify) return;
    const key = f.notify;
    setChatKeyStatus('loading');
    let alive = true;
    api.chats({ key }).then((r) => {
      if (!alive || notifyRef.current !== key) return;
      const row = r.data?.[0] || null;
      setPickedChat(row);
      setChatKeyStatus(row ? 'ready' : 'missing');
    }).catch(() => {
      if (alive && notifyRef.current === key) setChatKeyStatus('missing');
    });
    return () => { alive = false; clearTimeout(chatTimer.current); };
  }, [open]);
  const cron = buildCron(f);

  // One page of chats for the picker's current query; a slower answer to
  // a superseded query is dropped by the sequence. Appends never repeat a
  // key already listed.
  const loadChats = (q, { append = false } = {}) => {
    const seq = ++chatSeq.current;
    const offset = append ? chatList.items.length : 0;
    setChatList((cur) => ({ ...cur, status: 'loading' }));
    api.chats(append ? { q, offset, limit: 30 } : { q, limit: 30 }).then((r) => {
      if (seq !== chatSeq.current) return;
      const rows = r.data || [];
      const pg = r.page || {};
      setChatList((cur) => {
        if (!append) return { status: 'ready', items: rows, total: pg.total ?? rows.length, hasMore: !!pg.hasMore };
        const have = new Set(cur.items.map((x) => x.key));
        return { status: 'ready', items: [...cur.items, ...rows.filter((c) => !have.has(c.key))], total: pg.total ?? cur.total, hasMore: !!pg.hasMore };
      });
      if (!q) setChatsEmpty((cur) => (cur === null ? (pg.total ?? rows.length) === 0 : cur));
    }).catch(() => {
      if (seq === chatSeq.current) setChatList((cur) => ({ ...cur, status: 'error' }));
    });
  };
  const onChatQuery = (q) => {
    setChatQuery(q);
    clearTimeout(chatTimer.current);
    chatTimer.current = setTimeout(() => loadChats(q), 250);
  };
  const onChatOpen = () => {
    if (chatList.status === 'idle' || chatList.status === 'error') loadChats(chatQuery);
  };
  const onChatMore = () => {
    if (chatList.hasMore && chatList.status !== 'loading') loadChats(chatQuery, { append: true });
  };
  const onChatRetry = () => loadChats(chatQuery);
  const pickChat = (v) => {
    set('notify')(v);
    if (!v) { setPickedChat(null); return; }
    setPickedChat(chatList.items.find((c) => c.key === v) || null);
  };
  const chatTriggerText = !f.notify ? 'Only the thread'
    : pickedChat && pickedChat.key === f.notify ? chatRowText(pickedChat)
    : chatKeyStatus === 'loading' ? 'Loading…'
    : `${f.notify.split(':')[1] || f.notify} (no longer linked)`;
  const chatItems = chatList.items.map((c) => ({ value: c.key, text: chatRowText(c) }));

  const save = async () => {
    setErr('');
    let doc;
    try {
      const fusion = f.runtime?.runtime === 'fusion';
      const agent = !fusion && f.runtime?.runtime === 'agent';
      const providerId = !agent && !fusion ? f.runtime?.providerId || '' : '';
      const modelId = fusion ? '' : f.runtime?.modelId || '';
      const notify = f.notify ? (() => {
        if (pickedChat && pickedChat.key === f.notify) {
          return { channel: pickedChat.channel, chatId: pickedChat.chatId, thread: pickedChat.thread || '' };
        }
        const [channel, chatId, thread] = f.notify.split(':');
        return { channel, chatId, thread };
      })() : null;
      doc = {
        name: f.name.trim(), prompt: f.prompt.trim(),
        agentId: agent ? f.runtime.agentId : '', providerId, modelId,
        fusionId: fusion ? f.runtime.fusionId || '' : '',
        schedule: f.schedule, timezone: f.zone.trim(), thread: f.thread, projectId: f.projectId, notify,
        next: f.next || '', gate: { when: f.gate }, quiet: f.quiet, sandboxed: f.sandboxed,
        check: f.schedule === 'cron' && f.checkKind
          ? { kind: f.checkKind, target: f.checkTarget.trim(), when: f.checkWhen,
              ...(f.checkWhen === 'match' && f.checkPattern ? { pattern: f.checkPattern } : {}) }
          : null,
        enabled: f.enabled, expiresAt: f.expires ? fromZoned(f.expires, f.zone.trim()) : null,
        runAt: f.schedule === 'once' ? fromZoned(f.runAt, f.zone.trim()) : null,
        cron: f.schedule === 'cron' ? cron : '',
        events: f.schedule === 'webhook' ? f.events.split(',').map((x) => x.trim()).filter(Boolean) : [],
      };
    } catch (e) { setErr(e.message); return; }
    setBusy('save');
    try {
      const saved = isNew ? await api.createAutomation(doc) : await api.updateAutomation(a.id, { ...doc, updatedAt: a.updatedAt });
      onSaved(saved.id, isNew && saved.schedule === 'webhook'); onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const remove = async () => {
    setBusy('delete'); setErr('');
    try { await api.deleteAutomation(a.id); onSaved(); onClose(); }
    catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };
  const testSend = async () => {
    setBusy('test'); setErr('');
    try { await api.testAutomation(a.id); toast('Test message sent. Check the chat.'); } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  const field = (label, body, hint) => html`<${Field} label=${label} hint=${hint}>${body}</${Field}>`;
  const projectOptions = [{ value: '', text: 'No project' }, ...s.projects.items.map((p) => ({ value: p.id, text: p.name }))];
  const nextOptions = [{ value: '', text: 'Stop here' },
    ...automations.filter((x) => x.id !== a?.id).map((x) => ({ value: x.id, text: x.name })),
    ...(f.next && !automations.some((x) => x.id === f.next) ? [{ value: f.next, text: f.next + ' (missing)' }] : [])];
  // The sandbox switch's block reason, first match wins: a runtime the
  // sandbox cannot cover, no project to confine to, then the host's own
  // verdict. A stored sandboxed automation keeps its switch so the owner
  // can still turn it off.
  const sandboxBlock = f.runtime?.runtime === 'agent' ? 'An agent runs its own tools — the sandbox cannot cover them.'
    : f.runtime?.runtime === 'fusion' ? 'A fusion can hand work to an agent the sandbox cannot cover.'
    : !f.projectId ? 'Pick a project first — the sandbox confines runs to its folders.'
    : sandbox?.available === false ? (sandbox.reason || 'Sandboxed runs are unavailable on this host.')
    : '';
  const nextAuto = f.next ? automations.find((x) => x.id === f.next) : null;
  const chainSandboxWarn = f.sandboxed && nextAuto && !nextAuto.sandboxed
    ? "The next automation is not sandboxed and will receive this one's answer." : '';

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'New automation' : `Edit ${a?.name || ''}`}
    footer=${html`
      ${!isNew && (confirmDelete
        ? html`<span class="mr-auto flex items-center gap-2 text-sm">Delete it?
            <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>
            <${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}></span>`
        : html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`)}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!!busy || !(f.runtime?.runtime === 'agent' ? f.runtime.agentId : f.runtime?.runtime === 'fusion' ? f.runtime.fusionId : f.runtime?.providerId && f.runtime?.modelId)} onClick=${save}>${isNew ? 'Create' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); save(); }}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      ${field('Name', html`<${TextInput} value=${f.name} onInput=${(e) => set('name')(e.target.value)} placeholder="Morning summary" />`)}
      <div class="flex flex-col gap-1.5 text-sm">
        <${Field} label="Prompt">
          <${TextArea} inputRef=${promptArea} class="h-28" value=${f.prompt} onInput=${(e) => set('prompt')(e.target.value)}
                      placeholder="Summarize what changed in the repo since yesterday and list anything that needs me."></${TextArea}>
        </${Field}>
        <${EnhanceButton} key=${isNew ? 'new' : a?.id} kind="automation" id=${isNew ? undefined : a?.id} name=${f.name.trim()}
          value=${f.prompt} onChange=${set('prompt')} field=${promptArea} disabled=${!!busy} projectId=${f.projectId || undefined} />
      </div>
      ${field('Runs on', html`<div class="flex flex-col gap-1.5">
        ${(!!f.runtime || s.agents.items.length || s.providers.items.some((g) => g.models.length) || (s.fusions.status === 'ready' && s.fusions.items.length > 0))
          ? html`<${ModelPicker} simple allowFusion placement="bottom-start" value=${f.runtime} onPick=${set('runtime')}
              localOnly=${!!(f.projectId && (s.projects.items || []).find((p) => p.id === f.projectId)?.localModelsOnly)} />`
          : html`<p class="text-warn text-xs">Add a provider, an agent, or a fusion first.</p>`}
        ${s.fusions.status === 'loading' && html`<div class="flex items-center gap-2 text-faint text-xs"><${Spinner} size=${12} /> Loading fusions…</div>`}
        ${s.fusions.status === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad">${s.fusions.error}
          <button type="button" class="underline" onClick=${() => loadFusions()}>Retry</button></div>`}
      </div>`,
        'The same provider, agent, and fusion list as the composer; a fusion’s sidekick joins on the first handoff — nothing is picked for you.')}

      <div class="flex flex-col gap-2 text-sm">
        <span class="text-muted">When</span>
        <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Schedule">
          ${[['cron', 'Repeat'], ['once', 'Once'], ['webhook', 'Webhook']].map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${f.schedule === v}
            class=${cx('px-3 h-7 rounded-md', f.schedule === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')} onClick=${() => set('schedule')(v)}>${t}</button>`)}
        </div>
        ${f.schedule === 'webhook' && html`<div class="flex flex-col gap-1.5">
          <span class="text-xs text-muted">Events</span>
          <${TextInput} aria-label="Events" value=${f.events} onInput=${(e) => set('events')(e.target.value)} placeholder="pull_request.opened, workflow_run.completed" />
          <span class="text-xs text-faint">Leave empty to take every event. Use event or event.action — for example pull_request.opened, workflow_run.completed, payment_intent.succeeded.</span>
          <span class="text-xs text-faint">NusaShell listens on this machine. A service on the internet reaches the webhook through a tunnel or reverse proxy pointed at this server.</span>
        </div>`}
        ${f.schedule !== 'webhook' && (f.schedule === 'once'
          ? html`<${DateTimeField} class="w-56" label="Run at" value=${f.runAt} onChange=${set('runAt')} />`
          : html`<div class="flex flex-wrap items-center gap-2">
              <${Select} label="Repeat" class="w-44" value=${f.preset} onChange=${set('preset')} options=${[
                { value: 'minutes', text: 'Every few minutes' }, { value: 'hourly', text: 'Every hour' }, { value: 'daily', text: 'Every day' },
                { value: 'weekdays', text: 'Every weekday' }, { value: 'weekly', text: 'Every week' }, { value: 'monthly', text: 'Every month' },
                { value: 'custom', text: 'Cron expression' }]} />
              ${f.preset === 'minutes' && html`<span class="flex items-center gap-2 whitespace-nowrap">every <${NumberField} label="Minutes" min=${1} max=${59} value=${f.every} onChange=${set('every')} /> minutes</span>`}
              ${f.preset === 'hourly' && html`<span class="flex items-center gap-2 whitespace-nowrap">at minute <${NumberField} label="Minute" min=${0} max=${59} value=${f.minute} onChange=${set('minute')} /></span>`}
              ${f.preset === 'weekly' && html`<${Select} label="Day" class="w-36" value=${String(f.day)} onChange=${(v) => set('day')(+v)} options=${DAYS.map((d, i) => ({ value: String(i), text: d }))} />`}
              ${f.preset === 'monthly' && html`<span class="flex items-center gap-2 whitespace-nowrap">on day <${NumberField} label="Day of month" min=${1} max=${31} value=${f.date} onChange=${set('date')} /></span>`}
              ${['daily', 'weekdays', 'weekly', 'monthly'].includes(f.preset) && html`<span class="flex items-center gap-2 whitespace-nowrap">at <${TimeField} label="Time" value=${f.time} onChange=${set('time')} /></span>`}
              ${f.preset === 'custom' && html`<${TextInput} full=${false} class="w-44 font-mono" aria-label="Cron expression" value=${f.cron} onInput=${(e) => set('cron')(e.target.value)} placeholder="0 9 * * 1-5" />`}
            </div>
            <span class="text-xs text-faint">${f.preset === 'custom' ? 'minute · hour · day of month · month · day of week' : html`Cron <code class="font-mono">${cron}</code>`}. A run missed while the server was off happens once when it is back.</span>`)}
        <label class="flex items-center gap-2 text-xs text-muted whitespace-nowrap">Time zone
          <${TextInput} dense class="max-w-56" value=${f.zone} onInput=${(e) => set('zone')(e.target.value)} placeholder="Asia/Jakarta" /></label>
        ${f.schedule === 'cron' && html`<div class="flex flex-col gap-2 border-t border-line pt-3">
          ${field('Before each run', html`<${Select} label="Before each run" class="w-64" value=${f.checkKind} onChange=${(v) => setF((x) => x.checkKind === v
            ? x
            : { ...x, checkKind: v, checkTarget: '', checkPattern: '', checkWhen: 'change' })} options=${[
            { value: '', text: 'Always run' },
            { value: 'url', text: 'Check a web address first' },
            { value: 'tcp', text: 'Check a TCP port first' }]} />`)}
          ${f.checkKind && html`<div class="flex flex-col gap-2">
            ${f.checkKind === 'url'
              ? html`<${Field} label="Address">
                  <${TextInput} value=${f.checkTarget} onInput=${(e) => set('checkTarget')(e.target.value)} placeholder="https://example.com/feed.xml" />
                </${Field}>`
              : html`<${Field} label="Host and port">
                  <${TextInput} value=${f.checkTarget} onInput=${(e) => set('checkTarget')(e.target.value)} placeholder="127.0.0.1:5432" />
                </${Field}>`}
            ${field('Run when', html`<${Select} label="Run when" class="w-64" value=${f.checkWhen} onChange=${set('checkWhen')} options=${checkWhenOptions(f.checkKind, f.checkWhen)} />`)}
            ${f.checkWhen === 'match' && html`<${Field} label="Pattern">
              <${TextInput} value=${f.checkPattern} onInput=${(e) => set('checkPattern')(e.target.value)} placeholder="HTTP 5\\d\\d|ERROR" />
            </${Field}>`}
            <span class="text-xs text-faint">The check uses no model. When there is nothing to do, no run starts. Run now skips the check.</span>
            ${f.checkKind === 'url' && f.checkWhen === 'change' && html`<span class="text-xs text-faint">Compares the first 16 KB of the answer. A page that prints a time or a random id changes every time.</span>`}
            ${(f.checkWhen === 'match' || f.checkWhen === 'fail') && html`<span class="text-xs text-faint">Starts a run at every scheduled time while it holds.</span>`}
          </div>`}
        </div>`}
      </div>

      <div class="grid sm:grid-cols-2 gap-4">
        ${field('Thread', html`<${Select} label="Thread" value=${f.thread} onChange=${set('thread')} options=${[
          { value: 'new', text: 'A new thread each run' }, { value: 'same', text: 'One thread for every run' }]} />`,
          f.thread === 'same' ? 'Each run sees the earlier ones.' : 'Runs start fresh.')}
        ${field('Project', html`<${Select} label="Project" value=${f.projectId} onChange=${set('projectId')} options=${projectOptions} />`, 'New threads work in its folders.')}
        ${field('Also send the reply to', html`<${OptionSearch} label="Result chat" value=${f.notify} text=${chatTriggerText}
          none=${{ value: '', text: 'Only the thread' }} items=${chatItems} query=${chatQuery} onQuery=${onChatQuery}
          status=${chatList.status} hasMore=${chatList.hasMore} onMore=${onChatMore} onRetry=${onChatRetry}
          onOpen=${onChatOpen} onPick=${pickChat} placeholder="Search chats" emptyText="No chats match." />`,
          chatsEmpty === true ? 'Chats appear here after they message NusaShell once.' : 'The final reply only; tool work stays on the web.')}
        ${field('Stop after', html`<${DateTimeField} clearable label="Expires at" value=${f.expires} onChange=${set('expires')} />`, 'Optional. No run starts after this.')}
        ${field('Then run', html`<${Select} label="Next automation" value=${f.next} onChange=${set('next')} options=${nextOptions} />`,
          'On success, this run’s final reply becomes the next automation’s input.')}
        ${chainSandboxWarn && html`<span class="text-xs text-warn">${chainSandboxWarn}</span>`}
        ${field('When the reply is unchanged', html`<${Select} label="Gate" value=${f.gate} onChange=${set('gate')} options=${[
          { value: 'always', text: 'Notify and chain every run' }, { value: 'changed', text: 'Only when the reply changed' }]} />`,
          'A gate never skips the run — only its chat message and chain.')}
        ${field('Quiet', html`<${Toggle} checked=${f.quiet} onChange=${set('quiet')} label="Quiet" />`,
          'A finished run sends no chat message; a failed one still notifies.')}
      </div>
      <div class="flex flex-col gap-1.5 text-sm border-t border-line pt-4">
        <div class="flex items-center justify-between gap-3">
          <span class="text-muted">Run in a sandbox</span>
          <${Toggle} checked=${f.sandboxed} onChange=${set('sandboxed')} label="Run in a sandbox" disabled=${!!sandboxBlock && !f.sandboxed} />
        </div>
        <span class="text-xs text-faint">Commands and file tools reach only this project's folders. No browser, computer use, plugins, memory, or your profile. The internet stays open.</span>
        ${f.schedule === 'webhook' && !f.sandboxed && html`<span class="text-xs text-faint">Suggested here: a webhook brings in text from outside.</span>`}
        ${sandboxBlock && html`<span class="text-xs text-warn">${sandboxBlock}</span>`}
      </div>
      ${!isNew && html`<div class="flex items-center justify-between text-sm border-t border-line pt-4">
        <div><div>Enabled</div><div class="text-xs text-muted">A paused automation keeps its history.</div></div>
        <div class="flex items-center gap-3">
          ${a?.notify && html`<${Button} busy=${busy === 'test'} onClick=${testSend}>Send a test to the chat</${Button}>`}
          <${Toggle} checked=${f.enabled} onChange=${set('enabled')} label="Enabled" />
        </div>
      </div>`}
    </form>
  </${Dialog}>`;
}
