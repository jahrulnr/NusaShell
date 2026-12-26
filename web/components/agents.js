// Settings → Providers → ACP agents: external agent CLIs that speak ACP.
// Lists configured agents, discovers installed CLIs, and edits one agent at
// a time. Launch environment values are write-only: a stored value comes
// back as its reference and is kept unless the user replaces or removes it.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast, state, emit, same } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadAgents, loadAgentModels, loadUsage, navigate, agentOptionList } from '../lib/chat.js';
import { Icon } from './icons.js';
import { Button, Card, Dialog, ErrorBlock, Field, Section, Select, Spinner, TextArea, TextInput, Toggle, TabIntro } from './ui.js';
import { useXterm } from './terminal.js';
import { DefaultOptions } from './agent-options.js';


const POLICIES = [
  { value: 'ask', text: 'Ask for every permission' },
  { value: 'auto_safe', text: 'Allow reads, ask for changes' },
  { value: 'auto_all', text: 'Allow everything' },
];
const policyText = (p) => POLICIES.find((x) => x.value === p)?.text || p;

export function Agents({ arg }) {
  const s = useStore();
  const a = s.agents;
  const editing = arg === 'new' ? { isNew: true } : a.items.find((x) => x.id === arg);
  const close = () => navigate('#/settings/agents');
  return html`<div>
    <${TabIntro} desc="Agent CLIs that speak the Agent Client Protocol. They run their own tools; you approve what they ask for."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/agents/new')}><${Icon} name="plus" size=${14} /> Add agent</${Button}>`} />
    ${a.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[64px] rounded-xl"></div>`)}</div>`}
    ${a.status === 'error' && html`<${ErrorBlock} title="Could not load agents" message=${a.error} onRetry=${loadAgents} />`}
    <div class="flex flex-col gap-2">
      ${a.items.map((x) => html`<button key=${x.id} type="button" onClick=${() => navigate('#/settings/agents/' + encodeURIComponent(x.id))}
        class="text-left rounded-xl border border-line bg-panel hover:bg-hover px-4 py-3 flex items-center gap-4">
        <${Icon} name="bot" class="text-faint" />
        <div class="flex-1 min-w-0">
          <div class="flex items-center gap-2"><span class="font-medium truncate">${x.name || x.id}</span>
            ${x.name && x.name !== x.id && html`<span class="text-xs text-faint font-mono">${x.id}</span>`}</div>
          <div class="text-xs text-muted truncate mt-0.5 font-mono">${[x.command, ...x.args].join(' ')}</div>
        </div>
        <span class="hidden sm:block text-xs text-faint">${policyText(x.policy)}</span>
        <${Icon} name="chevronRight" class="text-faint" />
      </button>`)}
    </div>
    <${Detected} configured=${a.items} />
    ${arg && a.status === 'ready' && !editing && html`<${ErrorBlock} class="mt-4" title="Agent not found" message=${`No agent named “${arg}”.`} />`}
    <${AgentDialog} key=${(arg || '') + (editing ? ':1' : ':0')} agent=${editing} onClose=${close} />
  </div>`;
}

// Detected lists known agent CLIs found on this machine's PATH.
function Detected({ configured }) {
  const [st, setSt] = useState({ status: 'loading', list: [], error: '' });
  const [busy, setBusy] = useState(false);
  const load = async () => {
    setSt((x) => ({ ...x, status: 'loading' }));
    try { const r = await api.detectAgents(); setSt({ status: 'ready', list: r.data || [], error: '' }); }
    catch (e) { setSt({ status: 'error', list: [], error: errorText(e) }); }
  };
  useEffect(() => { load(); }, [configured.length]);
  const fresh = st.list.filter((c) => !c.registered);
  const addAll = async () => {
    setBusy(true);
    try {
      await api.importAgents();
      await loadAgents();
      await loadUsage();
    } catch (e) { toast('Could not add agents: ' + errorText(e), 'error'); }
    setBusy(false);
  };
  return html`<${Section} class="mt-8" title="Found on this machine" desc="Known agent CLIs on PATH. Log in with each agent's own CLI before first use."
    action=${fresh.length > 0 && html`<${Button} busy=${busy} onClick=${addAll}>Add ${fresh.length === 1 ? 'it' : `all ${fresh.length}`}</${Button}>`}>
    ${st.status === 'loading' && html`<div class="flex items-center gap-2 text-muted text-sm"><${Spinner} /> Looking for agent CLIs…</div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title="Detection failed" message=${st.error} onRetry=${load} />`}
    ${st.status === 'ready' && !st.list.length && html`<p class="text-muted text-sm">No known agent CLIs found. Install one (Claude Agent, Codex, Gemini CLI, …) or add a command by hand.</p>`}
    ${st.status === 'ready' && st.list.length > 0 && html`<${Card}>
      ${st.list.map((c) => html`<div key=${c.id} class="flex items-center gap-3 px-4 py-2.5 text-sm">
        <div class="flex-1 min-w-0">
          <div class="font-medium">${c.name}</div>
          <div class="text-xs text-faint truncate font-mono">${[c.command, ...c.args].join(' ')}</div>
        </div>
        ${c.registered ? html`<span class="text-xs text-ok">Added</span>` : html`<span class="text-xs text-faint">Not added</span>`}
      </div>`)}
    </${Card}>`}
  </${Section}>`;
}

// envText renders stored variables as NAME=<ref> lines; the ref round-trips
// unchanged, so saving without touching a line keeps its secret.
const envText = (env) => (env || []).map((e) => `${e.name}=${e.ref}`).join('\n');
function parseEnv(text) {
  const env = {};
  for (const line of text.split('\n')) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf('=');
    if (i <= 0) throw new Error(`“${t}” is not NAME=VALUE`);
    env[t.slice(0, i).trim()] = t.slice(i + 1);
  }
  return env;
}
// Arguments are one per line so values with spaces need no quoting.
const parseArgs = (text) => text.split('\n').map((x) => x.trim()).filter(Boolean);

function AgentDialog({ agent, onClose }) {
  const open = !!agent;
  const isNew = !!agent?.isNew;
  const [f, setF] = useState(() => ({
    id: agent?.id || '', name: agent?.name || '', command: agent?.command || '',
    args: (agent?.args || []).join('\n'), env: envText(agent?.env), policy: agent?.policy || 'ask',
    autoStart: !!agent?.autoStart, defaults: agentOptionList(agent?.defaults),
  }));
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const idOk = /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(f.id);
  const valid = idOk && f.command.trim() !== '';

  const save = async () => {
    setBusy('save'); setErr('');
    try {
      const doc = { name: f.name.trim(), command: f.command.trim(), args: parseArgs(f.args), env: parseEnv(f.env), policy: f.policy, autoStart: f.autoStart, defaults: f.defaults };
      const saved = await api.saveAgent(f.id, doc);
      await loadAgents();
      await loadUsage();
      // The definition changed; its model list may have too.
      delete state.agentModels[saved.id];
      emit();
      loadAgentModels(saved.id, true);
      onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const remove = async () => {
    setBusy('delete'); setErr('');
    try {
      await api.deleteAgent(f.id);
      await loadAgents();
      await loadUsage();
      delete state.agentModels[f.id];
      onClose();
    } catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'Add agent' : `Edit ${agent?.name || agent?.id || ''}`}
    footer=${html`
      ${!isNew && (confirmDelete
        ? html`<span class="mr-auto flex items-center gap-2 text-sm">Delete this agent?
            <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>
            <${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}></span>`
        : html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`)}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!valid || !!busy} onClick=${save}>${isNew ? 'Add agent' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); if (valid) save(); }}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <div class="grid sm:grid-cols-2 gap-3">
        <${Field} label="ID" error=${isNew && f.id && !idOk ? 'Letters, digits, dot, dash, underscore.' : undefined}>
          <${TextInput} value=${f.id} disabled=${!isNew} onInput=${(e) => set('id')(e.target.value)} placeholder="claude" autofocus=${isNew} />
        </${Field}>
        <${Field} label="Display name">
          <${TextInput} value=${f.name} onInput=${(e) => set('name')(e.target.value)} placeholder="Optional" />
        </${Field}>
      </div>
      <${Field} label="Command">
        <${TextInput} class="font-mono" value=${f.command} onInput=${(e) => set('command')(e.target.value)} placeholder="claude-agent-acp" />
      </${Field}>
      <${Field} label=${html`Arguments <span class="text-faint">· one per line</span>`}>
        <${TextArea} class="font-mono" rows="2" value=${f.args} onInput=${(e) => set('args')(e.target.value)} placeholder="--acp"></${TextArea}>
      </${Field}>
      <${Field} label=${html`Environment <span class="text-faint">· NAME=value per line, stored encrypted; env:VAR reads the server's environment</span>`}>
        <${TextArea} class="font-mono" rows="3" value=${f.env} onInput=${(e) => set('env')(e.target.value)} placeholder="ANTHROPIC_API_KEY=…"></${TextArea}>
      </${Field}>
      <div class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Approvals</span>
        <${Select} label="Approval policy" value=${f.policy} options=${POLICIES} onChange=${set('policy')} />
      </div>
      <div class="flex items-center justify-between gap-3 text-sm">
        <div><div>Start with the server</div>
          <div class="text-xs text-faint">Keeps the agent running. Otherwise it stops after a few idle minutes and the next message starts it again.</div></div>
        <${Toggle} checked=${f.autoStart} onChange=${set('autoStart')} label="Start with the server" />
      </div>
      <div class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Session defaults</span>
        ${isNew ? html`<p class="text-xs text-faint">Save the agent first; its options come from the agent itself.</p>`
          : open && html`<${DefaultOptions} id=${agent.id} value=${f.defaults} onChange=${set('defaults')} />`}
      </div>
    </form>
    ${!isNew && open && html`<${AgentUpdate} id=${agent.id} />`}
    ${!isNew && open && html`<${AgentRuntime} id=${agent.id} />`}
  </${Dialog}>`;
}

const fmtUptime = (ms) => {
  const s = Math.floor(ms / 1000);
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm';
};
const STATE = { running: ['bg-ok', 'Running'], stopped: ['bg-faint', 'Not running'], error: ['bg-bad', 'Failed'] };

// Sensitive keys need an explicit approval that names them before the
// sign-in socket may open. The set is closed; the contract names it.
export const SENSITIVE_ENV_KEYS = Object.freeze([
  'PATH', 'LD_PRELOAD', 'LD_LIBRARY_PATH', 'NODE_OPTIONS',
  'HTTP_PROXY', 'HTTPS_PROXY', 'SSL_CERT_FILE', 'SSL_CERT_DIR',
]);

const SENSITIVE_WHAT = {
  PATH: 'which program is found',
  LD_PRELOAD: 'how libraries load',
  LD_LIBRARY_PATH: 'how libraries load',
  NODE_OPTIONS: 'how Node starts',
  HTTP_PROXY: 'where traffic is sent',
  HTTPS_PROXY: 'where traffic is sent',
  SSL_CERT_FILE: 'which certificates are trusted',
  SSL_CERT_DIR: 'which certificates are trusted',
};

export const ENV_EMPTY = 'No extra environment. The terminal runs with the program and args above.';
export const ENV_MASKED_NOTE = '(hidden here; the terminal receives the real value)';
export const SENSITIVE_HEADING = 'This sign-in changes how the agent runs';
export const SENSITIVE_ASK = 'Allow these keys for this sign-in?';
export const SENSITIVE_EXACT = 'The terminal gets them exactly as stored.';
export const REFUSED = 'No terminal was opened.';
export const METHOD_GONE = 'The agent no longer offers this sign-in.';
export const STATUS_READING = "Reading the agent's sign-in methods.";
export const STATUS_FAILED = "Could not read the agent's sign-in methods.";
export const TERMINAL_FAILED = 'The terminal did not start.';
export const OPENED_HINT = 'Closing this ends the sign-in. When it ends the agent stops, and its next start reads the new login.';

export function isMaskedEnvValue(value) {
  return value === '***' || (typeof value === 'string' && /^\*+$/.test(value));
}

// Keys that need approval: the closed set by name, plus any name the client
// could not read (masked key), because approval must not depend on a name
// the owner never saw.
export function sensitiveEnvKeys(env) {
  const out = [];
  for (const [key] of Object.entries(env || {})) {
    if (SENSITIVE_ENV_KEYS.includes(key) || isMaskedEnvValue(key) || key === '') out.push(key);
  }
  return out;
}

export function formatEnvLine(key, value) {
  if (isMaskedEnvValue(value)) return `${key}=*** ${ENV_MASKED_NOTE}`;
  return `${key}=${value}`;
}

export function sensitiveLine(key) {
  const what = SENSITIVE_WHAT[key] || 'how the agent runs';
  return `${key} — ${what}`;
}

export function runningLine(command) {
  const parts = Array.isArray(command) ? command.filter((p) => p != null && p !== '') : [];
  return parts.length ? `Running: ${parts.join(' ')}` : 'Running:';
}

function envEntries(env) {
  if (!env || typeof env !== 'object' || Array.isArray(env)) return [];
  return Object.entries(env);
}

// SignInPanel shows program, args, and env before any socket exists. The
// terminal opens only after that display (and any sensitive-key approval).
function SignInPanel({ id, method, onClose, onRefresh }) {
  const cmd = Array.isArray(method.command) ? method.command : [];
  const program = cmd[0] || '';
  const args = cmd.slice(1);
  const entries = envEntries(method.env);
  const sensitive = sensitiveEnvKeys(method.env);
  const needsApproval = sensitive.length > 0;
  const [opened, setOpened] = useState(false);
  const [refused, setRefused] = useState(false);
  const [gone, setGone] = useState(false);

  const openTerminal = () => {
    setRefused(false);
    setOpened(true);
  };
  const refuse = () => {
    setRefused(true);
    setOpened(false);
  };
  const close = () => {
    // Refusing never claims the sign-in succeeded; a finished run reloads.
    if (opened) onRefresh?.();
    onClose();
  };

  if (opened) {
    return html`<${SignInTerminal} id=${id} method=${method} command=${cmd}
      onClose=${close} onGone=${() => { setOpened(false); setGone(true); }} />`;
  }

  return html`<${Dialog} open title=${'Sign in — ' + method.name} onClose=${close}
    class="w-[min(820px,calc(100vw-24px))]"
    footer=${html`
      ${needsApproval
        ? html`<${Button} kind="ghost" class="w-full sm:w-auto" onClick=${refuse}>Cancel</${Button}>
            <${Button} kind="primary" class="w-full sm:w-auto" onClick=${openTerminal}>Allow and open</${Button}>`
        : html`<${Button} kind="ghost" class="w-full sm:w-auto" onClick=${close}>Close</${Button}>
            <${Button} kind="primary" class="w-full sm:w-auto" onClick=${openTerminal}><${Icon} name="terminal" size=${13} /> Open terminal</${Button}>`}`}>
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start">
      <div class="min-w-0 flex-1 flex flex-col gap-3">
        <div>
          <p class="text-xs text-muted mb-1">Program</p>
          <code class="block rounded-lg bg-raised border border-line px-2.5 py-2 font-mono text-sm break-all">${program || '—'}</code>
        </div>
        <div>
          <p class="text-xs text-muted mb-1">Args</p>
          ${args.length === 0
            ? html`<p class="text-sm text-faint">No args.</p>`
            : html`<ul class="rounded-lg bg-raised border border-line divide-y divide-line font-mono text-sm">
                ${args.map((a, i) => html`<li key=${i} class="px-2.5 py-1.5 break-all">${a}</li>`)}
              </ul>`}
        </div>
      </div>
      <div class="min-w-0 flex-1 flex flex-col gap-2">
        <div class="flex items-baseline justify-between gap-2">
          <p class="text-xs text-muted">Environment</p>
          ${entries.length > 0 && html`<p class="text-xs text-faint">${entries.length} ${entries.length === 1 ? 'key' : 'keys'}</p>`}
        </div>
        ${entries.length === 0
          ? html`<p class="text-sm text-muted">${ENV_EMPTY}</p>`
          : html`<pre class="max-h-48 overflow-auto rounded-lg bg-raised border border-line px-2.5 py-2 font-mono text-sm whitespace-pre-wrap break-all">${entries.map(([k, v]) => formatEnvLine(k, v)).join('\n')}</pre>`}
      </div>
    </div>
    ${needsApproval && html`<div class="mt-4 rounded-xl border border-warn/40 bg-warn/10 px-4 py-3">
      <p class="text-sm font-medium">${SENSITIVE_HEADING}</p>
      <ul class="mt-2 text-sm list-disc ps-4">${sensitive.map((key) => html`<li key=${key}>${sensitiveLine(key)}</li>`)}</ul>
      <p class="mt-3 text-sm">${SENSITIVE_ASK}</p>
      <p class="mt-1 text-sm text-muted">${sensitive.join(', ')}</p>
      <p class="mt-1 text-sm text-muted">${SENSITIVE_EXACT}</p>
    </div>`}
    ${refused && html`<p role="status" class="mt-3 text-sm">${REFUSED}</p>`}
    ${gone && html`<div class="mt-3">
      <p role="alert" class="text-sm">${METHOD_GONE}</p>
      <div class="mt-2"><${Button} kind="ghost" onClick=${() => { setGone(false); onRefresh?.(); }}>Read again</${Button}></div>
    </div>`}
  </${Dialog}>`;
}

// SignInTerminal is the socket session. It mounts only after the panel has
// shown argv and env and any sensitive keys were approved.
function SignInTerminal({ id, method, command, onClose, onGone }) {
  const box = useRef();
  const [gen, setGen] = useState(0);
  const { st } = useXterm(box, `/api/agents/${encodeURIComponent(id)}/sign-in`, { methodId: method.id }, gen, TERMINAL_FAILED);
  const done = st.status === 'exited';
  const failed = st.status === 'error';
  useEffect(() => {
    // A 400 for an unknown/non-terminal method surfaces as a failed open
    // before ready. Re-read so the panel can say the method is gone.
    if (failed && /no longer|not offered|unknown|not a terminal|400/i.test(st.message || '')) onGone?.();
  }, [failed, st.message]);
  return html`<${Dialog} open title=${'Sign in — ' + method.name} onClose=${onClose} class="w-[min(820px,calc(100vw-24px))]"
    footer=${html`
      <span class="flex-1 text-xs text-faint">${done || failed ? '' : 'Type into the terminal. Links open in a new tab.'}</span>
      ${failed && html`<${Button} kind="ghost" onClick=${() => setGen((n) => n + 1)}>Try again</${Button}>`}
      ${done && html`<${Button} kind="ghost" onClick=${() => setGen((n) => n + 1)}>Run again</${Button}>`}
      <${Button} kind=${done && st.ok ? 'primary' : 'ghost'} onClick=${onClose}>${done ? 'Done' : 'Close'}</${Button}>`}>
    <p class="mb-2 text-sm font-mono break-all">${runningLine(command)}</p>
    <p class="mb-3 text-sm text-muted">${OPENED_HINT}</p>
    ${failed && html`<div role="status" class="mb-3 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-sm">
      <p>${TERMINAL_FAILED}</p>
      ${st.message && st.message !== TERMINAL_FAILED && html`<p class="mt-1 text-muted break-words">${st.message}</p>`}
    </div>`}
    ${done && html`<div role="status" class=${'mb-3 rounded-lg border px-3 py-2 text-sm ' + (st.ok ? 'border-ok/40 bg-ok/10' : 'border-warn/40 bg-warn/10')}>
      ${st.ok ? OPENED_HINT : (st.message || 'The sign-in ended.')}
    </div>`}
    <div class="relative h-[min(420px,55dvh)] rounded-lg border border-line bg-bg overflow-hidden">
      ${st.status === 'connecting' && html`<div class="absolute inset-0 grid place-items-center text-muted text-sm pointer-events-none"><span class="flex items-center gap-2"><${Spinner} size=${12} /> Starting the sign-in…</span></div>`}
      <div ref=${box} class="absolute inset-0 pl-2 pt-1"></div>
    </div>
  </${Dialog}>`;
}

const UPDATE_POLL_MS = 2000;
const UPDATE_POLLING = new Set(['checking', 'waiting', 'updating']);
const UPDATE_STATUS = {
  checking: 'Checking for updates…',
  unknown: 'Update status unavailable.',
  current: 'Up to date',
  unchecked: 'Newer version not checked',
  available: 'Update available',
  waiting: 'Waiting for the agent to finish…',
  updating: 'Updating…',
  updated: 'Updated',
  error: 'Could not check or update the agent.',
};

// AgentUpdate is the edit dialog's Updates section. The first read starts
// the server's check; while it reports checking, waiting, or updating the
// section reads again every couple of seconds, one read at a time. Update
// is offered only for state "available" or "unchecked", and nothing
// retries by itself — Check status only reads.
function AgentUpdate({ id }) {
  const [st, setSt] = useState({ data: null, error: '', postError: '', posting: false });
  const stRef = useRef(st);
  stRef.current = st;
  const seq = useRef(0);
  const timer = useRef(0);
  const alive = useRef(true);
  const postingRef = useRef(false);
  const dataRef = useRef(null);

  const arm = (data) => {
    clearTimeout(timer.current);
    timer.current = 0;
    if (data && UPDATE_POLLING.has(data.state)) {
      timer.current = setTimeout(() => {
        // Hidden pages do not poll; the visibility listener reads once on
        // return, and this timer re-arms so the chain survives the hide.
        if (document.hidden) { arm(dataRef.current); return; }
        void refresh();
      }, UPDATE_POLL_MS);
    }
  };
  const refresh = async () => {
    const mine = ++seq.current;
    try {
      const data = await api.agentUpdate(id);
      if (!alive.current || mine !== seq.current) return;
      dataRef.current = data;
      setSt((v) => (v.data && same(v.data, data) && !v.error && !v.postError && !v.posting ? v : { ...v, data, error: '', postError: '' }));
      arm(data);
    } catch (e) {
      if (!alive.current || mine !== seq.current) return;
      const error = errorText(e);
      setSt((v) => (v.error === error ? v : { ...v, error }));
      // A failed read keeps the last known state polling: the server may
      // still be mid-check.
      arm(dataRef.current);
    }
  };
  const update = async () => {
    // A failed request leaves the outcome unknown: no second POST until a
    // read resolves the status.
    if (postingRef.current || stRef.current.postError ||
        (dataRef.current?.state !== 'available' && dataRef.current?.state !== 'unchecked')) return;
    postingRef.current = true;
    const mine = ++seq.current; // a read still in flight is now stale
    setSt((v) => ({ ...v, posting: true, postError: '' }));
    try {
      const data = await api.updateAgent(id);
      postingRef.current = false;
      if (!alive.current || mine !== seq.current) return;
      dataRef.current = data;
      setSt((v) => ({ ...v, data, posting: false, postError: '', error: '' }));
      arm(data);
    } catch (e) {
      postingRef.current = false;
      if (!alive.current || mine !== seq.current) return;
      setSt((v) => ({ ...v, posting: false, postError: errorText(e) }));
    }
  };
  useEffect(() => {
    alive.current = true;
    dataRef.current = null;
    postingRef.current = false;
    setSt({ data: null, error: '', postError: '', posting: false });
    void refresh();
    return () => {
      alive.current = false;
      seq.current += 1;
      clearTimeout(timer.current);
      timer.current = 0;
    };
  }, [id]);
  // Becoming visible earns one read now instead of waiting out the poll.
  useEffect(() => {
    const onVis = () => {
      if (document.hidden) return;
      clearTimeout(timer.current);
      timer.current = 0;
      if (dataRef.current && UPDATE_POLLING.has(dataRef.current.state)) void refresh();
    };
    document.addEventListener('visibilitychange', onVis);
    return () => document.removeEventListener('visibilitychange', onVis);
  }, [id]);

  const data = st.data;
  const shown = st.posting ? 'updating' : data?.state;
  let statusText = shown ? (UPDATE_STATUS[shown] || shown) : (st.error ? '' : UPDATE_STATUS.checking);
  if (shown === 'updating' && data?.state === 'updating') {
    statusText = 'Updating…';
    if (typeof data.progress === 'number') statusText += ' ' + data.progress + '%';
    if (data.elapsedSeconds >= 60) statusText += ' · ' + Math.floor(data.elapsedSeconds / 60) + ' min';
  }
  const live = !st.posting && data && !UPDATE_POLLING.has(data.state) ? (UPDATE_STATUS[data.state] || data.state || '') : '';
  const installed = data?.installedVersion || '';
  const latest = data?.latestVersion || '';
  const canCheck = !st.posting && (st.error !== '' || st.postError !== '' || data?.state === 'unknown' || data?.state === 'error');
  return html`<section class="mt-5 pt-4 border-t border-line flex flex-col gap-2 text-sm" data-agent-update>
    <div class="flex items-center gap-2 flex-wrap">
      <span class="font-medium">Updates</span>
      ${statusText && html`<span class="text-muted tabular-nums">${statusText}</span>`}
      <span class="flex-1"></span>
      ${(data?.state === 'available' || data?.state === 'unchecked') && html`<${Button} busy=${st.posting} disabled=${!!st.postError} onClick=${update}>Update</${Button}>`}
      ${canCheck && html`<${Button} kind="ghost" onClick=${() => { void refresh(); }}>Check status</${Button}>`}
    </div>
    ${(installed || latest) && html`<div class="flex flex-wrap gap-x-3 text-muted">
      ${installed && html`<span>Installed: ${installed}</span>`}
      ${latest && html`<span>Latest: ${latest}</span>`}
    </div>`}
    ${data?.message && html`<p class="text-muted break-words">${data.message}</p>`}
    ${st.postError && html`<${ErrorBlock} title="Update status is unknown. Check again before retrying." message=${st.postError} />`}
    ${st.error && html`<${ErrorBlock} title="Could not load update status." message=${st.error} />`}
    <span class="sr-only" role="status">${live}</span>
  </section>`;
}

// AgentRuntime shows the agent's process: state, sign-in, and its recent
// stderr. Reading it never starts the agent. A terminal method opens the
// review panel first — never the socket.
function AgentRuntime({ id }) {
  const [st, setSt] = useState({ status: 'loading', data: null, error: '' });
  const [elapsed, setElapsed] = useState(0);
  const [busy, setBusy] = useState('');
  const [signIn, setSignIn] = useState(null);
  const [showCmd, setShowCmd] = useState('');
  const [logsOpen, setLogsOpen] = useState(false);
  const logRef = useRef();
  const loadSeq = useRef(0);
  const load = async () => {
    const mine = ++loadSeq.current;
    try {
      const data = await api.agentStatus(id);
      if (mine !== loadSeq.current) return;
      setSt((x) => (x.status === 'ready' && x.error === '' && same(x.data, data) ? x : { status: 'ready', data, error: '' }));
    } catch (e) {
      if (mine !== loadSeq.current) return;
      setSt((x) => { const error = errorText(e); const status = x.data ? 'ready' : 'error'; return x.status === status && x.error === error ? x : { ...x, status, error }; });
    }
  };
  useEffect(() => {
    setSt({ status: 'loading', data: null, error: '' });
    setElapsed(0);
    load();
    // The status poll runs only while the page is visible, with one read
    // the moment it is.
    const t = setInterval(() => { if (!document.hidden) load(); }, 3000);
    const onVis = () => { if (!document.hidden) load(); };
    document.addEventListener('visibilitychange', onVis);
    return () => { clearInterval(t); document.removeEventListener('visibilitychange', onVis); };
  }, [id]);
  useEffect(() => {
    if (st.status !== 'loading') return;
    const start = Date.now();
    const timer = setInterval(() => setElapsed(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [st.status, id]);
  useEffect(() => { if (logsOpen && logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight; }, [logsOpen, st.data?.logs?.length]);

  const run = async (key, fn, done) => {
    setBusy(key);
    try { await fn(); if (done) toast(done); }
    catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
    load();
  };
  const copy = (text) => navigator.clipboard?.writeText(text).then(() => toast('Command copied.'), () => {});
  const openTerminalMethod = (m) => {
    // Re-check the method is still offered before opening the panel.
    const live = st.data?.authMethods?.find((x) => x.id === m.id && x.type === 'terminal');
    if (!live) {
      toast(METHOD_GONE, 'error');
      load();
      return;
    }
    setSignIn(live);
  };

  if (st.status === 'loading') {
    return html`<div class="mt-5 flex flex-col gap-2" aria-busy="true">
      <div class="skeleton h-16 rounded-xl"></div>
      ${elapsed >= 4000 && html`<p class="text-sm text-muted">${STATUS_READING}</p>`}
      ${elapsed >= 10000 && html`<div><${Button} onClick=${() => { loadSeq.current += 1; setSt({ status: 'loading', data: null, error: '' }); setElapsed(0); load(); }}>Retry</${Button}></div>`}
    </div>`;
  }
  if (st.status === 'error') return html`<${ErrorBlock} class="mt-5" title=${STATUS_FAILED} message=${st.error} onRetry=${() => { setSt({ status: 'loading', data: null, error: '' }); setElapsed(0); load(); }} />`;
  const d = st.data;
  const [dot, label] = STATE[d.state] || STATE.stopped;
  const quote = (a) => (/^[\w@%+=:,./-]+$/.test(a) ? a : `'${a.replace(/'/g, `'\\''`)}'`);
  return html`<section class="mt-5 pt-4 border-t border-line flex flex-col gap-3 text-sm">
    <div class="flex items-center gap-2 flex-wrap">
      <span class="font-medium">Process</span>
      <span class="inline-flex items-center gap-1.5 text-muted"><span class=${'size-2 rounded-full ' + dot}></span>${label}</span>
      ${d.state === 'running' && html`<span class="text-faint text-xs">pid ${d.pid} · up ${fmtUptime(d.uptimeMs)}</span>`}
      <span class="flex-1"></span>
      ${d.canLogout && d.state === 'running' && html`<${Button} kind="ghost" busy=${busy === 'logout'} disabled=${!!busy}
        onClick=${() => run('logout', () => api.logoutAgent(id), 'Signed out.')}>Sign out</${Button}>`}
      ${d.state !== 'stopped' && html`<${Button} kind="ghost" busy=${busy === 'restart'} disabled=${!!busy}
        onClick=${() => run('restart', () => api.restartAgent(id), 'Stopped — the next turn starts it again.')}>Restart</${Button}>`}
    </div>
    ${d.lastError && html`<div class=${'rounded-lg border px-3 py-2 ' + (d.authNeeded ? 'border-warn/40 bg-warn/10' : 'border-bad/30 bg-bad/10')}>
      ${d.authNeeded ? 'The agent needs you to sign in before it can work.' : d.lastError}
    </div>`}
    ${d.authMethods.length > 0 && html`<div class="flex flex-col gap-2">
      <span class="text-muted">Sign in</span>
      ${d.authMethods.map((m) => m.type === 'terminal'
        ? html`<div key=${m.id} class="flex flex-col gap-1.5">
            <div class="flex items-center gap-3">
              <div class="flex-1 min-w-0">${m.name}
                <div class="text-xs text-faint">${m.description || 'Interactive: it runs in a terminal here.'}
                  ${' '}<button type="button" class="underline hover:text-fg" aria-expanded=${showCmd === m.id}
                    onClick=${() => setShowCmd(showCmd === m.id ? '' : m.id)}>${showCmd === m.id ? 'Hide the command' : 'Or run it yourself'}</button></div>
              </div>
              <${Button} disabled=${!!busy} onClick=${() => openTerminalMethod(m)}><${Icon} name="terminal" size=${13} /> Sign in</${Button}>
            </div>
            ${showCmd === m.id && Array.isArray(m.command) && html`<div class="flex items-center gap-2">
              <code class="flex-1 min-w-0 truncate rounded bg-raised px-2 py-1 font-mono text-xs">${m.command.map(quote).join(' ')}</code>
              <${Button} kind="ghost" onClick=${() => copy(m.command.map(quote).join(' '))}><${Icon} name="copy" size=${13} /> Copy</${Button}>
            </div>`}
          </div>`
        : html`<div key=${m.id} class="flex items-center gap-3">
            <div class="flex-1 min-w-0">${m.name}${m.description && html`<div class="text-xs text-faint">${m.description}</div>`}</div>
            <${Button} busy=${busy === 'auth:' + m.id} disabled=${!!busy}
              onClick=${() => run('auth:' + m.id, () => api.authenticateAgent(id, m.id), 'Signed in.')}>Sign in</${Button}>
          </div>`)}
    </div>`}
    ${signIn && html`<${SignInPanel} id=${id} method=${signIn}
      onClose=${() => setSignIn(null)}
      onRefresh=${load} />`}
    <div>
      <button type="button" class="inline-flex items-center gap-1 text-muted hover:text-fg" aria-expanded=${logsOpen} onClick=${() => setLogsOpen(!logsOpen)}>
        <${Icon} name=${logsOpen ? 'chevronDown' : 'chevronRight'} size=${13} /> Logs <span class="text-faint">(${d.logs.length})</span>
      </button>
      ${logsOpen && (d.logs.length
        ? html`<pre ref=${logRef} class="rawtext mt-2 max-h-64 overflow-auto text-xs">${d.logs.join('\n')}</pre>`
        : html`<p class="mt-2 text-faint text-xs">Nothing written to stderr yet.</p>`)}
    </div>
  </section>`;
}
