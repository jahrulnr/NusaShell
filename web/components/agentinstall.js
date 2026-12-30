// The agent install surface and the one probe → save → sign-in flow behind
// it. The wizard's Install-an-agent step, the found-agents rows, the manual
// form, and Settings → ACP agents all run the same connect(): probe first,
// save only a clean answer, and leave the sign-in offer or the failure on
// the card. Catalog installs run server-side; the list polls only while
// one is in flight.
import { html, useCallback, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, state } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadAgents, loadUsage } from '../lib/chat.js';
import { Icon } from './icons.js';
import { Button, CopyButton, Disclosure, ErrorBlock, ExternalLink, Section, Spinner } from './ui.js';
import { SignInPanel } from './agentsignin.js';
import {
  agentSignInTitle, CANCEL, CHECK_AGAIN, LOCAL_BROWSER_HINT, LOCAL_BROWSER_WAITING,
  LOGIN_GENERIC, LOGIN_HINT, OR_TERMINAL_SIGN_IN, PROBE_FAILED, PROBE_TIMEOUT,
  SIGN_IN, SIGN_IN_FAILED_NOTE, SIGN_IN_OPEN_PAGE, SIGN_IN_STILL_OUT, SIGN_IN_WAITING,
} from '../lib/setup.js';

// The wave slot's icon: the vendor glyph where the icon set has one —
// ChatGPT plan signs in through Codex — and the name's first letter when
// nothing matches. An agent with no known glyph shows the generic bot.
// Agent ids cover the detect table, the install catalog, and the
// planusage brand aliases; a glyph exists in icons.js FILLED for each.
const ICON_BY_ID = {
  chatgpt: 'codex', openrouter: 'openrouter', openai: 'openai', anthropic: 'claude',
  gemini: 'gemini', 'gemini-studio': 'gemini', ollama: 'ollama',
  'openai-compatible': 'openai',
  claude: 'claude', codex: 'codex', devin: 'devin', copilot: 'copilot',
  opencode: 'opencode', goose: 'goose', kimi: 'kimi', cursor: 'cursor',
  kilo: 'kilocode', kilocode: 'kilocode', qwen: 'qwen', vibe: 'mistral',
  kiro: 'kiro', agy: 'antigravity', antigravity: 'antigravity',
  amp: 'amp', cline: 'cline', openhands: 'openhands',
};
export const slotIcon = (id) => ICON_BY_ID[id] || '';

// connectedAgents remembers every agent id a flow on this page finished
// cleanly. The first-run surfaces delete an abandoned save only when no
// flow anywhere reached done() for that id — a second surface connecting
// the same agent keeps it alive for both.
const connectedAgents = new Set();

// useAgentConnect runs one probe → save → sign-in flow per key. flows maps
// a caller's key to where its flow stands: probing, auth (saved, waiting
// on a Sign in button), signing (a non-terminal authenticate in flight,
// its URL prompt polled into the flow), login (auth needed, no usable
// method — the login command shows instead), or failed. onSaved fires
// once, only after a clean probe — the pre-sign-in save does not call
// it. panel is the SignInPanel vnode to render; it is never opened by
// itself. discardAbandoned (the first-run wizard's uses only) deletes on
// unmount every agent this hook created whose flow never finished.
export function useAgentConnect({ onSaved, discardAbandoned = false }) {
  const [flows, setFlows] = useState({});
  const [panelReq, setPanelReq] = useState(null);
  const flowsRef = useRef(flows);
  flowsRef.current = flows;
  const savedRef = useRef(onSaved);
  savedRef.current = onSaved;
  const busyRef = useRef(false);
  const aliveRef = useRef(true);
  // authCtrls holds each signing flow's AbortController by key.
  const authCtrls = useRef({});

  const setFlow = (key, patch) => setFlows((x) => ({ ...x, [key]: { ...(x[key] || {}), ...patch } }));
  const dropFlow = (key) => setFlows((x) => {
    if (!x[key]) return x;
    const next = { ...x };
    delete next[key];
    return next;
  });
  const done = (key, cand, saved) => {
    connectedAgents.add(saved?.id || cand.id);
    dropFlow(key);
    savedRef.current?.({ id: saved?.id || cand.id, name: saved?.name || cand.name || cand.id });
  };
  const saveDoc = (cand) => ({ env: {}, policy: 'ask', name: cand.name, command: cand.command, args: cand.args });
  // usableMethods is the sign-in offer a probe answer carries: terminal
  // methods that can run (they have a command) plus every non-terminal
  // one, in the server's own order — never re-sorted here.
  const usableMethods = (methods) => (methods || []).filter((m) => (m.type === 'terminal' ? !!m.command : true));
  const agentExists = (id) => (state.agents?.items || []).some((a) => a.id === id);
  // A save this hook started must not linger when its flow never
  // finished: the unmount sweep only sees flows already on screen, so a
  // probe that resolves after unmount deletes its own fresh agent. Only
  // the first-run surfaces delete, only for an agent that did not exist
  // before, and never for an id some flow already finished cleanly.
  const dropIfCreated = (cand, existed, saved) => {
    if (!discardAbandoned || existed) return;
    const id = saved?.id || cand.id;
    if (connectedAgents.has(id)) return;
    void api.deleteAgent(id).catch(() => {});
  };

  // finishProbe applies one probe answer for a candidate that is not
  // stored yet. A clean probe saves and calls onSaved; auth needed with
  // a usable method saves first — sign-in needs a stored agent — then
  // waits for the owner to pick a method; auth needed without one, a
  // timeout, and an error all leave the card its next step unsaved.
  const finishProbe = async (key, cand, r) => {
    if (!aliveRef.current) return;
    if (r?.ok) {
      const existed = agentExists(cand.id);
      const saved = await api.saveAgent(cand.id, saveDoc(cand));
      if (!existed) connectedAgents.delete(saved?.id || cand.id);
      await loadAgents();
      await loadUsage();
      // A clean probe means ready, not abandoned: nothing deletes here.
      if (!aliveRef.current) return;
      done(key, cand, saved);
      return;
    }
    if (r?.authNeeded) {
      const methods = usableMethods(r.authMethods);
      if (methods.length) {
        const existed = agentExists(cand.id);
        const saved = await api.saveAgent(cand.id, saveDoc(cand));
        if (!existed) connectedAgents.delete(saved?.id || cand.id);
        await loadAgents();
        if (!aliveRef.current) { dropIfCreated(cand, existed, saved); return; }
        setFlow(key, { phase: 'auth', cand, agentId: saved?.id || cand.id, methods, created: !existed || !!flowsRef.current[key]?.created, note: '' });
        return;
      }
      setFlow(key, { phase: 'login', cand, login: cand.login || '' });
      return;
    }
    setFlow(key, { phase: 'failed', cand, timedOut: !!r?.timedOut, text: r?.error || '' });
  };

  // probe runs one candidate check — {command, args} for a fresh probe.
  // One probe at a time across every flow this hook owns.
  const probe = async (key, cand) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setFlow(key, { phase: 'probing', cand });
    try {
      const r = await api.probeAgent({ command: cand.command, args: cand.args });
      await finishProbe(key, cand, r);
    } catch (e) {
      if (aliveRef.current) setFlow(key, { phase: 'failed', cand, text: errorText(e) });
    } finally {
      busyRef.current = false;
    }
  };

  // probeAfterSignIn re-reads a stored agent once its sign-in attempt is
  // done: ok finishes the flow, still-authNeeded returns to the method
  // list with the note, anything else is the card's failure.
  const probeAfterSignIn = async (key, cand, agentId, note) => {
    setFlow(key, { phase: 'probing' });
    try {
      const r = await api.probeAgent({ id: agentId });
      if (!aliveRef.current) return;
      if (r?.ok) {
        await loadUsage();
        if (!aliveRef.current) return;
        done(key, cand, { id: agentId });
        return;
      }
      if (r?.authNeeded) {
        const kept = flowsRef.current[key]?.methods || [];
        const fresh = usableMethods(r.authMethods);
        const methods = fresh.length ? fresh : kept;
        if (!methods.length) {
          setFlow(key, { phase: 'login', cand, login: cand.login || '' });
          return;
        }
        setFlow(key, { phase: 'auth', cand, agentId, methods, note });
        return;
      }
      setFlow(key, { phase: 'failed', cand, timedOut: !!r?.timedOut, text: r?.error || '' });
    } catch (e) {
      if (aliveRef.current) setFlow(key, { phase: 'failed', cand, text: errorText(e) });
    }
  };

  // connect starts a flow for a candidate {id, name, command, args,
  // login?}.
  const connect = useCallback((key, cand) => {
    void probe(key, { login: '', args: [], ...cand, name: cand.name || cand.id });
  }, []);

  // signInStored signs in an agent that was already stored — the hello
  // step's Sign in. It never saves: a save would overwrite the owner's
  // env and policy. The probe's own method list decides: usable methods
  // mean the auth offer (even when the probe reads ok — a sign-in may
  // still be owed), ok alone finishes, anything else is login or failed.
  const signInStored = useCallback((key, agent) => {
    const cur = flowsRef.current[key];
    if (cur?.phase === 'probing' || cur?.phase === 'signing') return;
    const cand = { id: agent.id, name: agent.name || agent.id, login: '', args: [] };
    void (async () => {
      setFlow(key, { phase: 'probing', cand, agentId: agent.id, stored: true });
      try {
        const r = await api.probeAgent({ id: agent.id });
        if (!aliveRef.current) return;
        const methods = usableMethods(r?.authMethods);
        if (methods.length) {
          setFlow(key, { phase: 'auth', cand, agentId: agent.id, methods, stored: true, note: '' });
          return;
        }
        if (r?.ok) {
          await loadUsage();
          if (!aliveRef.current) return;
          done(key, cand, { id: agent.id });
          return;
        }
        if (r?.authNeeded) {
          setFlow(key, { phase: 'login', cand, login: '' });
          return;
        }
        setFlow(key, { phase: 'failed', cand, timedOut: !!r?.timedOut, text: r?.error || '' });
      } catch (e) {
        if (aliveRef.current) setFlow(key, { phase: 'failed', cand, text: errorText(e) });
      }
    })();
  }, []);

  // checkAgain re-runs the flow's probe — a stored flow re-runs its own
  // sign-in probe instead of the candidate's command probe.
  const checkAgain = useCallback((key) => {
    const f = flowsRef.current[key];
    if (!f) return;
    if (f.stored) { signInStored(key, { id: f.agentId, name: f.cand?.name || f.agentId }); return; }
    if (f.cand) void probe(key, f.cand);
  }, [signInStored]);

  // signIn starts a stored agent's sign-in from the auth offer: a
  // terminal method opens the review panel; any other method runs
  // authenticate in flight while status polls hand the flow the URL
  // prompt the agent parked (a device code's page).
  const signIn = useCallback((key, methodId) => {
    const f = flowsRef.current[key];
    if (!f || f.phase !== 'auth') return;
    const method = (f.methods || []).find((m) => m.id === methodId);
    if (!method) return;
    if (method.type === 'terminal') {
      setPanelReq({ key, agentId: f.agentId, method, cand: f.cand });
      return;
    }
    const ctrl = new AbortController();
    authCtrls.current[key] = ctrl;
    setFlow(key, { phase: 'signing', method, prompt: null, note: '' });
    const agentId = f.agentId;
    const cand = f.cand;
    const poll = setInterval(() => {
      api.agentStatus(agentId).then((st) => {
        if (!aliveRef.current || authCtrls.current[key] !== ctrl) return;
        const p = st?.signInPrompt || null;
        setFlows((x) => {
          const cur = x[key];
          if (!cur || cur.phase !== 'signing') return x;
          const same = (cur.prompt?.url || '') === (p?.url || '') && (cur.prompt?.message || '') === (p?.message || '');
          return same ? x : { ...x, [key]: { ...cur, prompt: p } };
        });
      }).catch(() => { /* a missed poll keeps the last prompt */ });
    }, 2000);
    api.authenticateAgent(agentId, methodId, { signal: ctrl.signal }).then(async () => {
      clearInterval(poll);
      if (!aliveRef.current || authCtrls.current[key] !== ctrl) return;
      await probeAfterSignIn(key, cand, agentId, SIGN_IN_STILL_OUT);
    }).catch(async (e) => {
      clearInterval(poll);
      if (!aliveRef.current || authCtrls.current[key] !== ctrl) return;
      if (ctrl.signal.aborted || e?.name === 'AbortError') {
        setFlow(key, { phase: 'auth', note: '' });
        return;
      }
      setFlow(key, { phase: 'auth', note: `${SIGN_IN_FAILED_NOTE} ${errorText(e)}`.trim() });
    }).finally(() => {
      clearInterval(poll);
      if (authCtrls.current[key] === ctrl) delete authCtrls.current[key];
    });
  }, []);

  // cancelSignIn aborts a signing flow's authenticate; the catch path
  // lands the flow back on its method offer without a note.
  const cancelSignIn = useCallback((key) => {
    authCtrls.current[key]?.abort();
  }, []);

  // afterSignIn runs when the terminal panel closes after its terminal
  // was opened: the stored agent is probed once more by id.
  const afterSignIn = (s) => { void probeAfterSignIn(s.key, s.cand, s.agentId, ''); };

  const panel = panelReq && html`<${SignInPanel} id=${panelReq.agentId} method=${panelReq.method}
    onClose=${() => setPanelReq(null)}
    onRefresh=${() => { const s = panelReq; afterSignIn(s); }} />`;

  // Leaving the surface aborts every sign-in in flight; the first-run
  // wizard's uses also delete each agent this hook created whose flow
  // never finished, then reload the agent list. Settings never deletes.
  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      for (const ctrl of Object.values(authCtrls.current)) ctrl.abort();
      authCtrls.current = {};
      if (!discardAbandoned) return;
      const ids = [...new Set(Object.values(flowsRef.current)
        .filter((f) => f.created && f.agentId && !connectedAgents.has(f.agentId))
        .map((f) => f.agentId))];
      if (!ids.length) return;
      void (async () => {
        for (const id of ids) {
          try { await api.deleteAgent(id); } catch { /* best effort — the record may already be gone */ }
        }
        await loadAgents().catch(() => {});
      })();
    };
  }, [discardAbandoned]);

  return {
    flows,
    probing: Object.values(flows).some((f) => f.phase === 'probing'),
    connect,
    checkAgain,
    signIn,
    signInStored,
    cancelSignIn,
    panel,
  };
}

// ProbeResult is the answer a connect attempt leaves under its trigger:
// the sign-in offer (one button per method the server listed — the first
// primary, a terminal one opening the review panel, the rest running
// authenticate), the sign-in wait, the login command, the failure — each
// announced and each with the way to try again.
export function ProbeResult({ flow, onCheck, onSignIn, onCancel }) {
  if (!flow) return null;
  const label = flow.cand?.name || '';
  if (flow.phase === 'probing') {
    return html`<p role="status" class="flex items-center gap-1.5 text-xs text-muted"><${Spinner} size=${12} /> Starting ${label}…</p>`;
  }
  if (flow.phase === 'auth') {
    const methods = flow.methods || [];
    const browser = methods.some((m) => m.localBrowser);
    return html`<div role="status" class="flex flex-col gap-2">
      <p class="text-sm">${agentSignInTitle(label)}</p>
      <div class="flex flex-wrap items-start gap-2">
        ${methods.map((m, i) => html`<div key=${m.id} class="flex flex-col items-start gap-1">
          <${Button} kind=${i === 0 ? 'primary' : 'default'} class="max-sm:h-10" onClick=${() => onSignIn(m.id)}>${methods.length === 1 ? SIGN_IN : (m.name || m.id)}</${Button}>
          ${m.localBrowser && html`<p class="text-xs text-faint">${LOCAL_BROWSER_HINT}</p>`}
        </div>`)}
      </div>
      ${browser && flow.cand?.login && html`<div class="flex flex-col gap-1.5">
        <p class="text-xs text-faint">${OR_TERMINAL_SIGN_IN}</p>
        <div class="flex items-center gap-2 flex-wrap">
          <code class="font-mono text-xs text-muted break-all min-w-0">${flow.cand.login}</code>
          <${CopyButton} text=${flow.cand.login} />
          <${Button} class="max-sm:h-10" onClick=${onCheck}>${CHECK_AGAIN}</${Button}>
        </div>
      </div>`}
      ${browser && !flow.cand?.login && html`<div class="flex flex-col gap-1.5">
        <p class="text-xs text-faint">${LOGIN_GENERIC}</p>
        <div class="flex items-center gap-2 flex-wrap">
          <${Button} class="max-sm:h-10" onClick=${onCheck}>${CHECK_AGAIN}</${Button}>
        </div>
      </div>`}
      ${flow.note && html`<p class="text-xs text-faint">${flow.note}</p>`}
    </div>`;
  }
  if (flow.phase === 'signing') {
    return html`<${SignInWaiting} method=${flow.method} prompt=${flow.prompt} onCancel=${onCancel} />`;
  }
  if (flow.phase === 'login') {
    return html`<div role="status" class="flex flex-col gap-2">
      <p class="text-xs text-muted">${flow.login ? LOGIN_HINT(flow.login) : LOGIN_GENERIC}</p>
      <div class="flex items-center gap-2 flex-wrap">
        ${flow.login && html`<code class="font-mono text-xs text-muted break-all min-w-0">${flow.login}</code>`}
        ${flow.login && html`<${CopyButton} text=${flow.login} />`}
        <${Button} class="max-sm:h-10" onClick=${onCheck}>${CHECK_AGAIN}</${Button}>
      </div>
    </div>`;
  }
  return html`<div role="alert" class="flex flex-col gap-2 text-xs">
    <p class="text-bad">${flow.timedOut ? PROBE_TIMEOUT : PROBE_FAILED}</p>
    ${flow.text && html`<p class="font-mono text-faint break-all">${flow.text}</p>`}
    <div><${Button} class="max-sm:h-10" onClick=${onCheck}>${CHECK_AGAIN}</${Button}></div>
  </div>`;
}

// SignInWaiting is the block a non-terminal sign-in shows while the
// authenticate call runs: the spinner line, the URL prompt the agent
// parked (its message, an open link, a copy of the URL), the
// local-browser hint while no prompt has arrived, and Cancel. Settings
// reuses it for the same wait.
export function SignInWaiting({ method, prompt, onCancel }) {
  return html`<div role="status" class="flex flex-col gap-2">
    <p class="flex items-center gap-1.5 text-sm text-muted"><${Spinner} size=${12} /> ${SIGN_IN_WAITING}</p>
    ${prompt?.url && html`<div class="flex flex-col gap-1.5">
      ${prompt.message && html`<p class="text-sm break-words">${prompt.message}</p>`}
      <div class="flex items-center gap-2 flex-wrap">
        <${ExternalLink} href=${prompt.url} class="text-sm text-accent hover:underline">${SIGN_IN_OPEN_PAGE}</${ExternalLink}>
        <${CopyButton} text=${prompt.url} />
      </div>
    </div>`}
    ${!prompt && method?.localBrowser && html`<p class="text-xs text-faint">${LOCAL_BROWSER_WAITING}</p>`}
    <div><${Button} class="max-sm:h-10" onClick=${onCancel}>${CANCEL}</${Button}></div>
  </div>`;
}

const INSTALL_POLL_MS = 2000;
const elapsedText = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;
const candOf = (e) => ({ id: e.id, name: e.label, command: e.command, args: e.acpArgs || [], login: e.login || '' });

// AgentInstallList renders the catalog cards and owns their freshness: a
// first read shows skeletons, a failed first read an ErrorBlock, and a
// failed re-read keeps the last good cards. It re-reads on window focus
// and when the page becomes visible, and polls every 2 s only while some
// entry is installing and the page is visible — no timer otherwise, none
// after unmount. `only` filters entries before they render — it gets the
// entry and {configured, flow}. `section` wraps the cards in a titled
// Section for Settings and hides the whole thing when a ready read has
// nothing to list; without it the list renders bare, as the wizard does.
export function AgentInstallList({ onSaved, only, section, discardAbandoned }) {
  const s = useStore();
  const ac = useAgentConnect({ onSaved, discardAbandoned });
  const [cat, setCat] = useState({ status: 'loading', list: [], host: '', error: '' });
  const [visible, setVisible] = useState(() => !document.hidden);
  const [posting, setPosting] = useState({});
  const [postErr, setPostErr] = useState({});
  // seenInstalling marks an entry any catalog read or install answer saw
  // mid-install — not only one this list posted — so a reload or a second
  // tab still auto-connects what finishes. autoTriedRef spends the one
  // automatic connect each entry gets.
  const seenRef = useRef(new Set());
  const autoTriedRef = useRef(new Set());
  const seqRef = useRef(0);

  const markInstalling = (list) => {
    for (const e of list || []) if (e?.install?.state === 'installing') seenRef.current.add(e.id);
  };
  const load = async () => {
    const mine = ++seqRef.current;
    try {
      const r = await api.agentCatalog();
      if (mine !== seqRef.current) return;
      markInstalling(r.data);
      setCat({ status: 'ready', list: r.data || [], host: r.hostPlatform || '', error: '' });
    } catch (e) {
      if (mine !== seqRef.current) return;
      setCat((x) => (x.status === 'ready' ? x : { status: 'error', list: [], host: '', error: errorText(e) }));
    }
  };
  useEffect(() => { void load(); }, []);

  // Focus and becoming visible earn a re-read; hiding stops the poll.
  useEffect(() => {
    const onVis = () => {
      const v = !document.hidden;
      setVisible(v);
      if (v) void load();
    };
    const onFocus = () => { if (!document.hidden) void load(); };
    document.addEventListener('visibilitychange', onVis);
    window.addEventListener('focus', onFocus);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      window.removeEventListener('focus', onFocus);
    };
  }, []);

  const installing = cat.list.some((e) => e.install?.state === 'installing');
  useEffect(() => {
    if (!installing || !visible) return;
    const t = setInterval(() => { if (!document.hidden) void load(); }, INSTALL_POLL_MS);
    return () => clearInterval(t);
  }, [installing, visible]);

  const patchInstall = (id, st) => setCat((x) => ({
    ...x, list: x.list.map((e) => (e.id === id ? { ...e, install: st } : e)),
  }));
  const install = async (e) => {
    setPosting((x) => ({ ...x, [e.id]: true }));
    setPostErr((x) => ({ ...x, [e.id]: '' }));
    try {
      const st = await api.installAgent(e.id);
      if (st?.state === 'installing') seenRef.current.add(e.id);
      patchInstall(e.id, st);
    } catch (err) {
      setPostErr((x) => ({ ...x, [e.id]: errorText(err) }));
    } finally {
      setPosting((x) => ({ ...x, [e.id]: false }));
    }
  };
  const cancel = async (e) => {
    try {
      const st = await api.cancelAgentInstall(e.id);
      patchInstall(e.id, st);
    } catch (err) {
      setPostErr((x) => ({ ...x, [e.id]: errorText(err) }));
    }
  };

  // An entry this list saw installing that now answers a command connects
  // once, without a second click. An entry that already had its command on
  // the first read was never seen installing, so it never auto-connects.
  useEffect(() => {
    for (const e of cat.list) {
      if (!e.command || e.install?.state !== 'idle') continue;
      if (!seenRef.current.has(e.id) || autoTriedRef.current.has(e.id)) continue;
      if (ac.flows[e.id]) continue;
      autoTriedRef.current.add(e.id);
      ac.connect(e.id, candOf(e));
    }
  }, [cat.list, ac.flows, ac.connect]);

  const configured = new Set((s.agents?.items || []).map((a) => a.id));
  const entries = cat.list.filter((e) => {
    const flow = ac.flows[e.id] || null;
    return only ? only(e, { configured: configured.has(e.id), flow }) : true;
  });
  const wrap = (inner) => (section
    ? html`<${Section} title=${section.title} desc=${section.desc} class=${section.class || ''}>${inner}</${Section}>`
    : inner);

  const card = (e) => {
    const inst = e.install || {};
    const ist = inst.state || 'idle';
    const flow = ac.flows[e.id] || null;
    let stateBlock = null;
    let actions = null;
    if (ist === 'installing') {
      stateBlock = html`<div role="status" class="flex items-center gap-2 text-sm">
        <${Spinner} size=${14} />
        <span class="tabular-nums">Installing…${typeof inst.progress === 'number' ? ` ${inst.progress}%` : ''}</span>
        ${typeof inst.elapsedSeconds === 'number' && inst.elapsedSeconds > 0 && html`<span class="text-faint tabular-nums">${elapsedText(inst.elapsedSeconds)}</span>`}
      </div>
      <p class="text-xs text-faint">You can leave this page. It keeps going.</p>`;
      actions = html`<${Button} class="max-sm:h-10" onClick=${() => cancel(e)}>Cancel</${Button}>`;
    } else if (ist === 'failed') {
      stateBlock = html`<div role="alert" class="flex flex-col gap-2">
        <p class="text-sm">Could not install ${e.label}.</p>
        ${inst.message && html`<p class="text-sm text-muted break-words">${inst.message}</p>`}
        ${inst.output && html`<${Disclosure} label="What the installer said" class="text-xs">
          <pre class="mt-2 max-h-48 overflow-auto rounded-lg bg-raised border border-line px-2.5 py-2 font-mono text-xs whitespace-pre-wrap break-all">${inst.output}</pre>
        </${Disclosure}>`}
      </div>`;
      actions = html`<${Button} kind="primary" class="max-sm:h-10" onClick=${() => install(e)}>Try again</${Button}>`;
    } else if (flow) {
      stateBlock = html`<${ProbeResult} flow=${flow}
        onCheck=${() => ac.checkAgain(e.id)} onSignIn=${(mid) => ac.signIn(e.id, mid)} onCancel=${() => ac.cancelSignIn(e.id)} />`;
    } else if (!e.command) {
      actions = e.installCommand
        ? html`<${Button} kind="primary" class="max-sm:h-10" busy=${!!posting[e.id]} onClick=${() => install(e)}>Install</${Button}>`
        : html`<${ExternalLink} href=${e.docsUrl} class="text-sm text-accent hover:underline">See how to install it</${ExternalLink}>`;
    } else {
      actions = html`<${Button} kind="primary" class="max-sm:h-10" disabled=${ac.probing} onClick=${() => ac.connect(e.id, candOf(e))}>Use</${Button}>`;
    }
    const perr = postErr[e.id];
    return html`<div key=${e.id} class="rounded-xl border border-line bg-panel p-4 flex flex-col gap-2.5">
      <div class="flex items-center gap-2 flex-wrap">
        <span class="size-8 shrink-0 rounded-lg bg-raised border border-line grid place-items-center text-muted"><${Icon} name=${slotIcon(e.id) || 'bot'} size=${16} /></span>
        <span class="font-medium text-sm">${e.label}</span>
        ${e.freeLabel && html`<span class="rounded px-1 border border-line text-2xs leading-4 text-faint">${e.freeLabel}</span>`}
        ${actions && html`<span class="flex items-center gap-2 flex-wrap ml-auto">${actions}</span>`}
      </div>
      ${e.quotaNote && html`<p class="text-xs text-faint">${e.quotaNote}</p>`}
      ${stateBlock}
      ${perr && html`<p role="alert" class="text-sm text-bad break-words">${perr}</p>`}
      <div class="flex flex-wrap items-start gap-x-4 gap-y-1">
        ${!e.command && e.installCommand && html`<${Disclosure} label="Or run it yourself" class="text-xs">
          <div class="mt-2 flex flex-col gap-2">
            <code class="font-mono text-xs text-muted break-all">${e.installCommand}</code>
            <div class="flex items-center gap-2 flex-wrap">
              <${CopyButton} text=${e.installCommand} />
              <span class="text-xs text-faint">${cat.host === 'windows' ? 'Run this in PowerShell.' : 'Run this in a terminal.'}</span>
              <${Button} kind="ghost" onClick=${() => void load()}>${CHECK_AGAIN}</${Button}>
            </div>
          </div>
        </${Disclosure}>`}
        <${Disclosure} label="Details" class="text-xs">
          <div class="mt-1 flex flex-col gap-1.5">
            <p class="text-xs text-faint">${e.termsNote}</p>
            <${ExternalLink} href=${e.docsUrl} class="text-xs text-muted hover:text-fg underline">Documentation</${ExternalLink}>
          </div>
        </${Disclosure}>
      </div>
    </div>`;
  };

  if (cat.status === 'loading') {
    const skeleton = html`<div class="flex flex-col gap-3" aria-busy="true">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[132px] rounded-xl"></div>`)}</div>`;
    return wrap(skeleton);
  }
  if (cat.status === 'error') {
    return wrap(html`<${ErrorBlock} title="Could not load the agent catalog" message=${cat.error} onRetry=${load} />`);
  }
  if (section && entries.length === 0) return null;
  return wrap(html`<div class="flex flex-col gap-3">
    ${entries.map(card)}
    ${ac.panel}
  </div>`);
}
