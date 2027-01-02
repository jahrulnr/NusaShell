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
import { SignInPanel, METHOD_GONE } from './agentsignin.js';
import { AgentInstallList, SignInWaiting } from './agentinstall.js';
import { LOCAL_BROWSER_HINT } from '../lib/setup.js';
import { DefaultOptions } from './agent-options.js';
import { AgentSessionsSection } from './agentsessions.js';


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
    <${AgentSessionsSection} agents=${a.items} />
    <${Detected} configured=${a.items} />
    <${InstallSection} />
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
  return html`<${Section} class="mt-8" title="Found on this machine" desc="Agent CLIs already installed here."
    action=${fresh.length > 0 && html`<${Button} busy=${busy} onClick=${addAll}>Add ${fresh.length === 1 ? 'it' : `all ${fresh.length}`}</${Button}>`}>
    ${st.status === 'loading' && html`<div class="flex items-center gap-2 text-muted text-sm"><${Spinner} /> Looking for agent CLIs…</div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title="Detection failed" message=${st.error} onRetry=${load} />`}
    ${st.status === 'ready' && !st.list.length && html`<p class="text-muted text-sm">No agent found yet. Install one below, or add a command by hand.</p>`}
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

// InstallSection is the same catalog cards the wizard's install step
// shows. It lists only what is missing — an entry with no command, or one
// this list has an active flow for — and the section hides itself when a
// ready read has nothing to list. A finished connect toasts the agent's
// name.
function InstallSection() {
  return html`<${AgentInstallList}
    section=${{ title: 'Install an agent', desc: 'NusaShell installs it for you. Then sign in if it asks.', class: 'mt-8' }}
    onSaved=${(a) => toast(`${a.name || a.id} is ready.`)}
    only=${(e, { configured, flow }) => !!flow || (!e.command && !configured)} />`;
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

export const STATUS_READING = "Reading the agent's sign-in methods.";
export const STATUS_FAILED = "Could not read the agent's sign-in methods.";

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
  const [signing, setSigning] = useState('');
  const authCtrl = useRef(null);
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
  // A non-terminal sign-in runs authenticate in flight — a device code
  // or a browser flow can take minutes — while the status poll already
  // running feeds SignInWaiting its URL prompt. Cancel aborts the
  // request; an abort is not an error.
  const authenticate = (m) => {
    const ctrl = new AbortController();
    authCtrl.current = ctrl;
    setSigning(m.id);
    setBusy('auth:' + m.id);
    api.authenticateAgent(id, m.id, { signal: ctrl.signal }).then(() => {
      toast('Signed in.');
    }).catch((e) => {
      if (!ctrl.signal.aborted) toast(errorText(e), 'error');
    }).finally(() => {
      if (authCtrl.current === ctrl) authCtrl.current = null;
      setSigning('');
      setBusy('');
      load();
    });
  };
  const cancelAuth = () => authCtrl.current?.abort();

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
            <div class="flex-1 min-w-0">${m.name}${m.description && html`<div class="text-xs text-faint">${m.description}</div>`}${m.localBrowser && html`<div class="text-xs text-faint">${LOCAL_BROWSER_HINT}</div>`}</div>
            <${Button} busy=${busy === 'auth:' + m.id} disabled=${!!busy}
              onClick=${() => authenticate(m)}>Sign in</${Button}>
          </div>`)}
      ${signing && html`<${SignInWaiting}
        method=${d.authMethods.find((x) => x.id === signing) || null}
        prompt=${d.signInPrompt || null}
        onCancel=${cancelAuth} />`}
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
