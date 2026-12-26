// ThreadSettingsChip folds the thread's settings — model, effort or
// generation, agent options, persona, workspace, and context — into one
// button and one tabbed popover. The tabs reuse the bodies the composer
// pickers render, so no capability is forked and no behavior is duplicated.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { state, useStore } from '../lib/store.js';
import { api } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { selection, studioKind, studioParams, studioOptions, agentOptionMap, agentChipVisible, sessionOptionValue, isBossRoom } from '../lib/chat.js';
import { groupCatalogModels, modelRowId } from '../lib/models.js';
import { catalogChecked, chipName } from '../lib/binding.js';
import { generationSummary, useStudioCaps, GenerationBody } from './studio.js';
import { ModelBody, WorkspaceBody, RunsOnField, MachineFolderField, EffortField, contextRing, agentModelLabel } from './pickers.js';
import { SessionOptionsBody } from './agentbar.js';
import { PersonaList } from './personas.js';
import { editProject } from './projects.js';
import { Icon } from './icons.js';
import { Popover, IconButton, usePopoverTrigger, cx } from './ui.js';

export { EffortField } from './pickers.js';

// threadSettingsLabel is the chip's one-line answer: the model's display
// name, then the effort or generation summary when one is set. The name
// comes from the same helpers the model picker's trigger uses.
export function threadSettingsLabel(room, { fresh: _fresh, studio } = {}) {
  const s = state;
  const sel = selection(room);
  const kind = studio || studioKind(room);
  const info = room?.info || {};
  const provs = s.providers;
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);
  const fusion = sel.fusionId ? s.fusions.items.find((f) => f.id === sel.fusionId) : null;
  const storedLabel = sel.runtime === 'agent' ? agentModelLabel(s, sel.agentId, sel.modelId)
    : cur ? (cur.name || cur.id) : sel.modelId || 'Choose model';
  const model = fusion ? fusion.name : chipName(storedLabel, info, catalogChecked(s, info.runtime || sel.runtime));
  let detail = '';
  if (kind) {
    detail = generationSummary(kind, studioParams(room), studioOptions(room));
  } else if (sel.runtime === 'agent') {
    const opt = (room.agentOptions?.list || []).find((o) => o.id === 'reasoning_effort');
    const effort = opt ? sessionOptionValue(room, opt)
      : (agentOptionMap(room.sel?.agentOptions).reasoning_effort || agentOptionMap(room.info?.pending?.options).reasoning_effort || '');
    detail = effort && effort !== 'default' ? effort : '';
  } else if (cur) {
    // The effort the field shows: a variant group's own effort when the
    // pick sits in one (#193), else the room's stored effort.
    const selModelId = sel.modelId || '';
    const prov = provs.items.find((g) => g.id === sel.providerId);
    const selGroup = groupCatalogModels((prov?.models || []).filter((m) => m.listed !== false), { source: 'provider' })
      .find((r) => r.variantGroup && (r.id === modelRowId(selModelId) || (r.variantMembers || []).some((m) => m.id === selModelId))) || null;
    const effort = selGroup ? (cur?.variant?.effort || 'default') : (sel.effort || 'default');
    detail = effort !== 'default' ? effort : '';
  }
  return { model, detail, text: detail ? `${model} · ${detail}` : model };
}

// effortVisible mirrors EffortField's render gate — a provider model
// picked, or an agent catalog that splits an effort the session options do
// not already offer — outside studio and fusion-owned rooms — so the
// Effort heading shows only when the field has something to draw.
function effortVisible(room, s, sel, kind, opts) {
  if (kind || room.info?.sidekickOf) return false;
  if (sel.fusionId && s.fusions.items.some((f) => f.id === sel.fusionId)) return false;
  const provs = s.providers;
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);
  if (cur) return true;
  if (sel.runtime !== 'agent' || !sel.agentId) return false;
  const agentGrouped = groupCatalogModels(s.agentModels?.[sel.agentId]?.list || [], { source: 'agent' });
  const agentPick = agentGrouped.find((m) => (sel.modelId ? m.id === modelRowId(sel.modelId) : m.current));
  // A variant group draws its own per-key controls — they pick member
  // ids, not the reasoning_effort session option the exclusion guards.
  if (agentPick?.variantGroup) return true;
  return (agentPick?.efforts || []).length > 0 && !(opts?.list || []).some((o) => o.id === 'reasoning_effort');
}

export function ThreadSettingsChip({ room, fresh = false, studio = '', onClosed }) {
  const s = useStore();
  const sel = selection(room);
  const kind = studio || studioKind(room);
  const [open, setOpen] = useState(false);
  const press = usePopoverTrigger(open, setOpen);
  // The popover's tab. It lives on the chip, not inside the Popover, so it
  // survives the panel's unmount on close — the open effect below returns
  // it to the first tab every time, and nothing persists a pick.
  const [tab, setTab] = useState(kind ? 'generation' : 'model');
  const tabEls = useRef({});
  const mo = studioOptions(room);
  // Only a studio room reads its model's media capabilities; the hook runs
  // unconditionally with empty picks everywhere else, as GenerationPicker.
  const capsState = useStudioCaps(kind ? sel.providerId : '', kind ? sel.modelId : '', mo.endpoint || '');
  const { text } = threadSettingsLabel(room, { fresh, studio: kind });
  const close = () => setOpen(false);

  // onClosed runs once per open→close transition, whichever path closed the
  // popover — a pick, a light dismiss, Escape, or the trigger itself.
  const wasOpen = useRef(false);
  useEffect(() => {
    if (wasOpen.current && !open) onClosed?.();
    wasOpen.current = open;
  }, [open, onClosed]);

  const isFresh = fresh || !room?.id;
  const tabs = kind
    ? [{ id: 'generation', label: 'Generation', icon: 'sliders' }, { id: 'output', label: 'Output', icon: 'folder' }]
    : [{ id: 'model', label: 'Model', icon: 'sliders' }, { id: 'workspace', label: 'Workspace', icon: 'folder' },
      ...(!isFresh ? [{ id: 'persona', label: 'Persona', icon: 'spark' }] : [])];
  const firstTab = tabs[0].id;
  // Every open starts on the first tab — Model, or Generation in a studio
  // room. A layout effect, so the corrected tab paints instead of the one
  // the last visit left behind.
  useLayoutEffect(() => { if (open) setTab(firstTab); }, [open, firstTab]);

  // Arrow keys walk the visible tabs and move focus with the selection;
  // Home and End jump to the ends. The list keeps its own keys — this
  // handler only sees keys pressed inside the strip.
  const onTabKey = (e) => {
    const ids = tabs.map((t) => t.id);
    const i = Math.max(0, ids.indexOf(tab));
    let n = -1;
    if (e.key === 'ArrowRight') n = (i + 1) % ids.length;
    else if (e.key === 'ArrowLeft') n = (i - 1 + ids.length) % ids.length;
    else if (e.key === 'Home') n = 0;
    else if (e.key === 'End') n = ids.length - 1;
    if (n < 0) return;
    e.preventDefault();
    setTab(ids[n]);
    tabEls.current[ids[n]]?.focus();
  };

  // The agent-gone card asks for the model tab by raising
  // room.pickAgents, as it does for ModelPicker.
  const [agentJump, setAgentJump] = useState(0);
  useEffect(() => {
    if (!room?.pickAgents) return;
    room.pickAgents = false;
    setOpen(true);
    setTab(firstTab);
    setAgentJump((n) => n + 1);
  }, [room?.pickAgents]);

  // The composer's removed-machine line asks for the Workspace tab by
  // raising room.pickWorkspace, the same flag pickAgents uses for Model.
  useEffect(() => {
    if (!room?.pickWorkspace) return;
    room.pickWorkspace = false;
    setOpen(true);
    setTab(tabs.some((t) => t.id === 'workspace') ? 'workspace' : firstTab);
  }, [room?.pickWorkspace]);

  // A sidekick room names its fusion through its lead: the same read
  // ModelPicker makes, so the body's fusion summary lines stay honest.
  const sidekickOf = room?.info?.sidekickOf || '';
  const [leadInfo, setLeadInfo] = useState({ fusionId: '', title: '' });
  const leadSeq = useRef(0);
  const readLead = (quiet) => {
    if (!open || !sidekickOf) return;
    const mine = ++leadSeq.current;
    api.conversation(sidekickOf).then((info) => {
      if (mine === leadSeq.current) setLeadInfo({ fusionId: info.fusionId || '', title: info.title || '' });
    }, () => {
      // A quiet failure keeps the last answer; the open read still resets.
      if (mine === leadSeq.current && !quiet) setLeadInfo({ fusionId: '', title: '' });
    });
  };
  useEffect(() => { readLead(); }, [open, sidekickOf]);
  // A conversation notice naming the lead room — or no room — may have
  // changed its fusion: re-read quietly. Display data only; nothing the
  // owner picked or typed lives here.
  useFreshness(['conversation'], ({ all, changes }) => {
    if (open && sidekickOf && (all || changes.some((c) => !c.id || c.id === sidekickOf))) readLead(true);
  });

  const opts = room.agentOptions;
  // The same gate AgentOptions applies: an agent selected that is not
  // fusion-owned and whose option list is not a definitive empty. A fresh
  // thread has no id yet — its options are the agent's own list
  // (`GET /api/agents/:id/options`), the same probe an existing room reads,
  // and a pick stages on the draft until the first message creates the room.
  // Effective fusion id, the same gate effortVisible and ModelBody's owned
  // read: a fresh thread's pick lives in sel.fusionId before any room info
  // exists, and an existing room's pick is staged there until annotate lands.
  const runsFusion = !!room.info?.sidekickOf || (!!sel.fusionId && s.fusions.items.some((f) => f.id === sel.fusionId));
  const agentSection = !!sel.agentId && !runsFusion && agentChipVisible(opts);
  const warn = !!opts?.error && agentSection;

  const projectId = room.id ? room.info?.projectId : s.newProjectId;
  const project = projectId && (s.projects?.items || []).find((p) => p.id === projectId);
  const effort = effortVisible(room, s, sel, kind, opts);
  const view = contextRing(room);
  const ctxText = view && !view.hollow ? view.text : '';
  // The folder half of the Workspace (or studio Output) tab: a project
  // room names its project and lists its folders read-only — edits live
  // in project settings.
  // A project room on a machine keeps its project but works in the
  // machine's folder: the local project folders mean nothing there, so the
  // remote folder field takes their place. The Runs-on select shows under
  // the same rule the plain picker uses — a saved machine or an existing
  // ssh binding.
  const onMachine = sel.environment === 'ssh';
  const sshMachine = onMachine ? (s.sshTargets?.items || []).find((t) => t.id === sel.environmentTargetId) : null;
  // Studio, NusaBoss, and sandboxed rooms run on this computer only — the
  // same gate WorkspaceBody applies before offering "Runs on".
  const localOnlyRoom = isBossRoom({ id: room?.id, ...(room?.info || {}) }) || !!room?.info?.sandboxed || !!kind;
  const showRunsOn = !localOnlyRoom && ((s.sshTargets?.items || []).length > 0 || onMachine);
  const folderPanel = project
    ? html`<div>
        ${showRunsOn && html`<div class="px-3 pt-2.5"><${RunsOnField} room=${room} /></div>`}
        ${onMachine
          ? sshMachine && html`<${MachineFolderField} room=${room} machine=${sshMachine} onDone=${close} />`
          : html`<div>
        <div class="flex items-center gap-2 px-3 pt-2.5 pb-1.5">
          <span class="flex-1 min-w-0 truncate text-xs text-muted">${project.name}</span>
          <button type="button" onClick=${() => editProject(project)} class="text-xs text-accent hover:underline shrink-0">Edit project</button>
        </div>
        ${project.folders?.length > 0 && html`<ul aria-label="Project folders" class="flex flex-col gap-1 px-3 pb-3">
          ${project.folders.map((f, i) => html`<li key=${f} class="flex items-center gap-2 min-w-0 text-sm">
            <${Icon} name="folder" size=${14} class="shrink-0 text-faint" />
            <span class="min-w-0 flex-1 truncate text-muted" title=${f}>${f}</span>
            ${i === 0 && html`<span class="shrink-0 text-2xs text-faint">Primary</span>`}
          </li>`)}
        </ul>`}
      </div>`}
      </div>`
    : html`<${WorkspaceBody} room=${room} studio=${kind} onDone=${close} />`;

  return html`<div class="relative min-w-0">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick}
      aria-haspopup="dialog" aria-expanded=${open} aria-label=${'Thread settings: ' + text} title=${text}
      class="flex min-w-0 items-center gap-1.5 h-10 sm:h-8 px-2.5 rounded-lg text-sm text-muted hover:text-fg hover:bg-hover max-w-[60vw] sm:max-w-[40vw]">
      <${Icon} name="sliders" size=${15} class="shrink-0" />
      <span class="truncate">${text}</span>
      ${warn && html`<span class="size-1.5 rounded-full bg-warn shrink-0" aria-hidden="true" title="Session options can't be read right now"></span>`}
      <${Icon} name="chevronDown" size=${14} class="text-faint shrink-0" />
    </button>
    <${Popover} open=${open} onClose=${close} layer="top" placement="top-start" label="Thread settings" class="sm:w-[420px] h-[min(75dvh,640px)] flex flex-col">
      <div class="flex items-stretch shrink-0">
        <div role="tablist" aria-label="Thread settings" class="flex flex-1 min-w-0 border-b border-line" onKeyDown=${onTabKey}>
          ${tabs.map((t) => html`<button key=${t.id} ref=${(el) => { tabEls.current[t.id] = el; }}
            type="button" role="tab" aria-selected=${tab === t.id} tabIndex=${tab === t.id ? 0 : -1}
            onClick=${() => setTab(t.id)}
            class=${cx('flex-1 min-w-0 flex items-center justify-center gap-1.5 h-9 px-3 -mb-px border-b-2 text-sm whitespace-nowrap',
              tab === t.id ? 'border-accent text-fg' : 'border-transparent text-muted hover:text-fg hover:bg-hover')}>
            <${Icon} name=${t.icon} size=${14} class="shrink-0 hidden sm:block" /><span class="truncate">${t.label}</span>
          </button>`)}
        </div>
        <div class="flex items-center ps-2 pe-3 shrink-0 border-b border-line">
          <${IconButton} icon="x" label="Close thread settings" onClick=${close} />
        </div>
      </div>
      <div class="flex-1 min-h-0 flex flex-col">
        ${kind && html`<div role="tabpanel" aria-label="Generation"
            class=${tab === 'generation' ? 'flex-1 min-h-0 flex flex-col overflow-y-auto' : 'hidden'}>
          <${GenerationBody} room=${room} kind=${kind} capsState=${capsState} />
        </div>
        <div role="tabpanel" aria-label="Output"
            class=${tab === 'output' ? 'flex-1 min-h-0 flex flex-col overflow-y-auto' : 'hidden'}>
          ${folderPanel}
        </div>`}
        ${!kind && html`<div role="tabpanel" aria-label="Model"
            class=${tab === 'model' ? 'flex-1 min-h-0 flex flex-col' : 'hidden'}>
          <${ModelBody} room=${room} onClose=${close} active=${agentJump} leadInfo=${leadInfo} showEffort=${false} showAgentOptions=${false} />
          <div class="shrink-0 max-h-[45%] overflow-y-auto">
            ${effort && html`<div class="px-3 pt-3 pb-1 text-xs text-faint">Effort</div>
              <div class="px-3 pb-3"><${EffortField} room=${room} /></div>`}
            ${agentSection && html`<div class="px-3 pt-3 pb-1 text-xs text-faint">Agent options</div>
              <${SessionOptionsBody} room=${room} showHeading=${false} />`}
            ${ctxText && html`<div class="px-3 pt-3 pb-1 text-xs text-faint">Context</div>
              <div class="px-3 pb-3 text-xs text-muted">${ctxText}</div>`}
          </div>
        </div>
        <div role="tabpanel" aria-label="Workspace"
            class=${tab === 'workspace' ? 'flex-1 min-h-0 flex flex-col overflow-y-auto' : 'hidden'}>
          ${folderPanel}
        </div>
        ${!isFresh && html`<div role="tabpanel" aria-label="Persona"
            class=${tab === 'persona' ? 'flex-1 min-h-0 flex flex-col overflow-y-auto' : 'hidden'}>
          <${PersonaList} room=${room} onPicked=${close} />
        </div>`}`}
      </div>
    </${Popover}>
  </div>`;
}

// ContextBar is the context meter's row form: a thin bar and the percentage,
// desktop only — the phone row spends its targets elsewhere, and the full
// numbers live in the chip's Context tab and this tooltip. It returns
// nothing where contextRing has no view, as the ring did.
export function ContextBar({ room }) {
  const view = contextRing(room);
  if (!view) return null;
  const pct = view.hollow ? 0 : view.pct;
  const color = pct >= 90 ? 'var(--bad)' : pct >= 70 ? 'var(--warn)' : 'var(--accent)';
  return html`<span class="group relative hidden sm:inline-flex items-center gap-1.5 shrink-0" tabindex="0" role="img" aria-label=${view.text}>
    <div class="h-1.5 w-10 rounded-full bg-line overflow-hidden"><div class="h-full rounded-full" style=${{ width: pct + '%', background: color }}></div></div>
    <span class="text-2xs tabular-nums text-muted">${view.hollow ? '—' : pct + '%'}</span>
    <span role="tooltip" class="pointer-events-none absolute bottom-full right-0 mb-2 w-64 whitespace-normal text-left rounded-lg border border-line bg-raised px-2.5 py-1.5 text-xs shadow-pop opacity-0 group-hover:opacity-100 group-focus:opacity-100 transition-opacity">${view.text}</span>
  </span>`;
}
