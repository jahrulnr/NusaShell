// First-run setup: with no provider and no agent there is nothing to talk
// to, so the home view walks through connecting one — a model over an API
// or an agent CLI over ACP — in place, without a trip to Settings.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, setPref, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadProviders, loadAgents, loadAgentModels, loadUsage, navigate } from '../lib/chat.js';
import { Icon, Logo } from './icons.js';
import { cx, Button, ErrorBlock, Select, Spinner } from './ui.js';
import { API_STYLES } from '../lib/providers.js';
import {
  KEY_SIGN_IN_HINT, SETUP_SIGN_IN_KEY, keySignInNoticeFor,
  markSetupSignIn,
} from '../lib/keysignin.js';
import {
  CATALOG_HEADING, CATALOG_SUB, SEE_ALL, HIDE_ALL, COPY, COPIED,
  PROBE_FAILED, PROBE_TIMEOUT, LOGIN_HINT, LOGIN_GENERIC, CHECK_AGAIN, STILL_LOOKING, POLL_DONE,
  PROBE_BUSY, NOT_FOUND, INSTALL_MISSING, POLL,
  installFor, detectedFor,
} from '../lib/setup.js';

const inputCls = 'h-9 rounded-lg bg-raised border border-line px-3 text-[13px] outline-none focus:border-accent w-full';

// Presets fill what is the same for everyone on a host; the key is the
// owner's. Ollama runs locally and asks for none.
const PRESETS = [
  { id: 'openrouter', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1', note: 'Hundreds of models behind one key.' },
  { id: 'openai', name: 'OpenAI', style: 'responses', endpoint: 'https://api.openai.com/v1', note: 'GPT models on the Responses API.' },
  { id: 'anthropic', name: 'Anthropic', style: 'messages', endpoint: 'https://api.anthropic.com/v1', note: 'Claude models on the Messages API.' },
  { id: 'gemini', name: 'Gemini', style: 'generatecontent', endpoint: 'https://generativelanguage.googleapis.com/v1beta', note: 'Google Gemini models.' },
  { id: 'ollama', name: 'Ollama', style: 'completion', endpoint: 'http://127.0.0.1:11434/v1', note: 'Models running on this machine.', keyless: true },
  { id: 'custom', name: 'Other', style: 'completion', endpoint: '', note: 'Any OpenAI-compatible, Responses, Messages, or Gemini endpoint.', custom: true },
];

const slug = (s) => s.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[^a-z0-9]+|-+$/g, '');

// needsSetup is true once both lists have loaded empty.
export const needsSetup = (s) => s.providers.status === 'ready' && !s.providers.items.length
  && s.agents.status === 'ready' && !s.agents.items.length;

// SetupWizard runs the steps; onHold keeps it on screen once a step starts
// (saving the first provider would otherwise swap it for the composer
// before the owner picks a model), and onDone releases it.
export function SetupWizard({ onHold, onDone, resume = null }) {
  const s = useStore();
  // resume is the parked key sign-in result the caller already took from
  // storage; the wizard never reads it itself, so a providers reload
  // cannot consume it twice or drop the step it resumes at.
  const [step, setStep] = useState(() => {
    if (!resume) return { id: 'choose' };
    if (resume.result === 'signed_in') return { id: 'done-resume', providerId: resume.providerId };
    return { id: 'api-resume', providerId: resume.providerId, notice: keySignInNoticeFor(resume.result) };
  });
  const go = (next) => { onHold(); setStep(next); };
  const resumeProvider = step.providerId ? (s.providers.items || []).find((p) => p.id === step.providerId) || null : null;
  return html`<div class="w-full flex flex-col gap-6">
    <div class="flex items-center gap-2.5 px-1">
      <${Logo} size=${28} />
      <div>
        <h1 class="text-xl font-semibold tracking-tight">${step.id === 'done' || step.id === 'done-resume' ? 'Ready to go' : 'Connect something to talk to'}</h1>
        <p class="text-muted text-[13px] mt-0.5">${step.id === 'done' || step.id === 'done-resume' ? 'Add more any time in Settings.' : 'Set up one now. Providers and agents sit side by side in the model picker.'}</p>
      </div>
    </div>
    ${step.id === 'choose' && html`<${Choose} onPick=${(id) => id === 'oauth' ? navigate('#/settings/oauth') : go({ id })} />`}
    ${step.id === 'api' && html`<${ApiStep} onBack=${() => setStep({ id: 'choose' })} onSaved=${(p) => setStep({ id: 'done', provider: p })} />`}
    ${step.id === 'acp' && html`<${AcpStep} onBack=${() => setStep({ id: 'choose' })} onSaved=${(a) => setStep({ id: 'done', agent: a })} />`}
    ${step.id === 'done' && html`<${Done} provider=${step.provider} agent=${step.agent} onDone=${onDone} />`}
    ${step.id === 'done-resume' && (resumeProvider
      ? html`<${Done} provider=${resumeProvider} onDone=${onDone} />`
      : html`<div class="flex items-center gap-2 text-muted text-[13px]"><${Spinner} size=${14} /> Loading…</div>`)}
    ${step.id === 'api-resume' && html`<${ApiStep} notice=${step.notice} provider=${resumeProvider} onBack=${() => setStep({ id: 'choose' })} onSaved=${(p) => setStep({ id: 'done', provider: p })} onNotNow=${onDone} />`}
  </div>`;
}

function Choose({ onPick }) {
  const [found, setFound] = useState(null);
  useEffect(() => {
    api.detectAgents().then((r) => setFound((r.data || []).length), () => setFound(-1));
  }, []);
  const card = (id, icon, title, tag, desc, extra) => html`<button type="button" onClick=${() => onPick(id)}
    class="group flex flex-col gap-3 rounded-xl border border-line bg-panel p-4 text-left transition-colors hover:border-accent/60 hover:bg-hover">
    <span class="flex items-center gap-2.5">
      <span class="size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted group-hover:text-fg"><${Icon} name=${icon} size=${16} /></span>
      <span class="font-medium">${title}</span>
      <span class="rounded px-1 border border-line text-[10px] leading-4 text-faint">${tag}</span>
      <${Icon} name="chevronRight" size=${15} class="ml-auto text-faint group-hover:text-fg" />
    </span>
    <span class="text-muted text-[13px]">${desc}</span>
    ${extra}
  </button>`;
  return html`<div class="grid sm:grid-cols-2 gap-3">
    ${card('api', 'server', 'A model', 'API', 'OpenAI, Anthropic, Gemini, a local Ollama, or any compatible endpoint. Needs an API key.',
      html`<span class="text-xs text-faint mt-auto">Tools run inside NusaShell.</span>`)}
    ${card('oauth', 'key', 'An account', 'OAuth', 'ChatGPT plan and OpenRouter. Sign in with your account; no key to copy.',
      html`<span class="text-xs text-faint mt-auto">Signed in by NusaShell, not by hand.</span>`)}
    ${card('acp', 'bot', 'An agent CLI', 'ACP', 'Claude Agent, Codex, Gemini CLI and others installed here. They use their own login.',
      html`<span class=${cx('text-xs mt-auto', found > 0 ? 'text-ok' : 'text-faint')}>
        ${found === null ? html`<span class="inline-flex items-center gap-1.5"><${Spinner} size=${11} /> Looking on this machine…</span>`
          : found > 0 ? `${found} found on this machine` : found === 0 ? 'None found on this machine yet' : 'Could not look on this machine'}
      </span>`)}
  </div>`;
}

function Back({ onBack, disabled }) {
  return html`<button type="button" onClick=${onBack} disabled=${disabled}
    class="self-start -ml-1 flex items-center gap-1 px-1 text-[13px] text-muted hover:text-fg disabled:opacity-50">
    <${Icon} name="chevronLeft" size=${14} /> Back
  </button>`;
}

function ApiStep({ onBack, onSaved, notice = '', provider = null, onNotNow = null }) {
  const [preset, setPreset] = useState(PRESETS[0]);
  const [f, setF] = useState({ id: '', endpoint: provider?.endpoint || PRESETS[0].endpoint, style: PRESETS[0].style, key: '' });
  const [busy, setBusy] = useState(false);
  const [opening, setOpening] = useState(false);
  const [err, setErr] = useState('');
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const pick = (p) => { setPreset(p); setErr(''); setF((x) => ({ ...x, endpoint: p.endpoint, style: p.style })); };

  const id = preset.custom ? slug(f.id) : preset.id;
  const valid = !!id && /^https?:\/\/\S+$/.test(f.endpoint.trim()) && (preset.keyless || preset.custom || f.key.trim() !== '');
  // The consent flow needs the id and endpoint only — the vendor collects
  // the key, so the paste field's requirement does not apply to it.
  const signInValid = !!id && /^https?:\/\/\S+$/.test(f.endpoint.trim());

  const startSignIn = async () => {
    setOpening(true); setErr('');
    const doc = { name: preset.name, style: f.style, endpoint: f.endpoint.trim(), stream: true, models: [] };
    try {
      await api.saveProvider(id, doc);
      await loadProviders();
    } catch (e) { setErr(errorText(e)); setOpening(false); return; }
    markSetupSignIn(globalThis.sessionStorage, id);
    try {
      const res = await api.startKeySignIn(id);
      window.location.assign(res.authorizeUrl);
    } catch (e) {
      // The provider stays saved; only the marker and the offer reset.
      globalThis.sessionStorage.removeItem(SETUP_SIGN_IN_KEY);
      setErr(errorText(e));
      setOpening(false);
    }
  };

  const save = async () => {
    setBusy(true); setErr('');
    const doc = { name: preset.custom ? f.id.trim() : preset.name, style: f.style, endpoint: f.endpoint.trim(), stream: true, models: [] };
    if (f.key.trim()) doc.apiKey = f.key.trim();
    try {
      const res = await api.saveProvider(id, doc);
      await loadProviders();
      await loadUsage();
      const models = (res.models || []).filter((m) => m.listed !== false);
      if (!models.length) {
        // Saved, but nothing to pick: almost always a wrong key or endpoint.
        setErr(res.catalogError ? `Saved, but its model list could not be fetched: ${res.catalogError}` : 'Saved, but it lists no models.');
        setBusy(false);
        return;
      }
      onSaved({ id: res.id, name: res.name || res.id, models });
    } catch (e) { setErr(errorText(e)); setBusy(false); }
  };

  return html`<form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); if (valid && !busy) save(); }}>
    <${Back} onBack=${onBack} disabled=${busy} />
    ${notice && html`<p class="text-[13px] text-muted -mt-2">${notice}</p>`}
    <div class="grid grid-cols-2 sm:grid-cols-3 gap-2" role="radiogroup" aria-label="Provider">
      ${PRESETS.map((p) => html`<button key=${p.id} type="button" role="radio" aria-checked=${p === preset} onClick=${() => pick(p)} disabled=${busy}
        class=${cx('rounded-xl border px-3 py-2.5 text-left transition-colors', p === preset ? 'border-accent bg-hover' : 'border-line bg-panel hover:bg-hover')}>
        <span class="block font-medium text-[13px]">${p.name}</span>
        <span class="block text-xs text-muted mt-0.5 line-clamp-2">${p.note}</span>
      </button>`)}
    </div>
    <div class="flex flex-col gap-3 rounded-xl border border-line bg-panel p-4">
      ${preset.custom && html`<div class="grid sm:grid-cols-2 gap-3">
        <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Name</span>
          <input class=${inputCls} value=${f.id} onInput=${(e) => set('id')(e.target.value)} placeholder="My server" />
        </label>
        <div class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">API style</span>
          <${Select} label="API style" value=${f.style} options=${API_STYLES} onChange=${set('style')} />
        </div>
      </div>`}
      <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Endpoint</span>
        <input class=${inputCls + ' font-mono'} value=${f.endpoint} onInput=${(e) => set('endpoint')(e.target.value)} placeholder="https://api.example.com/v1" inputmode="url" />
      </label>
      <label class="flex flex-col gap-1.5 text-[13px]">
        <span class="text-muted">API key ${preset.keyless || preset.custom ? html`<span class="text-faint">· optional</span>` : ''}</span>
        <input class=${inputCls} type="password" autocomplete="off" value=${f.key} onInput=${(e) => set('key')(e.target.value)}
          placeholder="Paste a key, or env:VAR_NAME" autofocus=${!preset.custom} />
        <span class="text-xs text-faint">Stored encrypted on the server; it never comes back to the browser.</span>
      </label>
      ${preset.id === 'openrouter' && html`<div class="flex flex-col gap-1.5">
        <${Button} onClick=${startSignIn} busy=${opening} disabled=${opening || !signInValid}>${opening ? 'Opening openrouter.ai…' : 'Sign in with OpenRouter'}</${Button}>
        <span class="text-xs text-faint">${KEY_SIGN_IN_HINT}</span>
      </div>`}
    </div>
    ${err && html`<${ErrorBlock} title="Could not connect" message=${err} />`}
    <div class="flex items-center justify-end gap-3">
      ${busy && html`<span class="text-xs text-muted">Fetching the model list…</span>`}
      <${Button} type="submit" kind="primary" busy=${busy} disabled=${!valid || busy}>Connect ${preset.custom ? '' : preset.name}</${Button}>
    </div>
    ${onNotNow && html`<div class="flex justify-end"><${Button} onClick=${onNotNow}>Not now</${Button}></div>`}
  </form>`;
}

export function AcpStep({ onBack, onSaved }) {
  const [st, setSt] = useState({ status: 'loading', list: [], error: '' });
  // The catalog's host is the machine running the server — the install
  // target — so its platform, not the browser's, picks each card's step.
  const [cat, setCat] = useState({ status: 'loading', list: [], host: '', error: '' });
  const [seeAll, setSeeAll] = useState(false);
  const [poll, setPoll] = useState({ active: false, done: false });
  const [pv, setPv] = useState({});
  const [copied, setCopied] = useState('');
  const [err, setErr] = useState('');
  const [manual, setManual] = useState(false);
  const [m, setM] = useState({ name: '', command: '', args: '' });
  const probing = Object.values(pv).some((p) => p.busy);

  const load = async () => {
    setSt((x) => ({ ...x, status: 'loading' }));
    try { const r = await api.detectAgents(); setSt({ status: 'ready', list: r.data || [], error: '' }); }
    catch (e) { setSt({ status: 'error', list: [], error: errorText(e) }); }
  };
  useEffect(() => {
    load();
    api.agentCatalog()
      .then((r) => setCat({ status: 'ready', list: r.data || [], host: r.hostPlatform || '', error: '' }))
      .catch((e) => setCat({ status: 'error', list: [], host: '', error: errorText(e) }));
  }, []);

  // The bounded look-again: while nothing was detected and the catalog
  // cards are the offer, re-ask detect every POLL.everyMs up to POLL.max
  // times — one timer at a time, and finding anything hands off to load().
  const pollWanted = cat.status === 'ready' && st.status === 'ready' && !st.list.length;
  useEffect(() => {
    if (!pollWanted) return;
    let dead = false, count = 0, timer = null;
    setPoll({ active: true, done: false });
    const tick = async () => {
      if (dead) return;
      count += 1;
      try {
        const r = await api.detectAgents();
        if (dead) return;
        if ((r.data || []).length) {
          dead = true;
          setPoll({ active: false, done: false });
          await load();
          return;
        }
      } catch { /* a missed look is not the end of the window */ }
      if (dead) return;
      if (count >= POLL.max) { setPoll({ active: false, done: true }); return; }
      timer = setTimeout(tick, POLL.everyMs);
    };
    timer = setTimeout(tick, POLL.everyMs);
    return () => { dead = true; clearTimeout(timer); };
  }, [pollWanted]);

  // verifyAndSave is the one gate every ACP save passes — catalog card,
  // detected row, or the manual form: probe the candidate first, save only
  // a clean answer, and leave the sign-in command or the failure on screen.
  // loginCmd is the vendor-documented sign-in line when the surface knows
  // one; otherwise the probe's own terminal method answers, and failing
  // that the generic hint shows. A failed probe never saves.
  const verifyAndSave = async (key, id, doc, loginCmd) => {
    if (!doc?.command) return;
    setPv((x) => ({ ...x, [key]: { busy: true } }));
    let r;
    try { r = await api.probeAgent({ command: doc.command, args: doc.args }); }
    catch (e2) { setPv((x) => ({ ...x, [key]: { failed: true, text: errorText(e2) } })); return; }
    if (r.ok) {
      try {
        const saved = await api.saveAgent(id, { env: {}, policy: 'ask', ...doc });
        await loadAgents();
        await loadUsage();
        onSaved({ id: saved.id, name: saved.name || saved.id });
      } catch (e2) {
        setPv((x) => ({ ...x, [key]: {} }));
        setErr(errorText(e2));
      }
      return;
    }
    if (r.authNeeded) {
      const term = (r.authMethods || []).find((m) => m.type === 'terminal' && m.command);
      const cmd = term ? (Array.isArray(term.command) ? term.command.join(' ') : term.command) : '';
      setPv((x) => ({ ...x, [key]: { auth: true, login: loginCmd || cmd } }));
      return;
    }
    setPv((x) => ({ ...x, [key]: { failed: true, timedOut: !!r.timedOut, text: r.error || '' } }));
  };

  const copy = (k, text) => {
    try {
      const p = globalThis.navigator?.clipboard?.writeText?.(text);
      p?.then?.(() => { setCopied(k); setTimeout(() => setCopied(''), 2000); }, () => {});
    } catch { /* no clipboard — the text stays selectable */ }
  };

  // loginBits and failBits are the answer a probe leaves under a detected
  // row or the manual form: the terminal command when the agent advertised
  // one, the generic hint otherwise, and Check again to probe once more.
  const loginBits = (p, onCheck, ck) => html`<div class="flex flex-col gap-2">
    <p class="text-xs text-muted">${p.login ? LOGIN_HINT(p.login) : LOGIN_GENERIC}</p>
    <div class="flex items-center gap-2">
      ${p.login && html`<code class="font-mono text-xs text-muted break-all min-w-0">${p.login}</code>`}
      ${p.login && html`<${Button} onClick=${() => copy(ck, p.login)}>${copied === ck ? COPIED : COPY}</${Button}>`}
      <${Button} onClick=${onCheck}>${CHECK_AGAIN}</${Button}>
    </div>
  </div>`;
  const failBits = (p) => html`<div class="text-xs">
    <p class="text-bad">${p.timedOut ? PROBE_TIMEOUT : PROBE_FAILED}</p>
    ${p.text && html`<p class="font-mono text-faint mt-0.5 break-all">${p.text}</p>`}
  </div>`;

  const card = (e) => {
    const cand = detectedFor(e, st.list);
    const p = pv[e.id] || {};
    const inst = installFor(e, cat.host);
    const key = (k) => `${e.id}:${k}`;
    const doc = { name: e.label, command: cand?.command || '', args: e.acpArgs };
    const use = () => verifyAndSave(e.id, e.id, doc, e.login);
    const login = p.login || e.login;
    return html`<div key=${e.id} class="rounded-xl border border-line bg-panel p-4 flex flex-col gap-2.5">
      <div class="flex items-center gap-2 flex-wrap">
        <span class="font-medium text-[13px]">${e.label}</span>
        <span class="rounded px-1 border border-line text-[10px] leading-4 text-faint">${e.freeLabel}</span>
      </div>
      <p class="text-xs text-faint">${e.quotaNote}</p>
      <p class="text-xs text-faint">${e.termsNote}</p>
      ${inst.text
        ? inst.kind === 'download'
          ? html`<a href=${inst.text} target="_blank" rel="noopener noreferrer" class="font-mono text-xs text-accent hover:underline break-all block">${inst.text}</a>`
          : html`<div class="flex items-center gap-2">
              <code class="font-mono text-xs text-muted flex-1 min-w-0 break-all">${inst.text}</code>
              <${Button} disabled=${!!p.busy} onClick=${() => copy(key('install'), inst.text)}>${copied === key('install') ? COPIED : COPY}</${Button}>
            </div>`
        : html`<p class="text-xs text-faint">${INSTALL_MISSING}</p>`}
      <div class="flex items-center gap-3">
        <a href=${e.docsUrl} target="_blank" rel="noopener noreferrer" class="text-xs text-muted hover:text-fg underline">Documentation</a>
        <span class="flex-1"></span>
        ${p.auth || p.timedOut
          ? html`<${Button} onClick=${use}>${CHECK_AGAIN}</${Button}>`
          : html`<${Button} kind="primary" busy=${!!p.busy} disabled=${!cand || probing} onClick=${use}>${p.busy ? PROBE_BUSY : 'Use'}</${Button}>`}
      </div>
      ${!cand && html`<p class="text-xs text-faint">${NOT_FOUND}</p>`}
      ${p.auth && html`<div class="flex flex-col gap-2">
        <p class="text-xs text-muted">${LOGIN_HINT(login)}</p>
        <div class="flex items-center gap-2">
          <code class="font-mono text-xs text-muted break-all min-w-0">${login}</code>
          <${Button} onClick=${() => copy(key('login'), login)}>${copied === key('login') ? COPIED : COPY}</${Button}>
        </div>
      </div>`}
      ${p.failed && failBits(p)}
    </div>`;
  };

  const manualId = slug(m.name || m.command.split('/').pop() || '');
  const manualOk = !!manualId && m.command.trim() !== '';
  const manualDoc = { name: m.name.trim(), command: m.command.trim(), args: m.args.split(/\s+/).filter(Boolean) };
  const pm = pv.manual || {};
  const useManual = () => verifyAndSave('manual', manualId, manualDoc, '');
  const cardsShown = st.status === 'ready' && (st.list.length === 0 || seeAll);

  return html`<div class="flex flex-col gap-4">
    <${Back} onBack=${onBack} disabled=${probing} />
    ${st.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[60px] rounded-xl"></div>`)}</div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title="Could not look for agent CLIs" message=${st.error} onRetry=${load} />`}
    ${st.status === 'ready' && st.list.length > 0 && html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${st.list.map((c) => {
        const p = pv[c.id] || {};
        const doc = { name: c.name, command: c.command, args: c.args };
        const use = () => verifyAndSave(c.id, c.id, doc, '');
        return html`<div key=${c.id}>
          <div class="flex items-center gap-3 px-4 py-3">
            <span class="size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name="bot" size=${16} /></span>
            <div class="flex-1 min-w-0">
              <div class="font-medium text-[13px]">${c.name}</div>
              <div class="text-xs text-faint font-mono break-all">${[c.command, ...c.args].join(' ')}</div>
            </div>
            <${Button} busy=${!!p.busy} disabled=${probing} onClick=${use}>${p.busy ? PROBE_BUSY : 'Use'}</${Button}>
          </div>
          ${(p.auth || p.failed) && html`<div class="px-4 pb-3 flex flex-col gap-2">
            ${p.auth && loginBits(p, use, `${c.id}:login`)}
            ${p.failed && failBits(p)}
          </div>`}
        </div>`;
      })}
    </div>`}
    ${st.status === 'ready' && !st.list.length && html`<div class="rounded-xl border border-dashed border-line p-5 text-center">
      <p class="font-medium">No agent CLI found on this machine</p>
      <p class="text-muted text-[13px] mt-1">Install one that speaks ACP (Claude Agent, Codex, Gemini CLI, …) and log in with it, then look again — or enter its command below.</p>
      <${Button} class="mt-3" onClick=${load}><${Icon} name="refresh" size=${14} /> Look again</${Button}>
    </div>`}
    ${st.status === 'ready' && st.list.length > 0 && cat.status === 'ready' && html`<button type="button" onClick=${() => setSeeAll(!seeAll)}
      class="self-start text-[13px] text-muted hover:text-fg underline">${seeAll ? HIDE_ALL : SEE_ALL}</button>`}
    ${cardsShown && cat.status !== 'loading' && html`<div class="flex flex-col gap-3">
      <div>
        <div class="font-medium text-[13px]">${CATALOG_HEADING}</div>
        <p class="text-xs text-muted mt-0.5">${CATALOG_SUB}</p>
      </div>
      ${cat.status === 'error'
        ? html`<p class="text-xs text-bad">The catalog could not be loaded: ${cat.error}</p>`
        : html`<div class="flex flex-col gap-3">${cat.list.map(card)}</div>`}
      ${poll.active && !st.list.length && html`<p class="text-xs text-faint">${STILL_LOOKING}</p>`}
      ${poll.done && !st.list.length && html`<p class="text-xs text-faint">${POLL_DONE}</p>`}
    </div>`}
    ${st.status === 'ready' && (manual
      ? html`<form noValidate class="flex flex-col gap-3 rounded-xl border border-line bg-panel p-4" onSubmit=${(e) => { e.preventDefault(); if (manualOk && !probing) useManual(); }}>
          <div class="grid sm:grid-cols-2 gap-3">
            <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Command</span>
              <input class=${inputCls + ' font-mono'} value=${m.command} onInput=${(e) => setM({ ...m, command: e.target.value })} placeholder="claude-agent-acp" />
            </label>
            <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Arguments <span class="text-faint">· optional</span></span>
              <input class=${inputCls + ' font-mono'} value=${m.args} onInput=${(e) => setM({ ...m, args: e.target.value })} placeholder="--acp" />
            </label>
          </div>
          <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Name <span class="text-faint">· optional</span></span>
            <input class=${inputCls} value=${m.name} onInput=${(e) => setM({ ...m, name: e.target.value })} placeholder="My agent" />
          </label>
          ${pm.auth && loginBits(pm, useManual, 'manual:login')}
          ${pm.failed && failBits(pm)}
          <div class="flex justify-end gap-2">${pm.timedOut && html`<${Button} onClick=${(e) => { e.preventDefault(); if (manualOk && !probing) useManual(); }}>${CHECK_AGAIN}</${Button}>`}<${Button} type="submit" kind="primary" busy=${!!pm.busy} disabled=${!manualOk || probing}
            onClick=${(e) => { e.preventDefault(); if (manualOk && !probing) useManual(); }}>${pm.busy ? PROBE_BUSY : 'Add agent'}</${Button}></div>
        </form>`
      : html`<button type="button" onClick=${() => setManual(true)} class="self-start text-[13px] text-muted hover:text-fg underline">Enter a command by hand</button>`)}
    ${err && html`<${ErrorBlock} title="Could not add the agent" message=${err} />`}
    <p class="text-xs text-faint">Agents run their own tools and ask before acting; you answer in the thread.</p>
  </div>`;
}

// Done confirms what was connected and seeds the composer's choice: a
// provider's model picked here, or the agent (which may take a moment to
// start and list its models).
function Done({ provider, agent, onDone }) {
  const s = useStore();
  const [model, setModel] = useState(provider?.models[0]?.id || '');
  useEffect(() => { if (agent) loadAgentModels(agent.id, true); }, []);
  const am = agent && s.agentModels[agent.id];
  const start = () => {
    setPref('lastModel', provider ? { providerId: provider.id, modelId: model } : { agentId: agent.id });
    toast(`Connected ${(provider || agent).name}.`);
    onDone();
  };
  return html`<div class="flex flex-col gap-4">
    <div class="rounded-xl border border-line bg-panel p-4 flex flex-col gap-3">
      <div class="flex items-center gap-2.5">
        <span class="size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-ok"><${Icon} name="check" size=${16} /></span>
        <div class="min-w-0">
          <div class="font-medium">${(provider || agent).name} is connected</div>
          <div class="text-xs text-muted">
            ${provider ? `${provider.models.length} model${provider.models.length === 1 ? '' : 's'} available`
              : !am || am.status === 'loading' ? html`<span class="inline-flex items-center gap-1.5"><${Spinner} size=${11} /> Starting the agent…</span>`
              : am.status === 'error' ? html`<span class="text-bad">It did not start: ${am.error}</span>`
              : `${am.list.length || 'Its default'} model${am.list.length === 1 ? '' : 's'} ready`}
          </div>
        </div>
      </div>
      ${provider && provider.models.length > 1 && html`<div class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Start with</span>
        <${Select} label="Model" search value=${model} options=${provider.models.map((x) => ({ value: x.id, text: x.name || x.id, search: x.id }))} onChange=${setModel} />
      </div>`}
      ${am?.status === 'error' && html`<p class="text-xs text-muted">Log in with the agent's own CLI on this machine, then retry from the thread. Its command and environment are in Settings → Agents.</p>`}
    </div>
    <div class="flex justify-end"><${Button} kind="primary" onClick=${start}>Start chatting</${Button}></div>
  </div>`;
}
