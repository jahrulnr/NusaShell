// The import of an agent's own sessions: what the owner did with it in a
// terminal, an editor, or another app, brought in as threads. Each is a copy;
// the session stays with the agent as it was.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { navigate } from '../lib/chat.js';
import { searchItems } from '../lib/search.js';
import { Icon } from './icons.js';
import { Button, Checkbox, Dialog, EmptyState, ErrorBlock, Section, Select, Spinner, TextInput, relTime } from './ui.js';
import { WindowedList } from './windowed-list.js';

const keyOf = (x) => x.id;
const searchText = (x) => `${x.title} ${x.folder}`;
const updatedMs = (x) => Date.parse(x.updatedAt) || 0;
const never = () => false;
// A session touched this recently may still be running in its own app, and the
// copy would stop in the middle of its work.
const ACTIVE_MS = 10 * 60_000;
// Listing starts the agent, so coming back to the window asks again only
// after a while.
const STALE_MS = 60_000;

export function AgentSessionsSection({ agents }) {
  const [open, setOpen] = useState(false);
  if (!agents.length) return null;
  return html`<${Section} class="mt-8" title="Earlier work" desc="Bring in what you did with these agents outside NusaShell, in a terminal, an editor, or another app, and go on with it here."
    action=${html`<${Button} onClick=${() => setOpen(true)}><${Icon} name="download" size=${14} /> Import sessions</${Button}>`}>
    ${open && html`<${SessionsDialog} agents=${agents} onClose=${() => setOpen(false)} />`}
  </${Section}>`;
}

function SessionsDialog({ agents, onClose }) {
  const [agentID, setAgentID] = useState(agents[0].id);
  const [st, setSt] = useState({ status: 'loading', data: null, error: '' });
  const [query, setQuery] = useState('');
  const [picked, setPicked] = useState(() => new Set());
  const [failed, setFailed] = useState(() => new Map());
  // The run in progress: which session, how many are done, and whether the
  // owner asked to stop after this one.
  const [run, setRun] = useState(null);
  const reading = useRef(null);
  const readAt = useRef(0);
  const stop = useRef(false);
  const agent = agents.find((a) => a.id === agentID);
  const name = agent?.name || agentID;

  const load = async (quiet = false) => {
    reading.current?.abort();
    const ctl = new AbortController();
    reading.current = ctl;
    if (!quiet) setSt({ status: 'loading', data: null, error: '' });
    try {
      const data = await api.agentSessions(agentID, { signal: ctl.signal });
      readAt.current = Date.now();
      setSt({ status: 'ready', data, error: '' });
    } catch (e) {
      // A quiet read that fails keeps the list it would have replaced.
      if (!ctl.signal.aborted && !quiet) setSt({ status: 'error', data: null, error: errorText(e) });
    }
  };
  useEffect(() => {
    setPicked(new Set());
    setFailed(new Map());
    setQuery('');
    load();
    return () => reading.current?.abort();
  }, [agentID]);
  const loadNow = useRef(load);
  loadNow.current = () => { if (!run && st.status === 'ready' && !document.hidden && Date.now() - readAt.current > STALE_MS) load(true); };
  useEffect(() => {
    const back = () => loadNow.current();
    document.addEventListener('visibilitychange', back);
    return () => { stop.current = true; document.removeEventListener('visibilitychange', back); };
  }, []);

  const sessions = st.data?.sessions || [];
  const shown = useMemo(() => searchItems(sessions, query, { text: searchText, recency: updatedMs }), [sessions, query]);
  const chosen = sessions.filter((x) => picked.has(x.id) && !x.conversationId);
  const open = (cid) => { onClose(); navigate('#/c/' + encodeURIComponent(cid)); };
  const toggle = (sid) => setPicked((p) => { const n = new Set(p); if (!n.delete(sid)) n.add(sid); return n; });

  const start = async () => {
    stop.current = false;
    const todo = chosen;
    const ids = [];
    for (const [i, s] of todo.entries()) {
      if (stop.current) break;
      setRun({ id: s.id, n: i + 1, of: todo.length });
      setFailed((m) => { const n = new Map(m); n.delete(s.id); return n; });
      try {
        const res = await api.importAgentSession(agentID, s.id);
        ids.push(res.id);
        setSt((x) => x.data && { ...x, data: { ...x.data, sessions: x.data.sessions.map((row) => (row.id === s.id ? { ...row, conversationId: res.id } : row)) } });
        setPicked((p) => { const n = new Set(p); n.delete(s.id); return n; });
      } catch (e) {
        setFailed((m) => new Map(m).set(s.id, errorText(e)));
      }
    }
    setRun(null);
    // One session is the one to go on with.
    if (todo.length === 1 && ids.length === 1 && !stop.current) open(ids[0]);
  };

  const row = (s) => {
    const active = Date.now() - updatedMs(s) < ACTIVE_MS;
    const text = html`<span class="block min-w-0">
      <span class="block truncate">${s.title || 'Untitled session'}</span>
      <span class="block text-xs text-faint truncate">${s.updatedAt && `${relTime(s.updatedAt)} · `}<span class="font-mono">${s.folder}</span></span>
      ${active && !s.conversationId && html`<span class="block text-xs text-warn">Active just now. If it is still working, the copy ends where it is.</span>`}
      ${failed.has(s.id) && html`<span class="block text-xs text-bad break-words">Not imported: ${failed.get(s.id)}</span>`}
    </span>`;
    return html`<div data-agent-session=${s.id} class="flex items-center gap-3 px-3 py-2 text-sm border-b border-line">
      ${s.conversationId ? html`<span class="flex items-center gap-1.5 flex-1 min-w-0"><${Icon} name="check" size=${16} class="text-ok shrink-0" />${text}</span>
          <${Button} kind="ghost" onClick=${() => open(s.conversationId)}>Open</${Button}>`
        : html`<${Checkbox} class="flex-1 min-w-0 [&>span:last-child]:min-w-0 [&>span:last-child]:flex-1" checked=${picked.has(s.id)} onChange=${() => !run && toggle(s.id)}>${text}</${Checkbox}>
          ${run?.id === s.id && html`<${Spinner} />`}`}
    </div>`;
  };

  return html`<${Dialog} open=${true} onClose=${onClose} title=${agents.length > 1 ? 'Import sessions' : `Import sessions from ${name}`} bodyClass="flex flex-col gap-3"
    footer=${html`<span class="mr-auto text-xs text-faint" role="status">${run && `Importing ${run.n} of ${run.of}…`}</span>
      ${run ? html`<${Button} onClick=${() => { stop.current = true; setRun({ ...run, stopping: true }); }} disabled=${run.stopping}>${run.stopping ? 'Stopping…' : 'Stop'}</${Button}>`
        : html`<${Button} kind="ghost" onClick=${onClose}>Close</${Button}>
          <${Button} kind="primary" disabled=${!chosen.length} onClick=${start}>${chosen.length > 1 ? `Import ${chosen.length} sessions` : 'Import'}</${Button}>`}`}>
    <div class="flex flex-wrap items-center gap-2">
      ${agents.length > 1 && html`<div class="w-full sm:w-48"><${Select} label="Agent" value=${agentID} disabled=${!!run} options=${agents.map((a) => ({ value: a.id, text: a.name || a.id }))} onChange=${setAgentID} /></div>`}
      ${sessions.length > 0 && html`<div class="flex-1 min-w-48"><${TextInput} type="search" aria-label="Search sessions" placeholder="Search by title or folder" value=${query} onInput=${(e) => setQuery(e.target.value)} /></div>`}
    </div>
    ${st.status === 'loading' && html`<div aria-busy="true" class="flex flex-col gap-2">
      <p class="text-sm text-muted flex items-center gap-2"><${Spinner} /> Asking ${name} for its sessions…</p>
      ${[1, 2, 3, 4].map((i) => html`<div key=${i} class="skeleton h-12 rounded-lg"></div>`)}
    </div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title=${`Could not read ${name}'s sessions`} message=${st.error} onRetry=${() => load()} />`}
    ${st.status === 'ready' && !st.data.supported && html`<${EmptyState} icon="bot" title=${`${name} can't hand over its sessions`} desc="This version of the agent has no way to list them for another app. An update may bring it." />`}
    ${st.status === 'ready' && st.data.supported && !sessions.length && html`<${EmptyState} icon="bot" title="Nothing to import" desc=${st.data.own ? `All of ${name}'s sessions are threads here already.` : `${name} has no sessions on this computer.`} />`}
    ${sessions.length > 0 && (shown.length
      ? html`<div class="h-[min(48dvh,420px)] min-h-40 rounded-xl border border-line overflow-hidden"><${WindowedList} items=${shown} keyOf=${keyOf} renderRow=${row} height="100%" estimateRowHeight=${53} isSelectable=${never} resetKey=${agentID + '\n' + query} ariaLabel="Sessions" /></div>`
      : html`<p class="text-sm text-muted">No session matches.</p>`)}
    ${sessions.length > 0 && html`<p class="text-xs text-faint">A thread gets a copy of the messages and tool results, and the original session stays as it is. The agent goes on in a new session that can look everything up. Times are the session's last activity, because agents keep none for each message.${st.data.more ? ' Only the newest 2,000 sessions are listed.' : ''}${st.data.own ? ` ${st.data.own} ${st.data.own === 1 ? 'session is a thread' : 'sessions are threads'} here already and not listed.` : ''}</p>`}
  </${Dialog}>`;
}
