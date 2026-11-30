// Settings workspace: providers, agents, application settings, tool
// catalog, and about/update. Global scope only — per-thread choices live in
// the composer.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, setPref, toast, emit, state, askConfirm } from '../lib/store.js';
import { api, errorText, setCsrf } from '../lib/api.js';
import { loadProviders, navigate, deleteAllRooms, loadBoss, bossHeartbeat } from '../lib/chat.js';
import { useSettingsDoc, getPath } from '../lib/settings.js';
import { ensureSkillsRoute, skillsRouteState, watchSkillsRoute } from '../lib/skills.js';
import { API_STYLES, AGGREGATORS, STYLE_SHORT, MODEL_TYPES, UNUSED_MODEL_TYPES, PROMPT_CACHE_TTLS, promptCacheTtlValue } from '../lib/providers.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, Dialog, Select, TabIntro, Tabs, Toggle, ErrorBlock, Spinner, fmtTokens } from './ui.js';
import { MenuButton } from './chat.js';
import { Agents } from './agents.js';
import { Channels } from './channels.js';
import { Automations } from './automations.js';
import { Watchers } from './watchers.js';
import { Memory } from './memory.js';
import { Skills } from './skills.js';
import { WebSearch } from './websearch.js';
import { McpServers, BrowserSetup, BrowserLogins } from './mcp.js';
import { Models } from './models.js';
import { Fusions } from './fusions.js';
import { Personas } from './personas.js';
import { Markdown } from './transcript.js';
import { settleInstall } from '../lib/install.js';

// SECTIONS are the settings pages, grouped as the settings sidebar shows
// them. The sidebar replaces the thread list while Settings is open. `also`
// names the other routes a page owns as its tabs: #/settings/agents is the
// Providers page on its ACP tab, so the nav and the header name Providers.
export const SECTION_GROUPS = [
  { label: 'Runtimes', items: [
    { id: 'providers', label: 'Providers', icon: 'server', desc: 'Model APIs and ACP agents', also: ['agents'] },
    { id: 'models', label: 'Models', icon: 'spark', desc: 'Text, image, video, audio roles' },
    { id: 'fusions', label: 'Fusions', icon: 'link', desc: 'Lead and sidekick pairs' },
  ] },
  { label: 'Capabilities', items: [
    { id: 'tools', label: 'Tools', icon: 'tool', desc: 'Browser, MCP servers, catalog' },
    { id: 'web', label: 'Web search', icon: 'globe', desc: 'Sources, keys, limits' },
    { id: 'memory', label: 'Memory', icon: 'layers', desc: 'What threads remember' },
    { id: 'skills', label: 'Skills', icon: 'file', desc: 'Who may change each skill' },
  ] },
  { label: 'Reach', items: [
    { id: 'channels', label: 'Channels', icon: 'message', desc: 'WhatsApp, Telegram' },
    { id: 'automations', label: 'Automations', icon: 'clock', desc: 'Scheduled prompts' },
  ] },
  { label: 'App', items: [
    { id: 'profile', label: 'Profile', icon: 'user', desc: 'You, and the assistant you want' },
    { id: 'personas', label: 'Personas', icon: 'compass', desc: 'How threads work: agent, creator, …' },
    { id: 'boss', label: 'NusaBoss', icon: 'shield', desc: 'Resident assistant, heartbeat' },
    { id: 'general', label: 'General', icon: 'sliders', desc: 'Appearance, limits, account' },
    { id: 'about', label: 'About', icon: 'info', desc: 'Version and updates' },
  ] },
];
const SECTIONS = SECTION_GROUPS.flatMap((g) => g.items);
const sectionOf = (id) => SECTIONS.find((x) => x.id === id || x.also?.includes(id)) || SECTIONS[0];

// The nav and the page share one answer: a server that has no skills route
// must not keep a row that opens an error.
function useSkillsRoute() {
  const [route, setRoute] = useState(skillsRouteState());
  useEffect(() => {
    setRoute(skillsRouteState());
    ensureSkillsRoute();
    return watchSkillsRoute(setRoute);
  }, []);
  return route;
}

// Skills has a row only once the server has answered for it. Until then the
// row is absent: a row that appears and then vanishes is worse than one that
// arrives a moment late.
function groupsFor(route) {
  if (route === 'offered') return SECTION_GROUPS;
  return SECTION_GROUPS.map((g) => ({ ...g, items: g.items.filter((item) => item.id !== 'skills') }));
}

// SettingsNav is the sidebar while Settings is open: back to the threads,
// then every settings page by group.
export function SettingsNav() {
  const s = useStore();
  const skillsRoute = useSkillsRoute();
  const current = sectionOf(s.route.section).id;
  return html`<nav aria-label="Settings" class="flex flex-col h-full w-full bg-panel">
    <div class="flex items-center gap-1 px-2 h-12 shrink-0">
      <a href=${s.returnTo || '#/'} class="flex items-center gap-2 h-8 px-2 rounded-lg text-muted hover:text-fg hover:bg-hover text-[13px]">
        <${Icon} name="chevronLeft" /> Back to threads
      </a>
    </div>
    <div class="px-4 pb-2 text-[15px] font-semibold">Settings</div>
    <div class="flex-1 min-h-0 overflow-y-auto px-2 pb-3">
      ${groupsFor(skillsRoute).map((g) => html`<div key=${g.label} class="mt-2">
        <div class="px-2.5 pt-2 pb-1 text-xs text-faint">${g.label}</div>
        <ul class="flex flex-col gap-px">${g.items.map((x) => html`<li key=${x.id}>
          <a href=${'#/settings/' + x.id} aria-current=${x.id === current ? 'page' : undefined}
            class=${cx('flex items-center gap-2.5 px-2.5 py-1.5 rounded-lg', x.id === current ? 'bg-hover text-fg' : 'text-muted hover:text-fg hover:bg-hover')}>
            <${Icon} name=${x.icon} size=${16} class=${x.id === current ? 'text-accent' : ''} />
            <span class="min-w-0"><span class="block text-[13px] leading-5">${x.label}</span>
              <span class="block text-[11px] text-faint truncate">${x.desc}</span></span>
          </a></li>`)}</ul>
      </div>`)}
    </div>
  </nav>`;
}

export function SettingsView() {
  const s = useStore();
  const skillsRoute = useSkillsRoute();
  const page = sectionOf(s.route.section);
  // The route itself when the page owns it as a tab, else the page's own.
  const section = page.also?.includes(s.route.section) ? s.route.section : page.id;
  const hidden = skillsRoute === 'missing' && section === 'skills';
  // A link to a page this server does not have lands on the first page,
  // not on an empty one. replaceState keeps Back from returning to the dead link.
  useEffect(() => {
    if (!hidden) return;
    const first = '#/settings/' + SECTIONS[0].id;
    history.replaceState(null, '', first);
    navigate(first);
  }, [hidden]);
  return html`<div class="flex flex-col h-full">
    <header class="flex items-center gap-1 h-12 px-2 sm:px-4 border-b border-line shrink-0">
      <${MenuButton} />
      <span class="text-muted">Settings</span>
      ${!hidden && html`<span class="text-faint mx-1">/</span><span class="font-medium">${page.label}</span>`}
    </header>
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-3xl px-4 sm:px-6 py-6 sm:py-8">
        ${(section === 'providers' || section === 'agents') && html`<${ProvidersPage} tab=${section} arg=${s.route.arg} />`}
        ${section === 'models' && html`<${Models} arg=${s.route.arg} />`}
        ${section === 'fusions' && html`<${Fusions} arg=${s.route.arg} />`}
        ${section === 'channels' && html`<${Channels} />`}
        ${section === 'automations' && html`<${Automations} arg=${s.route.arg} />`}
        ${section === 'memory' && html`<${Memory} />`}
        ${!hidden && section === 'skills' && html`<${Skills} />`}
        ${section === 'web' && html`<${WebSearch} />`}
        ${section === 'general' && html`<${General} />`}
        ${section === 'boss' && html`<${BossSettings} />`}
        ${section === 'profile' && html`<${Profile} />`}
        ${section === 'personas' && html`<${Personas} arg=${s.route.arg} />`}
        ${section === 'tools' && html`<${Tools} />`}
        ${section === 'about' && html`<${About} />`}
      </div>
    </div>
  </div>`;
}

function SectionTitle({ title, desc, action }) {
  return html`<div class="flex items-end justify-between gap-4 mb-4">
    <div><h2 class="text-[17px] font-semibold">${title}</h2>${desc && html`<p class="text-muted text-[13px] mt-0.5">${desc}</p>`}</div>
    ${action}
  </div>`;
}

function Card({ children, class: cls = '' }) {
  return html`<div class=${cx('rounded-xl border border-line bg-panel divide-y divide-line', cls)}>${children}</div>`;
}

function Row({ title, desc, children }) {
  return html`<div class="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-6 px-4 py-3.5">
    <div class="flex-1 min-w-0"><div class="text-[13px] font-medium">${title}</div>${desc && html`<div class="text-xs text-muted mt-0.5">${desc}</div>`}</div>
    <div class="sm:shrink-0 flex items-center gap-2">${children}</div>
  </div>`;
}

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

// ---------------- Providers ----------------

const KEY_STATE = {
  unset: ['No key', 'text-faint'],
  env: ['Env variable', 'text-ok'],
  vaulted: ['Key stored', 'text-ok'],
  broken: ['Key unresolved', 'text-bad'],
};

// The Providers page holds both ways a thread reaches a model: an API
// provider, or an ACP agent CLI. Each tab keeps its own route, so an editor
// opened at #/settings/agents/<id> opens over the ACP tab.
const PROVIDER_TABS = [
  { id: 'providers', label: 'API providers', icon: 'server', href: '#/settings/providers' },
  { id: 'agents', label: 'ACP agents', icon: 'bot', href: '#/settings/agents' },
];

function ProvidersPage({ tab, arg }) {
  return html`<div>
    <h2 class="text-[17px] font-semibold">Providers</h2>
    <p class="text-muted text-[13px] mt-0.5">Where threads get their models: an API you hold a key for, or an agent CLI on this machine.</p>
    <${Tabs} label="Provider kind" tabs=${PROVIDER_TABS} current=${tab} class="mt-4 mb-5" />
    ${tab === 'providers' ? html`<${Providers} arg=${arg} />` : html`<${Agents} arg=${arg} />`}
  </div>`;
}

function Providers({ arg }) {
  const s = useStore();
  const g = s.providers;
  const editing = arg === 'new' ? { isNew: true } : g.items.find((x) => x.id === arg);
  const close = () => navigate('#/settings/providers');
  return html`<div>
    <${TabIntro} desc="Models reached over an API, such as OpenRouter, OpenAI, or a local server. Keys are write-only — they never come back to the browser."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/providers/new')}><${Icon} name="plus" size=${14} /> Add provider</${Button}>`} />
    ${g.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map(() => html`<div class="skeleton h-[72px] rounded-xl"></div>`)}</div>`}
    ${g.status === 'error' && html`<${ErrorBlock} title="Could not load providers" message=${g.error} onRetry=${loadProviders} />`}
    ${g.status === 'ready' && !g.items.length && html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
      <p class="font-medium">No providers yet</p>
      <p class="text-muted text-[13px] mt-1">Add an OpenAI-compatible, Responses, Anthropic Messages, or Gemini endpoint to start chatting.</p>
      <${Button} class="mt-4" kind="primary" onClick=${() => navigate('#/settings/providers/new')}>Add provider</${Button}>
    </div>`}
    <div class="flex flex-col gap-2">
      ${g.items.map((x) => {
        const [kl, kc] = KEY_STATE[x.keyState] || ['', ''];
        const listed = x.models.filter((m) => m.listed !== false).length;
        return html`<button key=${x.id} type="button" onClick=${() => navigate('#/settings/providers/' + encodeURIComponent(x.id))}
          class="text-left rounded-xl border border-line bg-panel hover:bg-hover px-4 py-3 flex items-center gap-4">
          <div class="flex-1 min-w-0">
            <div class="flex items-center gap-2"><span class="font-medium truncate">${x.name || x.id}</span>
              ${x.name && x.name !== x.id && html`<span class="text-xs text-faint font-mono">${x.id}</span>`}
              ${x.broken && html`<span class="text-xs text-bad">broken</span>`}</div>
            <div class="text-xs text-muted truncate mt-0.5">${x.style} · ${x.endpoint}</div>
          </div>
          <div class="hidden sm:flex flex-col items-end text-xs gap-0.5">
            <span class=${kc}>${kl}</span><span class="text-faint">${listed} models</span>
          </div>
          <${Icon} name="chevronRight" class="text-faint" />
        </button>`;
      })}
    </div>
    ${arg && g.status === 'ready' && !editing && html`<${ErrorBlock} class="mt-4" title="Provider not found" message=${`No provider named “${arg}”.`} />`}
    <${ProviderDialog} key=${(arg || '') + (editing ? ':1' : ':0')} provider=${editing} onClose=${close} />
  </div>`;
}

function stripModel(m) {
  const { listed, ...rest } = m;
  // An empty or unknown token is not a declaration. Absent clears it.
  if (rest.promptCacheTtl !== '5m' && rest.promptCacheTtl !== '1h') delete rest.promptCacheTtl;
  return rest;
}

function ProviderDialog({ provider, onClose }) {
  const open = !!provider;
  const isNew = !!provider?.isNew;
  const [f, setF] = useState(() => ({
    id: provider?.id || '', name: provider?.name || '', style: provider?.style || 'completion',
    endpoint: provider?.endpoint || '', stream: provider?.stream ?? true, aggregator: provider?.aggregator || '', apiKey: '', clearKey: false,
  }));
  const [models, setModels] = useState(provider?.models || []);
  const [q, setQ] = useState('');
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [note, setNote] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));

  const idOk = /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(f.id);
  const valid = idOk && /^https?:\/\/\S+$/.test(f.endpoint);

  const save = async () => {
    setBusy('save'); setErr(''); setNote('');
    const doc = { name: f.name, style: f.style, endpoint: f.endpoint.trim(), stream: f.stream, aggregator: f.aggregator, models: models.map(stripModel) };
    if (f.clearKey) doc.apiKey = '';
    else if (f.apiKey) doc.apiKey = f.apiKey;
    try {
      const res = await api.saveProvider(f.id, doc);
      await loadProviders();
      const added = res.added?.length || 0;
      toast(`Saved ${res.name || res.id}${added ? ` · imported ${added} model${added === 1 ? '' : 's'}` : ''}.`);
      if (res.catalogError) toast('Saved, but the model catalog could not be fetched: ' + res.catalogError, 'error');
      onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  const refresh = async () => {
    setBusy('import'); setErr(''); setNote('');
    try {
      const res = await api.importModels(f.id);
      setModels(res.models);
      await loadProviders();
      setNote(res.catalogError ? 'Catalog fetch failed: ' + res.catalogError : `Imported ${res.added.length} new model${res.added.length === 1 ? '' : 's'}.`);
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  const remove = async () => {
    setBusy('delete'); setErr('');
    try {
      await api.deleteProvider(f.id);
      await loadProviders();
      toast(`Removed ${f.name || f.id}.`);
      onClose();
    } catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };

  const needle = q.trim().toLowerCase();
  const shown = models.filter((m) => !needle || m.id.toLowerCase().includes(needle) || (m.name || '').toLowerCase().includes(needle));
  const [kl, kc] = KEY_STATE[provider?.keyState] || KEY_STATE.unset;

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'Add provider' : `Edit ${provider?.name || provider?.id || ''}`}
    footer=${html`
      ${!isNew && html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!valid || !!busy} onClick=${save}>${isNew ? 'Add provider' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); if (valid) save(); }}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <div class="grid sm:grid-cols-2 gap-3">
        <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">ID</span>
          <input class=${inputCls} value=${f.id} disabled=${!isNew} onInput=${(e) => set('id')(e.target.value)} placeholder="openrouter" autofocus=${isNew} />
          ${isNew && f.id && !idOk && html`<span class="text-xs text-bad">Letters, digits, dot, dash, underscore.</span>`}
        </label>
        <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Display name</span>
          <input class=${inputCls} value=${f.name} onInput=${(e) => set('name')(e.target.value)} placeholder="Optional" />
        </label>
      </div>
      <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">API style</span>
        <${Select} label="API style" value=${f.style} options=${API_STYLES} onChange=${set('style')} />
      </label>
      <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Endpoint</span>
        <input class=${inputCls} value=${f.endpoint} onInput=${(e) => set('endpoint')(e.target.value)} placeholder="https://api.example.com/v1" inputmode="url" />
      </label>
      <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Aggregator</span>
        <${Select} label="Aggregator" value=${f.aggregator} options=${AGGREGATORS} onChange=${set('aggregator')} />
        <span class="text-xs text-faint">Choose the program when this endpoint is your own OmniRoute or 9router. Its image, video, and web search work differently from a direct provider.</span>
      </label>
      <div class="flex flex-col gap-1.5 text-[13px]">
        <div class="flex items-center justify-between"><span class="text-muted">API key</span>${!isNew && html`<span class=${cx('text-xs', kc)}>${kl}</span>`}</div>
        <input class=${inputCls} type="password" autocomplete="off" value=${f.apiKey} disabled=${f.clearKey}
          onInput=${(e) => set('apiKey')(e.target.value)} placeholder=${isNew ? 'Paste a key, or env:VAR_NAME' : 'Leave blank to keep the stored key'} />
        ${!isNew && provider?.keySet && html`<${Checkbox} checked=${f.clearKey} onChange=${set('clearKey')} class="text-xs text-muted">Remove the stored key on save</${Checkbox}>`}
      </div>
      <div class="flex items-center justify-between text-[13px]">
        <div><div>Stream responses</div><div class="text-xs text-muted">Turn off only for providers that reject streaming.</div></div>
        <${Toggle} label="Stream responses" checked=${f.stream} onChange=${set('stream')} />
      </div>

      <div class="flex flex-col gap-2 text-[13px]">
        <div class="flex items-center justify-between gap-2">
          <span class="text-muted">Models <span class="text-faint">(${models.length})</span></span>
          ${!isNew && html`<${Button} kind="ghost" busy=${busy === 'import'} disabled=${!!busy} onClick=${refresh}><${Icon} name="refresh" size=${14} /> Refresh from provider</${Button}>`}
        </div>
        ${note && html`<div class="text-xs text-muted">${note}</div>`}
        ${isNew && html`<p class="text-xs text-muted">Models are imported from the provider's catalog when you save.</p>`}
        <div class="flex gap-2">
          ${models.length > 0 && html`<input class=${inputCls} value=${q} onInput=${(e) => setQ(e.target.value)} placeholder="Filter models" />`}
          <${AddModel} models=${models} onAdd=${(id) => { setModels([...models, { id }]); setQ(id); }} />
        </div>
        ${models.length > 0 && html`<div class="rounded-lg border border-line max-h-[26rem] overflow-y-auto divide-y divide-line has-[[data-model-toggle][aria-expanded=true]]:max-h-none has-[[data-model-toggle][aria-expanded=true]]:overflow-visible">
          ${shown.map((m) => html`<${ModelRow} key=${m.id} model=${m} providerStyle=${f.style} providerId=${f.id}
            saved=${!isNew && (provider?.models || []).some((x) => x.id === m.id)}
            onChange=${(next) => setModels(models.map((x) => (x === m ? next : x)))}
            onRemove=${() => setModels(models.filter((x) => x !== m))} />`)}
          ${!shown.length && html`<div class="px-3 py-2 text-faint">No model matches.</div>`}
        </div>`}
        ${models.length > 0 && html`<p class="text-xs text-faint">Model and generation option changes apply when you save the provider.</p>`}
      </div>
    </form>
    <${Dialog} open=${confirmDelete} onClose=${() => setConfirmDelete(false)} title="Delete provider?"
      footer=${html`<${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}>
        <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>`}>
      <p class="text-muted">Removes ${f.name || f.id} and its stored key. Threads bound to it need another model before their next turn.</p>
    </${Dialog}>
  </${Dialog}>`;
}

function AddModel({ models, onAdd }) {
  const [open, setOpen] = useState(false);
  const [id, setId] = useState('');
  const dup = models.some((m) => m.id === id.trim());
  const add = () => { const v = id.trim(); if (!v || dup) return; onAdd(v); setId(''); setOpen(false); };
  if (!open) return html`<${Button} kind="ghost" onClick=${() => setOpen(true)}><${Icon} name="plus" size=${14} /> Add model</${Button}>`;
  return html`<div class="flex gap-2 shrink-0">
    <input class=${cx(inputCls, 'sm:w-48', dup && 'border-bad')} autofocus value=${id} placeholder="model id" aria-label="New model id"
      onInput=${(e) => setId(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } if (e.key === 'Escape') { e.stopPropagation(); setOpen(false); } }} />
    <${Button} onClick=${add} disabled=${!id.trim() || dup}>Add</${Button}>
  </div>`;
}

const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

// ModelRow: one catalog entry with an inline editor for the per-model
// overrides the provider document carries (API style pin, defaults, limits).
function ModelRow({ model: m, providerStyle, providerId, saved, onChange, onRemove }) {
  const [open, setOpen] = useState(false);
  const media = isMediaModel(m);
  const set = optionCount(m.mediaOptions);
  const put = (k, v) => {
    const next = { ...m };
    if (v === '' || v === undefined || v === null || Number.isNaN(v)) delete next[k]; else next[k] = v;
    onChange(next);
  };
  const num = (k, int) => (e) => {
    const t = e.target.value.trim();
    put(k, t === '' ? '' : int ? parseInt(t, 10) : parseFloat(t));
  };
  const field = (label, k, opts = {}) => html`<label class="flex flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <input class=${inputCls} inputmode=${opts.int ? 'numeric' : 'decimal'} value=${m[k] ?? ''} placeholder=${opts.ph || 'Provider default'}
      onChange=${num(k, opts.int)} />
  </label>`;
  return html`<div class=${cx(m.listed === false && !open && 'opacity-50')}>
    <div class="flex items-center gap-2 px-3 h-9">
      <button type="button" data-model-toggle onClick=${() => setOpen(!open)} aria-expanded=${open} class="flex-1 min-w-0 flex items-center gap-2 text-left">
        <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
        <span class="truncate">${m.name || m.id}${m.name && m.name !== m.id && html`<span class="ml-2 text-faint font-mono text-xs">${m.id}</span>`}</span>
      </button>
      ${m.style && m.style !== providerStyle && html`<span class="text-[11px] text-accent border border-accent/40 rounded px-1.5 shrink-0" title="Uses its own API style">${STYLE_SHORT[m.style]}</span>`}
      ${m.modelType && m.modelType !== 'text' && html`<span class="text-[11px] text-muted border border-line rounded px-1.5 shrink-0">${m.modelType}</span>`}
      ${set > 0 && html`<span class="hidden sm:inline text-[11px] text-muted border border-line rounded px-1.5 shrink-0">${set} option${set === 1 ? '' : 's'} set</span>`}
      ${m.listed === false && html`<span class="text-[11px] text-faint shrink-0" title="Not offered in the chat picker">hidden</span>`}
      ${m.contextWindow > 0 && html`<span class="text-xs text-faint shrink-0">${fmtTokens(m.contextWindow)}</span>`}
      <button type="button" aria-label=${'Remove ' + m.id} title="Remove from this provider"
        onClick=${onRemove} class="size-6 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover shrink-0">
        <${Icon} name="x" size=${13} /></button>
    </div>
    ${open && html`<div class="px-3 pb-3 pt-1 grid sm:grid-cols-2 gap-3 bg-bg/40">
      <label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">API style for this model</span>
        <${Select} label="API style for this model" value=${m.style || ''}
          options=${[{ value: '', text: `Same as provider (${STYLE_SHORT[providerStyle]})` }, ...API_STYLES]}
          onChange=${(v) => put('style', v)} />
        <span class="text-xs text-faint">Pin when this model only works on another protocol — e.g. GPT models on Responses, Claude on Messages.</span>
      </label>
      <label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">Model type</span>
        <${Select} label="Model type" value=${m.modelType || ''} options=${MODEL_TYPES} onChange=${(v) => put('modelType', v)} />
        <span class="text-xs text-faint">Imported from the provider's catalog when it declares one. The type decides where a model can be used — a type no role uses yet appears in no picker.</span>
        ${UNUSED_MODEL_TYPES.has(m.modelType) && html`<span class="text-xs text-faint">A model with this type stays out of every picker.</span>`}
      </label>
      <label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Display name</span>
        <input class=${inputCls} value=${m.name ?? ''} placeholder=${m.id} onChange=${(e) => put('name', e.target.value.trim())} />
      </label>
      ${media && html`<${MediaOptions} providerId=${providerId} saved=${saved} model=${m} onChange=${onChange} />`}
      ${!media && html`<label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">Prompt cache</span>
        <${Select} label="Prompt cache" value=${promptCacheTtlValue(m.promptCacheTtl)}
          options=${PROMPT_CACHE_TTLS} onChange=${(v) => put('promptCacheTtl', v)} />
        <span class="text-xs text-faint">Not declared, or 5m, or 1h. Anything else is not declared.</span>
      </label>
      <label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Default reasoning effort</span>
        <${Select} label="Default reasoning effort" value=${m.effort || 'default'}
          options=${[{ value: 'default', text: 'Provider default' }, ...EFFORTS.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) }))]}
          onChange=${(v) => put('effort', v === 'default' ? '' : v)} />
      </label>
      ${field('Context window (tokens)', 'contextWindow', { int: true, ph: 'Unknown' })}
      ${field('Max output tokens', 'maxOutputTokens', { int: true })}
      ${field('Temperature', 'temperature')}
      ${field('Top P', 'topP')}`}
    </div>`}
  </div>`;
}

// A media model is one whose type, or declared output, is image or video —
// the models generation options apply to. Text-generation fields do not.
const isMediaModel = (m) => m.modelType === 'image' || m.modelType === 'video'
  || (!m.modelType && (m.outputModalities || []).some((x) => x === 'image' || x === 'video'));

const optionCount = (mo) => !mo ? 0 : Object.keys(mo.options || {}).length
  + Object.values(mo.providerOptions || {}).reduce((n, set) => n + Object.keys(set).length, 0);

// optionAccepts mirrors the server's descriptor check, so the editor flags
// what a generation would refuse before anything is sent.
function optionAccepts(d, v) {
  switch (d.type) {
    case 'enum': return typeof v === 'string' && (d.values || []).includes(v);
    case 'boolean': return typeof v === 'boolean';
    case 'string': return typeof v === 'string' && new TextEncoder().encode(v).length <= (d.maxLength || 512);
    case 'integer': case 'number':
      return typeof v === 'number' && Number.isFinite(v) && (d.type !== 'integer' || Number.isInteger(v))
        && (d.min == null || v >= d.min) && (d.max == null || v <= d.max);
  }
  return false;
}

const showValue = (v) => (typeof v === 'string' ? `“${v}”` : String(v));

// MediaOptions edits an image or video model's generation defaults: the
// upstream the model is pinned to, options every request carries, and
// provider-specific options for the pinned upstream. Which options exist
// comes from the provider, read for the saved provider; a value the
// current selection does not take is shown for removal, because a
// generation with it set stops instead of sending something unchecked.
function MediaOptions({ providerId, saved, model: m, onChange }) {
  const mo = m.mediaOptions || {};
  const endpoint = mo.endpoint || '';
  const values = mo.options || {};
  const po = mo.providerOptions || {};
  const [caps, setCaps] = useState(null);
  const [phase, setPhase] = useState('loading'); // loading | ready | error
  const [err, setErr] = useState('');
  const [slow, setSlow] = useState(false);
  const flight = useRef(0);

  const load = async (refresh) => {
    const n = ++flight.current;
    setPhase('loading'); setErr(''); setSlow(false);
    const timer = setTimeout(() => { if (n === flight.current) setSlow(true); }, 2500);
    try {
      const res = await api.mediaCapabilities(providerId, m.id, endpoint, refresh);
      if (n === flight.current) { setCaps(res); setPhase('ready'); }
    } catch (e) {
      if (n === flight.current) { setErr(errorText(e)); setPhase('error'); }
    }
    clearTimeout(timer);
  };
  // A late answer for an earlier model or endpoint is dropped by the
  // flight counter; the draft is never touched by a read.
  useEffect(() => { if (saved) load(false); }, [providerId, m.id, endpoint, saved]);

  const write = (next) => {
    const clean = { endpoint: next.endpoint || '', options: next.options || {}, providerOptions: {} };
    for (const [slug, s] of Object.entries(next.providerOptions || {})) if (Object.keys(s).length) clean.providerOptions[slug] = s;
    const nm = { ...m };
    if (!clean.endpoint && !Object.keys(clean.options).length && !Object.keys(clean.providerOptions).length) delete nm.mediaOptions;
    else nm.mediaOptions = clean;
    onChange(nm);
  };
  const setValue = (layer, key, v) => {
    const next = { endpoint, options: { ...values }, providerOptions: { ...po } };
    const target = layer === 'options' ? next.options : (next.providerOptions[endpoint] = { ...(po[endpoint] || {}) });
    if (v === undefined) delete target[key]; else target[key] = v;
    write(next);
  };

  const kind = caps?.media === 'video' ? 'Video' : 'Image';
  const head = html`<div class="flex items-center justify-between gap-2">
    <div><div class="text-[13px]">Generation options</div>
      <div class="text-xs text-faint">Defaults for every ${kind.toLowerCase()} this model makes. Provider default sends nothing and lets the provider decide.</div></div>
    ${saved && html`<${Button} kind="ghost" busy=${phase === 'loading' && !!caps} disabled=${phase === 'loading'} onClick=${() => load(true)}><${Icon} name="refresh" size=${14} /> Refresh</${Button}>`}
  </div>`;

  if (!saved) {
    return html`<section class="sm:col-span-2 flex flex-col gap-2 border-t border-line pt-3">${head}
      <p class="text-xs text-muted">Save the provider first — generation options are read from the saved provider.</p></section>`;
  }
  if (!caps) {
    return html`<section class="sm:col-span-2 flex flex-col gap-2 border-t border-line pt-3" aria-busy=${phase === 'loading'}>${head}
      ${phase === 'loading' && html`<p class="text-xs text-muted flex items-center gap-2" role="status"><${Spinner} size=${12} />
        ${slow ? 'Still checking generation options. You can keep editing the model.' : 'Checking generation options…'}</p>`}
      ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check generation options: ${err}</span>
        <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}
    </section>`;
  }

  const pinnable = caps.endpoints.filter((e) => e.pinnable);
  const unpinnable = caps.endpoints.length - pinnable.length;
  const endpointOptions = [{ value: '', text: 'Automatic — provider chooses' },
    ...pinnable.map((e) => ({ value: e.slug, text: e.name && e.name !== e.slug ? `${e.name} · ${e.slug}` : e.slug }))];
  if (endpoint && !pinnable.some((e) => e.slug === endpoint)) endpointOptions.push({ value: endpoint, text: `${endpoint} — unavailable` });

  // Saved values the current selection does not take — an unknown key or a
  // value its descriptor refuses; generation stops on them.
  const refused = (ds, set, layer) => Object.entries(set).filter(([k, v]) => {
    const d = ds.find((x) => x.key === k);
    return !d || !optionAccepts(d, v);
  }).map(([k, v]) => ({ layer, key: k, v }));
  const stale = [
    ...refused(caps.options, values, 'options'),
    ...(endpoint ? refused(caps.providerOptions, po[endpoint] || {}, 'providerOptions') : []),
  ];
  const usable = (ds, set) => Object.fromEntries(Object.entries(set).filter(([k, v]) => {
    const d = ds.find((x) => x.key === k);
    return d && optionAccepts(d, v);
  }));
  const shownValues = usable(caps.options, values);
  const shownPO = usable(caps.providerOptions, po[endpoint] || {});
  const dormant = Object.entries(po).filter(([slug]) => slug !== endpoint);
  const stillLoading = phase === 'loading';

  return html`<section class="sm:col-span-2 flex flex-col gap-3 border-t border-line pt-3" aria-busy=${stillLoading}>
    ${head}
    ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check generation options: ${err}. Your values are kept.</span>
      <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}
    ${stillLoading && html`<p class="text-xs text-muted flex items-center gap-2" role="status"><${Spinner} size=${12} /> Checking generation options…</p>`}
    ${caps.status === 'unsupported' && html`<p class="text-xs text-muted">${caps.reason || 'This model reports no generation options.'} Provider defaults are used.</p>`}
    ${caps.status === 'endpoint_unavailable' && caps.aggregated && html`<p class="text-xs text-bad" role="alert">The upstream ${endpoint} no longer serves this model. Choose another, or Automatic.</p>`}
    ${caps.status === 'endpoint_unavailable' && !caps.aggregated && html`<div class="flex items-center gap-2 text-xs" role="alert">
      <span class="flex-1 text-bad [overflow-wrap:anywhere]">This model is pinned to upstream ${endpoint}, but this provider does not route between upstreams. Generation with this model stops until the pin is removed.</span>
      <${Button} kind="ghost" onClick=${() => write({ endpoint: '', options: values, providerOptions: po })}>Remove pin</${Button}>
    </div>`}

    ${caps.aggregated && (caps.endpoints.length > 0 || endpoint) && html`<label class="flex flex-col gap-1">
      <span class="text-xs text-muted">Generation endpoint</span>
      <${Select} label="Generation endpoint" value=${endpoint} options=${endpointOptions} disabled=${stillLoading}
        onChange=${(v) => write({ endpoint: v, options: values, providerOptions: po })} />
      <span class="text-xs text-faint">Provider-specific options need a fixed upstream; Automatic lets the provider route and sends only options every upstream takes.${unpinnable ? ` ${unpinnable} upstream${unpinnable === 1 ? '' : 's'} cannot be pinned.` : ''}</span>
    </label>`}

    ${caps.options.length > 0 && html`<fieldset class="flex flex-col gap-2" disabled=${stillLoading}>
      <legend class="text-xs text-muted mb-1">${kind} settings</legend>
      <div class="grid sm:grid-cols-2 gap-3">
        ${caps.options.map((d) => html`<${OptionControl} key=${'o:' + endpoint + ':' + d.key} d=${d} value=${shownValues[d.key]} onSet=${(v) => setValue('options', d.key, v)} />`)}
      </div>
    </fieldset>`}

    ${caps.aggregated && html`<fieldset class="flex flex-col gap-2" disabled=${stillLoading}>
      <legend class="text-xs text-muted mb-1">Provider-specific options</legend>
      ${!endpoint && html`<p class="text-xs text-faint">Choose a generation endpoint to set options only that upstream takes.</p>`}
      ${endpoint && caps.providerOptions.length === 0 && caps.status === 'ready' && html`<p class="text-xs text-faint">${endpoint} takes no provider-specific option NusaShell can send.</p>`}
      ${endpoint && caps.providerOptions.length > 0 && html`<div class="grid sm:grid-cols-2 gap-3">
        ${caps.providerOptions.map((d) => html`<${OptionControl} key=${'p:' + endpoint + ':' + d.key} d=${d} value=${shownPO[d.key]} onSet=${(v) => setValue('providerOptions', d.key, v)} />`)}
      </div>`}
      ${caps.unavailable.length > 0 && html`<details class="text-xs text-faint">
        <summary class="cursor-pointer">Not offered (${caps.unavailable.length})</summary>
        <ul class="mt-1 flex flex-col gap-0.5">${caps.unavailable.map((u) => html`<li class="[overflow-wrap:anywhere]"><span class="font-mono">${u.key}</span> — ${u.reason}</li>`)}</ul>
      </details>`}
    </fieldset>`}

    ${stale.length > 0 && !stillLoading && html`<div class="flex flex-col gap-1.5 rounded-lg border border-bad/40 p-2" role="alert">
      <div class="text-xs text-bad">Needs attention — ${endpoint ? `upstream ${endpoint}` : caps.aggregated ? 'Automatic' : 'this model'} does not take these saved options. Generation with this model stops until they are removed.</div>
      ${stale.map((x) => html`<div class="flex items-center gap-2 text-xs">
        <span class="flex-1 font-mono [overflow-wrap:anywhere]">${x.key} = ${showValue(x.v)}</span>
        <${Button} kind="ghost" onClick=${() => setValue(x.layer, x.key, undefined)}>Remove</${Button}>
      </div>`)}
    </div>`}
    ${dormant.length > 0 && html`<p class="text-xs text-faint">Saved for ${dormant.map(([slug, s]) => `${slug} (${Object.keys(s).length})`).join(', ')} — ${caps.aggregated ? `not sent while ${endpoint || 'Automatic'} is selected` : 'not sent, because this provider does not route between upstreams'}.</p>`}
  </section>`;
}

// OptionControl renders one typed option. Empty is the provider default:
// the key is left out of the request, which is not the same as sending a
// value such as "auto" or false.
function OptionControl({ d, value, onSet }) {
  const [text, setText] = useState(value === undefined ? '' : String(value));
  const [bad, setBad] = useState('');
  useEffect(() => { setText(value === undefined ? '' : String(value)); setBad(''); }, [value]);
  const help = html`${d.description && html`<span class="text-xs text-faint">${d.description}</span>`}
    ${d.warning && html`<span class="text-xs text-warn">${d.warning}</span>`}`;
  const label = d.label || d.key;
  if (d.type === 'enum' || d.type === 'boolean') {
    const opts = d.type === 'enum'
      ? [{ value: '', text: 'Provider default (omit)' }, ...d.values.map((v) => ({ value: v, text: v === 'auto' ? 'Auto (send auto)' : v }))]
      : [{ value: '', text: 'Provider default (omit)' }, { value: 'true', text: 'On (send true)' }, { value: 'false', text: 'Off (send false)' }];
    const cur = value === undefined ? '' : String(value);
    return html`<label class="flex flex-col gap-1">
      <span class="text-xs text-muted">${label}</span>
      <${Select} label=${label} value=${cur} options=${opts}
        onChange=${(v) => onSet(v === '' ? undefined : d.type === 'boolean' ? v === 'true' : v)} />
      ${help}
    </label>`;
  }
  const numeric = d.type === 'integer' || d.type === 'number';
  const commit = () => {
    const t = numeric ? text.trim() : text;
    if (t === '') { setBad(''); onSet(undefined); return; }
    if (!numeric) {
      if (d.maxLength && new TextEncoder().encode(t).length > d.maxLength) { setBad(`At most ${d.maxLength} bytes.`); return; }
      setBad(''); onSet(t); return;
    }
    const n = Number(t);
    if (!Number.isFinite(n)) { setBad('Enter a number.'); return; }
    if (d.type === 'integer' && !Number.isInteger(n)) { setBad('Enter a whole number.'); return; }
    if ((d.min != null && n < d.min) || (d.max != null && n > d.max)) { setBad(`Enter a value from ${d.min ?? '−∞'} to ${d.max ?? '∞'}.`); return; }
    setBad(''); onSet(n);
  };
  const range = numeric && (d.min != null || d.max != null) ? ` (${d.min ?? '−∞'}–${d.max ?? '∞'})` : '';
  return html`<label class="flex flex-col gap-1">
    <span class="text-xs text-muted">${label}${range}</span>
    <input class=${cx(inputCls, bad && 'border-bad')} value=${text} placeholder="Provider default" inputmode=${numeric ? (d.type === 'integer' ? 'numeric' : 'decimal') : 'text'}
      aria-invalid=${!!bad} onInput=${(e) => setText(e.target.value)} onChange=${commit} />
    ${bad && html`<span class="text-xs text-bad">${bad}</span>`}
    ${help}
  </label>`;
}

// ---------------- General ----------------

const FIELDS = [
  { group: 'Conversation', note: 'Applies to the next turn.', items: [
    { key: 'conversation.max_turn_steps', label: 'Max steps per turn', desc: 'Model calls one turn may make before it stops.', type: 'int' },
    { key: 'conversation.compact_budget_pct', label: 'Auto-compact threshold', desc: 'Percent of the context window that triggers compaction.', type: 'int', suffix: '%' },
    { key: 'conversation.compact_keep_tail', label: 'Messages kept on compaction', desc: 'Most recent messages left verbatim.', type: 'int' },
    { key: 'conversation.mailbox_cap', label: 'Room queue size', desc: 'Pending jobs a thread may hold.', type: 'int' },
    { key: 'conversation.prompt_cache_ttl', label: 'Prompt cache TTL', desc: 'Empty is off. 5m or 1h is kept. Anything else is refused.', type: 'text' },
  ] },
  { group: 'Agents', note: 'Checked every minute.', items: [
    { key: 'agents.idle_timeout', label: 'Stop idle agents after', desc: 'How long an agent may run no turn before it stops; the next message starts it again. At least 1m, e.g. 5m. Agents set to start with the server stay.', type: 'duration' },
  ] },
  { group: 'Provider network', note: 'Applies after restart.', items: [
    { key: 'service.header_timeout', label: 'First-byte timeout', desc: 'How long to wait for a provider to start answering, e.g. 2m.', type: 'duration' },
    { key: 'service.idle_timeout', label: 'Stream idle timeout', desc: 'Longest silence allowed mid-stream, e.g. 90s.', type: 'duration' },
  ] },
  { group: 'Server', note: 'Applies after restart. For LAN access, listen on a LAN interface and add its IP to Allowed host names.', items: [
    { key: 'server.port', label: 'Port', desc: 'Port for the web UI and API.', type: 'int' },
    { key: 'server.bind', label: 'Listen address', desc: 'IP to bind. Use 127.0.0.1 for this device, or the server\'s LAN IP (0.0.0.0 listens on all IPv4 interfaces).', type: 'text' },
    { key: 'server.hosts', label: 'Allowed host names', desc: 'Accepted browser host names or IPs, comma-separated without ports. Does not open a listener.', type: 'list' },
    { key: 'server.public_url', label: 'Public URL', desc: 'The URL the outside world opens this server at (a reverse proxy\'s address). Does not open a listener; serve --open prefers it.', type: 'text' },
  ] },
  { group: 'Logs', note: 'Applies after restart.', items: [
    { key: 'log.max_lines', label: 'Lines per log file', type: 'int' },
    { key: 'log.max_files', label: 'Log files kept', type: 'int' },
  ] },
];


function SettingField({ field, value, onSaved }) {
  const show = (v) => (field.type === 'list' ? (v || []).join(', ') : v ?? '');
  const [text, setText] = useState(show(value));
  const [st, setSt] = useState({ s: 'idle' });
  useEffect(() => setText(show(value)), [JSON.stringify(value)]);
  const save = async (e) => {
    // The box holds the commit. Reading it here keeps a keypress that lands
    // before the typed state has rendered from saving the previous value.
    const raw = e?.target && typeof e.target.value === 'string' ? e.target.value : text;
    if (raw !== text) setText(raw);
    if (raw === show(value)) return;
    let v = raw.trim();
    if (field.type === 'int') {
      if (!/^\d+$/.test(v)) { setSt({ s: 'error', m: 'Enter a whole number.' }); return; }
      v = Number(v);
    } else if (field.type === 'list') v = v.split(',').map((x) => x.trim()).filter(Boolean);
    setSt({ s: 'saving' });
    try {
      onSaved(await api.setSetting(field.key, v));
      setSt({ s: 'saved' });
      setTimeout(() => setSt((x) => (x.s === 'saved' ? { s: 'idle' } : x)), 1500);
    } catch (e) { setSt({ s: 'error', m: errorText(e) }); }
  };
  return html`<${Row} title=${field.label} desc=${field.desc}>
    <div class="flex flex-col items-stretch sm:items-end gap-1 w-full sm:w-auto">
      <div class="flex items-center gap-2">
        <input class=${cx(inputCls, field.type === 'list' || field.type === 'text' ? 'sm:w-64' : 'sm:w-32', st.s === 'error' && 'border-bad')} value=${text}
          inputmode=${field.type === 'int' ? 'numeric' : undefined} aria-label=${field.label}
          spellcheck=${field.key === 'server.bind' ? false : undefined} autocapitalize=${field.key === 'server.bind' ? 'none' : undefined}
          onInput=${(e) => setText(e.target.value)} onBlur=${save}
          onKeyDown=${(e) => { if (e.key !== 'Enter') return; e.preventDefault(); save(e); }} />
        <span class="w-4 flex justify-center">
          ${st.s === 'saving' && html`<${Spinner} size=${13} />`}
          ${st.s === 'saved' && html`<${Icon} name="check" size=${14} class="text-ok" />`}
        </span>
      </div>
      ${st.s === 'error' && html`<span class="text-xs text-bad max-w-72">${st.m}</span>`}
    </div>
  </${Row}>`;
}

// PasswordDialog sets or changes the owner password. The server ends every
// other session and hands this page a new one.
function PasswordDialog({ hasPassword, onClose }) {
  const [f, setF] = useState({ current: '', next: '', again: '' });
  const [st, setSt] = useState({ busy: false, error: '' });
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value });
  const mismatch = f.again && f.next !== f.again;
  const submit = async (e) => {
    e.preventDefault();
    if (f.next !== f.again) { setSt({ busy: false, error: 'The new passwords do not match.' }); return; }
    setSt({ busy: true, error: '' });
    try {
      const res = await api.changePassword(f.current, f.next);
      if (res?.csrfToken) setCsrf(res.csrfToken);
      state.auth.hasPassword = true;
      emit();
      toast(hasPassword ? 'Password changed. Other browsers were logged out.' : 'Password set.');
      onClose();
    } catch (err) {
      setSt({ busy: false, error: errorText(err) });
    }
  };
  const field = (k, label, auto, autofocus) => html`<label class="flex flex-col gap-1.5 text-[13px]">
    <span class="text-muted">${label}</span>
    <input type="password" class=${inputCls} value=${f[k]} onInput=${set(k)} autocomplete=${auto} autofocus=${autofocus} required />
  </label>`;
  return html`<${Dialog} open title=${hasPassword ? 'Change password' : 'Set password'} onClose=${onClose} class="w-[min(420px,calc(100vw-24px))]">
    <form class="flex flex-col gap-3" onSubmit=${submit} noValidate>
      ${hasPassword && field('current', 'Current password', 'current-password', true)}
      ${field('next', 'New password', 'new-password', !hasPassword)}
      ${field('again', 'Repeat the new password', 'new-password', false)}
      ${(st.error || mismatch) && html`<p role="alert" class="text-[13px] text-bad">${st.error || 'The new passwords do not match.'}</p>`}
      <div class="flex justify-end gap-2 pt-1">
        <${Button} kind="ghost" type="button" onClick=${onClose}>Cancel</${Button}>
        <${Button} kind="primary" type="submit" busy=${st.busy}
          disabled=${!f.next || !f.again || mismatch || (hasPassword && !f.current)}>${hasPassword ? 'Change password' : 'Set password'}</${Button}>
      </div>
    </form>
  </${Dialog}>`;
}

function General() {
  const s = useStore();
  const [pwOpen, setPwOpen] = useState(false);
  const [doc, { reload, saved }] = useSettingsDoc();
  return html`<div class="flex flex-col gap-8">
    <section>
      <${SectionTitle} title="Account" desc=${s.auth.required
        ? 'This server asks for the owner password.'
        : 'Logins are off while only this machine can reach the server. The password is asked once the server is reachable from the network.'} />
      <${Card}>
        <${Row} title="Password" desc=${s.auth.hasPassword ? 'Changing it logs out every other browser.' : 'No password is set yet.'}>
          <${Button} onClick=${() => setPwOpen(true)}>${s.auth.hasPassword ? 'Change password' : 'Set password'}</${Button}>
        </${Row}>
        ${s.auth.required && html`<${Row} title="Session" desc="Logging out ends this browser's session.">
          <${Button} onClick=${async () => { try { await api.logout(); } catch { /* the cookie may already be gone */ } location.reload(); }}>Log out</${Button}>
        </${Row}>`}
      </${Card}>
      ${pwOpen && html`<${PasswordDialog} hasPassword=${s.auth.hasPassword} onClose=${() => setPwOpen(false)} />`}
    </section>
    <section>
      <${SectionTitle} title="Appearance" desc="Stored in this browser only." />
      <${Card}>
        <${Row} title="Theme">
          <${Select} label="Theme" class="w-40" value=${s.prefs.theme}
            options=${[{ value: 'system', text: 'System' }, { value: 'dark', text: 'Dark' }, { value: 'light', text: 'Light' }]}
            onChange=${(v) => setPref('theme', v)} />
        </${Row}>
        <${Row} title="Interface font" desc="Code and terminals keep their monospace font.">
          <${Select} label="Interface font" class="w-48" value=${s.prefs.font || ''}
            options=${[{ value: '', text: 'System default' }, { value: 'inter', text: 'Inter' }, { value: 'serif', text: 'Tinos (serif)' }]}
            onChange=${(v) => setPref('font', v)} />
        </${Row}>
      </${Card}>
    </section>
    ${doc.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-40 rounded-xl"></div></div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} />`}
    ${doc.status === 'ready' && html`<${Notifications} on=${getPath(doc.d, 'notifications.desktop') !== 'off'} onSaved=${saved} />`}
    ${doc.status === 'ready' && FIELDS.map((g) => html`<section key=${g.group}>
      <${SectionTitle} title=${g.group} desc=${g.note} />
      <${Card}>${g.items.map((f) => html`<${SettingField} key=${f.key} field=${f} value=${getPath(doc.d, f.key)} onSaved=${saved} />`)}</${Card}>
    </section>`)}
    <${DeleteAllData} />
  </div>`;
}

// DeleteAllData purges every thread and its files — uploads, page picks,
// browser recordings, saved views — after the owner types DELETE. A
// failed purge reports honestly; nothing local is cleared on error.
function DeleteAllData() {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const [st, setSt] = useState({ busy: false, error: '' });
  const run = async () => {
    setSt({ busy: true, error: '' });
    try {
      const res = await deleteAllRooms();
      setOpen(false);
      setText('');
      setSt({ busy: false, error: '' });
      toast(`Deleted ${res.deleted} threads and their files.`);
    } catch (e) {
      setSt({ busy: false, error: errorText(e) });
    }
  };
  return html`<section>
    <${SectionTitle} title="Data" desc="Deleting threads removes their history, uploads, page marks, browser recordings, and saved views — everywhere, permanently." />
    <${Card}>
      <${Row} title="Delete all threads" desc="Every conversation and its artifacts. Running turns are cancelled first.">
        <${Button} kind="danger" onClick=${() => setOpen(true)}>Delete all…</${Button}>
      </${Row}>
    </${Card}>
    ${open && html`<${Dialog} open title="Delete all threads?" onClose=${() => !st.busy && setOpen(false)} class="w-[min(420px,calc(100vw-24px))]">
      <div class="flex flex-col gap-3">
        <p class="text-[13px] text-muted">This deletes every thread, its history, uploads, page marks, browser recordings, and saved views. There is no undo.</p>
        <label class="flex flex-col gap-1.5 text-[13px]">
          <span class="text-muted">Type <code class="font-mono">DELETE</code> to confirm.</span>
          <input class=${inputCls} value=${text} onInput=${(e) => setText(e.target.value)} autocomplete="off" spellcheck=${false} autofocus />
        </label>
        ${st.error && html`<p role="alert" class="text-[13px] text-bad">${st.error}</p>`}
        <div class="flex justify-end gap-2 pt-1">
          <${Button} kind="ghost" type="button" onClick=${() => setOpen(false)} disabled=${st.busy}>Cancel</${Button}>
          <${Button} kind="danger" type="button" busy=${st.busy} disabled=${text !== 'DELETE' || st.busy} onClick=${run}>Delete all</${Button}>
        </div>
      </div>
    </${Dialog}>`}
  </section>`;
}

// ---------------- NusaBoss ----------------

const BOSS_DELIVERY = {
  sent: ['Sent', 'text-ok'],
  pending: ['Retrying', 'text-muted'],
  sending: ['Sending', 'text-muted'],
  failed: ['Not delivered', 'text-bad'],
  unknown: ['Unconfirmed', 'text-warn'],
};

const BOSS_SOURCE = {
  watching: ['Watching', 'text-ok'],
  limited: ['Partly', 'text-warn'],
  unavailable: ['Not available', 'text-faint'],
};

const SOURCE_DESC = {
  disk: 'Urgent below 1 GiB or 2% free — NusaBoss is told at once.',
  crash: 'A process killed for memory, or one crashing 3 times in 10 minutes, is urgent; other crashes wait for the next heartbeat.',
  turns: 'NusaBoss is told once a runtime or an automation keeps failing; if NusaBoss itself fails, NusaShell messages you directly.',
};

// PROFILE_FILES are the two files the Profile page edits, soul first: who the
// assistant is frames how it reads who the owner is.
const PROFILE_FILES = [
  { key: 'soul', file: 'soul.md', title: 'Your assistant', desc: 'Its voice, tone, manner, and character.',
    placeholder: 'Tone: casual and warm, straight to the point\nLanguage: Indonesian in chat, English for code\nAvoid: emoji, long preambles, repeating my question back' },
  { key: 'user', file: 'user.md', title: 'You', desc: 'Who you are, how you work, what you prefer.',
    placeholder: 'Name: Sam — call me Sam\nWork: product designer at a small studio\nHours: 09:00–18:00; only urgent things at night\nPrefer: short answers; show a command before running it' },
];

const byteLength = (s) => new TextEncoder().encode(s.trim()).length;

// Profile is the owner's user.md and soul.md: every thread reads them —
// harness threads, agents, and NusaBoss — and only the owner changes them.
function Profile() {
  const [load, setLoad] = useState({ status: 'loading' });
  const [drafts, setDrafts] = useState({});
  const [busy, setBusy] = useState('');
  const fetchProfile = async () => {
    setLoad({ status: 'loading' });
    try { setLoad({ status: 'ready', doc: await api.profile() }); } catch (e) { setLoad({ status: 'error', error: errorText(e) }); }
  };
  useEffect(() => { fetchProfile(); }, []);
  const doc = load.doc;
  const save = async (key) => {
    setBusy(key);
    try {
      const next = await api.saveProfile({ [key]: drafts[key] });
      setLoad({ status: 'ready', doc: next });
      setDrafts((d) => ({ ...d, [key]: undefined }));
      toast('Saved. Every thread reads it from the next message.');
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  return html`<div class="flex flex-col gap-8">
    <${SectionTitle} title="Profile" desc="Who you are, and the assistant you want. Every thread reads both — threads on a provider, agents, and NusaBoss — from its next message. Only you change them; the assistant suggests, it never edits." />
    ${load.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-40 rounded-xl"></div></div>`}
    ${load.status === 'error' && html`<${ErrorBlock} title="Could not load your profile" message=${load.error} onRetry=${fetchProfile} />`}
    ${doc && PROFILE_FILES.map((f) => {
      const value = drafts[f.key] ?? doc[f.key];
      const size = byteLength(value);
      const over = size > doc.maxBytes;
      const dirty = drafts[f.key] !== undefined && drafts[f.key].trim() !== doc[f.key];
      const clipped = doc.clipped.includes(f.file);
      return html`<section key=${f.key}>
        <${SectionTitle} title=${html`${f.title} <span class="font-mono text-[12px] font-normal text-faint">${f.file}</span>`} desc=${f.desc} />
        <div class="flex flex-col gap-2">
          ${clipped && html`<p class="text-[12px] text-warn">This file is longer than ${fmtKiB(doc.maxBytes)}: threads read only its beginning. Shorten it here to save the whole of it.</p>`}
          <textarea class="rounded-xl bg-raised border border-line px-3 py-2.5 text-[13px] font-mono leading-relaxed outline-none focus:border-accent w-full min-h-40"
            rows="8" value=${value} placeholder=${f.placeholder} aria-label=${f.file}
            onInput=${(e) => { const v = e.target.value; setDrafts((d) => ({ ...d, [f.key]: v })); }}></textarea>
          <div class="flex items-center justify-between gap-3">
            <span class=${cx('text-[12px]', over ? 'text-bad' : 'text-faint')}>${over ? `Too long: ${fmtKiB(size)} of ${fmtKiB(doc.maxBytes)}` : `${fmtKiB(size)} of ${fmtKiB(doc.maxBytes)}`}${!value.trim() ? ' · not written yet' : ''}</span>
            <div class="flex items-center gap-2">
              ${dirty && html`<${Button} kind="ghost" disabled=${busy === f.key} onClick=${() => setDrafts((d) => ({ ...d, [f.key]: undefined }))}>Discard</${Button}>`}
              <${Button} kind="primary" busy=${busy === f.key} disabled=${!dirty || over} onClick=${() => save(f.key)}>Save</${Button}>
            </div>
          </div>
        </div>
      </section>`;
    })}
    ${doc && html`<p class="text-[12px] text-faint">Both are plain Markdown files in <span class="font-mono break-all">${doc.dir}</span> — edit them by hand if you prefer; threads pick up the change from their next message. Your time zone is read from this machine.</p>`}
  </div>`;
}

const fmtKiB = (n) => (n < 1024 ? `${n} B` : `${(n / 1024).toFixed(1)} KiB`);

// BossSettings is NusaBoss's page: where it works, how often it checks in,
// and where its reports went. The assistant itself is permanent, so there is
// nothing to create or remove here.
function BossSettings() {
  const s = useStore();
  const [doc, { reload, saved }] = useSettingsDoc();
  const [busy, setBusy] = useState('');
  useEffect(() => { loadBoss(); }, []);
  const b = s.boss;
  const hb = b?.heartbeat || {};
  const afterSave = (d) => { saved(d); loadBoss(); };
  const toggle = async (v) => {
    setBusy('toggle');
    try { afterSave(await api.setSetting('boss.heartbeat', v ? 'on' : 'off')); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const check = async () => {
    setBusy('check');
    try {
      const how = await bossHeartbeat();
      toast(how === 'dropped' ? 'NusaBoss is busy — this check was skipped.' : 'NusaBoss is checking now.');
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const last = hb.lastAt
    ? `${new Date(hb.lastAt).toLocaleString()} — ${({ ran: 'checked', skipped_busy: 'skipped, it was busy', failed: 'failed' })[hb.lastOutcome] || hb.lastOutcome}${hb.lastError ? ': ' + hb.lastError : ''}`
    : 'No check yet.';
  return html`<div class="flex flex-col gap-8">
    <section>
      <${SectionTitle} title="NusaBoss" desc="Your resident assistant: one permanent thread that watches over this NusaShell and reports what needs you. It can be cleared or compacted, never deleted."
        action=${b?.conversationId && html`<a href=${'#/c/' + encodeURIComponent(b.conversationId)}
          class="inline-flex items-center gap-1.5 h-8 px-3 rounded-lg border border-line bg-raised text-[13px] hover:bg-hover shrink-0"><${Icon} name="message" size=${14} /> Open</a>`} />
    </section>
    ${doc.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-32 rounded-xl"></div></div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} />`}
    ${doc.status === 'ready' && html`<section>
      <${SectionTitle} title="Workspace" desc="Applies the next time NusaBoss is idle." />
      <${Card}>
        <${SettingField} field=${{ key: 'boss.workspace', label: 'Folder', desc: 'Where NusaBoss works. ~ is your home folder; the folder is created if missing.', type: 'text' }}
          value=${getPath(doc.d, 'boss.workspace')} onSaved=${afterSave} />
        ${b?.workspace && html`<${Row} title="Resolved path" desc=${b.workspaceError || 'The folder its turns run in.'}>
          <span class=${cx('font-mono text-[12px] break-all', b.workspaceError ? 'text-bad' : 'text-muted')}>${b.workspace}</span>
        </${Row}>`}
      </${Card}>
    </section>
    <section>
      <${SectionTitle} title="Heartbeat" desc="A scheduled check for what raises no alert of its own — stuck threads, automations that did not run, tightening resources. A check due while NusaBoss is working is skipped, not queued." />
      <${Card}>
        <${Row} title="Check in on its own" desc=${hb.on && hb.nextAt ? 'Next check at ' + new Date(hb.nextAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) + '.' : 'Each check is one model turn in the NusaBoss thread.'}>
          <${Toggle} checked=${getPath(doc.d, 'boss.heartbeat') !== 'off'} disabled=${busy === 'toggle'} onChange=${toggle} label="Heartbeat" />
        </${Row}>
        <${SettingField} field=${{ key: 'boss.heartbeat_interval', label: 'Every', desc: 'Time between checks, at least 5m, e.g. 30m or 1h.', type: 'duration' }}
          value=${getPath(doc.d, 'boss.heartbeat_interval')} onSaved=${afterSave} />
        <${Row} title="Last check" desc=${last}>
          <${Button} busy=${busy === 'check'} disabled=${!b?.conversationId} onClick=${check}><${Icon} name="refresh" size=${13} /> Check now</${Button}>
        </${Row}>
      </${Card}>
    </section>`}
    <section>
      <${SectionTitle} title="Watching" desc="What NusaShell itself watches and reports to NusaBoss." />
      <${Card}>
        ${!b && s.bossLoad?.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load NusaBoss" message=${s.bossLoad.error} onRetry=${loadBoss} /></div>`}
        ${!b && s.bossLoad?.status !== 'error' && html`<div class="px-4 py-3.5"><div class="skeleton h-4 w-1/2" data-boss-loading></div></div>`}
        ${b && html`<${Row} title="NusaShell itself" desc="An exit without a clean shutdown — a crash, an out-of-memory kill, a power loss — is reported when it starts again.">
          <span class="text-[12px] font-medium text-ok">Watching</span>
        </${Row}>`}
        ${(b?.sources || []).map((src) => {
          const [label, tone] = BOSS_SOURCE[src.state] || BOSS_SOURCE.unavailable;
          return html`<${Row} key=${src.kind} title=${src.name}
            desc=${html`${src.detail && html`<span class=${cx('block', src.state !== 'watching' && 'text-warn')}>${src.detail}</span>`}<span class="block">${SOURCE_DESC[src.kind] || ''}</span>`}>
            <span class=${cx('text-[12px] font-medium', tone)}>${label}</span>
          </${Row}>`;
        })}
      </${Card}>
    </section>
    <${Watchers} />
    <section>
      <${SectionTitle} title="Reports" desc="A report — anything but a quiet all-clear — shows on this machine's desktop and goes to every chat linked to the NusaBoss thread. Your own private WhatsApp and Telegram chats with NusaShell are that thread." />
      <${Card}>
        ${!b && s.bossLoad?.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load NusaBoss" message=${s.bossLoad.error} onRetry=${loadBoss} /></div>`}
        ${!b && s.bossLoad?.status !== 'error' && html`<div class="px-4 py-3.5"><div class="skeleton h-4 w-1/2" data-boss-loading></div></div>`}
        ${b && !b.deliveries?.length && html`<p class="px-4 py-3.5 text-[13px] text-faint">No report has gone to a chat yet.</p>`}
        ${b?.deliveries?.slice(0, 8).map((d) => {
          const [label, tone] = BOSS_DELIVERY[d.state] || BOSS_DELIVERY.unknown;
          return html`<${Row} key=${d.messageId + d.chat} title=${(d.chat || d.channel) + ' · ' + d.channel}
            desc=${new Date(d.createdAt).toLocaleString() + (d.reason ? ' — ' + d.reason : '')}>
            <span class=${cx('text-[12px] font-medium', tone)}>${label}${d.attempts > 1 ? ` · ${d.attempts} tries` : ''}</span>
          </${Row}>`;
        })}
      </${Card}>
    </section>
    ${(b?.incidents || []).length > 0 && html`<section>
      <${SectionTitle} title="Open incidents" desc="Conditions a monitor reported that have not cleared. A repeat of the same incident updates it instead of alerting again." />
      <${Card}>${b.incidents.map((i) => html`<${Row} key=${i.key} title=${i.title} desc=${i.key + ' · since ' + new Date(i.since).toLocaleString() + (i.count > 1 ? ` · ${i.count} times` : '')}>
        <span class=${cx('text-[12px] font-medium', i.severity === 'urgent' ? 'text-bad' : 'text-muted')}>${i.severity === 'urgent' ? 'Urgent' : 'Routine'}</span>
      </${Row}>`)}</${Card}>
    </section>`}
  </div>`;
}

// Desktop notifications show on the machine the server runs on — useful
// when that is this computer, silent on a headless server.
function Notifications({ on, onSaved }) {
  const [st, setSt] = useState({ status: 'loading' });
  const [busy, setBusy] = useState('');
  useEffect(() => { api.notifications().then((d) => setSt({ status: 'ready', d }), (e) => setSt({ status: 'error', error: errorText(e) })); }, []);
  const toggle = async (v) => {
    setBusy('toggle');
    try { onSaved(await api.setSetting('notifications.desktop', v ? 'on' : 'off')); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const test = async () => {
    setBusy('test');
    try { await api.testNotification(); toast('Sent a test notification.'); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const d = st.d;
  const desc = st.status === 'loading' ? 'Checking this machine…'
    : st.status === 'error' ? st.error
    : d.available ? `When a reply is ready, an agent asks permission, or an automation ends. Shown on the server’s desktop (${d.backend}).`
    : `Not available on the server: ${d.reason || 'no notification service'}.`;
  return html`<section>
    <${SectionTitle} title="Notifications" />
    <${Card}>
      <${Row} title="Desktop notifications" desc=${desc}>
        ${d?.available && html`<${Button} kind="ghost" busy=${busy === 'test'} onClick=${test}><${Icon} name="bell" size=${13} /> Test</${Button}>`}
        <${Toggle} checked=${on} disabled=${busy === 'toggle' || (st.status === 'ready' && !d.available)} onChange=${toggle} label="Desktop notifications" />
      </${Row}>
    </${Card}>
  </section>`;
}

// ---------------- Tools ----------------

function Tools() {
  const [t, setT] = useState({ status: 'loading' });
  const [open, setOpen] = useState(null);
  const load = () => {
    setT({ status: 'loading' });
    api.tools().then((r) => setT({ status: 'ready', items: r.data }), (e) => setT({ status: 'error', error: errorText(e), notFound: e.status === 404 }));
  };
  useEffect(load, []);
  const PERM = { agent: 'Agent', system: 'System', general: 'General' };
  return html`<div>
    <${McpServers} onChanged=${() => setTimeout(load, 1500)} />
    <${ControlActivity} />
    <${BrowserSetup} />
    <${BrowserLogins} />
    <${SectionTitle} title="Tools" desc="What the model can call in a new thread. Tool input and output show up in the transcript." />
    ${t.status === 'loading' && html`<div class="skeleton h-64 rounded-xl"></div>`}
    ${t.status === 'error' && html`<${ErrorBlock} title=${t.notFound ? 'No tool catalog' : 'Could not load tools'} message=${t.error} onRetry=${t.notFound ? null : load} />`}
    ${t.status === 'ready' && !t.items.length && html`<p class="text-muted">No tools are registered.</p>`}
    ${t.status === 'ready' && t.items.length > 0 && html`<${Card}>
      ${t.items.map((x) => html`<div key=${x.name}>
        <button type="button" onClick=${() => setOpen(open === x.name ? null : x.name)} aria-expanded=${open === x.name}
          class="w-full flex items-center gap-3 px-4 py-3 text-left hover:bg-hover">
          <span class=${cx('size-2 rounded-full shrink-0', x.enabled ? 'bg-ok' : 'bg-faint')} title=${x.enabled ? 'Enabled' : 'Disabled'}></span>
          <span class="font-mono text-[13px]">${x.name}</span>
          <span class="flex-1 truncate text-xs text-muted">${x.description}</span>
          <span class="text-[11px] text-faint border border-line rounded px-1.5">${PERM[x.permission] || x.permission}</span>
        </button>
        ${open === x.name && html`<div class="px-4 pb-3 flex flex-col gap-2">
          <p class="text-[13px] text-muted whitespace-pre-wrap">${x.description}</p>
          ${x.parameters && html`<pre class="rawtext">${JSON.stringify(x.parameters, null, 2)}</pre>`}
        </div>`}
      </div>`)}
    </${Card}>`}
  </div>`;
}

// ControlActivity shows the cross-thread tool log — which thread called
// list/read/send/spawn and friends, against which target, and how it
// ended. The server keeps the newest 500; this shows the last ~50.
function ControlActivity() {
  const [doc, setDoc] = useState({ status: 'loading' });
  const load = () => {
    setDoc({ status: 'loading' });
    api.controlActivity({ limit: 50 }).then(
      (d) => setDoc({ status: 'ready', entries: d.entries || [] }),
      (e) => setDoc({ status: 'error', error: errorText(e) }));
  };
  useEffect(load, []);
  const ms = (v) => v < 1000 ? `${v} ms` : `${(v / 1000).toFixed(1)} s`;
  return html`<section class="mt-8">
    <${SectionTitle} title="Cross-thread activity" desc="Calls one thread made to another through the conversation tools — metadata only."
      action=${html`<${Button} kind="ghost" onClick=${load}>Refresh</${Button}>`} />
    ${doc.status === 'loading' && html`<div class="skeleton h-32 rounded-xl"></div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load activity" message=${doc.error} onRetry=${load} />`}
    ${doc.status === 'ready' && !doc.entries.length && html`<p class="text-muted text-[13px]">No cross-thread calls yet.</p>`}
    ${doc.status === 'ready' && doc.entries.length > 0 && html`<${Card}>
      ${doc.entries.map((e, i) => html`<div key=${i} class="flex items-baseline gap-3 px-4 py-2 text-[13px] ${i ? 'border-t border-line' : ''}">
        <span class="text-faint shrink-0 w-40 truncate" title=${e.at}>${new Date(e.at).toLocaleString()}</span>
        <a class="text-accent hover:underline font-mono truncate max-w-40" href=${'#/c/' + encodeURIComponent(e.caller)} title=${e.caller}>${e.caller}</a>
        <span class="font-mono shrink-0 w-16">${e.tool}</span>
        <span class="flex-1 truncate text-muted">${e.target
          ? html`<a class="text-accent hover:underline font-mono" href=${'#/c/' + encodeURIComponent(e.target)} title=${e.target}>${e.target}</a>`
          : '—'}</span>
        <span class=${cx('shrink-0 w-14 text-right', e.outcome === 'error' ? 'text-bad' : 'text-ok')}>${e.outcome}</span>
        <span class="text-faint shrink-0 w-16 text-right">${ms(e.durationMs)}</span>
      </div>`)}
    </${Card}>`}
  </section>`;
}

// ---------------- About ----------------

function About() {
  const s = useStore();
  const u = s.update;
  const [busy, setBusy] = useState('');
  const [prog, setProg] = useState(null);
  // The install ended without the server coming back as a new version: the
  // page says so and offers the one thing it can still do.
  const [stuck, setStuck] = useState(false);

  const check = async () => {
    setBusy('check');
    try { state.update = await api.checkUpdate(); emit(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  // settle follows the install past the point where the server replaces
  // itself: the install state dies with the old process, so the version the
  // new one answers with is what the page reloads on (lib/install.js).
  const install = async () => {
    const ok = await askConfirm({
      title: 'Install update?',
      body: `NusaShell will download ${u?.latest ? 'v' + u.latest : 'the latest release'}, verify it, replace the binary and restart. This page reloads itself once the new version answers; if it does not come back, it offers you a reload instead.`,
      confirm: 'Update',
    });
    if (!ok) return;
    setBusy('install');
    setStuck(false);
    try {
      setProg(await api.installUpdate());
      const out = await settleInstall({
        progress: api.installProgress,
        version: api.update,
        sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
        reload: () => location.reload(),
        onProgress: (p) => setProg(p),
        from: u?.current || '',
      });
      if (out.outcome === 'failed') {
        setProg({ ...(out.progress || {}), state: 'failed', error: out.error || 'Install failed.' });
        toast('Update failed: ' + (out.error || 'the installer reported an error'), 'error');
      } else if (out.outcome === 'timeout') {
        setStuck(true);
        toast(out.version
          ? `The server answers ${out.version} — the update did not take effect. Reload to retry.`
          : 'The server has not answered yet. Reload once it is back.', 'error');
      }
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };

  const pct = prog?.bytesTotal ? Math.round((prog.bytesDone / prog.bytesTotal) * 100) : null;
  return html`<div class="flex flex-col gap-8">
    <section>
      <${SectionTitle} title="About NusaShell" desc="A local agent harness. Everything runs on this machine." />
      <${Card}>
        <${Row} title="Version" desc=${u?.enabled === false ? 'Development build — update checks are off.' : null}>
          <span class="font-mono text-[13px]">${u?.current || '—'}</span>
        </${Row}>
        ${u?.enabled !== false && html`<${Row} title="Latest release"
          desc=${u?.error ? u.error : u?.checkedAt ? 'Checked ' + new Date(u.checkedAt).toLocaleString() : 'Not checked yet'}>
          ${u?.latest && html`<span class="font-mono text-[13px]">${u.latest}</span>`}
          <${Button} busy=${busy === 'check'} disabled=${!!busy} onClick=${check}>Check now</${Button}>
        </${Row}>`}
        ${u?.available && html`<div class="px-4 py-3.5 flex flex-col gap-3">
          <div class="flex items-center justify-between gap-4">
            <div><div class="text-[13px] font-medium">Update to ${u.latest}</div>
              ${u.releaseUrl && html`<a class="text-xs text-accent underline" href=${u.releaseUrl} target="_blank" rel="noopener noreferrer">Release notes</a>`}</div>
            ${u.installable
              ? html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy} onClick=${install}><${Icon} name="download" size=${14} /> Install & restart</${Button}>`
              : html`<code class="text-xs text-muted">${u.installCommand}</code>`}
          </div>
          ${prog && html`<div class="flex flex-col gap-1.5" role="status">
            <div class="h-1.5 rounded-full bg-line overflow-hidden"><div class="h-full bg-accent transition-all" style=${{ width: (pct ?? (prog.state === 'succeeded' ? 100 : 5)) + '%' }}></div></div>
            <div class="text-xs text-muted">${prog.state === 'failed' ? html`<span class="text-bad">${prog.error || 'Install failed.'}</span>` : prog.state === 'succeeded' ? 'Installed — restarting the server…' : `${prog.phase || 'Working'}${pct != null ? ` · ${pct}%` : ''}`}</div>
          </div>`}
          ${stuck && html`<div class="flex items-center justify-between gap-3 rounded-lg border border-line bg-panel px-3 py-2 text-[13px]">
            <span class="text-muted">The server did not report a new version. Reload to check where the update stands.</span>
            <${Button} onClick=${() => location.reload()}><${Icon} name="refresh" size=${14} /> Reload</${Button}>
          </div>`}
          ${u.notes && html`<details class="text-[13px]" open>
            <summary class="cursor-pointer text-muted">What's new</summary>
            <div class="mt-2 max-h-72 overflow-y-auto overflow-x-hidden min-w-0">
              <${Markdown} text=${u.notes} />
            </div>
          </details>`}
        </div>`}
      </${Card}>
    </section>
  </div>`;
}
