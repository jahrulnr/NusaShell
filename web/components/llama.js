// Settings → Runtimes → llama.cpp: the models this computer runs by itself.
// One tab per kind of model — what is installed, what suits this computer,
// and the rest of Hugging Face — and the Runtime tab for llama.cpp itself
// (llama-runtime.js). The state is lib/llama.js's, fed by the socket.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { askConfirm, toast, useStore } from '../lib/store.js';
import { rolePatch, useSettingsDoc } from '../lib/settings.js';
import { loadOffline, offlineSnapshot, subscribeOffline, formatBytes } from '../lib/offline.js';
import {
  KINDS, LOAD_TEXT, ROLE_NAMES, jobEnded, kindOf, llamaSnapshot, loadLlama, machineText, modelJob,
  noteJob, roleHolder, serverState, subscribeLlama, suggestions, tokensText,
} from '../lib/llama.js';
import { Icon } from './icons.js';
import {
  Button, cx, Disclosure, EmptyState, ErrorBlock, ExternalLink, IconButton, PageHeader, Popover, relTime,
  Section, Select, Spinner, TabIntro, Tabs, TextInput, usePopoverTrigger,
} from './ui.js';
import { boxCls, FitTag, installModel, JobProgress, ModelPage, stopJob, Tag } from './llama-parts.js';
import { LlamaRuntime } from './llama-runtime.js';
import { ROLES } from './models.js';

const TABS = [
  ...KINDS.map((k) => ({ id: k.id, label: k.label, href: '#/settings/llama/' + k.id })),
  { id: 'runtime', label: 'Runtime', href: '#/settings/llama/runtime' },
];

// Models move in and out of memory without a word from the server, so an
// open page looks again now and then.
const LOOK_EVERY_MS = 15_000;

export function useLlama() {
  const [snap, setSnap] = useState(llamaSnapshot());
  useEffect(() => subscribeLlama(setSnap), []);
  useEffect(() => {
    void loadLlama();
    const t = setInterval(() => { if (!document.hidden) void loadLlama(); }, LOOK_EVERY_MS);
    return () => clearInterval(t);
  }, []);
  return snap;
}

const DOT = { ok: 'bg-ok', busy: 'bg-accent animate-pulse', bad: 'bg-bad', idle: 'bg-faint' };

export function Llama({ arg }) {
  const snap = useLlama();
  const tab = TABS.some((t) => t.id === arg) ? arg : 'embedding';
  const st = serverState(snap.data);
  return html`<div>
    <${PageHeader} title="llama.cpp" desc="Runs models on this computer. They need no account and no key, and what they read stays here."
      action=${st.text && html`<a href="#/settings/llama/runtime" class="inline-flex items-center gap-2 rounded-lg border border-line bg-raised px-3 h-8 text-sm text-muted hover:text-fg">
        <span class=${cx('size-2 rounded-full', DOT[st.tone])}></span>${st.text}</a>`} />
    <${Tabs} label="Local models" tabs=${TABS} current=${tab} class="mb-5" />
    ${snap.status === 'error' && html`<${ErrorBlock} title="Could not load the local models" message=${snap.error} onRetry=${loadLlama} />`}
    ${!snap.data && snap.status !== 'error' && html`<div class="flex flex-col gap-3" aria-busy="true">
      <div class="skeleton h-4 w-2/3 rounded"></div><div class="skeleton h-20 rounded-xl"></div><div class="skeleton h-40 rounded-xl"></div></div>`}
    ${snap.data && (tab === 'runtime' ? html`<${LlamaRuntime} snap=${snap} />` : html`<${KindTab} key=${tab} kind=${kindOf(tab)} snap=${snap} />`)}
  </div>`;
}

// KindTab is one kind of model.
function KindTab({ kind, snap }) {
  const data = snap.data;
  const s = useStore();
  const [doc, { saved }] = useSettingsDoc(['setting', 'provider']);
  const speech = kind.id === 'tts' || kind.id === 'stt';
  const [offline, setOffline] = useState(offlineSnapshot());
  useEffect(() => {
    if (!speech) return undefined;
    void loadOffline();
    return subscribeOffline(setOffline);
  }, [speech]);
  const installed = data.models.filter((m) => m.kind === kind.id);
  const picks = suggestions(data, kind.id);
  const holder = doc.status === 'ready' ? roleHolder(kind.id, doc.d, s.providers.items, offline.data) : null;
  const assign = async (roleId, model) => {
    const role = ROLES.find((r) => r.id === roleId);
    const values = rolePatch(role, model ? { provider: data.providerId, model: model.id } : {});
    // The rerank role works only while its own switch is on.
    if (roleId === 'rerank') values['memory.rerank'] = !!model;
    try {
      saved(await api.setSettings(values));
      await loadLlama();
      toast(model ? `${model.label} is now used for ${ROLE_NAMES[roleId]}.` : `${ROLE_NAMES[roleId]} is off.`, 'success');
    } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<div class="flex flex-col gap-7">
    <div>
      <${TabIntro} desc=${kind.desc} />
      ${kind.role && doc.status === 'ready' && html`<${InUse} kind=${kind} holder=${holder} />`}
    </div>
    <${Section} title="On this computer">
      ${installed.length
        ? html`<div class=${cx(boxCls, 'divide-y divide-line')}>${installed.map((m) => html`<${ModelRow} key=${m.id} m=${m} kind=${kind}
            job=${modelJob(data, m.id)} speed=${snap.speed} machine=${data.machine} onAssign=${assign} />`)}</div>`
        : html`<p class="text-sm text-muted">Nothing installed yet.${!data.runtime.installed ? ' llama.cpp itself installs with your first model.' : ''}</p>`}
    </${Section}>
    ${picks.length > 0 && html`<${Section} title="Suggested for this computer" desc=${`${machineText(data.machine)}. Chosen by what this computer can run; what a model is good at is on its own page.`}>
      <div class=${cx(boxCls, 'divide-y divide-line')}>${picks.map((p) => html`<${PickRow} key=${p.repo + p.quant} p=${p} />`)}</div>
    </${Section}>`}
    <${HubSearch} kind=${kind} data=${data} />
    <${AddFile} kind=${kind} />
  </div>`;
}

// InUse says what does this kind's job now: one of these models, a cloud
// model, or the offline speech engine, so nobody wonders which one answers.
function InUse({ kind, holder }) {
  const href = '#/settings/models' + (kind.id === 'tts' || kind.id === 'stt' ? '/audio' : '');
  return html`<div class=${cx(boxCls, 'px-4 py-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm')}>
    <span class="text-muted">In use for ${ROLE_NAMES[kind.role]}</span>
    <span class="flex-1 min-w-[10rem]">${holder ? html`<span class="font-medium break-words">${holder.text}</span>${!holder.local && holder.via && html`<span class="text-muted"> · ${holder.via}</span>`}` : html`<span class="text-muted">Nothing yet</span>`}</span>
    <a href=${href} class="text-accent hover:underline">Change in Models</a>
  </div>`;
}

// chatRoles are the jobs a chat model can take, in the order of the Models
// page. Reading images asks for a model that can.
const chatRoles = (m) => ['threads', 'chat', 'utility', ...(m.images ? ['vision'] : [])];

function UseMenu({ m, onAssign }) {
  const [open, setOpen] = useState(false);
  const press = usePopoverTrigger(open, setOpen);
  return html`<span class="relative inline-flex">
    <${Button} aria-haspopup="menu" aria-expanded=${open} ...${press}>Use for <${Icon} name="chevronDown" size=${13} /></${Button}>
    <${Popover} open=${open} onClose=${() => setOpen(false)} placement="bottom-end" layer="top" label=${`Use ${m.label} for`} class="sm:w-56 py-1">
      <div role="menu">${chatRoles(m).map((id) => {
        const on = m.roles.includes(id);
        return html`<button key=${id} type="button" role="menuitemcheckbox" aria-checked=${on} class="w-full flex items-center gap-2 px-3 h-10 sm:h-9 text-sm text-left hover:bg-hover"
          onClick=${() => { setOpen(false); onAssign(id, on ? null : m); }}>
          <span class="flex-1">${ROLE_NAMES[id]}</span>${on && html`<${Icon} name="check" size=${14} class="text-accent" />`}</button>`;
      })}</div>
    </${Popover}>
  </span>`;
}

// ModelRow is one installed model: what it is, where it stands, and what the
// owner can do with it in that state.
function ModelRow({ m, kind, job, speed, machine, onAssign }) {
  const [busy, setBusy] = useState('');
  const running = job && !jobEnded(job);
  const failed = job?.phase === 'failed' ? job.error : '';
  const ready = m.state === 'ready' && !running;
  const act = async (key, fn) => {
    setBusy(key);
    try { await fn(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
    await loadLlama();
  };
  const resume = () => act('resume', async () => noteJob(await api.llamaResumeModel(m.id, false)));
  const remove = () => act('remove', async () => {
    const used = m.roles.map((r) => ROLE_NAMES[r] || r);
    const yes = await askConfirm({
      title: `Remove ${m.label}?`,
      body: [
        m.path ? 'The file stays where it is on this computer.' : `This deletes ${formatBytes(m.sizeBytes)} from this computer.`,
        used.length ? `${used.join(' and ')} will have no model until you choose another.` : '',
      ].filter(Boolean).join(' '),
      confirm: 'Remove', danger: true,
    });
    if (yes) await api.llamaRemoveModel(m.id, true);
  });
  const facts = [
    formatBytes(m.sizeBytes), ready && LOAD_TEXT[m.load], kind.id === 'llm' && ready && `${tokensText(m.context)} context`,
    m.dimensions > 0 && kind.id === 'embedding' && `${m.dimensions} dimensions`,
  ].filter(Boolean);
  const partial = m.state === 'partial' && !running;
  const have = m.sizeBytes > 0 ? Math.floor((m.haveBytes / m.sizeBytes) * 100) : 0;
  return html`<div class="px-4 py-3.5 flex flex-col gap-2.5" data-model=${m.id}>
    <div class="flex flex-col sm:flex-row sm:items-center gap-3">
      <div class="flex-1 min-w-0">
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span class="text-sm font-medium break-words">${m.label}</span>
          ${m.roles.map((r) => html`<${Tag} key=${r} tone="accent">${r === kind.role ? 'In use' : ROLE_NAMES[r] || r}</${Tag}>`)}
        </div>
        <p class="text-xs text-muted mt-0.5 break-words">${facts.join(' · ')}${facts.length ? ' · ' : ''}${m.path
          ? html`<span class="font-mono break-all">${m.path}</span>`
          : html`<${ExternalLink} href=${'https://huggingface.co/' + m.repo} class="hover:text-fg hover:underline break-all">${m.repo}</${ExternalLink}>`}</p>
      </div>
      ${!running && html`<div class="flex items-center gap-1.5 shrink-0">
        ${ready && kind.role && !m.roles.includes(kind.role) && html`<${Button} kind="primary" disabled=${!!busy} onClick=${() => act('use', () => onAssign(kind.role, m))} busy=${busy === 'use'}>Use</${Button}>`}
        ${ready && !kind.role && html`<${UseMenu} m=${m} onAssign=${onAssign} />`}
        ${partial && html`<${Button} kind="primary" busy=${busy === 'resume'} onClick=${resume}>${failed ? 'Try again' : 'Continue'}</${Button}>`}
        ${m.state === 'problem' && html`<${Button} busy=${busy === 'resume'} onClick=${resume}>Check again</${Button}>`}
        ${ready && (m.load === 'loaded') && html`<${Button} kind="ghost" title="Free the memory it uses. It loads again when it is needed." aria-label=${`Unload ${m.label}`} busy=${busy === 'unload'} disabled=${!!busy} onClick=${() => act('unload', () => api.llamaUnloadModel(m.id))}>Unload</${Button}>`}
        <${IconButton} icon="trash" label=${`Remove ${m.label}`} disabled=${!!busy} onClick=${remove} />
      </div>`}
    </div>
    ${running && html`<${JobProgress} job=${job} speed=${speed[job.id]} onStop=${() => stopJob(job)} />`}
    ${(failed || m.problem) && !running && html`<p role="alert" class="text-xs text-bad break-words">${failed || m.problem}</p>`}
    ${partial && !failed && html`<p class="text-xs text-muted">Stopped at ${have}%. What arrived is kept.</p>`}
    ${ready && kind.id === 'llm' && html`<${ContextChoice} m=${m} machine=${machine} busy=${busy === 'context'} onPick=${(n) => act('context', () => api.llamaModelContext(m.id, n))} />`}
  </div>`;
}

// ContextChoice is how much a chat model reads at once, with what each
// choice costs in memory: the one setting worth showing for a model.
function ContextChoice({ m, machine, busy, onPick }) {
  const cost = (n) => (m.contextBytes > 0 ? ` · ${formatBytes(n * m.contextBytes)} of memory` : '');
  const limit = m.contextLimit || 131072;
  const steps = [16384, 32768, 65536, 131072, 262144].filter((n) => n <= limit
    && (!m.contextBytes || !machine.memoryBytes || n * m.contextBytes < machine.memoryBytes));
  const options = [{ value: '0', text: m.contextSet ? 'Automatic' : `Automatic · ${tokensText(m.context)}` }, ...steps.map((n) => ({ value: String(n), text: `${tokensText(n)} tokens${cost(n)}` }))];
  if (m.contextSet && !steps.includes(m.contextSet)) options.push({ value: String(m.contextSet), text: `${tokensText(m.contextSet)} tokens${cost(m.contextSet)}` });
  return html`<${Disclosure} label="Context">
    <div class="mt-2 flex flex-col gap-1.5 sm:max-w-sm">
      <${Select} label=${`Context of ${m.label}`} dense value=${String(m.contextSet || 0)} options=${options} disabled=${busy} onChange=${(v) => onPick(Number(v))} />
      <p class="text-xs text-faint">How much of a thread the model reads at once. NusaShell's own instructions and tools take about 14K of it. Changing it restarts llama.cpp.</p>
    </div>
  </${Disclosure}>`;
}

// PickRow is one suggested model.
function PickRow({ p }) {
  const [busy, setBusy] = useState(false);
  const install = async () => { setBusy(true); await installModel({ repo: p.repo, quant: p.quant, kind: p.kind, use: true }, p.label); setBusy(false); };
  return html`<div class="px-4 py-3.5 flex flex-col sm:flex-row sm:items-center gap-3">
    <div class="flex-1 min-w-0">
      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="text-sm font-medium">${p.label}</span>
        ${p.recommended && html`<${Tag} tone="ok">Recommended</${Tag}>`}
        <${FitTag} fit=${p.fit} />
      </div>
      <p class="text-xs text-muted mt-0.5">${[formatBytes(p.sizeBytes), p.languages, p.licence].filter(Boolean).join(' · ')} · <${ModelPage} repo=${p.page} /></p>
      ${p.limit && html`<p class="text-xs text-muted mt-1">${p.limit}</p>`}
      <p class="text-xs text-faint mt-1">${p.why ? p.why + ' ' : ''}${p.fit.reason}</p>
    </div>
    <${Button} kind=${p.recommended ? 'primary' : 'default'} class="self-start sm:self-auto" busy=${busy} aria-label=${`Install ${p.label}`} onClick=${install}>Install</${Button}>
  </div>`;
}

// ---------------- Hugging Face ----------------

const TYPING_MS = 400;

// HubSearch lists GGUF models from Hugging Face for this kind: the most
// downloaded first, or what the words typed find. Pages load on request, and
// the list opens only once it is asked for or scrolled to.
function HubSearch({ kind, data }) {
  const [text, setText] = useState('');
  const [query, setQuery] = useState('');
  const [st, setSt] = useState({ status: 'idle', items: [], next: '', error: '' });
  const [open, setOpen] = useState('');
  const box = useRef(null);
  const ctl = useRef(null);
  const read = async (cursor) => {
    ctl.current?.abort();
    const mine = new AbortController();
    ctl.current = mine;
    setSt((x) => (cursor ? { ...x, status: 'more', error: '' } : { status: 'loading', items: [], next: '', error: '' }));
    try {
      const r = await api.llamaSearch({ kind: kind.id, q: query, cursor }, mine.signal);
      setSt((x) => {
        const seen = new Set(cursor ? x.items.map((i) => i.id) : []);
        return { status: 'ready', items: [...(cursor ? x.items : []), ...r.items.filter((i) => !seen.has(i.id))], next: r.next, error: '' };
      });
    } catch (e) {
      if (!mine.signal.aborted) setSt((x) => ({ ...x, status: 'error', error: errorText(e) }));
    }
  };
  useEffect(() => {
    const t = setTimeout(() => setQuery(text.trim()), TYPING_MS);
    return () => clearTimeout(t);
  }, [text]);
  const [seen, setSeen] = useState(false);
  useEffect(() => {
    if (!globalThis.IntersectionObserver || !box.current) { setSeen(true); return undefined; }
    const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) setSeen(true); }, { rootMargin: '200px' });
    io.observe(box.current);
    return () => io.disconnect();
  }, []);
  useEffect(() => { if (seen) { setOpen(''); void read(''); } }, [seen, query, kind.id]);
  useEffect(() => () => ctl.current?.abort(), []);
  const rows = st.items;
  return html`<div ref=${box}><${Section} title="More on Hugging Face" desc="Any GGUF model can be installed, changed versions included. NusaShell only says when one is too heavy for this computer.">
    <div class="relative mb-3">
      <${Icon} name="search" size=${14} class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
      <${TextInput} class="pl-8 max-sm:h-10" type="search" value=${text} onInput=${(e) => setText(e.target.value)} placeholder="Search by name, or paste owner/name" aria-label=${`Search ${kind.label} models on Hugging Face`} autocapitalize="off" spellcheck="false" />
    </div>
    ${(st.status === 'idle' || st.status === 'loading') && html`<div class=${cx(boxCls, 'divide-y divide-line')} aria-busy="true">${[1, 2, 3].map((i) => html`<div key=${i} class="px-4 py-3.5"><div class="skeleton h-4 w-56 max-w-full rounded"></div><div class="skeleton h-3 w-40 rounded mt-2"></div></div>`)}</div>`}
    ${st.status === 'error' && !rows.length && html`<${ErrorBlock} title="Could not read Hugging Face" message=${st.error} onRetry=${() => read('')} />`}
    ${st.status === 'ready' && !rows.length && html`<${EmptyState} icon="search" title="No model found" desc=${query ? `Hugging Face has no GGUF ${kind.label.toLowerCase()} model for “${query}”. Paste a model’s full owner/name to reach one it does not list.` : 'Hugging Face lists no model of this kind right now.'} />`}
    ${rows.length > 0 && html`<div class=${cx(boxCls, 'divide-y divide-line')}>${rows.map((r) => html`<${RepoRow} key=${r.id} r=${r} kind=${kind} data=${data} open=${open === r.id} onToggle=${() => setOpen(open === r.id ? '' : r.id)} />`)}</div>`}
    ${st.status === 'error' && rows.length > 0 && html`<p role="alert" class="mt-2 text-xs text-bad">${st.error}</p>`}
    ${rows.length > 0 && st.next && html`<div class="mt-3 flex justify-center"><${Button} busy=${st.status === 'more'} onClick=${() => read(st.next)}>${st.status === 'error' ? 'Try again' : 'Show more'}</${Button}></div>`}
  </${Section}></div>`;
}

const count = (n) => new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(n || 0);
const params = (n) => (n > 0 ? `${count(n)} parameters` : '');

// RepoRow opens to the repository's versions: same model, different sizes.
function RepoRow({ r, kind, data, open, onToggle }) {
  const have = data.models.filter((m) => m.repo === r.id);
  return html`<div>
    <button type="button" aria-expanded=${open} onClick=${onToggle} class="w-full text-left px-4 py-3 flex items-center gap-3 hover:bg-hover">
      <span class="flex-1 min-w-0">
        <span class="block text-sm font-medium break-all">${r.id}</span>
        <span class="block text-xs text-muted mt-0.5">${[params(r.parameters), `${count(r.downloads)} downloads`, r.licence, r.updatedAt && !r.updatedAt.startsWith('0001') && `updated ${relTime(r.updatedAt)}`].filter(Boolean).join(' · ')}</span>
      </span>
      ${have.length > 0 && html`<${Tag} tone="accent">Installed</${Tag}>`}
      ${r.gated && html`<${Tag} tone="warn">Needs sign-in</${Tag}>`}
      <${Icon} name="chevronRight" size=${14} class=${cx('text-faint shrink-0 transition-transform', open && 'rotate-90')} />
    </button>
    ${open && html`<${Variants} repo=${r.id} kind=${kind} data=${data} />`}
  </div>`;
}

function Variants({ repo, kind, data }) {
  const [st, setSt] = useState({ status: 'loading', d: null, error: '', missing: false });
  const [busy, setBusy] = useState('');
  const ctl = useRef(null);
  const read = async () => {
    ctl.current?.abort();
    ctl.current = new AbortController();
    const { signal } = ctl.current;
    setSt({ status: 'loading', d: null, error: '', missing: false });
    try { setSt({ status: 'ready', d: await api.llamaRepo(repo, kind.id, signal), error: '', missing: false }); }
    catch (e) { if (!signal.aborted) setSt({ status: 'error', d: null, error: errorText(e), missing: e?.status === 404 }); }
  };
  useEffect(() => { void read(); return () => ctl.current?.abort(); }, [repo]);
  if (st.status === 'loading') return html`<div class="px-4 pb-4 flex items-center gap-2 text-sm text-muted" role="status"><${Spinner} /> Reading its versions</div>`;
  if (st.status === 'error') return html`<div class="px-4 pb-4"><${ErrorBlock} title=${st.missing ? 'This model is gone' : 'Could not read this model'} message=${st.error} onRetry=${st.missing ? undefined : read} /></div>`;
  const d = st.d;
  const install = async (v) => { setBusy(v.quant); await installModel({ repo, quant: v.quant, kind: kind.id, use: !!kind.role }, repo.split('/')[1]); setBusy(''); };
  // The version that suits this computer comes first; the rest wait behind
  // one line when there are many.
  const sorted = [...d.variants].sort((a, b) => Number(b.default) - Number(a.default));
  const few = sorted.length > 6 ? sorted.slice(0, 4) : sorted;
  const row = (v) => {
    const have = data.models.find((m) => m.repo === repo && m.id === v.installedId);
    return html`<div key=${v.quant} class="flex items-center gap-3 py-2">
      <div class="flex-1 min-w-0">
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1"><span class="text-sm font-mono break-all">${v.quant}</span><span class="text-xs text-muted">${formatBytes(v.sizeBytes)}</span>
          ${v.default && html`<${Tag} tone="ok">Suits this computer</${Tag}>`}<${FitTag} fit=${v.fit} /></div>
        ${(v.default || v.fit.level !== 'good') && html`<p class="text-xs text-faint mt-0.5">${v.fit.reason}</p>`}
      </div>
      ${have ? html`<span class="text-xs text-faint shrink-0">${have.state === 'ready' ? 'Installed' : 'On the list above'}</span>`
        : !d.gated && html`<${Button} kind=${v.default ? 'primary' : 'default'} busy=${busy === v.quant} disabled=${!!busy} aria-label=${`Install ${repo} ${v.quant}`} onClick=${() => install(v)}>Install</${Button}>`}
    </div>`;
  };
  return html`<div class="px-4 pb-4 flex flex-col gap-2">
    ${d.gated && html`<p class="text-sm text-warn">Its owner asks people to sign in to Hugging Face and accept terms first, which NusaShell cannot do. You can download the file yourself and add it below.</p>`}
    ${d.nonCommercial && html`<p class="text-sm text-warn">Its licence (${d.licence}) does not allow commercial use.</p>`}
    ${!d.variants.length ? html`<p class="text-sm text-muted">This repository holds no GGUF file llama.cpp can run.</p>`
      : html`<div class="divide-y divide-line">${few.map(row)}</div>
        ${few.length < sorted.length && html`<${Disclosure} label=${`${sorted.length - few.length} more versions`}><div class="divide-y divide-line">${sorted.slice(few.length).map(row)}</div></${Disclosure}>`}`}
    <p class="text-xs text-faint">${d.licence ? `Licence: ${d.licence}. ` : ''}<${ExternalLink} href=${'https://huggingface.co/' + repo} class="text-accent hover:underline">Read more on Hugging Face</${ExternalLink}></p>
  </div>`;
}

// ---------------- a file that is already here ----------------

function AddFile({ kind }) {
  const [path, setPath] = useState('');
  const [projector, setProjector] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const add = async (e) => {
    e.preventDefault();
    if (!path.trim() || busy) return;
    setBusy(true); setError('');
    try {
      noteJob(await api.llamaInstallModel({ path: path.trim(), projector: projector.trim(), use: !!kind.role }));
      await loadLlama();
      const added = llamaSnapshot().data?.models.find((m) => m.path === path.trim().replace(/^"|"$/g, ''));
      if (added && added.kind !== kind.id) toast(`${added.label} is on the ${kindOf(added.kind)?.label} tab.`);
      setPath(''); setProjector('');
    } catch (err) { setError(errorText(err)); }
    setBusy(false);
  };
  return html`<${Disclosure} label="Add a GGUF file from this computer">
    <form class=${cx(boxCls, 'mt-3 p-4 flex flex-col gap-3')} onSubmit=${add} noValidate>
      <label class="flex flex-col gap-1.5 text-sm"><span class="text-muted">File</span>
        <${TextInput} class="max-sm:h-10 font-mono" value=${path} invalid=${!!error} onInput=${(e) => { setPath(e.target.value); setError(''); }} placeholder="/home/you/models/model-Q4_K_M.gguf" autocapitalize="off" spellcheck="false" />
        <span class="text-xs text-faint">The file is used where it is, not copied. NusaShell reads what kind of model it is.</span></label>
      <label class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Second file, if the model has one (mmproj, for sound or images)</span>
        <${TextInput} class="max-sm:h-10 font-mono" value=${projector} onInput=${(e) => { setProjector(e.target.value); setError(''); }} placeholder="Optional" autocapitalize="off" spellcheck="false" /></label>
      ${error && html`<p role="alert" class="text-xs text-bad">${error}</p>`}
      <div><${Button} type="submit" kind="primary" busy=${busy} disabled=${!path.trim()}>Add</${Button}></div>
    </form>
  </${Disclosure}>`;
}

