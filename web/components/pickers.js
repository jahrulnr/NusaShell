// Composer pickers: model and workspace. The model picker lists every
// provider side by side — API providers and ACP agents — each with its
// models, so a room can move between them in one click. Provider models add
// effort and upstream choices; agents add the session options they report
// (modes such as plan/build/bypass, and their own config). The product mode
// hides the runtime it leaves out.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { state, useStore, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { selection, setSelection, setFusion, loadProviders, loadAgents, loadAgentModels, isBusy, loadAgentOptions, sessionOptionValue, setSessionOption, agentOptionMap, setStudioModel, studioKind, isBossRoom, loadFusions } from '../lib/chat.js';
import { comboAway, comboAwayText, comboGone, comboName, comboOf, comboPick, findCombo, memberKey, modeOf } from '../lib/combos.js';
import { studioModelServes } from '../lib/studio-capabilities.js';
import { groupCatalogModels, catalogRowBinding, modelRowId, parseBindingKey, rankModels, shortModelName, variantOptions, variantRepick } from '../lib/models.js';
import { normalizeSearchText, searchMatches } from '../lib/search.js';
import { useFreshness } from '../lib/freshness.js';
import { bindingKey, migrateLegacyPrefs, pinnedBindingKeys, recentBindingKeys, togglePinnedBinding } from '../lib/model-prefs.js';
import { readRecentFolders, recordRecentFolder, removeRecentFolder } from '../lib/recent-folders.js';
import { Icon, iconSVG } from './icons.js';
import { AgentOptionsNotice } from './agentbar.js';
import { FolderBrowser } from './folders.js';
import { WindowedList } from './windowed-list.js';
import { Button, cx, Popover, Spinner, ErrorBlock, Field, Select, TextInput, Toggle, fmtTokens, usePopoverTrigger } from './ui.js';
import { COULD_NOT_CHECK, bindingName, catalogChecked, catalogFailed, chipName, fallbackOffer, isBindingBroken, missingRowTitle } from '../lib/binding.js';
import { providerDisplay } from '../lib/providers.js';
import { AWAY_REASON } from '../lib/disclosures.js';
import { roomFusion, sideEffort, fusionHasAgent, fusionSides, sidePicked, SIDES, leadOf } from '../lib/fusions.js';
import { CONTAINER_NOTE, loadDockerTemplates, offComputer, putContainer } from '../lib/docker.js';
import { rootOf } from '../lib/place.js';

const ALL_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
// Route select option values carry this prefix so the empty route ("")
// stays a truthy, selectable value — slim-select's deferred pick ignores
// falsy ones. onChange strips exactly one prefix back off.
const ROUTE_VALUE = 'route:';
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
  if (comboOf(side)) return comboName(s, comboOf(side));
  if (side?.agentId) {
    const name = s.agents.items.find((x) => x.id === side.agentId)?.name || side.agentId;
    return side.modelId ? `${name} · ${modelRowId(side.modelId)}` : name;
  }
  const m = s.providers.items.find((x) => x.id === side?.providerId)?.models.find((x) => x.id === side?.modelId);
  return m?.name || side?.modelId || '—';
}

// pickerRankStats counts the flat item-list builds: the memoized list is
// the picker's derived data, and a store tick that changes none of its
// inputs must not rebuild it (web/AGENTS.md → Data growth).
export const pickerRankStats = { calls: 0 };

// rowKey is a catalog row's identity across the picker's lists — kind,
// runtime id, and row id — so the same model id on two providers or an
// agent never collides the way a bare id did.
const rowKey = (r) => r.kind + ':' + (r.agentId || r.providerId) + ':' + r.id;

// resolveBindingRows answers the catalog rows a stored preference key
// list names, in stored order, each row once: the scope triple narrows
// to one provider's or agent's rows at one service — the stored key's
// own, so a Plan key never lands on the API route the endpoint became —
// then the stored model picks the row, a variant member id landing on
// its own provider's group. The first row a key resolves to wins, the
// same first-match rule the flat catalog always had; a key naming
// nothing resolves to no row.
const resolveBindingRows = (index, keys) => {
  const out = [];
  const seen = new Set();
  for (const key of keys) {
    const t = parseBindingKey(key);
    if (!t) continue;
    const rows = index.get(JSON.stringify([t[0], t[1], t[3]]));
    const hit = rows && rows.find((e) => e.models.has(t[2]));
    if (hit && !seen.has(hit.rowKey)) {
      seen.add(hit.rowKey);
      out.push(hit.row);
    }
  }
  return out;
};

// storedRowKeys answers the stored keys that resolve to one catalog row —
// every key in the row's scope and service whose model the row answers
// to, so a pin written under a variant member id clears with the row's
// own id rather than surviving as a second entry for the same row, and a
// pin of the other service stays untouched.
const storedRowKeys = (index, keys, row) => {
  const b = catalogRowBinding(row);
  if (!b) return [];
  const rows = index.get(JSON.stringify([b.runtime, b.runtimeId, b.service])) || [];
  const entry = rows.find((e) => e.rowKey === rowKey(row));
  if (!entry) return [];
  const out = [];
  for (const key of keys) {
    const t = parseBindingKey(key);
    if (t && t[0] === b.runtime && t[1] === b.runtimeId && t[3] === b.service && entry.models.has(t[2])) out.push(key);
  }
  return out;
};

// The picker's scroll body is one flat item list for WindowedList: section
// heads, group heads, rows, Show-all buttons, and state notes are all items,
// and only model/fusion/bare rows activate. The callbacks are module-level
// so WindowedList's layout memo keeps its keyOf dependency stable.
const pickerItemKey = (item) => item.key;
const pickerItemSelectable = (item) => !item.away && (item.t === 'model' || item.t === 'fusion' || item.t === 'combo' || item.t === 'bare');

// roomLocalOnly answers whether the room a picker writes for sits under a
// project's local-models-only rule (ADR-0021): an existing room's info
// carries the flag; a fresh room's chosen project does.
const roomLocalOnly = (room, s) => {
  if (room?.id) return !!room.info?.localModels?.only;
  const pid = s.newProjectId || '';
  return !!(pid && (s.projects?.items || []).find((p) => p.id === pid)?.localModelsOnly);
};
const PICKER_GROUP_VISIBLE = 5;
// The Fusions group under All is a provider-shaped group: same head form,
// the Lead + sidekick hint as its badge, five rows, then Show all. Its
// expanded-set key follows the kind:id convention every group uses.
const FUSION_GROUP = { kind: 'fusion', id: 'fusions', name: 'Fusions' };
// Model combos list the same way, above the fusions.
const COMBO_GROUP = { kind: 'combo', id: 'combos', name: 'Combos' };

// studioCatalogGroups is the studio picker's catalog read: exactly the
// models that positively serve the room's medium, broken providers out —
// the same set a fresh studio seed may pick from.
export function studioCatalogGroups(providers, kind, needle = '') {
  return (providers || []).filter((g) => !g.broken).map((g) => {
    const models = groupCatalogModels((g.models || []).filter((m) => studioModelServes(m, kind)), { source: 'provider' })
      .filter((m) => searchMatches([m.name, m.id, g.id, g.name].join(' '), needle));
    return { kind: 'provider', id: g.id, name: providerDisplay(g), broken: g.broken, models };
  }).filter((x) => x.models.length);
}

export function ModelPicker({ room, value, onPick, simple = false, allowFusion = false, allowCombo = false, placement = 'top-end', localOnly = false, optional = false, empty = 'Choose model' }) {
  const s = useStore();
  const [open, setOpen] = useState(false);
  // The agent-gone card asks for this picker by raising room.pickAgents: one
  // panel, opened from a second place, never a second picker. The counter is
  // the body's jump signal — every open after a raise re-arms the agent
  // scope and scroll, exactly as the in-panel agentJump did.
  const [agentJump, setAgentJump] = useState(0);
  useEffect(() => {
    if (!room?.pickAgents) return;
    room.pickAgents = false;
    setOpen(true);
    setAgentJump((n) => n + 1);
  }, [room?.pickAgents]);
  const controlled = typeof onPick === 'function';
  const sel = controlled
    ? { runtime: '', agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '', ...(value || {}) }
    : selection(room);
  const studio = !simple && studioKind(room);
  const ownedRoom = !simple ? roomFusion(room?.info, sel, s.fusions) : null;
  const fusion = ownedRoom?.fusion || null;
  const provs = s.providers;
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);
  // A simple picker is a form field with no room. The band below reads and writes room
  // state, so it never mounts there: the form's own controls carry effort and session
  // options, as SideRuns does in fusions.js.
  const owned = !!ownedRoom;
  // A form field picks one runtime, not a pair — unless the caller opts into
  // fusions (the automation editor). There the rows come from the ready
  // catalog only: an error or a still-loading read offers nothing clickable,
  // not even items cached from an earlier good read.
  const fusionPick = simple && allowFusion;
  // A saved fusion id in a form field is a selection, not a catalog row: the
  // button names the fusion while the catalog is ready, admits the id is gone
  // only on a ready read that lacks it, and shows the raw id while the read
  // is still unknown.
  const fusionSel = fusionPick && sel.fusionId ? sel.fusionId : '';
  const fusionReady = s.fusions.status === 'ready';
  const fusionLabel = !fusionSel ? ''
    : fusionReady ? ((s.fusions.items.find((x) => x.id === fusionSel) || {}).name || `${fusionSel} (no longer offered)`)
    : fusionSel;

  const combo = comboOf(sel);

  const press = usePopoverTrigger(open, setOpen);
  const info = simple ? {} : room.info || {};
  const healthRuntime = info.runtime || sel.runtime;
  const broken = isBindingBroken(info);
  const checked = catalogChecked(s, healthRuntime);
  const failed = catalogFailed(s, healthRuntime);
  const storedLabel = combo ? comboName(s, combo) : sel.runtime === 'agent' ? agentModelLabel(s, sel.agentId, sel.modelId) : cur ? (cur.name || cur.id) : sel.modelId || empty;
  const label = fusionLabel || (fusion ? fusion.name : chipName(storedLabel, info, checked));
  const chosen = sel.runtime === 'agent' || sel.runtime === 'fusion' || !!((sel.runtime === 'harness' || sel.runtime === 'studio') && sel.modelId);
  // The record's pending is the pick that applies to the next turn — the
  // chip names it already, and this small marker says it is not running yet.
  const pending = simple ? null : room.info?.pending;

  return html`<div class="relative min-w-0 flex items-center">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} aria-haspopup="dialog" aria-expanded=${open}
      data-binding=${broken ? 'broken' : 'ok'}
      title=${broken && failed ? COULD_NOT_CHECK : label}
      aria-label=${label}
      class=${cx('flex min-w-0 items-center gap-1.5 h-8 px-2.5 rounded-lg text-sm hover:bg-hover max-w-[44vw] sm:max-w-64', chosen ? 'text-fg' : optional ? 'text-muted' : 'text-warn', ((broken && checked) || comboGone(s, combo)) && 'text-warn')}>
      ${fusion || fusionSel ? html`<${Icon} name="link" size=${14} class="text-accent shrink-0" />`
        : combo ? html`<${Icon} name="shuffle" size=${14} class="text-accent shrink-0" />`
        : studio ? html`<${Icon} name=${studio === 'speech' ? 'volume' : studio} size=${14} class="text-accent shrink-0" />`
          : sel.runtime === 'agent' && html`<${Icon} name="bot" size=${14} class="text-faint shrink-0" />`}
      <span class="truncate">${label}</span>
      ${!owned && !combo && sel.runtime === 'harness' && sel.effort && sel.effort !== 'default' && html`<span class="text-faint shrink-0">${sel.effort}</span>`}
      ${!owned && (pending?.runtime === 'agent' || pending?.runtime === 'harness') && html`<span class="text-faint shrink-0 text-2xs">next turn</span>`}
      <${Icon} name="chevronDown" size=${14} class="text-faint" />
    </button>
    ${broken && failed && html`<button type="button" onClick=${() => (healthRuntime === 'agent' ? loadAgents() : loadProviders())}
      aria-label="Retry checking this model" title=${COULD_NOT_CHECK}
      class="text-xs text-accent shrink-0 px-1">Retry</button>`}
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement=${placement} label="Choose model" scroll="list" class="sm:w-[400px]">
      <${ModelBody} room=${room} value=${value} onPick=${onPick} simple=${simple} allowFusion=${allowFusion} allowCombo=${allowCombo} localOnly=${localOnly}
        onClose=${() => setOpen(false)} active=${agentJump} />
    </${Popover}>
  </div>`;
}

// ModelBody is everything the model picker's popover shows: the search field,
// the scope chips, the model list, the fusion summary lines, the effort and
// upstream controls, the agent session section, and the footer links. The
// picker keeps the trigger and the open state; the body mounts with the
// popover, so its state is per open. `active` is the picker's agent-jump
// counter — a raise re-arms the agent scope and scroll on the next render.
export function ModelBody({ room, value, onPick, simple = false, allowFusion = false, allowCombo = false, onClose, active = 0, showEffort = true, showAgentOptions = true, localOnly = false }) {
  const s = useStore();
  // A room picker reads the rule off the room (or the fresh thread's
  // project); a form field's caller passes it — the automation editor knows
  // its project, the fusion editor has none.
  const localRule = simple ? !!localOnly : roomLocalOnly(room, s);
  const [q, setQ] = useState('');
  const bodyRef = useRef();
  const itemsRef = useRef([]);
  const searchRef = useRef();
  // The provider/agent chip narrows both views; the expanded set is the
  // groups the owner opened, per picker session; activeKey is the row the
  // search field's arrow keys highlight.
  const [scope, setScope] = useState('');
  const [expanded, setExpanded] = useState(() => new Set());
  const [activeKey, setActiveKey] = useState(null);
  const [upstreams, setUpstreams] = useState({ status: 'idle', list: [] });
  // A failed read is not cached, and the provider/model key does not change
  // when Retry is pressed, so the effect needs its own token to run again.
  const [upToken, setUpToken] = useState(0);
  const controlled = typeof onPick === 'function';
  const sel = controlled
    ? { runtime: '', agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '', ...(value || {}) }
    : selection(room);
  const studio = !simple && studioKind(room);
  // A room on an SSH machine or in a container runs there, but agents only
  // ever run on this computer: under the pick every agent row and every fusion carrying an
  // agent — lead or sidekick — stays listed, disabled, with its reason —
  // the same away mechanism the local-models rule uses.
  const awayRule = !simple && !studio && offComputer(sel.environment);
  // A stored SSH room the owner just moved back to this computer in the
  // picker is still on its machine until the next message carries the
  // move; agents stay disabled with the reason that says so.
  const awayMove = !simple && !studio && sel.environment === 'local'
    && (room?.info?.environment || 'local') !== 'local';
  // Fusions are a scope of their own now, equal to a provider: a room
  // picker lists the catalog as held, a form field only when the caller
  // opts in (the automation editor) and the read is ready — the same rule
  // the rows always used. The chip, the All group, and the scope all read
  // this one list, so they can never disagree.
  const fusionPick = simple && allowFusion;
  const fusionOffer = useMemo(() => (fusionPick
    ? (s.fusions.status === 'ready' ? s.fusions.items : [])
    : (!simple && !studio ? s.fusions.items : [])),
  [fusionPick, s.fusions.status, s.fusions.items, simple, studio]);
  // Combos follow the same rule.
  const comboSel = comboOf(sel);
  const comboOffer = useMemo(() => (simple
    ? (allowCombo && s.combos.status === 'ready' ? s.combos.items : [])
    : (studio ? [] : s.combos.items)),
  [simple, allowCombo, studio, s.combos.status, s.combos.items]);
  // In controlled use the owner of the dialog stores the pick; in a room the
  // room binding store owns it. The rows themselves are one implementation.
  // A simple picker is a form field with no controls under its list, so a
  // pick is the whole answer and the panel closes on it.
  const choose = (patch) => {
    if (onPick) onPick({ ...sel, ...patch });
    else setSelection(room, patch);
    if (simple) onClose();
  };
  const provs = s.providers;
  const agents = s.agents;
  // lib/chat.js writes state.agentModels[agentId] in place, so the object's
  // identity never moves; this signature is the catalog memo's real
  // dependency. Same rows in, same key out — an unchanged catalog keeps its
  // memo, and a content change still rebuilds it.
  const agentModelsKey = agents.items.map((a) => {
    const m = s.agentModels[a.id];
    if (!m) return '';
    return [m.status, m.report || '', m.error || '', m.reason || '', String(m.default || ''),
      (m.list || []).map((x) => x.id + ':' + (x.name || '') + ':' + (x.current ? 1 : 0) + ':' + (x.contextWindow || 0)).join(',')]
      .join('|');
  }).join(';');
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);

  // Agents report their models from a live session; ask each once the
  // picker opens — the body mounts with the popover, so mount is the open.
  useEffect(() => {
    if (studio) return;
    for (const a of agents.items) loadAgentModels(a.id);
  }, [agents.items.length, studio]);
  // An agent room names its model in the button; fetch the names for it.
  useEffect(() => { if (sel.runtime === 'agent' && sel.agentId) loadAgentModels(sel.agentId); }, [sel.runtime, sel.agentId]);
  // Provider effort list: the model's declared set, else the shared scale.
  // Agent effort from composite catalog rows lands in the session band below.
  // (The field itself is EffortField, which the showEffort prop gates.)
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
    if (simple || sel.runtime !== 'agent') return;
    loadAgentOptions(room);
  }, [sel.runtime, room?.id]);

  // upSeq orders upstream reads: the pick effect, a retry, and a provider
  // notice all share it, so an older answer never lands after a newer one.
  const upSeq = useRef(0);
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);
  const readUpstreams = (key, quiet) => {
    const mine = ++upSeq.current;
    if (!quiet) setUpstreams((u) => ({ status: 'loading', key, list: [], had: u.had }));
    api.upstreams(sel.providerId, sel.modelId).then((r) => {
      const list = r.data || [];
      upstreamCache.set(key, list);
      if (mine === upSeq.current && mounted.current) setUpstreams((u) => ({ status: 'ready', key, list, had: u.had || list.length > 0 }));
    }, () => {
      // A quiet failure keeps the list on screen; the pick stays either way.
      if (mine !== upSeq.current || !mounted.current || quiet) return;
      setUpstreams((u) => ({ status: 'error', key, list: [], had: u.had }));
    });
  };
  useEffect(() => {
    if (simple || studio || sel.runtime === 'agent' || comboSel || !sel.providerId || !sel.modelId) return;
    const key = sel.providerId + '|' + sel.modelId;
    if (upstreamCache.has(key)) {
      const list = upstreamCache.get(key);
      ++upSeq.current;
      setUpstreams((u) => ({ status: 'ready', key, list, had: u.had || list.length > 0 }));
      return;
    }
    readUpstreams(key, false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel.providerId, sel.modelId, upToken]);

  // A provider changed elsewhere can change this model's upstreams: drop the
  // cached answer and re-read quietly — the open picker's query, highlight,
  // scroll, and pick are state this never touches.
  useFreshness(['provider'], () => {
    if (simple || studio || sel.runtime === 'agent' || comboSel || !sel.providerId || !sel.modelId) return;
    const key = sel.providerId + '|' + sel.modelId;
    upstreamCache.delete(key);
    readUpstreams(key, true);
  });

  // The catalog is the expensive read, memoized on the catalog identities:
  // provider and agent rows flattened once, with the provider fields
  // rankModels needs attached — groupCatalogModels rows do not carry them;
  // the group does. Agent bare/unknown answers ride the same flat list as
  // synthetic rows so a query can still find them by the agent's name. One
  // row per short model id: composite catalog entries (effort in the id)
  // collapse here so the session panel keeps effort, not five Luna rows.
  const catalog = useMemo(() => {
    const groups = [];
    const flat = [];
    for (const g of provs.items) {
      const pool = studio
        ? (g.models || []).filter((m) => studioModelServes(m, studio))
        : (g.models || []).filter((m) => m.listed !== false);
      const pname = providerDisplay(g);
      // The provider's service is the server's own classification of its
      // endpoint — the same word a terminal binding and a stored key
      // carry, so a row resolves only the service it currently is.
      const rows = groupCatalogModels(pool, { source: 'provider' })
        .map((m) => ({ ...m, providerId: g.id, providerName: pname, kind: 'provider', agentId: '', service: g.service || 'unknown' }));
      if (rows.length) {
        groups.push({ kind: 'provider', id: g.id, name: pname, broken: g.broken, scopeId: g.id, rows });
        flat.push(...rows);
      }
    }
    if (!studio) {
      for (const a of agents.items) {
        const st = s.agentModels[a.id] || { status: 'idle', list: [] };
        // unknown is an answer with no rows. A data array on that body is
        // not the catalog, and it must not become the empty-list row.
        const unknown = st.report === 'unknown';
        const grouped = unknown ? [] : groupCatalogModels(st.list || [], { source: 'agent' });
        const rows = grouped.map((m) => ({ ...m, providerId: 'agent:' + a.id, providerName: a.name || a.id, kind: 'agent', agentId: a.id, service: 'unknown' }));
        // An agent whose list came back empty still runs — on a model only
        // it can name. That is a known empty catalog, not an unknown one.
        const bare = st.status === 'ready' && !unknown && !(st.list || []).length;
        const grp = {
          kind: 'agent', id: a.id, name: a.name || a.id, status: st.status, error: st.error,
          rows, bare, unknown, reason: st.reason || '', deflt: st.default || null, scopeId: 'agent:' + a.id,
        };
        groups.push(grp);
        flat.push(...rows);
        if (bare || unknown) {
          flat.push({
            id: a.id, name: a.name || a.id, providerId: 'agent:' + a.id, providerName: a.name || a.id,
            kind: 'agent', agentId: a.id, service: 'unknown', __bare: bare || undefined, __unknown: unknown || undefined,
            reason: grp.reason, deflt: grp.deflt,
          });
        }
      }
    }
    const scopes = [{ id: '', name: 'All' }, ...groups.filter((g) => g.rows.length).map((g) => ({ id: g.scopeId, name: g.name }))];
    return { groups, flat, scopes };
  }, [provs.items, agents.items, agentModelsKey, studio]);

  // The released bare-id recents and pins are carried into binding keys
  // once the catalog can say which route each named: providers and agents
  // answered, and every agent's model read settled — a half-read catalog
  // could call an id one provider's while an agent it has not read yet
  // also answers it. The studio picker's catalog is the media models
  // alone, so it never migrates; nothing is guessed either, an id no row
  // answers or two routes answer is dropped. The migration writes only
  // when a legacy key is still stored.
  const legacyCatalogReady = !studio && provs.status === 'ready' && agents.status === 'ready'
    && agents.items.every((a) => {
      const m = s.agentModels[a.id];
      return !!m && m.status !== 'idle' && m.status !== 'loading';
    });
  useEffect(() => {
    if (legacyCatalogReady) migrateLegacyPrefs(catalog.flat);
  }, [legacyCatalogReady, catalog]);

  const pins = pinnedBindingKeys(s.prefs);
  const recents = recentBindingKeys(s.prefs);
  const pinsKey = pins.join('');
  const recentsKey = recents.join('');
  const expandedKey = [...expanded].sort().join('');
  const selKey = [sel.runtime, sel.agentId, sel.providerId, sel.modelId, sel.fusionId, sel.effort, sel.upstream].join('');
  const roomInfo = simple ? null : room?.info;

  // Catalog rows by binding scope — the Recent and Pinned sections resolve
  // their stored keys through it: runtime+runtimeId+service narrows to
  // one provider's or agent's rows at the service the key recorded — a
  // provider edited to the other OpenAI service stops answering the old
  // key until it comes back — then the stored model picks the row, a
  // variant member id landing on its own provider's group. Agent
  // bare/unknown answers resolve to nothing, the same way they always did.
  const bindingIndex = useMemo(() => {
    const byScope = new Map();
    for (const r of catalog.flat) {
      const b = catalogRowBinding(r);
      if (!b) continue;
      const sk = JSON.stringify([b.runtime, b.runtimeId, b.service]);
      let arr = byScope.get(sk);
      if (!arr) byScope.set(sk, arr = []);
      arr.push({ row: r, rowKey: rowKey(r), models: b.models });
    }
    return byScope;
  }, [catalog]);
  // The rows the stored keys name, in stored order — Recent newest-first,
  // pins in pin order. A stored key that names no catalog row simply has
  // no row; nothing is fabricated for it.
  const pinRows = useMemo(() => resolveBindingRows(bindingIndex, pins),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [bindingIndex, pinsKey]);
  const recentRows = useMemo(() => resolveBindingRows(bindingIndex, recents),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [bindingIndex, recentsKey]);
  // A row carries the pin marker when a stored pin key resolved to it —
  // the same resolution the Pinned section lists, so marker and section
  // can never disagree.
  const pinnedRowKeys = useMemo(() => new Set(pinRows.map(rowKey)), [pinRows]);

  // The chips: All, then Recent and Fusions only while they have rows to
  // list, then the provider and agent scopes as before. Visibility reads
  // the unfiltered lists, never the query, so the row does not jump while
  // the owner types.
  const chips = useMemo(() => {
    const out = [{ id: '', name: 'All' }];
    if (recentRows.length) out.push({ id: 'sec:recent', name: 'Recent' });
    if (comboOffer.length) out.push({ id: 'sec:combos', name: 'Combos' });
    if (fusionOffer.length) out.push({ id: 'sec:fusions', name: 'Fusions' });
    for (const c of catalog.scopes.slice(1)) out.push(c);
    return out;
  }, [catalog, recentRows, comboOffer, fusionOffer]);

  // The flat item list is the picker's one derived collection: an empty
  // query shows Current, Recent, Pinned, then collapsed provider/agent
  // groups; a query is rankModels' flat answer with the provider named on
  // every row. Everything visible — heads, notes, the Show-all button, the
  // no-results line — is an item, so WindowedList mounts only the window.
  const items = useMemo(() => {
    pickerRankStats.calls++;
    const out = [];
    const selShort = modelRowId(sel.modelId || '');
    const searching = normalizeSearchText(q) !== '';
    const info = simple ? {} : room?.info || {};
    const healthRuntime = info.runtime || sel.runtime;
    const broken = isBindingBroken(info);
    const checked = catalogChecked(s, healthRuntime);
    const missing = bindingName(info, s);
    const offer = fallbackOffer(info, s);
    const providerRow = (s.providers.items || []).find((x) => x.id === (info.providerId || sel.providerId));
    const rowActive = (r) => !sel.fusionId && (r.kind === 'agent'
      ? sel.runtime === 'agent' && sel.agentId === r.agentId && (sel.modelId ? selShort === r.id : !!r.current)
      : (sel.runtime === (studio ? 'studio' : 'harness')) && r.providerId === sel.providerId
        && (selShort === r.id || (!!r.variantGroup && (r.variantMembers || []).some((m) => m.id === sel.modelId))));
    // Under a local-models-only rule (ADR-0021) an away row stays listed —
    // visible, disabled, with its reason — so the owner sees what the
    // project cannot use rather than finding it gone. Agents are always
    // away there: NusaShell cannot see where an agent sends content.
    const awayFor = (r) => {
      if (r.kind !== 'agent') return !localRule ? '' : (r.away || '');
      if (awayRule) return 'ssh';
      if (awayMove) return 'ssh_move';
      return localRule ? 'agent' : '';
    };
    const modelItem = (r, key, showProvider) => ({ key, t: 'model', row: r, showProvider, active: rowActive(r), pinned: pinnedRowKeys.has(rowKey(r)), away: awayFor(r) });

    if (broken && checked) {
      out.push({
        key: 'banner', t: 'banner',
        banner: { title: missingRowTitle(missing), sub: providerDisplay(providerRow) || info.providerId || '', offer },
      });
    }
    const loading = provs.status === 'loading' || (!studio && agents.status === 'loading');
    const nothing = !loading && provs.status === 'ready' && !provs.items.length
      && (studio || (agents.status === 'ready' && !agents.items.length));
    // The provider/agent status notes belong to the model scopes: the
    // Recent and Fusions chips list their own rows only. The broken-
    // binding banner above stays on every scope.
    const secScope = scope.startsWith('sec:');
    if (!secScope) {
      if (loading && !catalog.groups.length) out.push({ key: 'note:loading', t: 'note', note: 'loading' });
      if (provs.status === 'error') out.push({ key: 'note:perr', t: 'note', note: 'error', which: 'providers', title: 'Providers unavailable', message: provs.error });
      if (!studio && agents.status === 'error') out.push({ key: 'note:aerr', t: 'note', note: 'error', which: 'agents', title: 'Agents unavailable', message: agents.error });
      if (nothing && !comboOffer.length && !(fusionPick && fusionOffer.length > 0)) {
        out.push({ key: 'note:nothing', t: 'note', note: 'nothing' });
      }
    }

    // Combos list like the fusions below, and ahead of them.
    const comboMatch = (c) => searchMatches([c.name, c.description, ...c.members.map((m) => sideLabel(s, m))].join(' '), q);
    const comboItem = (c, key) => ({ key, t: 'combo', c, active: !sel.fusionId && comboSel === c.id,
      away: comboAway(c, { remote: awayRule, moving: awayMove, localOnly: localRule }) });
    const flatCombos = (scope === 'sec:combos' || (scope === '' && searching))
      ? comboOffer.filter(comboMatch).map((c) => comboItem(c, 'combo:' + c.id)) : [];
    for (const it of flatCombos) out.push(it);
    if (scope === 'sec:combos') {
      if (searching && !flatCombos.length) out.push({ key: 'note:cmbno', t: 'note', note: 'noresults', text: `No combos match “${q}”.` });
      return out;
    }

    // Fusions list under All — flat hits ahead of the models on a query,
    // the provider-style group on the empty view — and alone under their
    // own chip. A provider, agent, or Recent scope never shows one.
    const fusionMatch = (f) => searchMatches([f.name, f.description, ...fusionSides(f).map(([, side]) => sideLabel(s, side))].join(' '), q);
    const fusionAway = (f) => {
      if (fusionHasAgent(f)) {
        if (awayRule) return 'ssh';
        if (awayMove) return 'ssh_move';
      }
      return localRule && f.away ? f.away : '';
    };
    const fusionItem = (f, key) => ({ key, t: 'fusion', f, active: sel.fusionId === f.id, away: fusionAway(f) });
    const flatFusions = (scope === 'sec:fusions' || (scope === '' && searching))
      ? fusionOffer.filter(fusionMatch).map((f) => fusionItem(f, 'fusion:' + f.id))
      : [];
    for (const it of flatFusions) out.push(it);

    if (searching) {
      // The Fusions scope answers with its own rows only.
      if (scope === 'sec:fusions') {
        if (!flatFusions.length) out.push({ key: 'note:fusno', t: 'note', note: 'fusion-noresults', text: `No fusions match “${q}”.` });
        return out;
      }
      // Agents still starting or failed are not models, so they never rank;
      // their status notes stay visible (scope permitting) ahead of the hits.
      for (const grp of catalog.groups) {
        if (grp.kind !== 'agent' || (scope && grp.scopeId !== scope)) continue;
        if (grp.status === 'loading') out.push({ key: 'ast:' + grp.id + ':loading', t: 'note', note: 'agent-loading', grp });
        else if (grp.status === 'error') out.push({ key: 'ast:' + grp.id + ':error', t: 'note', note: 'agent-error', grp });
      }
      const rankPool = scope === 'sec:recent' ? recentRows : catalog.flat;
      const ranked = rankModels(rankPool, q, { scope: scope === 'sec:recent' ? '' : scope, pinKeys: pins, recentKeys: recents });
      for (const r of ranked) {
        if (r.__bare) out.push({ key: 'q:bare:' + r.agentId, t: 'bare', row: r, active: sel.runtime === 'agent' && sel.agentId === r.agentId && !sel.modelId, away: awayRule ? 'ssh' : (awayMove ? 'ssh_move' : (localRule ? 'agent' : '')) });
        else if (r.__unknown) out.push({ key: 'q:unknown:' + r.agentId, t: 'note', note: 'agent-unknown', row: r });
        else out.push(modelItem(r, 'q:' + rowKey(r), true));
      }
      // "No models match" only when the scope matched nothing at all — a
      // list of fusion hits is an answer, not an empty one.
      if (!ranked.length && !flatFusions.length && !flatCombos.length) out.push({ key: 'note:nores', t: 'note', note: 'noresults', text: `No models match “${q}”.` });
      return out;
    }

    // Empty search: the Recent and Fusions chips list only their own rows
    // — no head, no sections — and a provider or agent chip lists only its
    // group. All keeps Current (a selected fusion draws as the fusion row,
    // key 'sec:cur:row' like a model's), Recent, and Pinned — each deduped
    // against the sections above it — then the Fusions group, then the
    // provider and agent groups.
    if (scope === 'sec:recent') {
      for (const r of recentRows) out.push(modelItem(r, 'sec:recent:' + rowKey(r), true));
      return out;
    }
    if (scope === 'sec:fusions') return out;
    if (!scope) {
      const seen = new Set();
      if (sel.fusionId) {
        const cf = fusionOffer.find((f) => f.id === sel.fusionId);
        if (cf) {
          out.push({ key: 'sec:cur', t: 'section', sec: 'cur' });
          out.push(fusionItem(cf, 'sec:cur:row'));
        }
      } else if (comboSel) {
        const cc = comboOffer.find((c) => c.id === comboSel);
        if (cc) {
          out.push({ key: 'sec:cur', t: 'section', sec: 'cur' });
          out.push(comboItem(cc, 'sec:cur:row'));
        }
      } else {
        let curRow = null;
        if (sel.runtime === 'agent' && sel.agentId) {
          curRow = catalog.flat.find((r) => r.kind === 'agent' && !r.__bare && !r.__unknown && r.agentId === sel.agentId
            && (sel.modelId ? r.id === selShort : !!r.current)) || null;
        } else if (sel.providerId && (sel.runtime === 'harness' || sel.runtime === 'studio')) {
          curRow = catalog.flat.find((r) => r.kind === 'provider' && r.providerId === sel.providerId
            && (r.id === selShort || (!!r.variantGroup && (r.variantMembers || []).some((m) => m.id === sel.modelId)))) || null;
        }
        if (curRow) {
          out.push({ key: 'sec:cur', t: 'section', sec: 'cur' });
          // The Current row's key is stable across picks: WindowedList keys its
          // rows, so an id-bearing key would remount the row on every pick —
          // the panel invariant counts that as a structural removal.
          out.push(modelItem(curRow, 'sec:cur:row', true));
          seen.add(rowKey(curRow));
        }
      }
      const sectionRows = (rows) => {
        const out = [];
        for (const r of rows) {
          const k = rowKey(r);
          if (!seen.has(k)) { seen.add(k); out.push(r); }
        }
        return out;
      };
      const recentSec = sectionRows(recentRows);
      if (recentSec.length) {
        out.push({ key: 'sec:recent', t: 'section', sec: 'recent' });
        for (const r of recentSec) out.push(modelItem(r, 'sec:recent:' + rowKey(r), true));
      }
      const pinSec = sectionRows(pinRows);
      if (pinSec.length) {
        out.push({ key: 'sec:pinned', t: 'section', sec: 'pinned' });
        for (const r of pinSec) out.push(modelItem(r, 'sec:pinned:' + rowKey(r), true));
      }
      // The Fusions group is a provider-shaped group: same head form, the
      // Lead + sidekick hint as its badge, five rows, then Show all. A
      // selected fusion stays in it, the way a current model stays in its
      // provider group — there is no dedup against groups.
      for (const [grp, offer, item] of [[COMBO_GROUP, comboOffer, comboItem], [FUSION_GROUP, fusionOffer, fusionItem]]) {
        if (!offer.length) continue;
        const gk = grp.kind + ':' + grp.id;
        const open = expanded.has(gk);
        out.push({ key: 'head:' + gk, t: 'group', grp });
        for (const x of open ? offer : offer.slice(0, PICKER_GROUP_VISIBLE)) out.push(item(x, 'grp:' + gk + ':' + x.id));
        if (offer.length > PICKER_GROUP_VISIBLE) out.push({ key: 'more:' + gk, t: 'more', grp, expanded: open, total: offer.length });
      }
    }
    const scoped = scope ? catalog.groups.filter((g) => g.scopeId === scope) : catalog.groups;
    for (const grp of scoped) {
      const gk = grp.kind + ':' + grp.id;
      out.push({ key: 'head:' + gk, t: 'group', grp });
      if (grp.kind === 'agent') {
        if (grp.status === 'loading' && !grp.rows.length) out.push({ key: 'ast:' + gk + ':loading', t: 'note', note: 'agent-loading', grp });
        if (grp.status === 'error') out.push({ key: 'ast:' + gk + ':error', t: 'note', note: 'agent-error', grp });
      }
      const open = expanded.has(gk);
      const shown = open ? grp.rows : grp.rows.slice(0, PICKER_GROUP_VISIBLE);
      for (const r of shown) out.push(modelItem(r, 'grp:' + gk + ':' + rowKey(r), false));
      if (grp.rows.length > PICKER_GROUP_VISIBLE) out.push({ key: 'more:' + gk, t: 'more', grp, expanded: open, total: grp.rows.length });
      if (grp.unknown) out.push({ key: 'ast:' + gk + ':unknown', t: 'note', note: 'agent-unknown', grp });
      if (grp.bare) out.push({ key: 'bare:' + gk, t: 'bare', grp, active: sel.runtime === 'agent' && sel.agentId === grp.id && !sel.modelId, away: awayRule ? 'ssh' : (awayMove ? 'ssh_move' : (localRule ? 'agent' : '')) });
    }
    if (!loading && !nothing && !catalog.groups.length && !comboOffer.length && !(fusionPick && fusionOffer.length > 0)) {
      out.push({ key: 'note:empty', t: 'note', note: 'empty' });
    }
    return out;
  }, [catalog, recentRows, pinRows, pinnedRowKeys, comboOffer, fusionOffer, q, scope, pinsKey, recentsKey, expandedKey, selKey, roomInfo, simple, allowFusion, studio, localRule, awayRule, awayMove,
    provs.status, provs.error, agents.status, agents.error]);
  itemsRef.current = items;

  // A Recent, Combos, or Fusions chip can disappear under the open picker — the
  // last recent left the catalog, the last fusion was deleted — and its
  // scope falls back to All. Provider and agent scopes never fall back:
  // the agent jump relies on them.
  useEffect(() => {
    if (scope.startsWith('sec:') && !chips.some((c) => c.id === scope)) setScope('');
  }, [scope, chips]);

  // Opened for an agent: the chip scopes the list to that agent, so its
  // group is the first thing the window mounts however deep the provider
  // catalog runs; the scroll effect then brings its head into view.
  useEffect(() => {
    if (!active || studio || !agents.items.length) return;
    const want = room?.info?.agentId || sel.agentId || '';
    const a = agents.items.find((x) => x.id === want) || agents.items[0];
    setScope('agent:' + a.id);
  }, [active]);
  useEffect(() => {
    if (!active) return;
    const el = bodyRef.current && bodyRef.current.querySelector('[data-picker-kind="agent"]');
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'start' });
  }, [active, scope]);

  const ownedRoom = !simple ? roomFusion(room?.info, sel, s.fusions) : null;
  const fusion = ownedRoom?.fusion || null;
  const sideRoom = ownedRoom && ownedRoom.role !== 'lead';
  const owned = !!ownedRoom;
  const info = simple ? {} : room.info || {};
  const pendOpts = agentOptionMap(room?.info?.pending?.options);

  // A fallback pick is a rebind: the room moves to the role's model.
  const useFallback = () => {
    const pv = info.bindingFallback;
    if (!pv) return;
    if (studio && !pv.agentId) setStudioModel(room, pv.providerId, pv.modelId);
    else choose(pv.agentId
      ? { runtime: 'agent', agentId: pv.agentId, providerId: '', modelId: '', effort: 'default', upstream: '' }
      : { runtime: 'harness', agentId: '', providerId: pv.providerId, modelId: pv.modelId, effort: 'default', upstream: '' });
    onClose();
  };

  // Row activation is one path for clicks and for Enter in the search
  // field: the flat item's kind says what the pick means, and the emitted
  // id is the same modelRowId the picker always sent.
  const activateItem = (item) => {
    if (item.t === 'model') {
      const r = item.row;
      if (r.kind === 'agent') choose({ runtime: 'agent', agentId: r.agentId, providerId: '', modelId: r.id, effort: 'default', upstream: '', fusionId: '' });
      else if (studio) setStudioModel(room, r.providerId, r.id);
      else choose({ runtime: 'harness', agentId: '', providerId: r.providerId, modelId: r.id, effort: 'default', upstream: '', fusionId: '' });
    } else if (item.t === 'bare') {
      const aid = item.row ? item.row.agentId : item.grp.id;
      choose({ runtime: 'agent', agentId: aid, providerId: '', modelId: '', effort: 'default', upstream: '', fusionId: '' });
    } else if (item.t === 'combo') {
      if (!item.active) choose({ ...comboPick(item.c.id), fusionId: '' });
      onClose();
    } else if (item.t === 'fusion') {
      const f = item.f;
      if (fusionPick) { if (!item.active) choose({ runtime: 'fusion', fusionId: f.id, agentId: '', providerId: '', modelId: '', effort: 'default', upstream: '' }); }
      else if (!item.active) setFusion(room, f.id);
      onClose();
    }
  };

  // The search field keeps focus: arrows walk the highlight through the
  // flat list's selectable rows, Enter picks it, and with an empty query
  // Left/Right move the provider chip instead of the text cursor.
  const stepHighlight = (dir) => {
    const list = itemsRef.current;
    let i = activeKey == null ? -1 : list.findIndex((it) => it.key === activeKey);
    if (i < 0 && dir < 0) i = list.length;
    for (let n = 0; n < list.length; n++) {
      i += dir;
      if (i < 0 || i >= list.length) break;
      if (pickerItemSelectable(list[i])) { setActiveKey(list[i].key); return; }
    }
  };
  const stepScope = (dir) => {
    const i = chips.findIndex((c) => c.id === scope);
    const j = Math.min(Math.max((i < 0 ? 0 : i) + dir, 0), chips.length - 1);
    if (chips[j] && chips[j].id !== scope) setScope(chips[j].id);
  };
  const onSearchKey = (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      stepHighlight(e.key === 'ArrowDown' ? 1 : -1);
    } else if (e.key === 'Enter') {
      // Enter here only ever picks: in a form it must not submit the form.
      e.preventDefault();
      const it = itemsRef.current.find((x) => x.key === activeKey);
      if (it && pickerItemSelectable(it)) activateItem(it);
    } else if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !q.trim()) {
      e.preventDefault();
      stepScope(e.key === 'ArrowRight' ? 1 : -1);
    }
  };
  const toggleGroup = (grp) => {
    const k = grp.kind + ':' + grp.id;
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(k)) next.delete(k); else next.add(k);
      return next;
    });
  };

  const renderRow = (item) => {
    const hi = activeKey === item.key;
    switch (item.t) {
      case 'banner': {
        const b = item.banner;
        return html`<div data-binding-missing class="px-3 py-2.5 border-b border-line">
          <div class="text-sm font-medium break-words">${b.title}</div>
          ${b.sub && html`<div class="text-xs text-muted break-words mt-0.5">${b.sub}</div>`}
          <div class="mt-1.5 flex flex-wrap items-center gap-2">
            ${b.offer && html`<${Button} onClick=${useFallback}>${b.offer}</${Button}>`}
            <${Button} kind="ghost" onClick=${() => searchRef.current?.focus()}>Choose another model</${Button}>
          </div>
        </div>`;
      }
      case 'note': {
        switch (item.note) {
          case 'loading':
            return html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} /> Loading providers…</div>`;
          case 'error':
            return html`<div class="p-2"><${ErrorBlock} title=${item.title} message=${item.message} onRetry=${item.which === 'agents' ? loadAgents : loadProviders} /></div>`;
          case 'nothing':
            return html`<div class="px-3 py-4 text-muted">Nothing to chat with yet. <a class="text-accent underline" href="#/" onClick=${onClose}>Set one up</a>.</div>`;
          case 'noresults':
            return html`<div class="px-3 py-4 text-muted">${item.text}</div>`;
          case 'fusion-noresults':
            return html`<div class="px-3 py-4 text-muted">${item.text}</div>`;
          case 'empty':
            return html`<div class="px-3 py-4 text-muted">No models are listed for these providers.</div>`;
          case 'agent-loading':
            return html`<div class="px-3 h-8 flex items-center text-faint text-xs">Starting agent…</div>`;
          case 'agent-error':
            return html`<div class="px-3 py-1.5 text-xs text-bad flex items-start gap-2">
              <span class="flex-1 break-words">${item.grp.error}</span>
              <button type="button" class="text-accent shrink-0" onClick=${() => loadAgentModels(item.grp.id, true)}>Retry</button>
            </div>`;
          case 'agent-unknown': {
            const src = item.row || item.grp;
            return html`<div class="px-3 py-1.5 text-xs text-muted flex flex-col gap-0.5">
              <span>unknown</span>
              <span>${catalogDefaultLine(src.deflt)}</span>
              ${src.reason ? html`<span class="break-words">${src.reason}</span>` : null}
            </div>`;
          }
        }
        return null;
      }
      case 'section':
        return html`<div class="px-3 pt-2 pb-1 text-2xs text-faint" data-picker-section=${item.sec}>${item.sec === 'cur' ? 'Current' : item.sec === 'recent' ? 'Recent' : 'Pinned'}</div>`;
      case 'group': {
        const grp = item.grp;
        return html`<div class="px-3 pt-2 pb-1 text-2xs text-faint flex items-center gap-1.5" data-picker-kind=${grp.kind}>
          <span class="truncate">${grp.name}</span>
          ${grp.kind === 'agent' ? html`<span class="shrink-0 rounded px-1 border border-line text-2xs leading-4">ACP</span>`
            : grp.kind === 'fusion' ? html`<span class="shrink-0 rounded px-1 border border-line text-2xs leading-4">Lead + sidekick</span>`
            : grp.kind === 'combo' ? html`<span class="shrink-0 rounded px-1 border border-line text-2xs leading-4">The next one takes over</span>` : null}
          ${grp.broken && html`<span class="text-bad">· broken</span>`}
          ${grp.status === 'loading' && html`<${Spinner} size=${11} />`}
        </div>`;
      }
      case 'model': {
        const r = item.row;
        const name = r.name || r.id;
        const reason = item.away ? (AWAY_REASON[item.away] || item.away) : '';
        return html`<div class="relative flex items-center">
          <button type="button" data-model-row disabled=${!!item.away}
            title=${reason || undefined}
            class=${cx('w-full flex items-center gap-2 px-3 h-8 text-left pr-10', item.away ? 'text-faint cursor-not-allowed' : 'hover:bg-hover', (item.active || hi) && 'bg-hover')}>
            ${item.showProvider && html`<span class="text-faint truncate max-w-[34%] shrink-0">${r.providerName}</span>`}
            <span class="flex-1 truncate">${name}</span>
            ${item.away
              ? html`<span class="text-2xs text-faint shrink-0">${reason}</span>`
              : r.contextWindow > 0 && html`<span class="text-2xs text-faint">${fmtTokens(r.contextWindow)}</span>`}
            ${item.active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
          </button>
          <button type="button" aria-label=${item.pinned ? `Unpin ${name}` : `Pin ${name}`} aria-pressed=${item.pinned}
            onClick=${(e) => {
              e.stopPropagation();
              const b = catalogRowBinding(r);
              if (!b) return;
              // Unpinning clears every stored key that resolves to this
              // row — a member-id key names the same row, another
              // service's key names a different route — while pinning
              // writes the row's own binding key at its current service.
              if (item.pinned) {
                for (const k of storedRowKeys(bindingIndex, pins, r)) togglePinnedBinding(k);
              } else {
                togglePinnedBinding(bindingKey(b.runtime, b.runtimeId, r.id, b.service));
              }
            }}
            class="absolute right-0 top-0 h-8 w-9 flex items-center justify-center text-faint hover:text-fg">
            <${Icon} name="pin" size=${13} class=${item.pinned ? 'text-accent' : ''} />
          </button>
        </div>`;
      }
      case 'bare': {
        const reason = item.away ? (AWAY_REASON[item.away] || item.away) : '';
        return html`<button type="button" disabled=${!!item.away} title=${reason || undefined}
          class=${cx('w-full flex items-center gap-2 px-3 h-8 text-left', item.away ? 'text-faint cursor-not-allowed' : 'hover:bg-hover', (item.active || hi) && 'bg-hover')}>
          <span class="flex-1 truncate ${item.away ? '' : 'text-muted'}">This agent lists no models; it runs its own choice</span>
          ${item.away && html`<span class="text-2xs text-faint shrink-0">${reason}</span>`}
          ${item.active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
        </button>`;
      }
      case 'combo': {
        const c = item.c;
        const reason = item.away ? AWAY_REASON[item.away] : '';
        return html`<button type="button" data-combo-row disabled=${!!item.away} title=${comboAwayText(c, item.away) || reason || undefined}
          class=${cx('w-full flex items-center gap-2 px-3 py-1.5 text-left', item.away ? 'text-faint cursor-not-allowed' : 'hover:bg-hover', (item.active || hi) && 'bg-hover')}>
          <${Icon} name="shuffle" size=${14} class=${item.away ? 'text-faint shrink-0' : 'text-accent shrink-0'} />
          <span class="flex-1 min-w-0">
            <span class="block truncate" title=${c.name}>${c.name}</span>
            <span class="block truncate text-2xs text-faint">${modeOf(c.mode).label}: ${c.members.map((m) => sideLabel(s, m)).join(', ')}</span>
          </span>
          ${item.away && html`<span class="text-2xs text-faint shrink-0 max-w-[38%]">${reason}</span>`}
          ${item.active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
        </button>`;
      }
      case 'fusion': {
        const f = item.f;
        const reason = item.away ? (AWAY_REASON[item.away] || item.away) : '';
        return html`<button type="button" data-fusion-row disabled=${!!item.away} title=${reason || undefined}
          class=${cx('w-full flex items-center gap-2 px-3 py-1.5 text-left', item.away ? 'text-faint cursor-not-allowed' : 'hover:bg-hover', (item.active || hi) && 'bg-hover')}>
          <${Icon} name="link" size=${14} class=${item.away ? 'text-faint shrink-0' : 'text-accent shrink-0'} />
          <span class="flex-1 min-w-0">
            <span class="block truncate" title=${f.name}>${f.name}</span>
            <span class="block truncate text-2xs text-faint">${sideLabel(s, f.lead)} → ${sideLabel(s, f.sidekick)}${sidePicked(f.critic) ? ` · critic ${sideLabel(s, f.critic)}` : ''}</span>
          </span>
          ${item.away && html`<span class="text-2xs text-faint shrink-0">${reason}</span>`}
          ${item.active && html`<${Icon} name="check" size=${14} class="text-accent" />`}
        </button>`;
      }
      case 'more': {
        const grp = item.grp;
        return html`<button type="button" onClick=${() => toggleGroup(grp)}
          class="w-full px-3 h-8 text-left text-xs text-accent hover:bg-hover">${item.expanded ? 'Show fewer' : `Show all ${item.total}`}</button>`;
      }
    }
    return null;
  };

  if (sideRoom) {
    if (fusion) return html`<${FusionSummary} s=${s} fusion=${fusion} room=${room} sideRoom=${true} close=${onClose} />`;
    if (s.fusions.status === 'error') {
      return html`<div class="p-2"><${ErrorBlock} title="Could not read the fusion" message=${s.fusions.error || ''} onRetry=${loadFusions} /></div>`;
    }
    return html`<div class="shrink-0 bg-raised px-3 py-2.5 text-xs text-muted">Reading the fusion…</div>`;
  }

  return html`
      <div class="shrink-0 bg-raised flex items-center gap-2 px-3 h-11 border-b border-line">
        <${Icon} name="search" class="text-faint" />
        <input ref=${searchRef} autofocus value=${q} onInput=${(e) => setQ(e.target.value)} onKeyDown=${onSearchKey} placeholder="Search models"
          class="flex-1 bg-transparent outline-none text-sm" />
      </div>
      ${chips.length > 1 && html`<div class="shrink-0 bg-raised flex items-center gap-1 px-3 py-1.5 border-b border-line overflow-x-auto">
        ${chips.map((c) => html`<button key=${c.id || 'all'} type="button" aria-pressed=${scope === c.id} onClick=${() => setScope(c.id)}
          class=${cx('shrink-0 rounded-full px-2.5 h-6 text-xs border', scope === c.id ? 'border-accent text-accent' : 'border-line text-muted hover:text-fg hover:bg-hover')}>${c.name}</button>`)}
      </div>`}
      <div ref=${bodyRef} class="flex-1 min-h-0 grid grid-rows-1">
        <${WindowedList}
          items=${items} keyOf=${pickerItemKey} renderRow=${renderRow} isSelectable=${pickerItemSelectable}
          onActivate=${activateItem} activeKey=${activeKey} onActiveChange=${setActiveKey}
          height="100%" estimateRowHeight=${34} overscan=${8} resetKey=${q + ' ' + scope}
          data-scroll="list" ariaLabel="Models" />
      </div>
      ${!simple && fusion && html`<${FusionSummary} s=${s} fusion=${fusion} room=${room} sideRoom=${false} close=${onClose} />`}
      ${!simple && !fusion && findCombo(s, comboSel) && html`<${ComboSummary} s=${s} combo=${findCombo(s, comboSel)} info=${info} remote=${awayRule} localOnly=${localRule} close=${onClose} />`}
      ${!studio && !owned && !simple && (cur || (showAgentOptions && sel.runtime === 'agent')) && html`<div data-scroll="controls" class="shrink-0 min-h-0 overflow-y-auto border-t border-line bg-raised" style=${{ maxHeight: 'calc(var(--panel-room) * 0.4)' }}>
      ${cur && html`<div class="px-3 py-2.5 grid grid-cols-2 gap-x-3 gap-y-2">
        ${showEffort && html`<${EffortField} room=${room} />`}
        ${upCtl.show && html`<label class="flex flex-col gap-1 min-w-0">
          <span class="text-xs text-muted truncate flex items-center gap-1.5">Upstream ${upCtl.loading && html`<${Spinner} size=${11} class="text-faint" />`}</span>
          <${Select} dense label="Upstream" class="w-full" search value=${sel.upstream || ''}
            options=${[{ value: '', text: 'Auto' }, ...upCtl.list.map((p) => ({ value: p.slug, text: p.name }))]}
            onChange=${(v) => setSelection(room, { upstream: v })} />
          ${upCtl.error && html`<span class="flex items-center gap-2 text-2xs">
            <span class="flex-1 text-bad">Upstreams unavailable</span>
            <button type="button" class="text-accent shrink-0" onClick=${() => setUpToken((n) => n + 1)}>Retry</button>
          </span>`}
        </label>`}
      </div>`}
      ${showAgentOptions && sel.runtime === 'agent' && html`<div class="px-3 py-2.5 flex flex-col gap-2">
        ${agentOpts.status === 'loading' && html`<div class="flex items-center gap-2 text-faint text-xs"><${Spinner} size=${12} /> Asking the agent…</div>`}
        <${AgentOptionsNotice} room=${room} />
        ${agentOpts.status === 'ready' && !agentOpts.list.length && !catalogEfforts.length && (agentOpts.report === 'empty'
          ? html`<div class="flex items-center gap-2 text-faint text-xs">
              <span class="flex-1">The agent reports no options right now.</span>
              <button type="button" class="text-accent shrink-0" onClick=${() => loadAgentOptions(room, { force: true })}>Refresh</button>
            </div>`
          : html`<p class="text-faint text-xs">This agent offers no session options.</p>`)}
        ${showEffort && html`<${EffortField} room=${room} />`}
        ${agentOpts.list.length > 0 && html`<div class="grid grid-cols-2 gap-x-3 gap-y-2">
          ${agentOpts.list.map((o) => html`<label class="flex flex-col gap-1 min-w-0 only-of-type:col-span-full" key=${o.id}>
            <span class="flex items-center gap-1.5 text-xs text-muted min-w-0" title=${o.description || o.name}>
              <span class="truncate">${o.name}</span>
              ${pendOpts[o.id] !== undefined && html`<span class="text-2xs text-faint shrink-0">next turn</span>`}
            </span>
            ${o.deferred != null
              // A stored pick the session does not offer: shown as itself,
              // never as the active choice, and kept for when it appears.
              ? html`<${Select} dense label=${o.name} class="w-full" disabled value=${o.deferred}
                    options=${[{ value: o.deferred, text: o.deferred }]} />
                  <span class="text-2xs text-faint">Not offered — saved for when it is.</span>`
              : o.type === 'boolean'
                ? html`<${Select} dense label=${o.name} class="w-full" value=${sessionOptionValue(room, o)}
                    options=${[{ value: 'true', text: 'On' }, { value: 'false', text: 'Off' }]}
                    onChange=${(v) => setSessionOption(room, o.id, v)} />`
                : html`<${Select} dense label=${o.name} class="w-full" search=${(o.choices || []).length > 8} value=${sessionOptionValue(room, o)}
                    options=${(o.choices || []).map((c) => ({ value: c.value, text: c.name || c.value }))}
                    onChange=${(v) => setSessionOption(room, o.id, v)} />`}
          </label>`)}
        </div>`}
        ${(agentOpts.list.length > 0 || catalogEfforts.length > 0) && html`<p class="text-2xs text-faint">${busy || Object.keys(pendOpts).length
          ? 'Applies to the next turn.'
          : !room.id ? 'Applies to the thread this message starts.' : ''}</p>`}
      </div>`}
      </div>`}
      <div class="shrink-0 bg-raised flex border-t border-line">
        <a href=${'#/settings/providers' + (sel.providerId ? '/' + encodeURIComponent(sel.providerId) : '')} onClick=${onClose}
          class="flex-1 flex items-center max-sm:justify-center gap-2 px-3 max-sm:px-1 h-9 text-muted hover:text-fg hover:bg-hover">
          <${Icon} name="server" size=${14} class="max-sm:hidden" /> Providers
        </a>
        ${!studio && html`<a href="#/settings/agents" onClick=${onClose}
          class="flex-1 flex items-center max-sm:justify-center gap-2 px-3 max-sm:px-1 h-9 text-muted hover:text-fg hover:bg-hover border-l border-line">
          <${Icon} name="bot" size=${14} class="max-sm:hidden" /> Agents
        </a>`}
        ${(!simple || allowCombo) && !studio && html`<a href="#/settings/combos" onClick=${onClose}
          class="flex-1 flex items-center max-sm:justify-center gap-2 px-3 max-sm:px-1 h-9 text-muted hover:text-fg hover:bg-hover border-l border-line">
          <${Icon} name="shuffle" size=${14} class="max-sm:hidden" /> Combos
        </a>`}
        ${(!simple || allowFusion) && !studio && html`<a href="#/settings/fusions" onClick=${onClose}
          class="flex-1 flex items-center max-sm:justify-center gap-2 px-3 max-sm:px-1 h-9 text-muted hover:text-fg hover:bg-hover border-l border-line">
          <${Icon} name="link" size=${14} class="max-sm:hidden" /> Fusions
        </a>`}
      </div>`;
}

// EffortField is the Reasoning effort control from the model picker's
// controls block, on its own so the thread-settings popover can raise it
// as a section. For an aggregator variant group it also carries the
// group's Route select and Fast toggle — the same (effort, fast, route)
// choice the effort pick resolves; the agent variant is the
// catalog-split effort the agent section offered. It renders nothing
// where the picker shows no effort field: a studio or fusion-owned room,
// or a runtime with no effort to set.
export function EffortField({ room }) {
  const s = useStore();
  const sel = selection(room);
  if (!room || studioKind(room)) return null;
  if (roomFusion(room.info, sel, s.fusions)) return null;
  const provs = s.providers;
  const cur = sel.runtime === 'agent' ? null : provs.items.find((g) => g.id === sel.providerId)?.models.find((m) => m.id === sel.modelId);
  if (cur) {
    // The variant group the harness selection sits in, found through the
    // group's member variants: after a knob pick the stored modelId is a
    // concrete member id, not the group id. Scoped to the picked provider —
    // the picker's catalog finds the same row in its flat list.
    const selModelId = sel.modelId || '';
    const prov = provs.items.find((g) => g.id === sel.providerId);
    const selGroup = groupCatalogModels((prov?.models || []).filter((m) => m.listed !== false), { source: 'provider' })
      .find((r) => r.variantGroup && (r.id === modelRowId(selModelId) || (r.variantMembers || []).some((m) => m.id === selModelId))) || null;
    const efforts = cur.supportedEfforts?.length ? cur.supportedEfforts : ALL_EFFORTS;
    if (!selGroup) {
      return html`<label class="flex flex-col gap-1 min-w-0 only-of-type:col-span-full">
        <span class="text-xs text-muted truncate">Reasoning effort</span>
        <${Select} dense label="Reasoning effort" class="w-full" value=${sel.effort || 'default'}
          options=${[{ value: 'default', text: 'Default' }, ...efforts.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) }))]}
          onChange=${(v) => setSelection(room, { effort: v })} />
      </label>`;
    }
    // A variant member is one selection over the group's keys: each
    // control offers the group's own values, and a change re-picks the
    // member VariantControls resolves — the advertised id, never a
    // built string.
    return html`<${VariantControls} room=${room} group=${selGroup} modelId=${selModelId} />`;
  }
  if (sel.runtime === 'agent' && sel.agentId) {
    const agentGrouped = groupCatalogModels(s.agentModels[sel.agentId]?.list || [], { source: 'agent' });
    const agentPick = agentGrouped.find((m) => (sel.modelId ? m.id === modelRowId(sel.modelId) : m.current));
    // A catalog row with server-sent members is a group: one control per
    // undeclared key, resolving to the advertised member id.
    if (agentPick?.variantGroup) {
      return html`<${VariantControls} room=${room} group=${agentPick} modelId=${sel.modelId || ''} />`;
    }
    const catalogEfforts = agentPick?.efforts || [];
    const agentOpts = room.agentOptions;
    if (!catalogEfforts.length || (agentOpts?.list || []).some((o) => o.id === 'reasoning_effort')) return null;
    return html`<label class="flex flex-col gap-1 min-w-0">
      <span class="flex items-center gap-1.5 text-xs text-muted min-w-0">
        <span class="truncate">Reasoning effort</span>
        <span class="text-2xs text-faint shrink-0">from agent catalog</span>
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
    </label>`;
  }
  return null;
}

// VARIANT_KEY_LABELS names one variant-group control for the owner — the
// OmniRoute marker keys and the option keys an agent catalog may send
// share the map; a key it does not name shows as itself.
const VARIANT_KEY_LABELS = {
  effort: 'Reasoning effort',
  reasoning_effort: 'Reasoning effort',
  fast: 'Fast',
  route: 'Route',
  context: 'Context window',
};

// VariantControls draws one control per key a variant group offers — the
// OmniRoute variant markers and a catalog row's server-sent members share
// it. Each control offers every value the group carries for its key
// (variantOptions), and a pick re-picks through variantRepick: an exact
// member when the new selection names one, else the nearest member
// carrying the chosen value — the advertised member id the turn stores,
// with effort reset to default, never a built id string. When the repick
// moved other keys the notice line says which.
function VariantControls({ room, group, modelId }) {
  const members = group.variantMembers || [];
  const member = members.find((m) => m.id === modelId)
    || members.find((m) => m.id === group.id)
    || members[0];
  const [notice, setNotice] = useState(null);
  if (!member) return null;
  const sel = {};
  for (const k of group.variantKeys || []) sel[k.key] = member.values[k.key] ?? '';
  const opts = variantOptions(group);
  const pick = (key, value) => {
    const r = variantRepick(group, sel, key, value);
    // A value no member carries is not reachable through the controls;
    // when the repick still finds nothing, nothing is sent.
    if (!r) return;
    // The pick rebinds the room, so it carries the whole binding
    // selection(room) resolves — the kind, the agent or provider, the
    // pins — not a bare modelId: a room whose binding came from the
    // server has no runtime staged, and a partial patch is invisible to
    // selection(), which would re-send the old model instead.
    const s = selection(room);
    setSelection(room, {
      runtime: s.runtime, agentId: s.agentId, providerId: s.providerId,
      modelId: r.id, effort: 'default', upstream: s.upstream, fusionId: s.fusionId,
    });
    setNotice(r.changed.length
      ? {
          id: r.id,
          parts: r.changed.map((ck) => {
            const v = r.member.values[ck] ?? '';
            return `${VARIANT_KEY_LABELS[ck] || ck} ${v === '' ? 'Default' : String(v)}`;
          }),
        }
      : null);
  };
  const isMember = !!group.memberGroup;
  // One value across the whole group is no choice — the key shows no
  // control, for member groups and OmniRoute markers alike.
  const shown = opts.keys.filter((k) => k.values.length > 1);
  return html`<div class="contents">
    ${shown.map((k) => {
      const cur = sel[k.key] ?? '';
      const label = VARIANT_KEY_LABELS[k.key] || k.key;
      const boolPair = k.values.length === 2 && k.values.every((v) => v === true || v === false || v === 'true' || v === 'false');
      if (boolPair) {
        // The toggle emits the member's own value type: OmniRoute fast is
        // a boolean, an agent's fast option is the string it sent.
        const boolNative = members.some((m) => typeof m.values[k.key] === 'boolean');
        return html`<label key=${k.key} class="flex flex-col gap-1 min-w-0">
          <span class="text-xs text-muted truncate">${label}</span>
          <span class="flex items-center h-7"><${Toggle} checked=${cur === true || cur === 'true'} label=${label}
            onChange=${(v) => pick(k.key, boolNative ? v : String(v))} /></span>
        </label>`;
      }
      // Option values are coded so every reachable value round-trips,
      // the absent one included: a member group's keys prefix '<key>:',
      // the OmniRoute route keeps 'route:', and effort keeps 'default'
      // for the no-effort member.
      const code = (v) => {
        if (isMember) return k.key + ':' + v;
        if (k.key === 'route') return ROUTE_VALUE + v;
        return v === '' ? 'default' : v;
      };
      const decode = (v) => {
        if (isMember) return v.startsWith(k.key + ':') ? v.slice(k.key.length + 1) : v;
        if (k.key === 'route') return v.slice(ROUTE_VALUE.length);
        return v === 'default' ? '' : v;
      };
      const cap = (v) => v[0].toUpperCase() + v.slice(1);
      const options = isMember || k.key !== 'effort'
        ? k.values.map((v) => ({
            value: code(v),
            text: v === '' ? 'Default' : isMember || k.key === 'route' ? v : cap(v),
          }))
        : [
            ...(k.values.includes('') ? [{ value: 'default', text: 'Default' }] : []),
            ...k.values.filter((v) => v !== '').map((v) => ({ value: v, text: cap(v) })),
          ];
      return html`<label key=${k.key} class="flex flex-col gap-1 min-w-0 only-of-type:col-span-full">
        <span class="text-xs text-muted truncate">${label}</span>
        <${Select} dense label=${label} class="w-full" deferSelection value=${code(cur)} options=${options}
          onChange=${(v) => pick(k.key, decode(v))} />
      </label>`;
    })}
    ${notice && member && notice.id === member.id
      ? html`<div class="col-span-full text-2xs text-faint">Pilihan lain ikut berubah: ${notice.parts.join(', ')}</div>`
      : null}
  </div>`;
}

// FusionSummary says what a fusion's room runs as, read-only: each side's
// runtime and effort, with the links that go to the fusion and its other
// threads. The effort is the fusion's; the picker does not change it. A
// side room links back to its lead; a lead room links to each side room
// that exists.
function FusionSummary({ s, fusion, room, sideRoom, close }) {
  const link = (href, text, key) => html`<a key=${key} href=${href} onClick=${close} class="text-accent hover:underline">${text}</a>`;
  const sideLinks = sideRoom
    ? [link('#/c/' + encodeURIComponent(leadOf(room.info)), 'Lead thread', 'lead')]
    : ['sidekick', 'critic'].map((role) => {
        const side = SIDES[role];
        const id = room.info?.[side.id];
        if (id) return link('#/c/' + encodeURIComponent(id), side.noun + ' thread', role);
        return role === 'sidekick' ? html`<span key="sidekick-empty" class="text-faint">${side.opensHint}</span>` : null;
      }).filter(Boolean);
  return html`<div class=${cx('shrink-0 bg-raised px-3 py-2.5 flex flex-col gap-2 text-xs', !sideRoom && 'border-t border-line')}>
    ${fusionSides(fusion).map(([role, side]) => html`<div key=${role} class="flex items-center gap-2 min-w-0">
      <span class="shrink-0 text-faint w-16">${role}</span>
      <span class="truncate min-w-0">${sideLabel(s, side)}</span>
      <span class="shrink-0 text-muted truncate">· ${sideEffort(side)}</span>
    </div>`)}
    <div class="flex items-center gap-3">
      <a href=${'#/settings/fusions/' + encodeURIComponent(fusion.id)} onClick=${close} class="text-accent hover:underline">Edit fusion</a>
      ${sideLinks}
    </div>
  </div>`;
}

// ComboSummary says what a room's combo is made of, in order: which member
// answered last and which ones this place passes over.
function ComboSummary({ s, combo, info, remote, localOnly, close }) {
  const last = info.comboId === combo.id && (info.agentId || info.modelId) ? memberKey(info.agentId
    ? { agentId: info.agentId, modelId: info.modelId } : { providerId: info.providerId, modelId: info.modelId }) : '';
  const skip = (m) => m.skips.here || (remote && m.skips.remote) || (localOnly && m.skips.localOnly) || '';
  return html`<div data-combo-summary class="shrink-0 bg-raised px-3 py-2.5 flex flex-col gap-1.5 text-xs border-t border-line max-h-44 overflow-y-auto">
    ${combo.members.map((m, i) => html`<div key=${memberKey(m)} class="flex items-center gap-2 min-w-0">
      <span class="shrink-0 text-faint w-4 tabular-nums">${i + 1}</span>
      <span class=${cx('truncate min-w-0', skip(m) && 'text-faint line-through')}>${sideLabel(s, m)}</span>
      ${skip(m) ? html`<span class="shrink-0 text-faint">passed over here</span>`
        : memberKey(m) === last && html`<span class="shrink-0 rounded px-1 border border-line text-2xs leading-4 text-muted">Answered last</span>`}
    </div>`)}
    <div><a href=${'#/settings/combos/' + encodeURIComponent(combo.id)} onClick=${close} class="text-accent hover:underline">Edit combo</a></div>
  </div>`;
}

// sshMachines offers the "Runs on" select's machine rows: each saved
// target by name with the server glyph. `awayReason` — the reason a
// here-only binding (an agent, or a fusion carrying one) keeps every
// machine off this computer — disables them and rides the row itself:
// the name stays searchable and closed-select text, while the reason
// shows only inside the open list, right-aligned and faint, with the
// row's title for the tooltip. `removed` is the room's bound target the
// list no longer holds: it stays visible, disabled, so the owner sees
// what the room points at instead of a silent fallback.
function sshMachineOptions(s, awayReason, boundId) {
  const items = s.sshTargets?.items || [];
  const esc = (x) => String(x ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const opts = items.map((t) => ({
    value: t.id,
    text: t.name,
    search: `${t.name} ${t.host} ${t.username}`,
    disabled: !!awayReason,
    html: awayReason
      ? `<span class="ns-machine-row" title="${esc(awayReason)}" data-away="${esc(awayReason)}">${iconSVG('server', 13)}<span class="ns-machine-name">${esc(t.name)}</span></span>`
      : `<span style="display:inline-flex;align-items:center;gap:6px;vertical-align:middle">${iconSVG('server', 13)}<span>${esc(t.name)}</span></span>`,
  }));
  if (boundId && !items.some((t) => t.id === boundId)) {
    opts.push({ value: boundId, text: 'Removed machine', disabled: true });
  }
  return opts;
}

// containerOptions offers the containers that exist and, after them, a new
// one from each template. They carry a prefix, so a value names its kind.
const IN = 'docker:', NEW = 'new:';
const hostName = (s, id) => { const h = id && s.dockerHosts?.items.find((x) => x.id === id); return h ? ` on ${h.name}` : ''; };
function containerOptions(s, awayReason, boundId) {
  const items = s.dockerContainers?.items || [];
  const esc = (x) => String(x ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const row = (value, text, icon) => ({
    value, text, search: text, disabled: !!awayReason,
    html: `<span class="ns-machine-row"${awayReason ? ` title="${esc(awayReason)}" data-away="${esc(awayReason)}"` : ''}>${iconSVG(icon, 13)}<span class="ns-machine-name">${esc(text)}</span></span>`,
  });
  const opts = items.map((c) => row(IN + c.id, c.host ? `${c.name} · ${c.host}` : c.name, 'box'));
  if (boundId && !items.some((c) => c.id === boundId)) opts.push({ value: IN + boundId, text: 'Deleted container', disabled: true });
  return [...opts, ...(s.dockerTemplates?.items || []).map((t) => row(NEW + t.id, `New container from ${t.name}${hostName(s, t.hostId)}`, 'plus'))];
}

// useNewContainer makes a container of a template and hands it over. A
// template nobody built yet builds first, which the field shows.
function useNewContainer(onMade) {
  const s = useStore();
  const [wanted, setWanted] = useState('');
  const [error, setError] = useState('');
  const made = useRef(onMade);
  made.current = onMade;
  const template = (s.dockerTemplates?.items || []).find((t) => t.id === wanted) || null;
  const make = async (id) => {
    setError('');
    setWanted(id);
    try {
      const c = await api.createDockerContainer(id);
      putContainer(c);
      setWanted('');
      made.current(c);
    } catch (e) {
      if (e?.code !== 'docker_not_built') { setError(errorText(e)); setWanted(''); return; }
      try { await api.buildDockerTemplate(id); } catch (err) { setError(errorText(err)); setWanted(''); }
      void loadDockerTemplates({ quiet: true });
    }
  };
  const phase = template?.job?.phase || '';
  const building = useRef(false);
  useEffect(() => {
    if (!wanted) { building.current = false; return; }
    if (phase === 'running') { building.current = true; return; }
    if (!building.current) return;
    building.current = false;
    if (template?.job?.phase === 'failed') { setError(template.job.error || 'The build failed.'); setWanted(''); return; }
    void make(wanted);
  }, [wanted, phase]);
  return { make, error, busy: !!wanted, building: phase === 'running', name: template?.name || '', step: template?.job?.step || '', stop: () => setWanted('') };
}

// RunsOnField is the "Runs on" select the workspace picker shows once there
// is somewhere else to work (or the room is already bound to it): This
// computer, a container, a new one from a template, or a saved SSH machine.
// A pick clears the workspace — a local path means nothing elsewhere and a
// path there nothing here — and the turn carries the environment pair only
// when it differs from the room's. A project thread has no SSH machines to
// pick: its folders are on this computer.
export function RunsOnField({ room, inProject = false }) {
  const s = useStore();
  const sel = selection(room);
  const items = inProject ? [] : s.sshTargets?.items || [];
  const onMachine = sel.environment === 'ssh';
  const inContainer = sel.environment === 'docker';
  const boundId = onMachine || inContainer ? (sel.environmentTargetId || '') : '';
  const removed = onMachine && !!boundId && s.sshTargets?.status === 'ready' && !items.some((t) => t.id === boundId);
  const deleted = inContainer && !!boundId && s.dockerContainers?.status === 'ready' && !s.dockerContainers.items.some((c) => c.id === boundId);
  // A binding that names no target can't run until one is picked; it shows
  // as its own disabled row rather than impersonating This computer.
  const UNBOUND = '__ssh-unbound__';
  const value = !onMachine && !inContainer ? '' : !boundId ? UNBOUND : inContainer ? IN + boundId : boundId;
  // Agents run on this computer only — picked directly or carried by the
  // selected fusion — so a machine stays off while either holds. The
  // fusion's reason wins when both do: it is the binding the owner sees.
  const selFusion = sel.fusionId ? (s.fusions?.items || []).find((f) => f.id === sel.fusionId) : null;
  const fusionAgent = !!(selFusion && fusionHasAgent(selFusion));
  const agentBound = sel.runtime === 'agent' || fusionAgent;
  const awayReason = agentBound ? (fusionAgent ? 'Not available with this fusion' : 'Not available with an agent') : '';
  const options = [
    { value: '', text: 'This computer' },
    ...(value === UNBOUND ? [{ value: UNBOUND, text: inContainer ? 'No container picked' : 'No machine picked', disabled: true }] : []),
    ...containerOptions(s, awayReason, inContainer ? boundId : ''),
    ...(inProject ? [] : sshMachineOptions(s, awayReason, onMachine ? boundId : '')),
  ];
  const fresh = useNewContainer((c) => setSelection(room, { environment: 'docker', environmentTargetId: c.id, workspace: '' }));
  const pick = (v) => {
    if (v === UNBOUND) return;
    if (v.startsWith(NEW)) { void fresh.make(v.slice(NEW.length)); return; }
    fresh.stop();
    if (v) {
      setSelection(room, v.startsWith(IN)
        ? { environment: 'docker', environmentTargetId: v.slice(IN.length), workspace: '' }
        : { environment: 'ssh', environmentTargetId: v, workspace: '' });
      return;
    }
    // Back on this computer. A room already bound local keeps its folder —
    // the round trip reverts clean and nothing is sent; a room leaving
    // another machine clears to the local default, the same way the
    // contract's environment change drops the old driver's workspace path.
    const wasRemote = (room.info?.environment || 'local') !== 'local';
    setSelection(room, { environment: 'local', environmentTargetId: '', workspace: wasRemote ? '' : undefined });
  };
  return html`<div class="flex flex-col gap-1">
    <${Select} key=${fresh.busy ? 'busy' : 'idle'} label="Runs on" value=${value} options=${options} onChange=${pick} search=${options.length > 7} />
    ${fresh.busy && html`<div role="status" class="flex items-center gap-2 text-xs text-muted px-0.5"><${Spinner} size=${12} />
      <span class="flex-1 min-w-0 truncate">${fresh.building ? `Building ${fresh.name} first${fresh.step ? `: ${fresh.step}` : ''}…` : 'Making a container…'}</span></div>`}
    ${fresh.error && html`<div role="alert" class="text-xs text-bad px-0.5 break-words">${fresh.error} <a class="text-accent hover:underline" href="#/settings/docker">Docker machines</a></div>`}
    ${agentBound && html`<div class="text-2xs text-faint px-0.5">${fusionAgent
      ? 'This fusion uses an agent, and agents run on this computer only. Pick another model to use a machine.'
      : 'Agents run on this computer only. Pick a provider model to use a machine.'}</div>`}
    ${removed && html`<div class="text-2xs text-faint px-0.5">The machine this thread works on was removed.</div>`}
    ${deleted && html`<div class="text-2xs text-faint px-0.5">The container this thread works in was deleted.</div>`}
  </div>`;
}

// runsElsewhere says whether the "Runs on" select has anything to offer, or
// shows where the room already is.
export function runsElsewhere(s, sel, inProject) {
  return offComputer(sel.environment) || (s.dockerTemplates?.items || []).length > 0 || (s.dockerContainers?.items || []).length > 0
    || (!inProject && (s.sshTargets?.items || []).length > 0);
}

// ContainerPanel takes the folder browser's place for a thread in a
// container: it works in the container's own folder.
export function ContainerPanel({ id, inProject = false }) {
  const s = useStore();
  const c = (s.dockerContainers?.items || []).find((x) => x.id === id);
  if (!c) return null;
  return html`<div class="px-3 py-3 flex flex-col gap-2 text-sm">
    <div class="flex items-center gap-2 min-w-0"><${Icon} name="folder" size=${14} class="shrink-0 text-faint" /><span class="min-w-0 flex-1 truncate font-mono text-xs">${c.settings.folder}</span>${c.host && html`<span class="shrink-0 max-w-32 truncate text-xs text-muted">on ${c.host}</span>`}</div>
    <p class="text-xs text-muted">${CONTAINER_NOTE}${inProject ? ' The project’s folders stay out of it; its instructions and board still apply, and its threads can message each other.' : ''}</p>
    <div><a class="text-xs text-accent hover:underline" href="#/settings/docker">Docker machines</a></div>
  </div>`;
}

// MachineFolderField replaces the folder browser once a machine is picked:
// the working folder lives on that machine, so browsing this computer's
// disk would lie. The text must be a full remote path — '/', '~/…', or
// empty for the machine's own folder — and Enter or the button applies it
// like a browser pick does.
export function MachineFolderField({ room, machine, onDone }) {
  const [text, setText] = useState('');
  const [error, setError] = useState('');
  const apply = () => {
    const path = text.trim();
    if (path && !path.startsWith('/') && !path.startsWith('~/')) {
      setError('Type a full path on the machine, like /srv/app.');
      return;
    }
    // Empty means the machine's own folder — the target's configured one
    // when it has one, else the driver's default (the remote home), which
    // an absent workspace already resolves to.
    setSelection(room, { workspace: path || machine?.workspace || '' });
    onDone();
  };
  return html`<div class="flex flex-col gap-2 px-3 py-3">
    <${Field} label=${`Folder on ${machine?.name || 'the machine'}`} id="machine-folder" hint="Empty uses the machine's own folder.">
      <${TextInput} id="machine-folder" value=${text} placeholder=${machine?.workspace || '~'}
        onInput=${(e) => { setText(e.target.value); setError(''); }}
        onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); apply(); } }} />
    </${Field}>
    ${error && html`<div class="text-xs text-bad px-0.5">${error}</div>`}
    <div class="flex items-center justify-end gap-2">
      <button type="button" onClick=${onDone} class="h-8 px-3 rounded-lg text-muted hover:bg-hover">Cancel</button>
      <${Button} kind="primary" onClick=${apply}>Use this folder</${Button}>
    </div>
  </div>`;
}

// WorkspaceBody is the folder browser half of the thread-settings chip's
// Workspace section: the project branch stays on the chip, which only
// offers this when no project holds the room. A pick binds the room's
// workspace and closes the popover, as the inline FolderBrowser did. The
// Browse/Recent tabs share one recent-folders list between the working
// directory and the studio output directory. Once an SSH machine exists —
// or the room already runs on one — a "Runs on" select sits on top, and a
// machine pick swaps the browser for the remote folder field.
export function WorkspaceBody({ room, studio, onDone }) {
  const sel = selection(room);
  const s = useStore();
  const outDir = studio === 'speech' ? 'audio' : studio;
  const base = s.boss?.workspace || 'NusaBoss workspace';
  const machines = s.sshTargets?.items || [];
  const container = !studio && sel.environment === 'docker' ? sel.environmentTargetId : '';
  // Studio, NusaBoss, sandboxed, and agent-bound rooms only ever run on
  // this computer — the server refuses a remote binding on them, so the
  // select never offers one. A sandboxed room's flag lives on its info.
  const boss = isBossRoom({ id: room?.id, ...(room?.info || {}) });
  const localOnlyRoom = boss || !!room?.info?.sandboxed;
  const onMachine = !studio && !localOnlyRoom && sel.environment === 'ssh';
  const machine = onMachine ? machines.find((t) => t.id === sel.environmentTargetId) : null;
  const showRunsOn = !studio && !localOnlyRoom && runsElsewhere(s, sel, false);
  const [tab, setTab] = useState('browse');
  const [recent, setRecent] = useState(() => readRecentFolders());
  const [recentError, setRecentError] = useState(null);
  // The working folder's meaning-search consent is the server's stored
  // value for sel.workspace — a missing row reads off, and the box only
  // renders once the answer arrived. It belongs to the working directory
  // alone: the studio output directory and project folders never show it.
  const wsPath = sel.workspace || '';
  const [consent, setConsent] = useState({ path: '', enabled: false, busy: false, status: 'idle' });
  // consentSeq orders the consent reads and the save's answer: a notice
  // re-read or a save landing later always wins over an older GET.
  const consentSeq = useRef(0);
  const readConsent = (quiet) => {
    if (!wsPath || studio) return;
    const mine = ++consentSeq.current;
    api.meaningConsent(wsPath)
      .then((d) => {
        if (mine !== consentSeq.current) return;
        setConsent({ path: wsPath, enabled: d.enabled === true, busy: false, status: 'ready' });
      })
      .catch(() => {
        if (mine !== consentSeq.current) return;
        // A quiet failure keeps the box as it is; a first read still errors.
        setConsent((x) => (quiet && x.status === 'ready' ? x : { path: wsPath, enabled: false, busy: false, status: 'error' }));
      });
  };
  useEffect(() => {
    if (!wsPath || studio) {
      setConsent({ path: '', enabled: false, busy: false, status: 'idle' });
      return;
    }
    setConsent({ path: wsPath, enabled: false, busy: false, status: 'loading' });
    readConsent(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [wsPath, studio]);
  // Consent is a setting: a change elsewhere re-reads it quietly. The box
  // keeps its place; only the stored answer lands.
  useFreshness(['setting'], () => { if (wsPath && !studio) readConsent(true); });
  // The box shows what the server holds; a refused or failed save leaves
  // the owner's click showing nothing it did not earn.
  const saveConsent = async (on) => {
    setConsent((x) => ({ ...x, busy: true }));
    try {
      const d = await api.putMeaningConsent(wsPath, on);
      consentSeq.current += 1;
      setConsent({ path: wsPath, enabled: d.enabled === true, busy: false, status: 'ready' });
    } catch (err) {
      setConsent((x) => ({ ...x, busy: false }));
      toast(errorText(err), 'error');
    }
  };
  // A pick — "Use this folder" or a Recent row — records the folder, binds
  // the room's workspace, and closes.
  const pick = (path) => { recordRecentFolder(path); setSelection(room, { workspace: path }); onDone(); };
  // A Recent row validates before it picks: a folder that went away shows
  // the same not-found error the browser does, and the row stays so the
  // owner can remove it.
  const pickRecent = async (path) => {
    setRecentError(null);
    try { await api.browse(path); } catch (err) {
      setRecentError({ path, title: err.status === 404 ? 'Folder not found' : 'Cannot open folder', message: errorText(err) });
      return;
    }
    pick(path);
  };
  return html`<div class="flex flex-col flex-1 min-h-0">
    ${studio && html`<div class="px-3 pt-2.5 text-xs text-faint truncate shrink-0">Default: ${base}/${outDir}</div>`}
    ${showRunsOn && html`<div class="px-3 pt-2.5 shrink-0"><${RunsOnField} room=${room} /></div>`}
    ${container && !localOnlyRoom ? html`<${ContainerPanel} id=${container} />` : onMachine
      ? machine && html`<${MachineFolderField} room=${room} machine=${machine} onDone=${onDone} />`
      : html`
    <div role="tablist" aria-label="Folder picker" class="flex gap-1 px-3 pt-2 border-b border-line shrink-0">
      ${[['browse', 'Browse'], ['recent', 'Recent']].map(([id, label]) => html`<button key=${id} type="button" role="tab" aria-selected=${tab === id}
        class=${cx('inline-flex items-center h-8 px-2.5 -mb-px border-b-2 text-sm whitespace-nowrap', tab === id ? 'border-accent text-fg font-medium' : 'border-transparent text-muted hover:text-fg')}
        onClick=${() => { setTab(id); setRecentError(null); }}>${label}</button>`)}
    </div>
    ${tab === 'browse'
      ? html`<${FolderBrowser} scroll="panel" start=${sel.workspace || ''} title=${studio ? 'Output directory' : 'Working directory'}
          onPick=${pick} onCancel=${onDone} />`
      : html`<div class="flex flex-col flex-1 min-h-0">
          <div class="flex-1 min-h-0 overflow-y-auto py-1">
            ${recentError && html`<div class="p-2"><${ErrorBlock} title=${recentError.title} message=${recentError.message} onRetry=${() => pickRecent(recentError.path)} /></div>`}
            ${!recent.length && !recentError && html`<div class="px-3 py-3 text-faint">No recent folders yet.</div>`}
            ${recent.map((p) => html`<div key=${p} class="flex items-center gap-1 pr-2 hover:bg-hover">
              <button type="button" onClick=${() => pickRecent(p)} title=${p}
                class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 text-left">
                <${Icon} name="folder" size=${15} class="text-faint shrink-0" /><span class="truncate font-mono text-xs">${p}</span>
              </button>
              <button type="button" aria-label="Remove from recent" title="Remove from recent"
                class="size-7 inline-flex items-center justify-center rounded-md text-muted hover:bg-hover hover:text-bad shrink-0"
                onClick=${() => setRecent(removeRecentFolder(p))}><${Icon} name="x" size=${14} /></button>
            </div>`)}
          </div>
          <div class="flex items-center justify-end gap-2 px-3 py-2 border-t border-line shrink-0">
            <button type="button" onClick=${onDone} class="h-8 px-3 rounded-lg text-muted hover:bg-hover">Cancel</button>
          </div>
        </div>`}
    ${consent.status === 'ready' && html`<label class="flex items-center gap-4 px-3 py-3 border-t border-line cursor-pointer shrink-0">
      <span class="flex-1 min-w-0">
        <span id="meaning-consent-name" class="block text-sm font-medium">Search files by meaning</span>
        <span class="block text-xs text-muted mt-0.5">Sends the text of this folder's files to the embedding model. Off by default.</span>
      </span>
      <${Toggle} label="Search files by meaning" checked=${consent.enabled} disabled=${consent.busy} onChange=${saveConsent} />
    </label>`}
    `}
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

// rootOptions is the room-folder select's options: an "Other folder" row
// when path sits outside every root, then each root by its last segment.
export function rootOptions(list, path) {
  const root = rootOf(list, path);
  return [
    ...(!root ? [{ value: '', text: 'Other folder' }] : []),
    ...list.map((x) => ({ value: x, text: x.split(/[\\/]/).filter(Boolean).pop() || x })),
  ];
}

// RootPicker shows the folder in use and switches between the folders it is
// given when there is more than one. The side pane's Terminal pane passes
// the thread's folders; the Git pane passes the folders git serves.
export function RootPicker({ roots, path, onPick }) {
  const list = roots.list || [];
  if (list.length < 2) return html`<span class="flex items-center gap-1.5 min-w-0 text-xs text-muted" title=${path}><${Icon} name="folder" size=${13} class="shrink-0" /><bdi class="truncate">${path}</bdi></span>`;
  const root = rootOf(list, path);
  return html`<span class="flex items-center gap-1.5 min-w-0 text-xs text-muted">
    <${Icon} name="folder" size=${13} class="shrink-0" />
    <${Select} dense label="Folder" class="w-40" value=${root} onChange=${onPick} options=${rootOptions(list, path)} />
    ${path !== root && html`<bdi class="truncate" title=${path}>${root ? path.slice(root.length) : path}</bdi>`}
  </span>`;
}
