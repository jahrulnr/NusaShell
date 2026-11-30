// Personas: how a thread's assistant approaches its work. The composer shows
// the room's persona as one control (an icon on a phone, icon and name on a
// wider screen) and switches it from a list; a thread not started yet offers
// the personas as a row of chips over the composer instead. Settings →
// Personas lists them and edits one at a time on its own page.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast, askConfirm } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadPersonas, loadAgentModels, personaOf, setPersona, selection, navigate, agentOptionMap, agentOptionList } from '../lib/chat.js';
import { groupCatalogModels, modelRowId, shortModelName } from '../lib/models.js';
import { Icon } from './icons.js';
import { cx, Button, Popover, Select, ErrorBlock, Spinner, usePopoverTrigger } from './ui.js';
import { ModelPicker } from './pickers.js';
import { DefaultOptions } from './agent-options.js';

// The glyphs a persona may take — the server's closed set, in its order.
export const PERSONA_ICONS = ['spark', 'code', 'palette', 'flask', 'book', 'compass', 'bot', 'user', 'globe', 'terminal', 'pencil', 'image', 'video', 'shield', 'layers', 'message'];

// The question a new thread opens with, by persona. An owner's own persona
// asks the neutral one.
const HEADINGS = {
  default: 'What are we building?',
  agent: 'What are we shipping?',
  creator: 'What are we making?',
  researcher: 'What are we looking into?',
};
export const personaHeading = (p) => HEADINGS[p?.id] || 'What are we working on?';

const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
const cap = (s) => s[0].toUpperCase() + s.slice(1);

// suggestionLabel names the model a persona brings, in the catalog's words
// when the catalog has it; missing says the provider or agent is gone.
function suggestionLabel(s, p) {
  if (p.agentId) {
    const a = s.agents.items.find((x) => x.id === p.agentId);
    const base = p.modelId ? modelRowId(p.modelId) : '';
    const m = base && (s.agentModels[p.agentId]?.list || []).find((x) => modelRowId(x.id) === base);
    const parts = [a?.name || p.agentId, base && (m ? shortModelName(m.name, base) : base), ...(p.agentOptions || []).map((o) => o.value)];
    return { text: parts.filter(Boolean).join(' · '), missing: s.agents.status === 'ready' && !a };
  }
  if (p.providerId && p.modelId) {
    const prov = s.providers.items.find((x) => x.id === p.providerId);
    const m = prov?.models.find((x) => x.id === p.modelId);
    const text = [m?.name || p.modelId, p.effort, p.upstream].filter(Boolean).join(' · ');
    return { text, missing: s.providers.status === 'ready' && !m };
  }
  return null;
}

// PersonaGlyph is a persona's icon on its tile. The default persona stays
// quiet; any other one carries the accent, so a glance tells them apart.
function PersonaGlyph({ p, size = 'md', active = false }) {
  const quiet = p.id === 'default' && !active;
  return html`<span class=${cx('shrink-0 inline-flex items-center justify-center rounded-lg',
    size === 'lg' ? 'size-9' : 'size-8',
    quiet ? 'bg-raised text-muted' : 'bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent')}>
    <${Icon} name=${p.icon || 'spark'} size=${size === 'lg' ? 18 : 16} />
  </span>`;
}

// PersonaList is the switcher's body: one row per persona, the current one
// checked, each with what it is for and the model it brings.
function PersonaList({ room, onPicked }) {
  const s = useStore();
  const cur = selection(room).personaId;
  const ps = s.personas;
  return html`<div class="flex flex-col">
    <div class="sticky top-0 z-[1] flex items-center justify-between gap-2 px-3 pt-2.5 pb-1.5 bg-raised">
      <span class="text-xs font-medium text-muted">Persona</span>
      <a href="#/settings/personas" onClick=${onPicked} class="text-xs text-accent hover:underline">Manage</a>
    </div>
    ${ps.status === 'loading' && !ps.items.length && html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} /> Loading personas…</div>`}
    ${ps.status === 'error' && html`<div class="p-2"><${ErrorBlock} title="Personas unavailable" message=${ps.error} onRetry=${loadPersonas} /></div>`}
    <ul role="listbox" aria-label="Persona" class="flex flex-col px-1 pb-1">
      ${ps.items.map((p) => {
        const on = p.id === cur;
        const brings = suggestionLabel(s, p);
        return html`<li key=${p.id} role="option" aria-selected=${on}>
          <button type="button" onClick=${() => { onPicked(); if (!on) setPersona(room, p.id); }}
            class=${cx('w-full text-left flex items-start gap-3 px-2 py-2 rounded-lg hover:bg-hover', on && 'bg-hover')}>
            <${PersonaGlyph} p=${p} active=${on} />
            <span class="flex-1 min-w-0">
              <span class="flex items-center gap-1.5"><span class="text-[13px] font-medium truncate">${p.name}</span>
                ${on && html`<${Icon} name="check" size=${14} class="text-accent shrink-0" stroke=${2.25} />`}</span>
              ${p.description && html`<span class="block text-xs text-muted line-clamp-2">${p.description}</span>`}
              ${brings && html`<span class=${cx('mt-0.5 flex items-center gap-1 text-[11px] truncate', brings.missing ? 'text-warn' : 'text-faint')}>
                <${Icon} name="spark" size=${11} /><span class="truncate">${brings.missing ? brings.text + ' (not found)' : brings.text}</span></span>`}
            </span>
          </button>
        </li>`;
      })}
    </ul>
    <div class="sticky bottom-0 border-t border-line bg-raised px-1 py-1">
      <a href="#/settings/personas/new" onClick=${onPicked} class="flex items-center gap-2 h-9 px-2 rounded-lg text-[13px] text-muted hover:text-fg hover:bg-hover">
        <${Icon} name="plus" size=${15} /> New persona
      </a>
    </div>
  </div>`;
}

// PersonaPicker is the composer's control. On a phone it is a single icon
// button in the row (the sheet it opens names everything); from sm up it
// reads "icon Name ▾".
export function PersonaPicker({ room }) {
  const [open, setOpen] = useState(false);
  const press = usePopoverTrigger(open, setOpen);
  const s = useStore();
  const p = personaOf(room);
  const tinted = p.id !== 'default' && !p.unknown;
  // A list that failed to load is read again when the owner reaches for it.
  const toggle = (e) => {
    if (!open && s.personas.status === 'error') loadPersonas();
    press.onClick(e);
  };
  return html`<div class="relative shrink-0">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${toggle}
      aria-haspopup="listbox" aria-expanded=${open} aria-label=${p.unknown ? 'Persona (not loaded)' : 'Persona: ' + p.name}
      title=${p.unknown ? 'Personas could not be loaded' : 'Persona'}
      class=${cx('h-8 inline-flex items-center gap-1.5 rounded-lg text-[13px] hover:bg-hover',
        'w-8 justify-center sm:w-auto sm:px-2 sm:max-w-44',
        tinted ? 'text-accent' : 'text-muted hover:text-fg', open && 'bg-hover')}>
      <${Icon} name=${p.icon || 'spark'} size=${16} />
      <span class="hidden sm:inline truncate">${p.name}</span>
      <${Icon} name="chevronDown" size=${12} class="hidden sm:block opacity-60" />
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="top-start" label="Persona" class="sm:w-80">
      ${open && html`<${PersonaList} room=${room} onPicked=${() => setOpen(false)} />`}
    </${Popover}>
  </div>`;
}

// PersonaChips is a new thread's choice, above its composer: every persona
// as a chip in one row that scrolls sideways on a phone, so the choice is in
// reach of a thumb and costs the composer no room.
export function PersonaChips({ room }) {
  const s = useStore();
  const cur = selection(room).personaId;
  const row = useRef();
  // Keep the picked chip in view when the row scrolls.
  useEffect(() => {
    const el = row.current?.querySelector('[aria-checked="true"]');
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }, [cur, s.personas.items.length]);
  if (!s.personas.items.length) return null;
  return html`<div ref=${row} role="radiogroup" aria-label="Persona"
    class="persona-row flex gap-1.5 overflow-x-auto -mx-3 px-3 sm:mx-0 sm:px-0 sm:flex-wrap pb-2.5 snap-x">
    ${s.personas.items.map((p) => {
      const on = p.id === cur;
      return html`<button key=${p.id} type="button" role="radio" aria-checked=${on} title=${p.description || p.name}
        onClick=${() => setPersona(room, p.id)}
        class=${cx('snap-start shrink-0 h-8 inline-flex items-center gap-1.5 pl-2 pr-3 rounded-full border text-[13px] transition-colors',
          on ? 'border-[color-mix(in_srgb,var(--accent)_55%,var(--line))] bg-[color-mix(in_srgb,var(--accent)_12%,transparent)] text-fg'
            : 'border-line text-muted hover:text-fg hover:bg-hover')}>
        <${Icon} name=${p.icon || 'spark'} size=${15} class=${on ? 'text-accent' : ''} />
        <span class="whitespace-nowrap">${p.name}</span>
      </button>`;
    })}
    <a href="#/settings/personas/new" title="New persona" aria-label="New persona"
      class="snap-start shrink-0 size-8 inline-flex items-center justify-center rounded-full border border-dashed border-line text-faint hover:text-fg hover:bg-hover">
      <${Icon} name="plus" size=${14} />
    </a>
  </div>`;
}

// ---------------- Settings → Personas ----------------

export function Personas({ arg }) {
  const s = useStore();
  const ps = s.personas;
  useEffect(() => { loadPersonas(); }, []);
  if (arg) {
    const editing = arg === 'new' ? null : ps.items.find((p) => p.id === arg);
    if (arg !== 'new' && !editing) {
      if (ps.status === 'loading') return html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Loading…</div>`;
      return html`<div>
        <${BackLink} />
        <${ErrorBlock} title="Persona not found" message=${`No persona named “${arg}”.`} />
      </div>`;
    }
    return html`<${PersonaEditor} key=${arg + ':' + (editing?.updatedAt || '')} persona=${editing} />`;
  }
  return html`<div>
    <div class="flex items-end justify-between gap-4 mb-4">
      <div>
        <h2 class="text-[17px] font-semibold">Personas</h2>
        <p class="text-muted text-[13px] mt-0.5">How a thread's assistant works. Pick one in the composer; it adds its instructions to every turn and can bring its own model.</p>
      </div>
      <${Button} kind="primary" class="shrink-0" onClick=${() => navigate('#/settings/personas/new')}><${Icon} name="plus" size=${14} /> New</${Button}>
    </div>
    ${ps.status === 'loading' && !ps.items.length && html`<div class="grid sm:grid-cols-2 gap-2">${[1, 2, 3, 4].map((i) => html`<div key=${i} class="skeleton h-[92px] rounded-xl"></div>`)}</div>`}
    ${ps.status === 'error' && html`<${ErrorBlock} title="Could not load personas" message=${ps.error} onRetry=${loadPersonas} />`}
    <div class="grid sm:grid-cols-2 gap-2">
      ${ps.items.map((p) => {
        const brings = suggestionLabel(s, p);
        return html`<a key=${p.id} href=${'#/settings/personas/' + encodeURIComponent(p.id)}
          class="group rounded-xl border border-line bg-panel hover:bg-hover px-3.5 py-3 flex items-start gap-3 min-w-0">
          <${PersonaGlyph} p=${p} size="lg" active />
          <span class="flex-1 min-w-0">
            <span class="flex items-center gap-1.5 min-w-0">
              <span class="font-medium truncate">${p.name}</span>
              ${p.builtin && html`<span class="shrink-0 text-[10.5px] text-faint border border-line rounded px-1">${p.modified ? 'Edited' : 'Built-in'}</span>`}
            </span>
            <span class="block text-xs text-muted line-clamp-2 mt-0.5">${p.description || (p.instructions ? p.instructions.slice(0, 140) : 'No instructions — the assistant as it is.')}</span>
            ${brings && html`<span class=${cx('mt-1.5 flex items-center gap-1 text-[11px] min-w-0', brings.missing ? 'text-warn' : 'text-faint')}>
              <${Icon} name="spark" size=${11} /><span class="truncate">${brings.missing ? brings.text + ' (not found)' : brings.text}</span></span>`}
          </span>
          <${Icon} name="chevronRight" size=${15} class="text-faint mt-1 shrink-0" />
        </a>`;
      })}
    </div>
  </div>`;
}

function BackLink() {
  return html`<a href="#/settings/personas" class="inline-flex items-center gap-1 mb-4 text-[13px] text-muted hover:text-fg">
    <${Icon} name="chevronLeft" size=${14} /> Personas
  </a>`;
}

const inputCls = 'h-9 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

function Field({ label, hint, children, id }) {
  return html`<div class="flex flex-col gap-1.5">
    <label for=${id} class="text-[13px] font-medium">${label}</label>
    ${children}
    ${hint && html`<p class="text-xs text-faint">${hint}</p>`}
  </div>`;
}

// PersonaEditor edits one persona on its own page: who it is, what it tells
// the assistant, and the model it brings. Nothing is stored until Save.
function PersonaEditor({ persona }) {
  const s = useStore();
  const isNew = !persona;
  const [f, setF] = useState(() => ({
    name: persona?.name || '',
    icon: persona?.icon || 'spark',
    description: persona?.description || '',
    instructions: persona?.instructions || '',
    agentId: persona?.agentId || '',
    providerId: persona?.providerId || '',
    modelId: persona?.modelId || '',
    effort: persona?.effort || '',
    upstream: persona?.upstream || '',
    agentOptions: persona?.agentOptions || [],
  }));
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const area = useRef();
  // The instructions box grows with its text up to most of the screen; past
  // that, it scrolls itself.
  useEffect(() => {
    const el = area.current;
    if (!el) return;
    el.style.height = 'auto';
    el.style.height = Math.min(el.scrollHeight + 2, Math.round(innerHeight * 0.6)) + 'px';
  }, [f.instructions]);
  const dirty = isNew || ['name', 'icon', 'description', 'instructions', 'agentId', 'providerId', 'modelId', 'effort', 'upstream']
    .some((k) => (persona?.[k] || '') !== f[k])
    || JSON.stringify(persona?.agentOptions || []) !== JSON.stringify(f.agentOptions);
  const hasModel = !!(f.agentId || (f.providerId && f.modelId));
  const cur = f.providerId && s.providers.items.find((p) => p.id === f.providerId)?.models.find((m) => m.id === f.modelId);
  const efforts = cur?.supportedEfforts?.length ? cur.supportedEfforts : EFFORTS;
  // An aggregator lists the upstreams that serve the model; a provider that
  // routes nowhere lists none, and then there is nothing to pin.
  const [ups, setUps] = useState({ key: '', list: [], status: 'idle' });
  const upKey = f.providerId && f.modelId ? f.providerId + '|' + f.modelId : '';
  useEffect(() => {
    if (!upKey) return;
    let live = true;
    setUps({ key: upKey, list: [], status: 'loading' });
    api.upstreams(f.providerId, f.modelId).then(
      (r) => live && setUps({ key: upKey, list: r.data || [], status: 'ready' }),
      () => live && setUps({ key: upKey, list: [], status: 'error' }));
    return () => { live = false; };
  }, [upKey]);
  const upList = ups.key === upKey ? ups.list : [];
  const upOptions = [{ value: '', text: 'Auto' }, ...upList.map((u) => ({ value: u.slug, text: u.name || u.slug })),
    ...(f.upstream && !upList.some((u) => u.slug === f.upstream) ? [{ value: f.upstream, text: f.upstream }] : [])];
  // An agent whose catalog splits a model by effort offers that effort as a
  // pick of its own, the same one the thread's model picker shows.
  useEffect(() => { if (f.agentId) loadAgentModels(f.agentId); }, [f.agentId]);
  const agentRow = f.agentId ? groupCatalogModels(s.agentModels[f.agentId]?.list || [], { source: 'agent' })
    .find((m) => (f.modelId ? m.id === modelRowId(f.modelId) : m.current)) : null;
  const agentEfforts = agentRow?.efforts || [];
  const picks = agentOptionMap(f.agentOptions);
  const setPick = (id, v) => {
    const next = { ...picks };
    if (v) next[id] = v; else delete next[id];
    set({ agentOptions: agentOptionList(next, f.agentOptions.map((o) => o.id)) });
  };
  const bytes = new TextEncoder().encode(f.instructions).length;
  const over = bytes > 16 * 1024;

  const save = async (e) => {
    e?.preventDefault();
    if (!f.name.trim()) { setError('Give the persona a name.'); return; }
    if (over) { setError('The instructions are longer than 16 KB.'); return; }
    setBusy('save');
    setError('');
    try {
      const body = { ...f, ...(f.agentId ? { effort: '', upstream: '' } : { agentOptions: [] }), ...(persona ? { updatedAt: persona.updatedAt } : {}) };
      const v = isNew ? await api.createPersona(body) : await api.savePersona(persona.id, body);
      await loadPersonas();
      toast(isNew ? `${v.name} created.` : `${v.name} saved.`);
      navigate('#/settings/personas');
    } catch (err) { setError(errorText(err)); }
    setBusy('');
  };
  const remove = async () => {
    if (!await askConfirm({ title: `Delete ${persona.name}?`, body: 'Threads on this persona go back to Default from their next turn.', confirm: 'Delete', danger: true })) return;
    setBusy('delete');
    try {
      await api.deletePersona(persona.id);
      await loadPersonas();
      toast(`${persona.name} deleted.`);
      navigate('#/settings/personas');
    } catch (err) { setError(errorText(err)); setBusy(''); }
  };
  const reset = async () => {
    if (!await askConfirm({ title: `Reset ${persona.name}?`, body: 'Its name, instructions, and model go back to how NusaShell ships them.', confirm: 'Reset' })) return;
    setBusy('reset');
    try {
      await api.resetPersona(persona.id);
      await loadPersonas();
      toast(`${persona.name} reset.`);
    } catch (err) { setError(errorText(err)); setBusy(''); }
  };

  const binding = f.agentId ? { runtime: 'agent', agentId: f.agentId, modelId: f.modelId }
    : f.providerId ? { runtime: 'harness', providerId: f.providerId, modelId: f.modelId, effort: f.effort || 'default' } : null;

  return html`<form noValidate onSubmit=${save} class="pb-24 sm:pb-0">
    <${BackLink} />
    <div class="flex items-center gap-3 mb-6">
      <${PersonaGlyph} p=${{ id: persona?.id || 'new', icon: f.icon }} size="lg" active />
      <div class="min-w-0">
        <h2 class="text-[17px] font-semibold truncate">${f.name.trim() || (isNew ? 'New persona' : persona.name)}</h2>
        <p class="text-xs text-muted">${isNew ? 'Your own persona' : persona.builtin ? (persona.modified ? 'Built-in · edited' : 'Built-in') : 'Your own persona'}</p>
      </div>
    </div>

    <div class="flex flex-col gap-5">
      <div class="grid sm:grid-cols-[1fr_1.4fr] gap-5">
        <${Field} label="Name" id="persona-name">
          <input id="persona-name" class=${inputCls} value=${f.name} maxLength=${40} placeholder="e.g. Reviewer"
            onInput=${(e) => set({ name: e.target.value })} />
        </${Field}>
        <${Field} label="Description" id="persona-desc" hint="One line the persona list shows.">
          <input id="persona-desc" class=${inputCls} value=${f.description} maxLength=${160} placeholder="What it is for"
            onInput=${(e) => set({ description: e.target.value })} />
        </${Field}>
      </div>

      <div class="flex flex-col gap-1.5">
        <span class="text-[13px] font-medium" id="persona-icon">Icon</span>
        <div role="radiogroup" aria-labelledby="persona-icon" class="flex flex-wrap gap-1.5">
          ${PERSONA_ICONS.map((name) => html`<button key=${name} type="button" role="radio" aria-checked=${f.icon === name} aria-label=${name}
            onClick=${() => set({ icon: name })}
            class=${cx('size-9 inline-flex items-center justify-center rounded-lg border transition-colors',
              f.icon === name ? 'border-accent text-accent bg-[color-mix(in_srgb,var(--accent)_12%,transparent)]' : 'border-line text-muted hover:text-fg hover:bg-hover')}>
            <${Icon} name=${name} size=${17} />
          </button>`)}
        </div>
      </div>

      <${Field} label="Instructions" id="persona-instructions">
        <textarea ref=${area} id="persona-instructions" rows=${8} value=${f.instructions}
          placeholder="How should the assistant work in this persona? Its focus, how it checks its work, what it delivers, the tone it writes in…"
          onInput=${(e) => set({ instructions: e.target.value })}
          class="min-h-40 rounded-lg bg-raised border border-line px-3 py-2.5 text-[13px] leading-relaxed font-mono outline-none focus:border-accent w-full resize-y"></textarea>
        <div class="flex items-start justify-between gap-3 text-xs">
          <span class="text-faint">Added after NusaShell's own instructions on every turn. It never overrides safety or tool permissions. Agents over ACP get it as session context.</span>
          <span class=${cx('shrink-0 tabular-nums', over ? 'text-bad' : 'text-faint')}>${(bytes / 1024).toFixed(1)} / 16 KB</span>
        </div>
      </${Field}>

      <div class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
        <div>
          <div class="text-[13px] font-medium">Model</div>
          <p class="text-xs text-muted mt-0.5">Picking this persona switches the thread to this model${f.agentId ? ' and its session options' : f.providerId ? (upList.length || f.upstream ? ', effort, and upstream' : ' and effort') : ''}. You can still change them in the thread afterwards.</p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <div class="rounded-lg border border-line bg-raised min-w-0 max-w-full">
            <${ModelPicker} simple placement="bottom-start" value=${binding || { runtime: '' }}
              onPick=${(v) => set(v.runtime === 'agent'
                // Another agent offers other options; the same one keeps them.
                ? { agentId: v.agentId, providerId: '', modelId: v.modelId || '', effort: '', upstream: '', agentOptions: v.agentId === f.agentId ? f.agentOptions : [] }
                // Upstreams serve one model; another model starts on Auto.
                : { agentId: '', providerId: v.providerId, modelId: v.modelId, agentOptions: [],
                  effort: v.effort && v.effort !== 'default' ? v.effort : f.effort,
                  upstream: v.providerId === f.providerId && v.modelId === f.modelId ? f.upstream : '' })} />
          </div>
          ${hasModel && html`<${Button} kind="ghost" onClick=${() => set({ agentId: '', providerId: '', modelId: '', effort: '', upstream: '', agentOptions: [] })}>Keep the thread's model</${Button}>`}
          ${!hasModel && html`<span class="text-xs text-faint">None — the thread keeps its own model.</span>`}
        </div>
        ${hasModel && f.providerId && html`<div class="grid sm:grid-cols-2 gap-3 border-t border-line pt-3">
          <label class="flex flex-col gap-1 min-w-0">
            <span class="text-xs text-muted">Reasoning effort</span>
            <${Select} dense label="Reasoning effort" class="w-full" value=${f.effort || ''}
              options=${[{ value: '', text: 'Thread default' }, ...efforts.map((e) => ({ value: e, text: cap(e) }))]}
              onChange=${(v) => set({ effort: v })} />
          </label>
          ${(upList.length > 0 || f.upstream) && html`<label class="flex flex-col gap-1 min-w-0">
            <span class="text-xs text-muted">Upstream</span>
            <${Select} dense label="Upstream" class="w-full" search=${upOptions.length > 8} value=${f.upstream}
              options=${upOptions} onChange=${(v) => set({ upstream: v })} />
          </label>`}
          ${ups.key === upKey && ups.status === 'loading' && html`<span class="flex items-center gap-2 text-xs text-faint self-end h-8"><${Spinner} size=${12} /> Checking upstreams…</span>`}
        </div>`}
        ${f.agentId && html`<div class="flex flex-col gap-2 border-t border-line pt-3 text-[13px]">
          <span class="text-xs text-muted">Session options · unset ones stay on the agent's default</span>
          ${agentEfforts.length > 0 && html`<div class="flex items-center gap-3">
            <span class="flex-1 min-w-0 truncate">Reasoning effort</span>
            <${Select} dense label="Reasoning effort" class="w-44" value=${picks.reasoning_effort || ''}
              options=${[{ value: '', text: 'Agent’s default' }, ...agentEfforts.map((e) => ({ value: e, text: cap(e) }))]}
              onChange=${(v) => setPick('reasoning_effort', v)} />
          </div>`}
          <${DefaultOptions} key=${f.agentId} id=${f.agentId} value=${f.agentOptions} model=${false} action="Choose options"
            onChange=${(v) => set({ agentOptions: v })} />
        </div>`}
      </div>

      ${error && html`<p role="alert" class="text-[13px] text-bad">${error}</p>`}
    </div>

    <div class="fixed sm:static inset-x-0 bottom-0 z-10 mt-6 flex items-center gap-2 px-4 sm:px-0 py-3 sm:py-0 border-t sm:border-0 border-line bg-bg sm:bg-transparent pb-[max(12px,env(safe-area-inset-bottom))] sm:pb-0">
      ${!isNew && persona.builtin && persona.modified && html`<${Button} kind="ghost" busy=${busy === 'reset'} disabled=${!!busy} onClick=${reset}>Reset</${Button}>`}
      ${!isNew && !persona.builtin && html`<${Button} kind="danger" busy=${busy === 'delete'} disabled=${!!busy} onClick=${remove}>Delete</${Button}>`}
      <span class="flex-1"></span>
      <${Button} onClick=${() => navigate('#/settings/personas')} disabled=${!!busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" busy=${busy === 'save'} disabled=${!!busy || !dirty}>${isNew ? 'Create' : 'Save'}</${Button}>
    </div>
  </form>`;
}
