// First-run setup: with no provider and no agent there is nothing to talk
// to, so the home view walks a first-time owner through connecting one —
// an agent CLI found on this machine, an account sign-in, or a pasted API
// key — then proves the pick answers (POST /api/hello) before chat begins.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { state, useStore, setPref, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadProviders, loadAgents, loadUsage, navigate } from '../lib/chat.js';
import { editProject } from './projects.js';
import { Icon, Logo } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, Select, Spinner } from './ui.js';
import { WindowedList } from './windowed-list.js';
import { API_STYLES, presetsForTab, presetProviderDocument } from '../lib/providers.js';
import { modelPresets } from '../lib/modelpresets.js';
import { useProviderSignIn } from '../lib/signin.js';
import { keySignInNoticeFor, markSetupSignIn, SETUP_SIGN_IN_KEY } from '../lib/keysignin.js';
import { searchItems } from '../lib/search.js';
import {
  CONNECT_TITLE, CONNECT_SUB, PICK_TITLE, pickSub, helloTitle, HELLO_SUB, HELLO_SLOW, HELLO_SLOW_MS,
  failTitle, FAIL_SUB, FAIL_DETAIL, answeredIn,
  FOUND_LABEL, FOUND_NOTE, FOUND_NONE, INSTALL_FIRST, INSTALL_MORE,
  ACCOUNT_LABEL, ACCOUNT_NOTE,
  KEY_LABEL, KEY_PLACEHOLDER, KEY_HINT, KEY_UNKNOWN, keyLooksLike, OLLAMA_HINT, KEY_BUSY,
  codeTitle, CODE_SUB, CODE_WAITING, CODE_EXPIRED, CODE_NEW, CODE_OPEN,
  PICK_SEARCH, PICK_NOTE, SAY_HELLO, PICK_NO_MATCH, PICK_EMPTY, PICK_FAILED,
  TRY_AGAIN, CHANGE_KEY, SIGN_IN_AGAIN, PICK_OTHER, CONNECT_OTHER, START,
  UTILITY_LABEL, UTILITY_NOTE, NEXT_LABEL, NEXT,
  KEY_PROVIDERS, providerForKey, priceText,
  CATALOG_HEADING, CATALOG_SUB, LOOK_AGAIN, COPY, COPIED,
  PROBE_FAILED, PROBE_TIMEOUT, LOGIN_HINT, LOGIN_GENERIC, CHECK_AGAIN, STILL_LOOKING, POLL_DONE,
  PROBE_BUSY, NOT_FOUND, INSTALL_MISSING, POLL,
  installFor, detectedFor,
} from '../lib/setup.js';

const inputCls = 'h-8 max-sm:h-10 rounded-lg bg-raised border border-line px-3 text-[13px] outline-none focus:border-accent w-full';
const boxCls = 'rounded-xl border border-line bg-panel divide-y divide-line';
const slug = (s) => s.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[^a-z0-9]+|-+$/g, '');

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
const slotIcon = (id) => ICON_BY_ID[id] || '';

// modelText feeds lib/search.js — a module-level function so its
// normalized text is cached per model, not recomputed per render.
const modelText = (m) => `${m.name || ''} ${m.id || ''}`;
// modelKeyOf is the windowed list's row key — hoisted so the list's
// layout memo keeps a stable keyOf dependency across renders.
const modelKeyOf = (m) => m.id;
const listedModels = (p) => (p?.models || []).filter((m) => m?.listed !== false);
const helloLanguage = () => globalThis.navigator?.language || 'en';
// A model row renders ≈55.5px tall. The pick box hugs the rows it shows —
// capped by the viewport — so a short catalog never gets an inner
// scrollbar; 56px a row keeps that guarantee, 55 is the windowing estimate.
const PICK_ROW_H = 56;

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
    if (resume?.result === 'signed_in') return { id: 'resume-pick', providerId: resume.providerId };
    return { id: 'connect', notice: resume ? keySignInNoticeFor(resume.result) : '' };
  });
  // Provider ids this run wrote: a second connect of the same preset or
  // key reuses the id (PUT is an upsert, never a duplicate), and an id
  // that belonged to a provider from before the wizard is never taken.
  // A resumed sign-in already wrote its provider before the redirect, so
  // its id is ours to reuse too — a cancelled consent must not mint
  // openrouter-2 on the next try.
  const made = useRef(new Set(resume?.providerId ? [resume.providerId] : []));
  // The key section's draft survives connect → pick → back; focusKey is a
  // one-shot request to focus the key field (Change the key).
  const [keyForm, setKeyForm] = useState({ key: '', providerId: KEY_PROVIDERS[0].id, manual: false, name: '', style: 'completion', endpoint: '', focusKey: false });
  const pickDraft = useRef(null);
  const rootRef = useRef(null);
  const focusKey = `${step.id}|${step.phase || ''}|${step.nonce || 0}`;

  // A parked sign-in result that came back signed_in resumes at the pick
  // step once the provider list has loaded; a provider that never landed
  // drops back to connect.
  useEffect(() => {
    if (step.id !== 'resume-pick' || s.providers.status === 'loading') return;
    const p = (s.providers.items || []).find((x) => x.id === step.providerId);
    setStep(p
      ? { id: 'pick', target: { id: p.id, name: p.name || p.id, via: 'account' } }
      : { id: 'connect', notice: '' });
  }, [step.id, step.providerId, s.providers.status, s.providers.items]);

  // Step changes move focus to the step's heading; the first paint keeps
  // the page's own focus.
  const mounted = useRef(false);
  useEffect(() => {
    if (!mounted.current) { mounted.current = true; return; }
    // Change the key asked for its field, which the key section already
    // focused; the heading must not take that back.
    if (keyForm.focusKey) return;
    rootRef.current?.querySelector('[data-step-heading]')?.focus({ preventScroll: true });
  }, [focusKey]);

  const claimProviderId = (base) => {
    if (made.current.has(base)) return base;
    const items = s.providers.items || [];
    if (!items.some((p) => p.id === base)) return base;
    for (let i = 2; ; i++) {
      const cand = `${base}-${i}`;
      if (!made.current.has(cand) && !items.some((p) => p.id === cand)) return cand;
    }
  };

  // saveProviderDoc is the key path's one save: claim an id this run may
  // use, PUT the document, reload so needsSetup flips under the held
  // wizard, and hand the pick step what the server answered.
  const saveProviderDoc = async (baseId, doc) => {
    onHold();
    const id = claimProviderId(baseId);
    const res = await api.saveProvider(id, doc);
    made.current.add(id);
    await loadProviders();
    await loadUsage();
    return { id: res?.id || id, name: res?.name || doc.name || id, catalogError: res?.catalogError || '' };
  };

  // connectAccount is the preset path's save plus its branch: OpenRouter
  // leaves for the vendor's key consent, every other account preset hands
  // the device-code panel the provider it just wrote.
  const connectAccount = async (preset) => {
    onHold();
    const doc = presetProviderDocument(preset);
    const { id: _path, ...body } = doc;
    const id = claimProviderId(preset.id);
    const res = await api.saveProvider(id, body);
    made.current.add(id);
    await loadProviders();
    await loadUsage();
    if (preset.id === 'openrouter') {
      markSetupSignIn(globalThis.sessionStorage, id);
      try {
        const r = await api.startKeySignIn(id);
        window.location.assign(r.authorizeUrl);
      } catch (e) {
        // The provider stays saved; only the marker and the offer reset.
        globalThis.sessionStorage.removeItem(SETUP_SIGN_IN_KEY);
        throw e;
      }
      return null;
    }
    const provider = { id: res?.id || id, name: res?.name || preset.title || id };
    setStep({ id: 'signin', providerId: provider.id, name: provider.name, preset });
    return provider;
  };

  // signInAgain restarts a failed account connection. The provider record
  // says which flow it has — a key consent or a device code — so no preset
  // lookup is needed while it exists; a provider that is gone falls back
  // to the preset connect, then to plain connect.
  const signInAgain = async (pick) => {
    const p = (s.providers.items || []).find((x) => x.id === pick.id);
    if (!p) {
      try {
        const list = await modelPresets().catch(() => []);
        const preset = presetsForTab(list, 'oauth').find((x) => x.id === pick.id || x.id === pick.preset?.id);
        if (preset) { await connectAccount(preset); return; }
      } catch { /* fall through to connect */ }
      setStep({ id: 'connect', notice: '' });
      return;
    }
    try {
      if (p.keySignInSupported === true) {
        markSetupSignIn(globalThis.sessionStorage, p.id);
        const r = await api.startKeySignIn(p.id);
        window.location.assign(r.authorizeUrl);
      } else {
        setStep({ id: 'signin', providerId: p.id, name: p.name || pick.name, preset: pick.preset || null });
      }
    } catch (e) {
      // Same reset connectAccount does: a refused consent start leaves no
      // marker behind, and the failure reads as an error, not a notice.
      globalThis.sessionStorage.removeItem(SETUP_SIGN_IN_KEY);
      toast(errorText(e), 'error');
    }
  };

  const goPick = (pick) => setStep({ id: 'pick', target: pick });
  const goHelloAgent = (agent) => setStep({
    id: 'hello', target: { kind: 'agent', id: agent.id, name: agent.name || agent.id },
    phase: 'asking', nonce: 0, reply: '', latencyMs: 0, error: '', slow: false,
  });
  const goHelloProvider = (pick, m) => setStep({
    id: 'hello',
    target: { kind: 'provider', pick, modelId: m.id, modelName: m.name || m.id },
    phase: 'asking', nonce: 0, reply: '', latencyMs: 0, error: '', slow: false,
  });
  const goAcp = () => { onHold(); setStep({ id: 'acp' }); };
  const goConnect = (notice = '') => setStep({ id: 'connect', notice });

  const helloBack = (st) => (st.target.kind === 'agent' ? goConnect() : setStep({ id: 'pick', target: st.target.pick }));
  const helloAction = (st, action) => {
    const pick = st.target.pick;
    if (action === 'pick-other') return setStep({ id: 'pick', target: pick });
    if (action === 'try-again') return setStep({ ...st, phase: 'asking', nonce: (st.nonce || 0) + 1, reply: '', latencyMs: 0, error: '', slow: false });
    if (action === 'change-key') {
      setKeyForm((x) => ({ ...x, providerId: pick.keyId || 'custom', key: '', manual: true, focusKey: true }));
      return goConnect();
    }
    if (action === 'sign-in-again') return signInAgain(pick);
    if (action === 'connect-other') return goConnect();
  };

  const bandTarget = (t) => {
    if (t.kind === 'agent') return { icon: slotIcon(t.id) || 'bot', name: t.name };
    const p = t.pick || {};
    return {
      icon: slotIcon(p.id) || slotIcon(p.preset?.id || '') || slotIcon(p.keyId || ''),
      name: p.name || '',
    };
  };
  const band = (() => {
    if (step.id === 'pick') { const b = bandTarget({ kind: 'provider', pick: step.target }); return { state: 'chosen', ...b }; }
    if (step.id === 'hello') {
      const b = bandTarget(step.target);
      const state = step.phase === 'answered' ? 'answered' : step.phase === 'failed' ? 'failed' : 'asking';
      return { state, ...b };
    }
    return { state: 'idle', icon: '', name: '' };
  })();

  const announceFor = (st) => {
    if (st.id === 'connect') return st.notice ? `${CONNECT_TITLE}. ${st.notice}` : CONNECT_TITLE;
    if (st.id === 'acp') return CATALOG_HEADING;
    if (st.id === 'signin') return codeTitle(st.name);
    if (st.id === 'pick') return PICK_TITLE;
    if (st.id === 'hello') {
      const n = st.target.kind === 'agent' ? st.target.name : st.target.modelName;
      if (st.phase === 'answered') return answeredIn(n, st.latencyMs);
      if (st.phase === 'failed') return failTitle(n);
      return helloTitle(n);
    }
    return '';
  };

  return html`<div class="relative mx-auto w-full max-w-xl px-4 pt-4 sm:pt-[clamp(16px,9vh,96px)] pb-10" ref=${rootRef}>
    <div class="flex flex-col gap-6">
      <${WaveBand} state=${band.state} icon=${band.icon} name=${band.name} />
      ${step.id === 'connect' && html`<${ConnectSection} notice=${step.notice || ''} keyForm=${keyForm} setKeyForm=${setKeyForm}
        onHold=${onHold} onConnectProvider=${saveProviderDoc} onProviderSaved=${goPick}
        onAccount=${connectAccount} onAgent=${goHelloAgent} onInstall=${goAcp} />`}
      ${step.id === 'acp' && html`<${AcpStep} onBack=${() => goConnect()} onSaved=${(a) => goHelloAgent(a)} />`}
      ${step.id === 'signin' && html`<${SignInStep} providerId=${step.providerId} name=${step.name}
        onBack=${() => goConnect()} onSignedIn=${(p) => setStep({ id: 'pick', target: { id: p.id, name: p.name || step.name, via: 'account', preset: step.preset || null } })} />`}
      ${step.id === 'pick' && html`<${PickStep} target=${step.target} draft=${pickDraft}
        onBack=${() => goConnect()} onPick=${(m) => goHelloProvider(step.target, m)} />`}
      ${step.id === 'resume-pick' && html`<div class="flex items-center justify-center gap-2 text-muted"><${Spinner} /> Loading…</div>`}
      ${step.id === 'hello' && html`<${HelloStep} step=${step}
        onUpdate=${(patch) => setStep((x) => ({ ...x, ...patch }))}
        onBack=${() => helloBack(step)} onAction=${(a) => helloAction(step, a)} onDone=${onDone} />`}
      <div aria-live="polite" class="sr-only">${announceFor(step)}</div>
    </div>
  </div>`;
}

// WaveBand is the wizard's one persistent header: the logo's wave between
// NusaShell and what it is being connected to. Its swell height is the
// connection's state; the right slot lands the agent or preset's glyph.
function WaveBand({ state: bandState, icon, name }) {
  const wave = (h) => `M-240 44 q60 -${h} 120 0 ${'t120 0 '.repeat(16)}`;
  return html`<div class="setup-wave" data-state=${bandState} aria-hidden="true">
    <span class="setup-end"><${Logo} size=${48} /></span>
    <svg class="water" viewBox="0 0 600 88" preserveAspectRatio="none"><g class="swell">
      <path class="w2" d=${wave(56)} /><path class="w3" d=${wave(38)} /><path class="w1" d=${wave(56)} />
    </g></svg>
    <span key=${icon || name || 'none'} class=${cx('setup-end slot', (icon || name) && 'filled')}>
      ${icon ? html`<${Icon} name=${icon} size=${24} />` : name ? html`<span class="text-[17px] font-semibold">${name[0]}</span>` : html`<${Icon} name="plus" size=${18} />`}
    </span>
  </div>`;
}

// Head is a step's centred title; the h1 takes focus on step changes
// (tabindex -1, no visible ring — it is a focus target, not a control).
const Head = ({ title, sub }) => html`<div class="text-center">
  <h1 data-step-heading tabIndex="-1" class="text-[22px] sm:text-[26px] leading-tight font-semibold tracking-tight outline-none">${title}</h1>
  <p class="text-muted text-[13px] mt-1.5">${sub}</p></div>`;

const Label = ({ children }) => html`<h2 class="text-[12px] font-medium text-muted px-1">${children}</h2>`;

// ConnectSection is step 1: the three ways in, one screen.
function ConnectSection({ notice, keyForm, setKeyForm, onHold, onConnectProvider, onProviderSaved, onAccount, onAgent, onInstall }) {
  return html`<div class="flex flex-col gap-6">
    <${Head} title=${CONNECT_TITLE} sub=${CONNECT_SUB} />
    <${FoundSection} onHold=${onHold} onAgent=${onAgent} onInstall=${onInstall} />
    <${AccountSection} onAccount=${onAccount} notice=${notice} />
    <${KeySection} keyForm=${keyForm} setKeyForm=${setKeyForm} onConnectProvider=${onConnectProvider} onProviderSaved=${onProviderSaved} />
  </div>`;
}

// FoundSection lists the agent CLIs detected on this machine. A row's
// Connect probes, saves, and hands the agent to hello; the install links
// open the catalog/manual AcpStep whose behaviour is unchanged.
function FoundSection({ onHold, onAgent, onInstall }) {
  const [det, setDet] = useState({ status: 'loading', list: [], error: '' });
  const [pv, setPv] = useState({});
  const [copied, setCopied] = useState('');
  const [err, setErr] = useState('');
  const probing = Object.values(pv).some((p) => p.busy);

  const load = async () => {
    setDet((x) => ({ ...x, status: 'loading' }));
    try { const r = await api.detectAgents(); setDet({ status: 'ready', list: r.data || [], error: '' }); }
    catch (e) { setDet({ status: 'error', list: [], error: errorText(e) }); }
  };
  useEffect(() => { load(); }, []);

  const copy = (k, text) => {
    try {
      const p = globalThis.navigator?.clipboard?.writeText?.(text);
      p?.then?.(() => { setCopied(k); setTimeout(() => setCopied(''), 2000); }, () => {});
    } catch { /* no clipboard — the text stays selectable */ }
  };

  // connect is the detected row's one gate, the same rule AcpStep's
  // verifyAndSave keeps: probe first, save only a clean answer, and leave
  // the sign-in command or the failure inside the row. One row at a time.
  const connect = async (c) => {
    onHold();
    setPv((x) => ({ ...x, [c.id]: { busy: true } }));
    let r;
    try { r = await api.probeAgent({ command: c.command, args: c.args || [] }); }
    catch (e) { setPv((x) => ({ ...x, [c.id]: { failed: true, text: errorText(e) } })); return; }
    if (r?.ok) {
      try {
        const saved = await api.saveAgent(c.id, { env: {}, policy: 'ask', name: c.name || c.id, command: c.command, args: c.args || [] });
        await loadAgents();
        await loadUsage();
        onAgent({ id: saved?.id || c.id, name: saved?.name || c.name || c.id });
      } catch (e2) {
        setPv((x) => ({ ...x, [c.id]: {} }));
        setErr(errorText(e2));
      }
      return;
    }
    if (r?.authNeeded) {
      const term = (r.authMethods || []).find((m) => m.type === 'terminal' && m.command);
      const cmd = term ? (Array.isArray(term.command) ? term.command.join(' ') : term.command) : '';
      setPv((x) => ({ ...x, [c.id]: { auth: true, login: cmd } }));
      return;
    }
    setPv((x) => ({ ...x, [c.id]: { failed: true, timedOut: !!r?.timedOut, text: r?.error || '' } }));
  };

  const bits = (c) => {
    const p = pv[c.id] || {};
    if (p.auth) return html`<div class="flex flex-col gap-2">
      <p class="text-xs text-muted">${p.login ? LOGIN_HINT(p.login) : LOGIN_GENERIC}</p>
      <div class="flex items-center gap-2">
        ${p.login && html`<code class="font-mono text-xs text-muted break-all min-w-0">${p.login}</code>`}
        ${p.login && html`<${Button} onClick=${() => copy(`${c.id}:login`, p.login)}>${copied === `${c.id}:login` ? COPIED : COPY}</${Button}>`}
        <${Button} onClick=${() => connect(c)}>${CHECK_AGAIN}</${Button}>
      </div></div>`;
    if (p.failed) return html`<div class="text-xs">
      <p class="text-bad">${p.timedOut ? PROBE_TIMEOUT : PROBE_FAILED}</p>
      ${p.text && html`<p class="font-mono text-faint mt-0.5 break-all">${p.text}</p>`}
    </div>`;
    return null;
  };

  return html`<section class="flex flex-col gap-2">
    <${Label}>${FOUND_LABEL}</${Label}>
    ${det.status === 'loading' && html`<div class=${boxCls}>${[1, 2].map((i) => html`<div key=${i} class="px-3.5 py-3"><div class="skeleton h-9 rounded-lg"></div></div>`)}</div>`}
    ${det.status === 'error' && html`<${ErrorBlock} title="Could not look for agent CLIs" message=${det.error} onRetry=${load} />`}
    ${det.status === 'ready' && !det.list.length && html`<div class="rounded-xl border border-dashed border-line p-5 text-center">
      <p class="text-muted text-[13px]">${FOUND_NONE}</p>
      <${Button} kind="primary" class="mt-3 max-sm:h-10" onClick=${onInstall}>${INSTALL_FIRST}</${Button}>
    </div>`}
    ${det.status === 'ready' && det.list.length > 0 && html`<div class=${boxCls}>
      ${det.list.map((c) => {
        const p = pv[c.id] || {};
        return html`<div key=${c.id}>
          <div class="flex items-center gap-3 px-3.5 py-3">
            <span class="size-9 shrink-0 rounded-lg bg-raised border border-line grid place-items-center text-muted"><${Icon} name=${slotIcon(c.id) || 'bot'} size=${18} /></span>
            <span class="flex-1 min-w-0"><span class="block text-[13px] font-medium truncate">${c.name || c.id}</span><span class="block text-xs text-muted truncate">${FOUND_NOTE}</span></span>
            <${Button} class="max-sm:h-10" busy=${!!p.busy} disabled=${probing && !p.busy} onClick=${() => connect(c)}>${p.busy ? PROBE_BUSY : (p.auth || p.timedOut ? CHECK_AGAIN : 'Connect')}</${Button}>
          </div>
          ${(p.auth || p.failed) && html`<div class="px-4 pb-3 flex flex-col gap-2">${bits(c)}</div>`}
        </div>`;
      })}
    </div>
    <button type="button" onClick=${onInstall} class="self-start px-1 text-xs text-muted hover:text-fg underline">${INSTALL_MORE}</button>`}
    ${err && html`<${ErrorBlock} title="Could not add the agent" message=${err} />`}
  </section>`;
}

// AccountSection offers the oauth presets — ChatGPT plan and OpenRouter —
// with their notes. A preset-load failure shows inside this section only.
function AccountSection({ onAccount, notice }) {
  const [st, setSt] = useState({ status: 'loading', presets: [], error: '' });
  const [busyId, setBusyId] = useState('');
  const [err, setErr] = useState('');
  const load = () => {
    modelPresets().then(
      (list) => setSt({ status: 'ready', presets: presetsForTab(list, 'oauth'), error: '' }),
      (e) => setSt({ status: 'ready', presets: [], error: errorText(e) }),
    );
  };
  useEffect(() => { load(); }, []);
  const connect = async (p) => {
    if (busyId) return;
    setBusyId(p.id); setErr('');
    try { await onAccount(p); }
    catch (e) { setErr(errorText(e)); }
    setBusyId('');
  };
  return html`<section class="flex flex-col gap-2">
    <${Label}>${ACCOUNT_LABEL}</${Label}>
    ${notice && html`<p class="px-1 text-[13px] text-muted">${notice}</p>`}
    ${st.status === 'loading' && html`<div class=${boxCls}>${[1, 2].map((i) => html`<div key=${i} class="px-3.5 py-3"><div class="skeleton h-9 rounded-lg"></div></div>`)}</div>`}
    ${st.error && html`<${ErrorBlock} title="Could not load the sign-in options" message=${st.error} onRetry=${load} />`}
    ${st.status === 'ready' && !st.error && html`<div class=${boxCls}>
      ${st.presets.map((p) => html`<div key=${p.id} class="flex items-center gap-3 px-3.5 py-3">
        <span class="size-9 shrink-0 rounded-lg bg-raised border border-line grid place-items-center text-muted"><${Icon} name=${slotIcon(p.id)} size=${18} /></span>
        <span class="flex-1 min-w-0"><span class="block text-[13px] font-medium truncate">${p.title || p.id}</span><span class="block text-xs text-muted">${ACCOUNT_NOTE[p.id] || p.why || ''}</span></span>
        <${Button} class="max-sm:h-10" busy=${busyId === p.id} disabled=${!!busyId && busyId !== p.id} onClick=${() => connect(p)}>${busyId === p.id ? '…' : 'Sign in'}</${Button}>
      </div>`)}
    </div>`}
    ${err && html`<${ErrorBlock} title="Could not connect" message=${err} />`}
  </section>`;
}

// KeySection is the paste-an-a-key form. Typing selects the provider the
// key looks like until the owner picks one by hand; after that the pick
// is never overridden. Ollama hides the key field, Other reveals the
// endpoint fields.
function KeySection({ keyForm, setKeyForm, onConnectProvider, onProviderSaved }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const keyRef = useRef(null);
  const preset = KEY_PROVIDERS.find((p) => p.id === keyForm.providerId) || KEY_PROVIDERS[0];
  const recognized = providerForKey(keyForm.key);
  const unknownKey = !!keyForm.key.trim() && !recognized && !keyForm.manual && !preset.keyless;
  const valid = !unknownKey && (preset.custom
    ? !!keyForm.name.trim() && /^https?:\/\/\S+$/.test(keyForm.endpoint.trim())
    : preset.keyless || keyForm.key.trim() !== '');
  const hint = preset.keyless ? OLLAMA_HINT
    : recognized ? keyLooksLike((KEY_PROVIDERS.find((p) => p.id === recognized) || {}).name || '')
    : unknownKey ? KEY_UNKNOWN : KEY_HINT;

  // Change the key lands here with the provider picked and an empty,
  // focused key field — a one-shot flag the draft carries.
  useEffect(() => {
    if (!keyForm.focusKey) return;
    keyRef.current?.focus();
    setKeyForm((x) => ({ ...x, focusKey: false }));
  }, []);

  const onKeyInput = (v) => setKeyForm((x) => {
    const next = { ...x, key: v };
    if (!x.manual) {
      const pid = providerForKey(v);
      if (pid) next.providerId = pid;
      else if (!v.trim()) next.providerId = KEY_PROVIDERS[0].id;
    }
    return next;
  });

  const connect = async () => {
    if (!valid || busy) return;
    setBusy(true); setErr('');
    const doc = {
      name: preset.custom ? keyForm.name.trim() : preset.name,
      // A named provider keeps its own wire style — OpenAI is responses,
      // Anthropic messages — only Other takes the form's pick.
      style: preset.custom ? keyForm.style : preset.style,
      endpoint: preset.custom ? keyForm.endpoint.trim() : preset.endpoint,
      stream: true, models: [],
    };
    if (keyForm.key.trim() && !preset.keyless) doc.apiKey = keyForm.key.trim();
    try {
      // A custom name with no Latin letters or digits slugs to nothing —
      // 'custom' is the base id then, and claimProviderId dedupes it.
      const baseId = preset.custom ? (slug(keyForm.name.trim()) || 'custom') : preset.id;
      const saved = await onConnectProvider(baseId, doc);
      onProviderSaved({ id: saved.id, name: saved.name, via: 'key', keyId: preset.id, catalogError: saved.catalogError });
    } catch (e) { setErr(errorText(e)); }
    setBusy(false);
  };

  return html`<section class="flex flex-col gap-2">
    <${Label}>${KEY_LABEL}</${Label}>
    <form noValidate class="rounded-xl border border-line bg-panel p-3.5 flex flex-col gap-2.5" onSubmit=${(e) => { e.preventDefault(); connect(); }}>
      ${preset.custom && html`<div class="grid sm:grid-cols-3 gap-2">
        <input class=${inputCls} value=${keyForm.name} onInput=${(e) => setKeyForm((x) => ({ ...x, name: e.target.value }))} placeholder="Name" aria-label="Name" />
        <div class="min-w-0"><${Select} class="max-sm:[--ss-main-height:40px]" label="API style" value=${keyForm.style} options=${API_STYLES} onChange=${(v) => setKeyForm((x) => ({ ...x, style: v }))} disabled=${busy} /></div>
        <input class=${inputCls + ' font-mono'} value=${keyForm.endpoint} onInput=${(e) => setKeyForm((x) => ({ ...x, endpoint: e.target.value }))} placeholder="https://api.example.com/v1" aria-label="Endpoint" inputmode="url" />
      </div>`}
      <div class="flex flex-col sm:flex-row gap-2">
        ${!preset.keyless && html`<input ref=${keyRef} class=${inputCls} type="password" autocomplete="off" value=${keyForm.key} onInput=${(e) => onKeyInput(e.target.value)} placeholder=${KEY_PLACEHOLDER} aria-label=${KEY_LABEL} />`}
        <div class="sm:w-44 shrink-0"><${Select} class="max-sm:[--ss-main-height:40px]" label="Provider" value=${preset.id} options=${KEY_PROVIDERS.map((p) => ({ value: p.id, text: p.name }))} onChange=${(v) => setKeyForm((x) => ({ ...x, providerId: v, manual: true }))} disabled=${busy} /></div>
        <${Button} kind="primary" class="px-4 max-sm:h-10" type="submit" disabled=${!valid || busy} busy=${busy}>${busy ? KEY_BUSY : 'Connect'}</${Button}>
      </div>
      <p class="text-xs text-faint">${hint}</p>
      ${err && html`<${ErrorBlock} title="Could not connect" message=${err} />`}
    </form>
  </section>`;
}

// SignInStep is the device-code panel a non-OpenRouter account preset
// lands on after its provider is saved: the one-time code to type on the
// vendor's page, a copy and open-page pair, and the wait until it lands.
// It only carries the owner onward for a sign-in it watched: a code that
// was pending here, whose view then settled, and a provider that now reads
// signed_in. An already-signed-in provider — Sign in again on a finished
// connection — waits for a real code instead of skipping straight to pick.
export function SignInStep({ providerId, name, onBack, onSignedIn }) {
  const signIn = useProviderSignIn(providerId);
  const s = useStore();
  const [copied, setCopied] = useState('');
  const started = useRef(false);
  const sawPending = useRef(false);
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    signIn.start();
  }, []);
  const provider = (s.providers.items || []).find((p) => p.id === providerId);
  const signedIn = provider?.credential?.state === 'signed_in';
  const view = signIn.view;
  useEffect(() => {
    if (view?.kind === 'pending') sawPending.current = true;
    else if (view?.kind === 'expired' || view?.kind === 'error') sawPending.current = false;
  }, [view]);
  useEffect(() => {
    if (signedIn && sawPending.current && !view) onSignedIn(provider);
  }, [signedIn, view]);

  const copy = (text) => {
    try {
      const p = globalThis.navigator?.clipboard?.writeText?.(text);
      p?.then?.(() => { setCopied('code'); setTimeout(() => setCopied(''), 2000); }, () => {});
    } catch { /* no clipboard — the code stays selectable */ }
  };

  const url = view?.kind === 'pending' ? (view.verificationUrl || '') : '';
  const safeUrl = url.startsWith('https://') || url.startsWith('http://');
  return html`<div class="flex flex-col gap-6">
    <${Head} title=${codeTitle(name)} sub=${CODE_SUB} />
    <${Back} onBack=${onBack} />
    ${!view && html`<div class="flex flex-col items-center gap-4 rounded-xl border border-line bg-panel p-5" aria-hidden="true">
      <div class="skeleton h-9 w-44 rounded-lg"></div>
      <div class="skeleton h-8 w-64 max-w-full rounded-lg"></div>
      <div class="skeleton h-4 w-52 rounded"></div>
    </div>`}
    ${view?.kind === 'pending' && html`<div class="flex flex-col items-center gap-4 rounded-xl border border-line bg-panel p-5">
      <code class="select-all font-mono text-2xl sm:text-3xl font-semibold tracking-[0.18em]">${view.userCode}</code>
      <div class="flex items-center gap-3">
        <${Button} class="max-sm:h-10" onClick=${() => copy(view.userCode)}>${copied === 'code' ? COPIED : COPY}</${Button}>
        ${safeUrl && html`<a href=${url} target="_blank" rel="noopener noreferrer"
          class="inline-flex items-center justify-center gap-1.5 whitespace-nowrap shrink-0 rounded-lg px-3 h-8 max-sm:h-10 text-[13px] font-medium bg-accent text-accent-fg hover:brightness-110 transition">${CODE_OPEN}</a>`}
      </div>
      <p class="flex items-center gap-1.5 text-xs text-muted"><${Spinner} size=${12} /> ${CODE_WAITING}</p>
    </div>`}
    ${view?.kind === 'expired' && html`<div class="flex flex-col items-center gap-3">
      <p class="text-[13px] text-muted">${CODE_EXPIRED}</p>
      <${Button} onClick=${signIn.start}>${CODE_NEW}</${Button}>
    </div>`}
    ${view?.kind === 'error' && html`<${ErrorBlock} title="Sign-in failed" message=${view.text} onRetry=${signIn.start} />`}
  </div>`;
}

export function AcpStep({ onBack, onSaved }) {
  const [st, setSt] = useState({ status: 'loading', list: [], error: '' });
  // The catalog's host is the machine running the server — the install
  // target — so its platform, not the browser's, picks each card's step.
  const [cat, setCat] = useState({ status: 'loading', list: [], host: '', error: '' });
  const [poll, setPoll] = useState({ active: false, done: false });
  const [pv, setPv] = useState({});
  const [copied, setCopied] = useState('');
  const [err, setErr] = useState('');
  const [manual, setManual] = useState(false);
  const [m, setM] = useState({ name: '', command: '', args: '' });
  const probing = Object.values(pv).some((p) => p.busy);
  const probingRef = useRef(false);
  probingRef.current = probing;
  const looks = useRef(0);
  const [pollWin, setPollWin] = useState(0);

  // A detect refresh keeps the last list on screen — a missed look is not
  // an empty machine, and the cards' Use buttons keep their candidates.
  const load = async () => {
    try { const r = await api.detectAgents(); setSt({ status: 'ready', list: r.data || [], error: '' }); }
    catch (e) { setSt((x) => ({ ...x, status: 'error', error: errorText(e) })); }
  };
  useEffect(() => {
    load();
    api.agentCatalog()
      .then((r) => setCat({ status: 'ready', list: r.data || [], host: r.hostPlatform || '', error: '' }))
      .catch((e) => setCat({ status: 'error', list: [], host: '', error: errorText(e) }));
  }, []);

  // The bounded look-again runs for as long as this step is open — found
  // agents or not — so a card's Use enables itself after an install.
  // POLL.max looks per window; LOOK_AGAIN opens a new one. A probe in
  // flight pauses the window without spending a look.
  useEffect(() => {
    let dead = false, timer = null;
    setPoll({ active: true, done: false });
    const tick = async () => {
      if (dead) return;
      if (!probingRef.current) {
        looks.current += 1;
        await load();
        if (dead) return;
        if (looks.current >= POLL.max) { setPoll({ active: false, done: true }); return; }
      }
      timer = setTimeout(tick, POLL.everyMs);
    };
    timer = setTimeout(tick, POLL.everyMs);
    return () => { dead = true; clearTimeout(timer); };
  }, [pollWin]);

  const lookAgain = () => { looks.current = 0; setPollWin((w) => w + 1); };

  // verifyAndSave is the one gate every ACP save passes — catalog card or
  // the manual form: probe the candidate first, save only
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
        setPv((x) => ({ ...x, [key]: {} }));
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

  // loginBits and failBits are the answer a probe leaves under the manual
  // form: the terminal command when the agent advertised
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
        <span class="size-8 shrink-0 rounded-lg bg-raised border border-line grid place-items-center text-muted"><${Icon} name=${slotIcon(e.id) || 'bot'} size=${16} /></span>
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
      ${st.status === 'ready' && !cand && html`<p class="text-xs text-faint">${NOT_FOUND}</p>`}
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

  return html`<div class="flex flex-col gap-6">
    <${Head} title=${CATALOG_HEADING} sub=${CATALOG_SUB} />
    <${Back} onBack=${onBack} disabled=${probing} />
    <div class="flex flex-col gap-3">
      ${cat.status === 'loading' && html`<div class="flex flex-col gap-3">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[120px] rounded-xl"></div>`)}</div>`}
      ${cat.status === 'error' && html`<p class="text-xs text-bad">The catalog could not be loaded: ${cat.error}</p>`}
      ${cat.status === 'ready' && html`<div class="flex flex-col gap-3">${cat.list.map(card)}</div>`}
    </div>
    ${st.status === 'error' && html`<${ErrorBlock} title="Could not look for agent CLIs" message=${st.error} onRetry=${load} />`}
    ${poll.active && html`<p class="text-xs text-faint">${STILL_LOOKING}</p>`}
    ${poll.done && html`<div class="flex items-center gap-3">
      <p class="text-xs text-faint flex-1">${POLL_DONE}</p>
      <${Button} onClick=${lookAgain}>${LOOK_AGAIN}</${Button}>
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

function Back({ onBack, disabled }) {
  return html`<button type="button" onClick=${onBack} disabled=${disabled}
    class="self-start -ml-1 flex items-center gap-1 px-1 text-[13px] text-muted hover:text-fg disabled:opacity-50">
    <${Icon} name="chevronLeft" size=${14} /> Back
  </button>`;
}

// PickStep is step 2: the provider's listed models, searchable and
// windowed for the 5,000-model case, with the Free filter when it means
// something. importModels runs only when the provider lists nothing.
function PickStep({ target, draft, onBack, onPick }) {
  const [st, setSt] = useState({ status: 'loading', models: [], error: '' });
  const restored = draft?.current?.for === target.id ? draft.current : null;
  const [q, setQ] = useState(restored?.q || '');
  const [freeOnly, setFreeOnly] = useState(!!restored?.free);
  const [sel, setSel] = useState(restored?.sel || '');
  const [active, setActive] = useState(null);
  // A save-time catalogError is shown once — the first resolve for this
  // provider. Retry must reach importModels, not replay the same error.
  const catalogErrShown = useRef('');

  // The pick draft survives a trip through hello and back.
  useEffect(() => { draft.current = { for: target.id, sel, q, free: freeOnly }; }, [target.id, sel, q, freeOnly]);

  const resolve = async () => {
    const listed = listedModels((state.providers.items || []).find((p) => p.id === target.id));
    if (listed.length) { setSt({ status: 'ready', models: listed, error: '' }); return; }
    if (target.catalogError && catalogErrShown.current !== target.id) {
      catalogErrShown.current = target.id;
      setSt({ status: 'error', models: [], error: target.catalogError });
      return;
    }
    setSt({ status: 'loading', models: [], error: '' });
    try {
      const res = await api.importModels(target.id);
      await loadProviders();
      if (res?.catalogError) { setSt({ status: 'error', models: [], error: res.catalogError }); return; }
      const listed2 = listedModels((state.providers.items || []).find((p) => p.id === target.id));
      setSt({ status: 'ready', models: listed2, error: '' });
    } catch (e) { setSt({ status: 'error', models: [], error: errorText(e) }); }
  };
  useEffect(() => { resolve(); }, [target.id]);

  const models = st.models;
  // Exactly one listed model is the only preselection the pick makes.
  useEffect(() => {
    if (st.status === 'ready' && models.length === 1) setSel((cur) => cur || models[0].id);
  }, [st.status, models]);

  const freeCount = models.filter((m) => m.free === true).length;
  const showFree = freeCount > 0 && freeCount < models.length;
  const priced = models.some((m) => { const t = priceText(m); return t !== '' && t !== 'Free'; });
  const rows = (() => {
    const pool = freeOnly ? models.filter((m) => m.free === true) : models;
    return searchItems(pool, q, { text: modelText });
  })();
  const selModel = models.find((m) => m.id === sel) || null;

  const renderModelRow = (m) => {
    const on = m.id === sel;
    const price = priceText(m);
    return html`<div class=${cx('flex items-center gap-3 px-3.5 py-2.5 border-l-2',
      on ? 'bg-hover border-accent' : cx('border-transparent', m.id === active ? 'bg-hover' : 'hover:bg-hover'))}>
      <span class="flex-1 min-w-0"><span class="block text-[13px] font-medium truncate">${m.name || m.id}</span><span class="block text-xs text-faint font-mono truncate">${m.id}</span></span>
      ${price !== '' && html`<span class=${cx('text-xs shrink-0 tabular-nums', price === 'Free' ? 'text-ok font-medium' : 'text-muted')}>${price}</span>`}
    </div>`;
  };

  return html`<div class="flex flex-col gap-6">
    <${Head} title=${PICK_TITLE} sub=${st.status === 'ready' ? pickSub(target.name, models.length, priced) : target.name} />
    ${st.status === 'loading' && html`<div class="rounded-xl border border-line bg-panel">${[1, 2, 3, 4].map((i) => html`<div key=${i} class="px-3.5 py-3 border-b border-line last:border-0"><div class="skeleton h-8 rounded-lg"></div></div>`)}</div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title=${PICK_FAILED} message=${st.error} onRetry=${resolve} />`}
    ${st.status === 'ready' && !models.length && html`<div class="rounded-xl border border-dashed border-line p-5 text-center">
      <p class="text-muted text-[13px]">${PICK_EMPTY}</p>
    </div>`}
    ${st.status === 'ready' && models.length > 0 && html`<div class="flex flex-col gap-2.5">
      <div class="flex gap-2">
        <input class=${inputCls} placeholder=${PICK_SEARCH} aria-label=${PICK_SEARCH} value=${q} onInput=${(e) => setQ(e.target.value)} />
        ${showFree && html`<div role="radiogroup" aria-label="Price" class="shrink-0 flex h-8 max-sm:h-10 rounded-lg border border-line bg-raised p-0.5 text-[13px]">
          <button type="button" role="radio" aria-checked=${!freeOnly} onClick=${() => setFreeOnly(false)} class=${cx('px-3 h-full rounded-md', !freeOnly ? 'bg-hover' : 'text-muted')}>All</button>
          <button type="button" role="radio" aria-checked=${freeOnly} onClick=${() => setFreeOnly(true)} class=${cx('px-3 h-full rounded-md', freeOnly ? 'bg-hover' : 'text-muted')}>Free ${freeCount}</button>
        </div>`}
      </div>
      <div class="rounded-xl border border-line bg-panel overflow-hidden">
        ${rows.length
          ? html`<${WindowedList} items=${rows} keyOf=${modelKeyOf} renderRow=${renderModelRow}
              height=${`min(50vh, 28rem, ${rows.length * PICK_ROW_H}px)`} estimateRowHeight=${PICK_ROW_H} ariaLabel=${PICK_TITLE}
              activeKey=${active} onActiveChange=${setActive} onActivate=${(m) => setSel(m.id)}
              resetKey=${q + '|' + (freeOnly ? 'free' : 'all')} />`
          : html`<p class="px-3.5 py-6 text-center text-[13px] text-muted">${PICK_NO_MATCH}</p>`}
      </div>
    </div>`}
    <div class="flex items-center gap-3">
      <button type="button" onClick=${onBack} class="text-[13px] text-muted hover:text-fg max-sm:min-h-10">Back</button>
      <span class="flex-1 text-right text-xs text-faint">${PICK_NOTE}</span>
      <${Button} kind="primary" class="px-4 max-sm:h-10" disabled=${!selModel} onClick=${() => selModel && onPick({ id: selModel.id, name: selModel.name || selModel.id })}>${SAY_HELLO}</${Button}>
    </div>
  </div>`;
}

// HelloStep is step 3: the proof the pick answers. Asking shows the slow
// line after HELLO_SLOW_MS and a Back that aborts; the answer becomes the
// page heading; a failure offers the way out that fits how it connected.
function HelloStep({ step, onUpdate, onBack, onAction, onDone }) {
  const target = step.target;
  const name = target.kind === 'agent' ? target.name : target.modelName;
  const [utility, setUtility] = useState(true);
  const [saving, setSaving] = useState(false);
  const [finishErr, setFinishErr] = useState('');
  const ctrl = useRef(null);
  const updateRef = useRef(onUpdate);
  updateRef.current = onUpdate;

  // The ask runs once per target and retry nonce. Leaving or unmounting
  // aborts the request; a late answer from an abandoned one is dropped.
  const askKey = `${target.kind}:${target.kind === 'agent' ? target.id : `${target.pick.id}/${target.modelId}`}:${step.nonce || 0}`;
  useEffect(() => {
    const c = new AbortController();
    ctrl.current = c;
    let slowTimer = null;
    slowTimer = setTimeout(() => updateRef.current({ slow: true }), HELLO_SLOW_MS);
    const body = target.kind === 'agent'
      ? { agentId: target.id, language: helloLanguage() }
      : { providerId: target.pick.id, modelId: target.modelId, language: helloLanguage() };
    api.sayHello(body, { signal: c.signal }).then((res) => {
      clearTimeout(slowTimer);
      if (c.signal.aborted) return;
      updateRef.current({ phase: 'answered', reply: res?.reply || '', latencyMs: res?.latencyMs || 0, slow: false });
    }).catch((e) => {
      clearTimeout(slowTimer);
      if (c.signal.aborted) return;
      updateRef.current({ phase: 'failed', error: errorText(e), slow: false });
    });
    return () => { c.abort(); clearTimeout(slowTimer); };
  }, [askKey]);

  const cancel = () => { ctrl.current?.abort(); onBack(); };

  // finish is the one save every exit shares: lastModel always, the
  // utility role when ticked. A failed settings write shows in place and
  // the owner can untick and go on; controls stay disabled while saving.
  const finish = async (exit) => {
    if (saving) return;
    setSaving(true); setFinishErr('');
    try {
      setPref('lastModel', target.kind === 'agent'
        ? { runtime: 'agent', agentId: target.id }
        : { runtime: 'harness', providerId: target.pick.id, modelId: target.modelId });
      if (utility) {
        await api.setSettings(target.kind === 'agent'
          ? { 'models.utility.agent': target.id }
          : { 'models.utility.provider': target.pick.id, 'models.utility.model': target.modelId });
      }
    } catch (e) { setFinishErr(errorText(e)); setSaving(false); return; }
    setSaving(false);
    if (exit === 'project') editProject({ isNew: true });
    else if (exit === 'chat') navigate('#/settings/channels');
    else if (exit === 'profile') navigate('#/settings/profile');
    onDone();
  };

  if (step.phase === 'answered') {
    return html`<div class="flex flex-col gap-6">
      <div class="text-center flex flex-col gap-3 py-2">
        <h1 data-step-heading tabIndex="-1" class="setup-reply setup-rise outline-none">${step.reply}</h1>
        <p class="text-xs text-muted setup-rise" style=${{ animationDelay: '120ms' }}>${answeredIn(name, step.latencyMs)}</p>
      </div>
      <div class="flex justify-center setup-rise" style=${{ animationDelay: '240ms' }}>
        <${Button} kind="primary" class="h-11 px-6 text-[14px] max-sm:h-12" disabled=${saving} onClick=${() => finish('start')}>${START}</${Button}>
      </div>
      ${finishErr && html`<p role="alert" class="text-center text-[13px] text-bad">${finishErr}</p>`}
      <div class="setup-rise flex flex-col gap-5 border-t border-line pt-5" style=${{ animationDelay: '360ms' }}>
        <div>
          <${Checkbox} checked=${utility} onChange=${setUtility}><span class="text-[13px] font-medium">${UTILITY_LABEL}</span></${Checkbox}>
          <p class="pl-[22px] text-xs text-muted mt-0.5">${UTILITY_NOTE}</p>
        </div>
        <div class="flex flex-col gap-2">
          <${Label}>${NEXT_LABEL}</${Label}>
          <div class="grid sm:grid-cols-3 gap-2">
            ${NEXT.map((n) => html`<button key=${n.id} type="button" disabled=${saving} onClick=${() => finish(n.id)}
              class="flex sm:flex-col items-center sm:items-start gap-3 rounded-xl border border-line bg-panel p-3.5 text-left hover:border-accent/60 hover:bg-hover disabled:opacity-50">
              <span class="text-muted"><${Icon} name=${n.icon} size=${18} /></span>
              <span><span class="block text-[13px] font-medium">${n.title}</span><span class="block text-xs text-muted mt-0.5">${n.note}</span></span>
            </button>`)}
          </div>
        </div>
      </div>
    </div>`;
  }

  if (step.phase === 'failed') {
    const t = target;
    const pick = t.kind === 'agent' ? null : t.pick;
    const buttons = t.kind === 'agent'
      ? [['connect-other', CONNECT_OTHER], ['try-again', TRY_AGAIN]]
      : [
        [pick.via === 'account' ? 'sign-in-again' : pick.keyId === 'ollama' ? 'connect-other' : 'change-key',
          pick.via === 'account' ? SIGN_IN_AGAIN : pick.keyId === 'ollama' ? CONNECT_OTHER : CHANGE_KEY],
        ['pick-other', PICK_OTHER],
        ['try-again', TRY_AGAIN],
      ];
    return html`<div class="flex flex-col gap-6">
      <${Head} title=${failTitle(name)} sub=${FAIL_SUB} />
      <${ErrorBlock} title=${FAIL_DETAIL} message=${step.error} />
      <div class="flex flex-wrap justify-center gap-2">
        ${buttons.map(([action, label], i) => html`<${Button} key=${action} kind=${i === buttons.length - 1 ? 'primary' : 'default'} class="max-sm:h-10" onClick=${() => onAction(action)}>${label}</${Button}>`)}
      </div>
    </div>`;
  }

  return html`<div class="flex flex-col gap-6">
    <${Head} title=${helloTitle(name)} sub=${HELLO_SUB} />
    ${step.slow && html`<p class="text-center text-[13px] text-muted">${HELLO_SLOW}</p>`}
    <div class="flex justify-center">
      <button type="button" onClick=${cancel} class="text-[13px] text-muted hover:text-fg max-sm:min-h-10">Back</button>
    </div>
  </div>`;
}
