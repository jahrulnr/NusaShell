// Composer pickers: model and workspace. The model picker lists every
// provider side by side — API providers and ACP agents — each with its
// models, so a room can move between them in one click. Provider models add
// effort and upstream choices; agents add the session options they report
// (modes such as plan/build/bypass, and their own config). The product mode
// hides the runtime it leaves out.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { state, useStore } from '../lib/store.js';
import { api } from '../lib/api.js';
import { selection, setSelection, setFusion, loadProviders, loadAgents, loadAgentModels, isBusy, loadAgentOptions, sessionOptionValue, setSessionOption, agentOptionMap, setStudioModel, studioKind, studioOutputDir } from '../lib/chat.js';
import { groupCatalogModels, modelRowId, shortModelName } from '../lib/models.js';
import { Icon } from './icons.js';
import { AgentOptionsNotice } from './agentbar.js';
import { FolderBrowser } from './folders.js';
import { Button, cx, Popover, Spinner, ErrorBlock, Select, fmtTokens, usePopoverOpen, usePopoverTrigger } from './ui.js';
import { COULD_NOT_CHECK, bindingName, catalogChecked, catalogFailed, chipName, fallbackOffer, isBindingBroken, missingRowTitle } from '../lib/binding.js';
import { editProject } from './projects.js';
import { sideEffort } from '../lib/fusions.js';

const ALL_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
const upstreamCache = new Map();

// upstreamControl decides what the upstream select renders from the loader
// state. Once a model's list ever came back non-empty (`had`), the control
// stays mounted for the rest of the panel session — across picks, refetches,
// and the frame between a pick and its effect — because an unmounted select
// is the flicker an owner reads as the popup closing and reopening. Its
// content stays honest instead: the list renders only for the key it was
// fetched for, and a load or a failure never keeps the previous model's
// list. A failure mounts the control even before any list has arrived, so
// the owner can retry; a load or an empty answer before that first list
// still hides it.
export const upstreamControl = (up, key) => ({
  show: !!up.had || (up.status === 'error' && up.key === key),
  list: up.key === key && up.status !== 'loading' && up.status !== 'error' ? up.list || [] : [],
  loading: up.status === 'loading' && up.key === key,
  error: up.status === 'error' && up.key === key,
});

// catalogDefaultLine is the default an unknown catalog names. The words
// match the read-only model list: unset, the supplier in parentheses, or
// the id and who supplies it.
function catalogDefaultLine(d) {
  if (!d || !d.by || d.by === 'unset') return 'default: unset';
  if (!d.id) return `default: (${d.by})`;
  return `default: ${d.id} (${d.by})`;
}

// agentModelLabel names an agent choice: the picked model when there is
// one, else the model the agent itself would run — the one it marks
// current. Until the list says which that is, the button names the agent
// and the state instead of lending the agent's name to a model. An unknown
// catalog names its default when that default has an id.
export function agentModelLabel(s, agentId, modelId) {
  const name = s.agents.items.find((x) => x.id === agentId)?.name || agentId;
  const st = s.agentModels[agentId];
  if (modelId) {
    const short = modelRowId(modelId);
    const m = (st?.list || []).find((x) => x.id === modelId || modelRowId(x.id) === short);
    if (m) return shortModelName(m.name, short);
    return short || modelId;
  }
  const cur = st?.list.find((x) => x.current);
  if (cur) return shortModelName(cur.name, modelRowId(cur.id));
  if (st?.report === 'unknown' && (st.default?.name || st.default?.id)) {
    return shortModelName(st.default.name, modelRowId(st.default.id || ''));
  }
  return `${name} · default`;
}

// sideLabel names one side of a fusion as a picker row does: the agent and
// the model it runs, or the provider model.
export function sideLabel(s, side) {
  if (side?.agentId) {
    const name = s.agents.items.find((x) => x.id === side.agentId)?.name || side.agentId;
    return side.modelId ? `${name} · ${modelRowId(side.modelId)}` : name;
  }
  const m = s.providers.items.find((x) => x.id === side?.providerId)?.models.find((x) => x.id === side?.modelId);
  return m?.name || side?.modelId || '—';
}

// studioCatalogGroups is the studio picker's catalog read: exactly the
// models of the room's medium, including entries hidden from chat pickers.
export function studioCatalogGroups(providers, kind, needle = '') {
  const hit = (...xs) => !needle || xs.some((x) => String(x || '').toLowerCase().includes(needle));
  return (providers || []).map((g) => {
    const models = groupCatalogModels((g.models || []).filter((m) => m.modelType === kind), { source: 'provider' })
      .filter((m) => hit(m.name, m.id, g.id, g.name));
    return { kind: 'provider', id: g.id, name: g.name || g.id, broken: g.broken, models };
  }).filter((x) => x.models.length);
}

export function ModelPicker({ room, value, onPick, simple = false, allowFusion = false, placement = 'top-end' }) {
  const s = useStore();
  const [open, setOpen] = useState(false);
  // The agent-gone card asks for this picker by raising room.pickAgents: one
  // panel, opened from a second place, never a second picker.
  const [agentJump, setAgentJump] = useState(0);
  useEffect(() => {
    if (!room?.pickAgents) return;
    room.pickAgents = false;
    setOpen(true);
    setAgentJump((n) => n + 1);
  }, [room?.pickAgents]);
  const [q, setQ] = useState('');
  const bodyRef = useRef();
  const searchRef = useRef();
  // A changed filter is a new target: the list starts at its top. Anything
  // else that re-renders the picker — a store tick, effort, upstream — leaves
  // the scroll where the owner put it. The rows follow the same rule.
  useEffect(() => { if (bodyRef.current) bodyRef.current.scrollTop = 0; }, [q]);
  // Opened for an agent: the first agent group is what the owner came for.
  useEffect(() => {
    if (!open || !agentJump) return;
    const el = bodyRef.current && bodyRef.current.querySelector('[data-picker-kind="agent"]');
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'start' });
  }, [open, agentJump]);
  const [upstreams, setUpstreams] = useState({ status: 'idle', list: [] });
  // A sidekick room names its fusion through its lead: read the lead once the
  // picker opens.
  const [leadInfo, setLeadInfo] = useState({ fusionId: '', title: '' });
  const sidekickOf = room?.info?.sidekickOf || '';
  useEffect(() => {
    if (simple || !open || !sidekickOf) return;
    let live = true;
    api.conversation(sidekickOf).then((info) => { if (live) setLeadInfo({ fusionId: info.fusionId || '', title: info.title || '' }); },
      () => { if (live) setLeadInfo({ fusionId: '', title: '' }); });
    return () => { live = false; };
  }, [open, sidekickOf]);
  // A failed read is not cached, and the provider/model key does not change
  // when Retry is pressed, so the effect needs its own token to run again.
  const [upToken, setUpToken] = useState(0);
  const controlled = typeof onPick === 'function';
  const sel = controlled
    ? { runtime: '', agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '', ...(value || {}) }
    : selection(room);
  const studio = !simple && studioKind(room);
  // In controlled use the owner of the dialog stores the pick; in a room the
  // room binding store owns it. The rows themselves are one implementation.
  // A simple picker is a form field with no controls under its list, so a
  // pick is the whole answer and the panel closes on it.
  const choose = (patch) => {
    if (onPick) onPick({ ...sel, ...patch });
    else setSelection(room, patch);
    if (simple) setOpen(false);
  };
  const provs = s.providers;
  const agents = s.agents;
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);

  // Agents report their models from a live session; ask each once the
  // picker opens.
  useEffect(() => {
    if (!open || studio) return;
    for (const a of agents.items) loadAgentModels(a.id);
  }, [open, agents.items.length, studio]);
  // An agent room names its model in the button; fetch the names for it.
  useEffect(() => { if (sel.runtime === 'agent' && sel.agentId) loadAgentModels(sel.agentId); }, [sel.runtime, sel.agentId]);
  // Provider effort list: the model's declared set, else the shared scale.
  // Agent effort from composite catalog rows lands in the session band below.
  const efforts = cur?.supportedEfforts?.length ? cur.supportedEfforts : ALL_EFFORTS;
  const upCtl = upstreamControl(upstreams, sel.providerId + '|' + sel.modelId);
  const agentGrouped = sel.runtime === 'agent' && sel.agentId
    ? groupCatalogModels(s.agentModels[sel.agentId]?.list || [], { source: 'agent' })
    : [];
  const agentPick = agentGrouped.find((m) => (sel.modelId ? m.id === modelRowId(sel.modelId) : m.current));
  const catalogEfforts = agentPick?.efforts || [];

  // Agent session options: every agent defines its own set — Claude Code's
  // plan/accept-edits/bypass modes, Devin's, and whatever config each
  // offers — so the controls are generated from what the agent reports
  // rather than from a list we would have to keep in step.
  // The session options are the room's list (lib/chat.js), the same one the
  // composer's chip reads: opening this panel only asks the shared loader, so
  // a pick made in either control shows in both.
  // The picker's agent section answers the same way as the options panel: a failed
  // read says Retry (AgentOptionsNotice), an empty answer says Refresh. The labels
  // stay apart on purpose; see the comment in agentbar.js.
  const agentOpts = simple ? { status: 'ready', list: [], report: 'ready' } : room.agentOptions;
  // A pick while a turn runs is stored and applies to the next one — the
  // controls stay open and say so, instead of refusing a change the room
  // can already accept.
  const busy = simple ? false : isBusy(room);
  useEffect(() => {
    if (simple || !open || sel.runtime !== 'agent') return;
    loadAgentOptions(room);
  }, [open, sel.runtime, room?.id]);

  useEffect(() => {
    if (simple || studio || !open || sel.runtime === 'agent' || !sel.providerId || !sel.modelId) return;
    const key = sel.providerId + '|' + sel.modelId;
    if (upstreamCache.has(key)) {
      const list = upstreamCache.get(key);
      setUpstreams((u) => ({ status: 'ready', key, list, had: u.had || list.length > 0 }));
      return;
    }
    setUpstreams((u) => ({ status: 'loading', key, list: [], had: u.had }));
    let live = true;
    api.upstreams(sel.providerId, sel.modelId).then((r) => {
      const list = r.data || [];
      upstreamCache.set(key, list);
      if (live) setUpstreams((u) => ({ status: 'ready', key, list, had: u.had || list.length > 0 }));
    }, () => { if (live) setUpstreams((u) => ({ status: 'error', key, list: [], had: u.had })); });
    return () => { live = false; };
  }, [open, sel.providerId, sel.modelId, upToken]);

  const needle = q.trim().toLowerCase();
  const hit = (...xs) => !needle || xs.some((x) => String(x || '').toLowerCase().includes(needle));
  // One row per short model id: composite catalog entries (effort in the
  // id) collapse here so the session panel keeps effort, not five Luna rows.
  const groups = studio ? studioCatalogGroups(provs.items, studio, needle) : provs.items.map((g) => {
    const listed = g.models.filter((m) => m.listed !== false);
    const models = groupCatalogModels(listed, { source: 'provider' }).filter((m) => hit(m.name, m.id, g.id, g.name));
    return { kind: 'provider', id: g.id, name: g.name || g.id, broken: g.broken, models };
  }).filter((x) => x.models.length);
  for (const a of studio ? [] : agents.items) {
    const st = s.agentModels[a.id] || { status: 'idle', list: [] };
    // unknown is an answer with no rows. A data array on that body is not
    // the catalog, and it must not become the empty-list row.
    const unknown = st.report === 'unknown';
    const grouped = unknown ? [] : groupCatalogModels(st.list || [], { source: 'agent' });
    const models = grouped.filter((m) => hit(m.name, m.id, a.id, a.name));
    // An agent whose list came back empty still runs — on a model only it
    // can name. The row says so instead of offering a fake model. That is
    // a known empty catalog, not an unknown one.
    const bare = st.status === 'ready' && !unknown && !(st.list || []).length;
    const shown = !needle || models.length || st.status !== 'ready' || (bare && hit(a.id, a.name))
      || (unknown && hit(a.id, a.name, st.reason, st.default?.id, st.default?.name, st.default?.by));
    if (shown) {
      groups.push({
        kind: 'agent', id: a.id, name: a.name || a.id, status: st.status, error: st.error, models, bare, unknown,
        reason: st.reason || '', deflt: st.default || null,
      });
    }
  }
  const loading = provs.status === 'loading' || (!studio && agents.status === 'loading');
  const nothing = !loading && provs.status === 'ready' && !provs.items.length && (studio || (agents.status === 'ready' && !agents.items.length));
  // The open list is rebuilt only when the model ids or their order change,
  // or the checked row does. A store tick that leaves those alone keeps the
  // same row nodes, so the scroll is not thrown back to the top.
  const listKey = groups.map((g) => g.kind + ':' + g.id + '=' + g.models.map((m) => m.id).join(',')
    + (g.unknown ? '|unknown:' + (g.deflt?.by || '') + ':' + (g.deflt?.id || '') + ':' + (g.reason || '') : '')
    + (g.bare ? '|bare' : '')).join(';')
    + '>' + (sel.agentId || '') + '/' + (sel.providerId || '') + '/' + (sel.modelId || '');
  const modelRows = useMemo(() => groups.map((grp) => html`<div key=${grp.kind + ':' + grp.id} data-picker-kind=${grp.kind}>
          <div class="px-3 pt-2 pb-1 text-[11px] text-faint flex items-center gap-1.5">
            <span class="truncate">${grp.name}</span>
            <span class="shrink-0 rounded px-1 border border-line text-[10px] leading-4">${grp.kind === 'agent' ? 'ACP' : 'API'}</span>
            ${grp.broken && html`<span class="text-bad">· broken</span>`}
            ${grp.status === 'loading' && html`<${Spinner} size=${11} />`}
          </div>
          ${grp.status === 'loading' && !grp.models.length && html`<div class="px-3 h-8 flex items-center text-faint text-[12px]">Starting agent…</div>`}
          ${grp.status === 'error' && html`<div class="px-3 py-1.5 text-[12px] text-bad flex items-start gap-2">
            <span class="flex-1 break-words">${grp.error}</span>
            <button type="button" class="text-accent shrink-0" onClick=${() => loadAgentModels(grp.id, true)}>Retry</button>
          </div>`}
          ${grp.models.map((m) => {
            // An agent room without a stored model runs the one the agent
            // marks current: that row carries the check, so the pick the
            // button names is the same one the list shows. Composite catalog
            // ids match by their short base — never as the stored modelId.
            const selShort = modelRowId(sel.modelId || '');
            const active = !sel.fusionId && (grp.kind === 'agent'
              ? sel.runtime === 'agent' && sel.agentId === grp.id && (sel.modelId ? selShort === m.id : !!m.current)
              : (sel.runtime === (studio ? 'studio' : 'harness')) && grp.id === sel.providerId && selShort === m.id);
            const pick = grp.kind === 'agent'
              ? () => choose({ runtime: 'agent', agentId: grp.id, providerId: '', modelId: m.id, effort: 'default', upstream: '', fusionId: '' })
              : studio
                ? () => setStudioModel(room, grp.id, m.id)
                : () => choose({ runtime: 'harness', agentId: '', providerId: grp.id, modelId: m.id, effort: 'default', upstream: '', fusionId: '' });
            return html`<button key=${m.id || 'default'} type="button" onClick=${pick}
              class=${cx('w-full flex items-center gap-2 px-3 h-8 text-left hover:bg-hover', active && 'bg-hover')}>
              <span class="flex-1 truncate">${m.name || m.id}</span>
              ${m.contextWindow > 0 && html`<span class="text-[11px] text-faint">${fmtTokens(m.contextWindow)}</span>`}
              ${active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
            </button>`;
          })}
          ${grp.unknown && html`<div class="px-3 py-1.5 text-[12px] text-muted flex flex-col gap-0.5">
            <span>unknown</span>
            <span>${catalogDefaultLine(grp.deflt)}</span>
            ${grp.reason ? html`<span class="break-words">${grp.reason}</span>` : null}
          </div>`}
          ${grp.bare && html`<button type="button"
            onClick=${() => choose({ runtime: 'agent', agentId: grp.id, providerId: '', modelId: '', effort: 'default', upstream: '', fusionId: '' })}
            class=${cx('w-full flex items-center gap-2 px-3 h-8 text-left hover:bg-hover', sel.runtime === 'agent' && sel.agentId === grp.id && !sel.modelId && 'bg-hover')}>
            <span class="flex-1 truncate text-muted">This agent lists no models; it runs its own choice</span>
            ${sel.runtime === 'agent' && sel.agentId === grp.id && !sel.modelId && html`<${Icon} name="check" size=${14} class="text-accent" />`}
          </button>`}
        </div>`), [listKey + '|' + (sel.fusionId || '')]);

  // Fusions sit above the models: picking one binds the room to its lead and
  // gives the lead its sidekick. Only a room picker offers them — a form
  // field (simple) picks one runtime, not a pair.
  // A lead room runs its fusion's lead side; a sidekick room runs the sidekick
  // side of the fusion its lead leads. Either way the fusion owns the room's
  // effort and options, so the picker shows them read-only and offers no
  // control for them. A deleted fusion is no fusion: the room runs its picks.
  const sideRoom = !simple && !!sidekickOf;
  const fusionId = sideRoom ? leadInfo.fusionId : sel.fusionId;
  const fusion = fusionId ? s.fusions.items.find((f) => f.id === fusionId) : null;
  // A simple picker is a form field with no room. The band below reads and writes room
  // state, so it never mounts there: the form's own controls carry effort and session
  // options, as SideRuns does in fusions.js.
  const owned = !simple && (!!fusion || sideRoom);
  // A form field picks one runtime, not a pair — unless the caller opts into
  // fusions (the automation editor). There the rows come from the ready
  // catalog only: an error or a still-loading read offers nothing clickable,
  // not even items cached from an earlier good read.
  const fusionPick = simple && allowFusion;
  const fusionRows = fusionPick
    ? (s.fusions.status === 'ready' ? s.fusions.items : []).filter((f) => hit(f.name, f.description, sideLabel(s, f.lead), sideLabel(s, f.sidekick)))
    : !simple && !studio ? s.fusions.items.filter((f) => hit(f.name, f.description, sideLabel(s, f.lead), sideLabel(s, f.sidekick))) : [];
  // A saved fusion id in a form field is a selection, not a catalog row: the
  // button names the fusion while the catalog is ready, admits the id is gone
  // only on a ready read that lacks it, and shows the raw id while the read
  // is still unknown.
  const fusionSel = fusionPick && sel.fusionId ? sel.fusionId : '';
  const fusionReady = s.fusions.status === 'ready';
  const fusionLabel = !fusionSel ? ''
    : fusionReady ? ((s.fusions.items.find((x) => x.id === fusionSel) || {}).name || `${fusionSel} (no longer offered)`)
    : fusionSel;

  const press = usePopoverTrigger(open, setOpen);
  const info = simple ? {} : room.info || {};
  const healthRuntime = info.runtime || sel.runtime;
  const broken = isBindingBroken(info);
  const checked = catalogChecked(s, healthRuntime);
  const failed = catalogFailed(s, healthRuntime);
  const missing = bindingName(info, s);
  const offer = fallbackOffer(info, s);
  const storedLabel = sel.runtime === 'agent' ? agentModelLabel(s, sel.agentId, sel.modelId) : cur ? (cur.name || cur.id) : sel.modelId || 'Choose model';
  const label = fusionLabel || (fusion ? fusion.name : chipName(storedLabel, info, checked));
  const providerRow = (s.providers.items || []).find((x) => x.id === (info.providerId || sel.providerId));
  // A fallback pick is a rebind: the room moves to the role's model.
  const useFallback = () => {
    const pv = info.bindingFallback;
    if (!pv) return;
    if (studio && !pv.agentId) setStudioModel(room, pv.providerId, pv.modelId);
    else choose(pv.agentId
      ? { runtime: 'agent', agentId: pv.agentId, providerId: '', modelId: '', effort: 'default', upstream: '' }
      : { runtime: 'harness', agentId: '', providerId: pv.providerId, modelId: pv.modelId, effort: 'default', upstream: '' });
    setOpen(false);
  };
  const chosen = sel.runtime === 'agent' || sel.runtime === 'fusion' || !!((sel.runtime === 'harness' || sel.runtime === 'studio') && sel.modelId);
  // The record's pending is the pick that applies to the next turn — the
  // chip names it already, and this small marker says it is not running yet.
  const pending = simple ? null : room.info?.pending;
  const pendOpts = agentOptionMap(pending?.options);
  return html`<div class="relative min-w-0 flex items-center">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} aria-haspopup="dialog" aria-expanded=${open}
      data-binding=${broken ? 'broken' : 'ok'}
      title=${broken && failed ? COULD_NOT_CHECK : label}
      aria-label=${label}
      class=${cx('flex min-w-0 items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13px] hover:bg-hover max-w-[44vw] sm:max-w-64', chosen ? 'text-fg' : 'text-warn', broken && checked && 'text-warn')}>
      ${fusion || fusionSel ? html`<${Icon} name="link" size=${14} class="text-accent shrink-0" />`
        : studio ? html`<${Icon} name=${studio === 'speech' ? 'volume' : studio} size=${14} class="text-accent shrink-0" />`
          : sel.runtime === 'agent' && html`<${Icon} name="bot" size=${14} class="text-faint shrink-0" />`}
      <span class="truncate">${label}</span>
      ${!owned && sel.runtime === 'harness' && sel.effort && sel.effort !== 'default' && html`<span class="text-faint shrink-0">${sel.effort}</span>`}
      ${!owned && (pending?.runtime === 'agent' || pending?.runtime === 'harness') && html`<span class="text-faint shrink-0 text-[11px]">next turn</span>`}
      <${Icon} name="chevronDown" size=${14} class="text-faint" />
    </button>
    ${broken && failed && html`<button type="button" onClick=${() => (healthRuntime === 'agent' ? loadAgents() : loadProviders())}
      aria-label="Retry checking this model" title=${COULD_NOT_CHECK}
      class="text-[12px] text-accent shrink-0 px-1">Retry</button>`}
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement=${placement} label="Choose model" scroll="list" class="sm:w-[400px]">
      <div class="shrink-0 bg-raised flex items-center gap-2 px-3 h-11 border-b border-line">
        <${Icon} name="search" class="text-faint" />
        <input ref=${searchRef} autofocus value=${q} onInput=${(e) => setQ(e.target.value)} placeholder="Search models"
          class="flex-1 bg-transparent outline-none text-[13px]" />
      </div>
      <div ref=${bodyRef} data-scroll="list" class="flex-1 min-h-0 overflow-y-auto">
      <div class="py-1">
        ${broken && checked && html`<div data-binding-missing class="px-3 py-2.5 border-b border-line">
          <div class="text-[13px] font-medium break-words">${missingRowTitle(missing)}</div>
          ${(providerRow?.name || info.providerId) && html`<div class="text-[12px] text-muted break-words mt-0.5">${providerRow?.name || info.providerId}</div>`}
          <div class="mt-1.5 flex flex-wrap items-center gap-2">
            ${offer && html`<${Button} onClick=${useFallback}>${offer}</${Button}>`}
            <${Button} kind="ghost" onClick=${() => searchRef.current?.focus()}>Choose another model</${Button}>
          </div>
        </div>`}
        ${loading && !groups.length && html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} /> Loading providers…</div>`}
        ${provs.status === 'error' && html`<div class="p-2"><${ErrorBlock} title="Providers unavailable" message=${provs.error} onRetry=${loadProviders} /></div>`}
        ${!studio && agents.status === 'error' && html`<div class="p-2"><${ErrorBlock} title="Agents unavailable" message=${agents.error} onRetry=${loadAgents} /></div>`}
        ${nothing && !(fusionPick && s.fusions.status === 'ready' && s.fusions.items.length > 0) && html`<div class="px-3 py-4 text-muted">
          Nothing to chat with yet. <a class="text-accent underline" href="#/" onClick=${() => setOpen(false)}>Set one up</a>.
        </div>`}
        ${!loading && !nothing && !groups.length && !(fusionPick && fusionRows.length > 0) && html`<div class="px-3 py-4 text-muted">${q.trim() ? `No model matches “${q}”.` : 'No models are listed for these providers.'}</div>`}
        ${fusionRows?.length > 0 && html`<div data-picker-kind="fusion">
          <div class="px-3 pt-2 pb-1 text-[11px] text-faint flex items-center gap-1.5">
            <span class="truncate">NusaShell Fusion</span>
            <span class="shrink-0 rounded px-1 border border-line text-[10px] leading-4">Lead + sidekick</span>
          </div>
          ${fusionRows.map((f) => {
            const active = sel.fusionId === f.id;
            return html`<button key=${f.id} type="button" onClick=${() => {
              if (fusionPick) { if (!active) choose({ runtime: 'fusion', fusionId: f.id, agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '' }); }
              else if (!active) setFusion(room, f.id);
              setOpen(false);
            }}
              class=${cx('w-full flex items-center gap-2 px-3 py-1.5 text-left hover:bg-hover', active && 'bg-hover')}>
              <${Icon} name="link" size=${14} class="text-accent shrink-0" />
              <span class="flex-1 min-w-0">
                <span class="block truncate" title=${f.name}>${f.name}</span>
                <span class="block truncate text-[11px] text-faint">${sideLabel(s, f.lead)} → ${sideLabel(s, f.sidekick)}</span>
              </span>
              ${active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
            </button>`;
          })}
        </div>`}
        ${modelRows}
      </div>
      </div>
      ${sideRoom && !fusion && html`<div class="shrink-0 border-t border-line bg-raised px-3 py-2.5 text-[12px] text-muted">Reading the fusion…</div>`}
      ${!simple && fusion && html`<${FusionSummary} s=${s} fusion=${fusion} room=${room} sideRoom=${sideRoom} close=${() => setOpen(false)} />`}
      ${!studio && !owned && !simple && (cur || sel.runtime === 'agent') && html`<div data-scroll="controls" class="shrink-0 min-h-0 overflow-y-auto border-t border-line bg-raised" style=${{ maxHeight: 'calc(var(--panel-room) * 0.4)' }}>
      ${cur && html`<div class="px-3 py-2.5 grid grid-cols-2 gap-x-3 gap-y-2">
        <label class="flex flex-col gap-1 min-w-0 only-of-type:col-span-full">
          <span class="text-xs text-muted truncate">Reasoning effort</span>
          <${Select} dense label="Reasoning effort" class="w-full" value=${sel.effort || 'default'}
            options=${[{ value: 'default', text: 'Default' }, ...efforts.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) }))]}
            onChange=${(v) => setSelection(room, { effort: v })} />
        </label>
        ${upCtl.show && html`<label class="flex flex-col gap-1 min-w-0">
          <span class="text-xs text-muted truncate flex items-center gap-1.5">Upstream ${upCtl.loading && html`<${Spinner} size=${11} class="text-faint" />`}</span>
          <${Select} dense label="Upstream" class="w-full" search value=${sel.upstream || ''}
            options=${[{ value: '', text: 'Auto' }, ...upCtl.list.map((p) => ({ value: p.slug, text: p.name }))]}
            onChange=${(v) => setSelection(room, { upstream: v })} />
          ${upCtl.error && html`<span class="flex items-center gap-2 text-[11px]">
            <span class="flex-1 text-bad">Upstreams unavailable</span>
            <button type="button" class="text-accent shrink-0" onClick=${() => setUpToken((n) => n + 1)}>Retry</button>
          </span>`}
        </label>`}
      </div>`}
      ${sel.runtime === 'agent' && html`<div class="px-3 py-2.5 flex flex-col gap-2">
        ${agentOpts.status === 'loading' && html`<div class="flex items-center gap-2 text-faint text-xs"><${Spinner} size=${12} /> Asking the agent…</div>`}
        <${AgentOptionsNotice} room=${room} />
        ${agentOpts.status === 'ready' && !agentOpts.list.length && !catalogEfforts.length && (agentOpts.report === 'empty'
          ? html`<div class="flex items-center gap-2 text-faint text-xs">
              <span class="flex-1">The agent reports no options right now.</span>
              <button type="button" class="text-accent shrink-0" onClick=${() => loadAgentOptions(room, { force: true })}>Refresh</button>
            </div>`
          : html`<p class="text-faint text-xs">This agent offers no session options.</p>`)}
        ${catalogEfforts.length > 0 && !agentOpts.list.some((o) => o.id === 'reasoning_effort') && html`<label class="flex flex-col gap-1 min-w-0">
          <span class="flex items-center gap-1.5 text-xs text-muted min-w-0">
            <span class="truncate">Reasoning effort</span>
            <span class="text-[11px] text-faint shrink-0">from agent catalog</span>
          </span>
          <${Select} dense label="Reasoning effort" class="w-full"
            value=${agentOptionMap(room.sel.agentOptions).reasoning_effort || agentOptionMap(room.info?.pending?.options).reasoning_effort || 'default'}
            options=${[{ value: 'default', text: 'Default' }, ...catalogEfforts.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) }))]}
            onChange=${(v) => {
              const val = v === 'default' ? '' : v;
              // Catalog-split effort is not yet an agent option: stage it on
              // the selection (or park it when setSessionOption knows the key).
              if (setSessionOption(room, 'reasoning_effort', val) === 'missing') {
                setSelection(room, { agentOptions: { ...agentOptionMap(room.sel.agentOptions), reasoning_effort: val } });
              }
            }} />
        </label>`}
        ${agentOpts.list.length > 0 && html`<div class="grid grid-cols-2 gap-x-3 gap-y-2">
          ${agentOpts.list.map((o) => html`<label class="flex flex-col gap-1 min-w-0 only-of-type:col-span-full" key=${o.id}>
            <span class="flex items-center gap-1.5 text-xs text-muted min-w-0" title=${o.description || o.name}>
              <span class="truncate">${o.name}</span>
              ${pendOpts[o.id] !== undefined && html`<span class="text-[11px] text-faint shrink-0">next turn</span>`}
            </span>
            ${o.deferred != null
              // A stored pick the session does not offer: shown as itself,
              // never as the active choice, and kept for when it appears.
              ? html`<${Select} dense label=${o.name} class="w-full" disabled value=${o.deferred}
                    options=${[{ value: o.deferred, text: o.deferred }]} />
                  <span class="text-[11px] text-faint">Not offered — saved for when it is.</span>`
              : o.type === 'boolean'
                ? html`<${Select} dense label=${o.name} class="w-full" value=${sessionOptionValue(room, o)}
                    options=${[{ value: 'true', text: 'On' }, { value: 'false', text: 'Off' }]}
                    onChange=${(v) => setSessionOption(room, o.id, v)} />`
                : html`<${Select} dense label=${o.name} class="w-full" search=${(o.choices || []).length > 8} value=${sessionOptionValue(room, o)}
                    options=${(o.choices || []).map((c) => ({ value: c.value, text: c.name || c.value }))}
                    onChange=${(v) => setSessionOption(room, o.id, v)} />`}
          </label>`)}
        </div>`}
        ${(agentOpts.list.length > 0 || catalogEfforts.length > 0) && html`<p class="text-[11px] text-faint">${busy || Object.keys(pendOpts).length
          ? 'Applies to the next turn.'
          : !room.id ? 'Applies to the thread this message starts.' : ''}</p>`}
      </div>`}
      </div>`}
      <div class="shrink-0 bg-raised flex border-t border-line">
        <a href=${'#/settings/providers' + (sel.providerId ? '/' + encodeURIComponent(sel.providerId) : '')} onClick=${() => setOpen(false)}
          class="flex-1 flex items-center gap-2 px-3 h-9 text-muted hover:text-fg hover:bg-hover">
          <${Icon} name="server" size=${14} /> Providers
        </a>
        ${!studio && html`<a href="#/settings/agents" onClick=${() => setOpen(false)}
          class="flex-1 flex items-center gap-2 px-3 h-9 text-muted hover:text-fg hover:bg-hover border-l border-line">
          <${Icon} name="bot" size=${14} /> Agents
        </a>`}
        ${(!simple || allowFusion) && !studio && html`<a href="#/settings/fusions" onClick=${() => setOpen(false)}
          class="flex-1 flex items-center gap-2 px-3 h-9 text-muted hover:text-fg hover:bg-hover border-l border-line">
          <${Icon} name="link" size=${14} /> Fusions
        </a>`}
      </div>
    </${Popover}>
  </div>`;
}

// FusionSummary says what a fusion's room runs as, read-only: each side's
// runtime and effort, with the links that go to the fusion and its other
// thread. The effort is the fusion's; the picker does not change it.
function FusionSummary({ s, fusion, room, sideRoom, close }) {
  return html`<div class="shrink-0 border-t border-line bg-raised px-3 py-2.5 flex flex-col gap-2 text-[12px]">
    ${[['Lead', fusion.lead], ['Sidekick', fusion.sidekick]].map(([role, side]) => html`<div key=${role} class="flex items-center gap-2 min-w-0">
      <span class="shrink-0 text-faint w-16">${role}</span>
      <span class="truncate min-w-0">${sideLabel(s, side)}</span>
      <span class="shrink-0 text-muted truncate">· ${sideEffort(side)}</span>
    </div>`)}
    <div class="flex items-center gap-3">
      <a href=${'#/settings/fusions/' + encodeURIComponent(fusion.id)} onClick=${close} class="text-accent hover:underline">Edit fusion</a>
      ${sideRoom
        ? html`<a href=${'#/c/' + encodeURIComponent(room.info.sidekickOf)} onClick=${close} class="text-accent hover:underline">Lead thread</a>`
        : room.info?.sidekickId
          ? html`<a href=${'#/c/' + encodeURIComponent(room.info.sidekickId)} onClick=${close} class="text-accent hover:underline">Sidekick thread</a>`
          : html`<span class="text-faint">Sidekick opens on first handoff</span>`}
    </div>
  </div>`;
}

const base = (p) => (p ? p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || p : '');

export function WorkspacePicker({ room }) {
  const s = useStore();
  const sel = selection(room);
  const studio = studioKind(room);
  const outDir = studioOutputDir(studio);
  const fallbackBase = s.boss?.workspace || '';
  const defaultTitle = fallbackBase ? `Default: ${fallbackBase}/${outDir}` : `Default: NusaBoss workspace/${outDir}`;
  // A room in a project works in the project's folders; the chip names the
  // project and opens its editor instead of a folder browser.
  const projectId = room.id ? room.info?.projectId : s.newProjectId;
  const project = projectId && s.projects.items.find((p) => p.id === projectId);
  const [open, setOpen] = usePopoverOpen(!project);
  const press = usePopoverTrigger(open, setOpen);
  if (project) {
    return html`<button type="button" onClick=${() => editProject(project)} title=${project.folders.join('\n')}
      class="flex min-w-0 items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13px] text-muted hover:text-fg hover:bg-hover max-w-[40vw] sm:max-w-56">
      <${Icon} name="layers" size=${15} class="shrink-0" /><span class="truncate">${project.name}</span>
    </button>`;
  }
  return html`<div class="relative min-w-0">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} aria-haspopup="dialog" aria-expanded=${open} title=${sel.workspace || (studio ? defaultTitle : 'Choose a working directory')}
      class="flex w-full min-w-0 items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13px] text-muted hover:text-fg hover:bg-hover max-w-[40vw] sm:max-w-56">
      <${Icon} name="folder" size=${15} />
      <span class="truncate">${base(sel.workspace) || (studio ? 'Output' : 'Workspace')}</span>
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="top-start" label=${studio ? 'Output directory' : 'Working directory'} class="sm:w-[420px] flex flex-col">
      ${open && html`<${FolderBrowser} scroll="panel" start=${sel.workspace || ''} title=${studio ? 'Output directory' : 'Working directory'}
        onPick=${(path) => { setSelection(room, { workspace: path }); setOpen(false); }} onCancel=${() => setOpen(false)} />`}
    </${Popover}>
  </div>`;
}

// fmtCost writes an agent's reported session cost in its own currency; a code
// the browser does not know is shown as given.
function fmtCost({ amount, currency }) {
  try {
    return new Intl.NumberFormat(undefined, { style: 'currency', currency, maximumFractionDigits: amount < 1 ? 4 : 2 }).format(amount);
  } catch { return `${amount} ${currency}`; }
}

const finite = (n) => (typeof n === 'number' && Number.isFinite(n) ? n : null);

// meterAgent is the name already on the client, or the room's agent id.
// A model id is not a stand-in for it.
function meterAgent(room) {
  const id = room.info?.agentId || selection(room).agentId || '';
  const named = id && state.agents.items.find((a) => a.id === id)?.name;
  return (named && String(named).trim()) || id;
}

function costClause(cost) {
  if (!cost || typeof cost.amount !== 'number' || !Number.isFinite(cost.amount)) return '';
  if (typeof cost.currency !== 'string' || !cost.currency.trim()) return '';
  return ` · session cost ${fmtCost(cost)}`;
}

// contextRing is the one footer ring. A missing figure is not a zero: an
// agent room with no report is a hollow ring, and a provider room with no
// window is nothing. The percent is used/size, rounded, and not capped.
// The count is the agent's live report, or the server's estimate for a
// provider model. A missing estimate is not a zero, and a turn's own
// usage is not the session figure.
export function contextRing(room) {
  const agent = selection(room).runtime === 'agent';
  const c = room.ctx;
  const total = finite(c?.total) > 0 ? c.total : null;
  const used = agent ? finite(c?.live) : finite(c?.estimate);
  const who = meterAgent(room);
  if (total == null || used == null) {
    if (!agent) return null;
    return { hollow: true, text: `Context not reported by ${who}. Nothing has arrived from it yet.` };
  }
  const pct = Math.round((used / total) * 100);
  const qualifier = pct > 100 ? 'over' : agent ? 'live' : 'estimated';
  let text = `${pct}% (${fmtTokens(used)} / ${fmtTokens(total)}) context used · ${qualifier}`;
  text += costClause(c.cost);
  return { hollow: false, pct, text };
}

export function ContextMeter({ room }) {
  useStore();
  const view = contextRing(room);
  if (!view) return null;
  const r = 7, len = 2 * Math.PI * r;
  const pct = view.hollow ? 0 : view.pct;
  const color = pct >= 90 ? 'var(--bad)' : pct >= 70 ? 'var(--warn)' : 'var(--accent)';
  return html`<span class="group relative inline-flex shrink-0 items-center justify-center size-8" tabindex="0" role="img" aria-label=${view.text}>
    <svg width="18" height="18" viewBox="0 0 18 18" aria-hidden="true">
      <circle cx="9" cy="9" r=${r} fill="none" stroke="var(--line)" stroke-width="2.5" />
      ${!view.hollow && pct > 0 && html`<circle cx="9" cy="9" r=${r} fill="none" stroke=${color} stroke-width="2.5" stroke-linecap="round"
        stroke-dasharray=${`${(pct / 100) * len} ${len}`} transform="rotate(-90 9 9)" />`}
    </svg>
    <span role="tooltip" class="pointer-events-none absolute bottom-full right-0 mb-2 w-64 whitespace-normal text-left rounded-lg border border-line bg-raised px-2.5 py-1.5 text-xs shadow-pop opacity-0 group-hover:opacity-100 group-focus:opacity-100 transition-opacity">${view.text}</span>
  </span>`;
}

// rootOf is the thread folder a path sits in, or '' when none of them holds it.
export function rootOf(list, path) {
  return list.find((x) => path === x || path.startsWith(x + '/')) || '';
}

// RootPicker shows the folder in use and switches between the folders it is
// given when there is more than one. The side pane's Files and Terminal panes
// pass the thread's folders; the Git pane passes the folders git serves.
export function RootPicker({ roots, path, onPick }) {
  const list = roots.list || [];
  if (list.length < 2) return html`<span class="flex items-center gap-1.5 min-w-0 text-[12px] text-muted" title=${path}><${Icon} name="folder" size=${13} class="shrink-0" /><bdi class="truncate">${path}</bdi></span>`;
  const root = rootOf(list, path);
  return html`<span class="flex items-center gap-1.5 min-w-0 text-[12px] text-muted">
    <${Icon} name="folder" size=${13} class="shrink-0" />
    <${Select} dense label="Folder" class="w-40" value=${root} onChange=${onPick}
      options=${[...(!root ? [{ value: '', text: 'Other folder' }] : []), ...list.map((x) => ({ value: x, text: x.split('/').pop() || x }))]} />
    ${path !== root && html`<bdi class="truncate" title=${path}>${root ? path.slice(root.length) : path}</bdi>`}
  </span>`;
}
