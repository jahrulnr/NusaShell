// Memory: what threads remember about the owner and their work. Models and
// agents save memories as they work, and after a compaction the utility
// model suggests the ones a thread missed; here the owner reviews them —
// reads, corrects, verifies, flags, forgets, restores, deletes, accepts or
// dismisses suggestions — and turns memory or suggestions off. A memory is
// one fact: a name, a one-line description the index shows, and a body
// read on demand.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast, askConfirm } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadSSHTargets } from '../lib/chat.js';
import { createPagedCollection } from '../lib/paged.js';
import { onResourceChange } from '../lib/freshness.js';
import {
  RESET_ACTION, RESET_CANCEL, RESET_CONFIRM, RESET_EMPTY, RESET_LOADING, RESET_NO_PROJECTS, RESET_PROJECT_GONE,
  RESET_RELOAD, RESET_TITLE, RESET_ZONE, RESET_ZONE_DESC,
  memoryKey, memoryRowKey, memoryView, suggestionKey, suggestionRowKey,
  resetBody, resetCountsLine, resetFailure, resetNotice, maintenanceLine,
  shortSeenLine, shortEmptyText,
  SHORT_FORGET_TITLE, SHORT_FORGET_BODY, SHORT_FORGET_CONFIRM, SHORT_FORGET_CANCEL, SHORT_FORGET_ERROR,
} from '../lib/memory.js';
import { WindowedList } from './windowed-list.js';
import { Icon } from './icons.js';
import { cx, Button, Card, Dialog, ErrorBlock, EmptyState, Field, IconButton, PageHeader, Popover, Row, Select, Spinner, Tabs, TextArea, TextInput, Toggle, relTime } from './ui.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';

const PAGE = 50;

const TYPES = [
  { value: 'feedback', text: 'Feedback', hint: 'How to work: corrections and approaches the owner confirmed.' },
  { value: 'user', text: 'User', hint: 'Who the owner is: role, expertise, preferences.' },
  { value: 'project', text: 'Project', hint: 'Decisions, constraints, and deadlines the code does not record. Ages after 30 days.' },
  { value: 'reference', text: 'Reference', hint: 'Where something lives outside the workspace. Ages after 90 days.' },
];
const STATUSES = [['active', 'In use'], ['stale', 'Stale'], ['archived', 'Forgotten']];
const SOURCES = { owner: 'Written by you', agent: 'Saved by a thread', consolidation: 'Suggested from a thread, accepted by you' };

// Segmented is a small radio group of text buttons.
function Segmented({ label, value, options, onChange, disabled }) {
  return html`<div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit text-sm" role="radiogroup" aria-label=${label}>
    ${options.map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${value === v} disabled=${disabled}
      class=${cx('px-3 h-7 rounded-md flex items-center gap-1.5 disabled:opacity-60', value === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
      onClick=${() => onChange(v)}>${t}</button>`)}
  </div>`;
}

// scopeLabel names where a memory applies, from the projects and threads
// the sidebar already knows.
function scopeLabel(s, scope) {
  if (scope === 'global') return { text: 'Everywhere', icon: 'globe' };
  const [kind, sid] = [scope.slice(0, scope.indexOf(':')), scope.slice(scope.indexOf(':') + 1)];
  if (kind === 'project') {
    const p = s.projects.items.find((x) => x.id === sid);
    return { text: p ? p.name : 'A deleted project', icon: 'folder', faint: !p };
  }
  const c = s.convs.items.find((x) => x.id === sid);
  return { text: c?.title || 'One thread', icon: 'message', href: '#/c/' + encodeURIComponent(sid) };
}

// machineLabel names where a memory holds, beside its scope. "shared"
// needs no word — it holds on every machine — and "local" only matters
// once an SSH machine exists to tell it apart from. An "ssh:<id>" memory
// is its machine's name, or "Removed machine" once the target list is
// ready and lacks it; while the list still loads the label stays absent
// rather than flash the wrong word. The target is matched by its full
// "ssh:" + id text, never by parsing the id back out.
function machineLabel(s, machine) {
  if (!machine || machine === 'shared') return null;
  const targets = s.sshTargets?.items || [];
  if (machine === 'local') return targets.length ? { text: 'This computer', icon: 'server' } : null;
  if (!machine.startsWith('ssh:') || s.sshTargets?.status !== 'ready') return null;
  const t = targets.find((x) => 'ssh:' + x.id === machine);
  return t ? { text: t.name, icon: 'server' } : { text: 'Removed machine', icon: 'server', faint: true };
}

// placeLabels is where a memory reaches, in the words a row shows. On one
// machine a global memory is not "Everywhere": the machine alone says it.
function placeLabels(s, scope, machine) {
  const held = machineLabel(s, machine);
  if (!held) return [scopeLabel(s, scope)];
  return scope === 'global' ? [held] : [scopeLabel(s, scope), held];
}

// Freshness is a small marker on purpose: a memory nobody verified lately is
// the common case, not a warning.
function Freshness({ m }) {
  if (m.status === 'archived') return html`<span class="shrink-0 text-2xs text-faint">Forgotten ${relTime(m.archivedAt)}</span>`;
  if (m.freshness === 'stale') return html`<span class="shrink-0 inline-flex items-center gap-1 text-2xs text-muted" title=${m.reason || 'Not verified for a long time'}>
    <span class="size-1.5 rounded-full bg-warn"></span>Not verified</span>`;
  if (m.freshness === 'aging') return html`<span class="shrink-0 text-2xs text-faint" title="Not verified for a while">Aging</span>`;
  return null;
}

const EMPTY = [];

// MEMORY_TABS are the page's tabs, one per route arg: a bare
// #/settings/memory and an unknown arg open Memories.
const MEMORY_TABS = [
  { id: 'memories', label: 'Memories', href: '#/settings/memory' },
  { id: 'suggested', label: 'Suggested', href: '#/settings/memory/suggested' },
  { id: 'short', label: 'Short', href: '#/settings/memory/short' },
  { id: 'settings', label: 'Settings', href: '#/settings/memory/settings' },
];

// A paged list ends in one row of its own while there is more to read: the
// way to the next page when scrolling to it did not already load it, and
// where a failed page says so.
const MORE = { more: true };
const memoryItemKey = (item) => (item?.more ? '/more' : memoryRowKey(item));
const suggestionItemKey = (item) => (item?.more ? '/more' : suggestionRowKey(item));
const notMore = (item) => !item?.more;
function MoreRow({ phase, error, title, onNext }) {
  return html`<div class="flex justify-center px-4 py-3">${phase === 'error'
    ? html`<${ErrorBlock} title=${title} message=${error} onRetry=${onNext} />`
    : html`<${Button} kind="ghost" busy=${phase === 'more'} onClick=${onNext}>Show more</${Button}>`}</div>`;
}

export function Memory({ arg }) {
  const s = useStore();
  const tab = MEMORY_TABS.find((t) => t.id === arg) || MEMORY_TABS[0];
  const [off, setOff] = useState(false);
  const [pending, setPending] = useState(0);
  // The filters seed from the last visit (memoryView): each combination
  // has its own paged collection and cache entry, so returning restores
  // the same view the owner left.
  const [f, setF] = useState(() => {
    const x = { q: '', type: '', status: 'active', scope: '', machine: '', ...(memoryView.filters || {}) };
    if (!x.status) x.status = 'active';
    return x;
  });
  const [query, setQuery] = useState(() => memoryView.filters?.q || '');
  const activeKey = memoryKey(f);
  // The open row is the windowed list's controlled active key: one row
  // expanded at a time, restored with the filters on a revisit.
  const [open, setOpen] = useState(() => (memoryView.openKey === activeKey ? memoryView.openId : null));
  const [editing, setEditing] = useState(null);
  const [suggestionsKey, setSuggestionsKey] = useState(0);

  // One paged collection per filter combination. The module-level cache
  // keeps each combination's loaded pages and paging position, so
  // switching filters — or leaving and returning — restores rows at once
  // while refreshHead catches the head up quietly. statesRef remembers
  // each combination's last snapshot so a revisit renders before the
  // effect subscribes; metaRef holds the last page.total each answered —
  // the count line reads it, never a client-side sum. patchedRef and
  // hiddenRef are the row actions' stand-in until the next head read: a
  // verify or stale patches the row's fields in place, while an archive,
  // restore, or delete hides a row the current filters no longer match.
  const collsRef = useRef(null);
  if (!collsRef.current) collsRef.current = new Map();
  const statesRef = useRef(new Map());
  const metaRef = useRef(new Map());
  const patchedRef = useRef(new Map());
  const hiddenRef = useRef(new Set());
  const fRef = useRef(f);
  fRef.current = f;
  const getCollection = (key) => {
    let c = collsRef.current.get(key);
    if (!c) {
      c = createPagedCollection({
        key,
        paging: 'offset',
        pageSize: PAGE,
        keyOf: memoryRowKey,
        fetchPage: async ({ offset, limit, params, signal }) => {
          const p = params || {};
          const r = await api.memories({ q: p.q || '', type: p.type || '', status: p.status || '', scope: p.scope || '', machine: p.machine || '', offset, limit }, signal);
          const items = Array.isArray(r?.data) ? r.data : null;
          if (items === null) throw new Error('The memories list did not come back as a list.');
          const total = typeof r?.page?.total === 'number' ? r.page.total : items.length;
          if (!signal.aborted) metaRef.current.set(key, { answered: true, total });
          return { items, hasMore: offset + items.length < total };
        },
      });
      collsRef.current.set(key, c);
    }
    return c;
  };
  const [, setSnap] = useState(null);

  // The switch is on the Settings tab, so the lists say when it is off.
  useEffect(() => {
    if (tab.id !== 'settings') api.settings().then((d) => setOff(d?.memory?.enabled === 'off'), () => {});
  }, [tab.id]);
  useEffect(() => { api.memorySuggestions({ limit: 1 }).then((r) => setPending(r.pending), () => {}); }, []);
  // Typing narrows the list after a short pause, not on every key.
  useEffect(() => { const t = setTimeout(() => setF((x) => ({ ...x, q: query.trim() })), 250); return () => clearTimeout(t); }, [query]);
  // The machine names the labels and the filter read: one quiet list load
  // on mount, kept fresh by chat.js's 'ssh-target' notice subscription —
  // a failed read leaves the labels absent, never an error on this page.
  useEffect(() => { loadSSHTargets(); }, []);

  // Subscribe to the active combination's collection: a never-visited one
  // loads its first page, a cached one refreshes its head quietly. A
  // resource.changed notice patches the loaded rows it names — one
  // filtered read each — and only a change the rows do not cover earns
  // the quiet head read; freshness.js coalesces the burst into one batch.
  // A broad memory notice can be a reset, which clears suggestions too:
  // the mounted Suggestions child re-reads through reloadKey and every
  // other tab takes one isolated pending read for the badge.
  useEffect(() => {
    const c = getCollection(activeKey);
    const push = () => {
      const st = c.getState();
      statesRef.current.set(activeKey, st);
      setSnap(st);
    };
    push();
    const unsub = c.subscribe(push);
    const st = c.getState();
    if (st.params === undefined) void c.loadFirst({ ...fRef.current });
    else void c.refreshHead();
    let alive = true;
    const ac = new AbortController();
    // The badge's one pending read: memory-suggestion notices and broad
    // memory writes (a reset moves suggestions too) share it, coalesced
    // to a single read per notice tick; badgeSeq keeps an older answer
    // from landing after a newer one.
    let badgeSeq = 0;
    let badgeQueued = false;
    const queueBadge = () => {
      if (tab.id === 'suggested' || badgeQueued) return;
      badgeQueued = true;
      Promise.resolve().then(() => {
        badgeQueued = false;
        if (!alive || tab.id === 'suggested' || ac.signal.aborted) return;
        const seq = ++badgeSeq;
        api.memorySuggestions({ limit: 1 }, ac.signal).then((r) => {
          if (alive && seq === badgeSeq && !ac.signal.aborted) setPending(r.pending);
        }, () => {});
      });
    };
    const revalidate = async ({ all, changes }) => {
      if (!all && changes.some((p) => !p.id)) queueBadge();
      if (tab.id !== 'memories') return;
      const rows = c.getState().rows;
      const byID = new Set(rows.map(memoryRowKey));
      c.invalidatePending();
      const known = changes.filter((p) => byID.has(p.id));
      const head = all || known.length !== changes.length;
      const writes = await Promise.all(known.map(async ({ id, deleted }) => {
        if (deleted) return [id, null];
        try {
          const rsp = await api.memories({ ...c.getState().params, id, limit: 1 }, ac.signal);
          if (!Array.isArray(rsp?.data)) throw new Error('The memory read did not come back as a list.');
          return [id, rsp.data[0] ?? null];
        } catch { return null; }
      }));
      if (!alive) return;
      let dropped = false;
      for (const result of writes) {
        if (!result) continue;
        const [id, row] = result;
        patchedRef.current.delete(id);
        hiddenRef.current.delete(id);
        if (row === null) dropped = true;
        c.updateItem(id, () => row);
      }
      // A row that left the filters — or is gone — moved the head's
      // count and page boundaries with it, so it earns the quiet read
      // even when every notice named a held row.
      if (head || dropped) await c.refreshHead();
    };
    // Batches drain one at a time: a newer notice waits for the reads
    // before it instead of making an older row's patch vanish unresolved.
    let reads = Promise.resolve();
    const offFresh = onResourceChange('memory', (batch) => {
      reads = reads.catch(() => {}).then(() => { if (alive) return revalidate(batch); });
      return reads;
    });
    const offSug = onResourceChange('memory-suggestion', queueBadge);
    return () => { alive = false; ac.abort(); offFresh(); offSug(); unsub(); };
  }, [activeKey, tab.id]);

  useEffect(() => () => {
    for (const c of collsRef.current.values()) c.dispose();
    collsRef.current.clear();
  }, []);

  // Remember the filters and the open row for the next visit.
  useEffect(() => {
    memoryView.filters = { ...f };
    memoryView.openKey = activeKey;
    memoryView.openId = open;
  }, [f, activeKey, open]);

  // One refresh for every in-page change — a save, an archive, a delete,
  // a decision, a reset — so the lists and the pending badge re-read
  // together. The memories list merges its head quietly; rows past it keep
  // their patched or hidden state.
  const refresh = () => {
    void collsRef.current.get(memoryKey(fRef.current))?.refreshHead();
    setSuggestionsKey((k) => k + 1);
    api.memorySuggestions({ limit: 1 }).then((r) => setPending(r.pending), () => {});
  };

  // A row action changes what the server would return for it: the
  // mutation's answer is the row's authoritative state, patched in place
  // — or dropped when it leaves these filters or is gone. An answer
  // without a view (a stubbed fixture) falls back to the transition
  // table until the head read lands.
  const rowChanged = (action, m, why, view) => {
    const c = collsRef.current.get(memoryKey(fRef.current));
    const next = { verify: 'active', stale: 'stale', archive: 'archived', restore: 'active' }[action] || '';
    const status = view?.status || next;
    const fits = status !== '' && (f.status === '' ? status !== 'archived' : status === f.status);
    patchedRef.current.delete(m.id);
    hiddenRef.current.delete(m.id);
    if (action === 'delete' || (view && !fits)) {
      c?.updateItem(m.id, () => null);
    } else if (view) {
      c?.updateItem(m.id, () => view);
    } else if (!fits) {
      hiddenRef.current.add(m.id);
    } else if (action === 'verify') {
      patchedRef.current.set(m.id, { status: 'active', freshness: 'fresh', verifiedAt: new Date().toISOString(), reason: '' });
    } else if (action === 'stale') {
      patchedRef.current.set(m.id, { status: 'stale', freshness: 'stale', reason: why || '' });
    }
    refresh();
  };

  const filtered = f.q || f.type || f.scope || f.machine || (f.status === 'active' ? '' : f.status);
  const scopeOptions = [{ value: '', text: 'Anywhere' }, { value: 'global', text: 'Everywhere (global)' },
    ...s.projects.items.map((p) => ({ value: 'project:' + p.id, text: p.name }))];
  if (f.scope && !scopeOptions.some((o) => o.value === f.scope)) scopeOptions.push({ value: f.scope, text: scopeLabel(s, f.scope).text });
  // The machine filter exists only where there is something to tell apart:
  // a saved SSH machine, or a filter already set on one that may be gone.
  const machines = s.sshTargets?.items || [];
  const machineOptions = [
    { value: '', text: 'Any machine' },
    { value: 'shared', text: 'Every machine' },
    { value: 'local', text: 'This computer' },
    ...machines.map((t) => ({ value: 'ssh:' + t.id, text: t.name })),
  ];
  if (f.machine && !machineOptions.some((o) => o.value === f.machine)) {
    // A gone machine stays listed; until the target list answers, nothing
    // says which one it is, so it keeps a neutral word.
    machineOptions.push({ value: f.machine, text: machineLabel(s, f.machine)?.text || 'SSH machine' });
  }
  const showMachineFilter = machines.length > 0 || !!f.machine;

  // The active combination's last snapshot: rows are the collection's,
  // with the row actions' patches and hides applied for display.
  const st = statesRef.current.get(activeKey) || null;
  const phase = st?.status || 'loading';
  const rows = st?.rows || EMPTY;
  const meta = metaRef.current.get(activeKey);
  const answered = !!meta?.answered;
  const total = meta?.total || 0;
  const hasMore = !!st?.hasMore;
  const items = useMemo(() => {
    const out = [];
    for (const r of rows) {
      if (hiddenRef.current.has(r.id)) continue;
      const p = patchedRef.current.get(r.id);
      out.push(p ? { ...r, ...p } : r);
    }
    if (hasMore) out.push(MORE);
    return out;
  }, [rows, hasMore]);
  const toggleOpen = (item) => setOpen((cur) => (cur === item?.id ? null : item?.id || null));
  const retryFirst = () => {
    const c = collsRef.current.get(activeKey);
    if (c) void c.loadFirst(c.getState().params || { ...fRef.current });
  };
  const retryNext = () => { void collsRef.current.get(activeKey)?.loadNext(); };
  const renderMemoryRow = (m) => (m.more
    ? html`<${MoreRow} phase=${phase} error=${st?.error || ''} title="Could not load more memories" onNext=${retryNext} />`
    : html`<${MemoryRow} m=${m} open=${open === m.id} onEdit=${() => setEditing(m)} onChanged=${rowChanged} />`);

  const tabs = MEMORY_TABS.map((t) => (t.id === 'suggested' && pending > 0
    ? { ...t, label: html`Suggested<span class="min-w-4 h-4 px-1 rounded-full bg-accent text-accent-fg text-2xs leading-4 text-center tabular-nums">${pending}</span>` } : t));

  return html`<div data-fill=${tab.id === 'memories' || tab.id === 'suggested' ? '' : undefined}>
    <${PageHeader} title="Memory" desc="What models and agents remember about you and your work, across threads." class="mb-4 shrink-0"
      action=${html`<${Button} kind="primary" class="shrink-0" onClick=${() => setEditing({ isNew: true })}><${Icon} name="plus" size=${14} /> New memory</${Button}>`} />
    <${Tabs} label="Memory" tabs=${tabs} current=${tab.id} class="mb-4 shrink-0" />
    ${off && tab.id !== 'settings' && html`<p role="status" class="mb-3 shrink-0 text-sm text-muted">Memory is off, so threads do not read or save any of this. <a class="text-accent hover:underline" href="#/settings/memory/settings">Turn it on</a></p>`}

    ${tab.id === 'settings' && html`<${MemorySettings} onReset=${refresh} />`}
    ${tab.id === 'suggested' && html`<${Suggestions} onPending=${setPending} reloadKey=${suggestionsKey} onChanged=${refresh} />`}
    ${tab.id === 'short' && html`<${ShortTopics} />`}
    ${tab.id === 'memories' && html`<div class="flex-1 min-h-0 flex flex-col">

    <div class="shrink-0 flex flex-col sm:flex-row gap-2 mb-3">
      <label class="relative flex-1 min-w-0">
        <${Icon} name="search" size=${14} class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
        <${TextInput} class="pl-8" type="search" aria-label="Search memories" placeholder="Search names, descriptions, and bodies"
          value=${query} onInput=${(e) => setQuery(e.target.value)} />
      </label>
      <div class="flex flex-wrap gap-2">
        <${Select} label="Type" class="w-36" value=${f.type} onChange=${(v) => setF((x) => ({ ...x, type: v }))}
          options=${[{ value: '', text: 'All types' }, ...TYPES.map((t) => ({ value: t.value, text: t.text }))]} />
        <${Select} label="Scope" class="w-44" value=${f.scope} search=${scopeOptions.length > 8} onChange=${(v) => setF((x) => ({ ...x, scope: v }))} options=${scopeOptions} />
        ${showMachineFilter && html`<${Select} label="Machine" class="w-40" value=${f.machine} search=${machineOptions.length > 8}
          onChange=${(v) => setF((x) => ({ ...x, machine: v }))} options=${machineOptions} />`}
      </div>
    </div>
    <div class="shrink-0 flex items-center justify-between gap-3 mb-3">
      <${Segmented} label="Status" value=${f.status} options=${STATUSES} onChange=${(v) => setF((x) => ({ ...x, status: v }))} />
      <span class="text-xs text-faint flex items-center gap-1.5">
        ${(phase === 'loading' || phase === 'more') && html`<${Spinner} size=${11} />`}
        ${answered && `${total} ${total === 1 ? 'memory' : 'memories'}`}
      </span>
    </div>

    ${phase === 'loading' && rows.length === 0 && html`<div class="flex flex-col gap-2">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${phase === 'error' && rows.length === 0 && html`<${ErrorBlock} title="Could not load memories" message=${st?.error || ''} onRetry=${retryFirst} />`}
    ${phase === 'idle' && answered && total === 0 && (filtered
      ? html`<${EmptyState} title="Nothing matches"
          desc=${f.status === 'archived' ? 'Forgotten memories are kept for 30 days, then deleted.' : 'Try other words, or clear the filters.'}
          action=${html`<${Button} kind="ghost" onClick=${() => { setQuery(''); setF({ q: '', type: '', status: 'active', scope: '', machine: '' }); }}>Clear filters</${Button}>`} />`
      : html`<${EmptyState} icon="layers" title="Nothing remembered yet"
          desc="Tell a thread “remember that …”, or correct how it works. It saves what should carry over to later threads, and it shows up here."
          action=${html`<${Button} onClick=${() => setEditing({ isNew: true })}>Write one yourself</${Button}>`} />`)}

    ${!(phase === 'loading' && rows.length === 0) && !(phase === 'error' && rows.length === 0) && !(phase === 'idle' && answered && total === 0) && html`<div class="flex-1 min-h-0 rounded-xl border border-line bg-panel overflow-hidden"><${WindowedList}
      key=${activeKey} items=${items} keyOf=${memoryItemKey} renderRow=${renderMemoryRow} height="100%" isSelectable=${notMore}
      estimateRowHeight=${56} activeKey=${open} onActivate=${toggleOpen}
      restoreKey=${activeKey} ariaLabel="Memories"
      onEndReached=${() => { void collsRef.current.get(activeKey)?.loadNext(); }} /></div>`}
    ${phase === 'error' && rows.length > 0 && !hasMore && html`<div class="mt-3 shrink-0"><${ErrorBlock} title="Could not refresh memories" message=${st?.error || ''} onRetry=${refresh} /></div>`}
    </div>`}
    <${MemoryDialog} key=${editing ? editing.id || 'new' : 'closed'} memory=${editing} onClose=${() => setEditing(null)} onSaved=${refresh} />
  </div>`;
}

// MemorySettings is the Settings tab: the switches, the nightly pass, and the
// reset. onReset tells the page its lists are stale.
function MemorySettings({ onReset }) {
  const [enabled, setEnabled] = useState({ status: 'loading' });
  const settled = (d) => ({ status: 'ready', on: d?.memory?.enabled !== 'off', suggest: d?.memory?.consolidation !== 'off', utility: !!d?.models?.utility?.model,
    rerank: d?.memory?.rerank === true, rerankModel: !!(d?.models?.rerank?.provider && d?.models?.rerank?.model) });
  const load = () => {
    setEnabled({ status: 'loading' });
    api.settings().then((d) => setEnabled(settled(d)), (e) => setEnabled({ status: 'error', error: errorText(e) }));
  };
  useEffect(load, []);
  // A switch shows what the server holds; a refused or failed save leaves it
  // where it was, so a click never shows a write that did not land.
  const save = async (key, value) => {
    setEnabled((x) => ({ ...x, busy: true }));
    try { setEnabled(settled(await api.setSetting(key, value))); }
    catch (e) { setEnabled((x) => ({ ...x, busy: false })); toast(errorText(e), 'error'); }
  };
  // Without a rerank model the box can only be cleared: it can never be turned on.
  const rerankLocked = !!enabled.busy || (!enabled.rerankModel && !enabled.rerank);

  // The nightly pass's status line: read when the tab opens, and again
  // after a Run now — the pass runs in the background, so the answer
  // lands on the refetches the POST schedules, never on a poll.
  const [maint, setMaint] = useState({ status: 'loading' });
  const [maintBusy, setMaintBusy] = useState(false);
  const loadMaint = () => api.memoryMaintenance().then(
    (v) => setMaint({ status: 'ready', view: v }),
    (e) => setMaint({ status: 'error', error: errorText(e) }),
  );
  useEffect(() => { void loadMaint(); }, []);
  const runNow = async () => {
    setMaintBusy(true);
    try {
      await api.runMemoryMaintenance();
      setTimeout(() => void loadMaint(), 2000);
      setTimeout(() => void loadMaint(), 10000);
    } catch (e) {
      if (e?.status === 409) void loadMaint();
      else toast(errorText(e), 'error');
    }
    setMaintBusy(false);
  };

  const models = (kind) => html`Needs a ${kind} model — <a class="text-accent hover:underline" href="#/settings/models">assign one in Models</a>.`;

  return html`<div class="flex flex-col gap-6">
    ${enabled.status === 'loading' && html`<div aria-busy="true" class="skeleton h-48 rounded-xl"></div>`}
    ${enabled.status === 'error' && html`<${ErrorBlock} title="Could not read the memory settings" message=${enabled.error} onRetry=${load} />`}
    ${enabled.status === 'ready' && html`<${Card}>
      <${Row} inline title="Use memory" desc="Off: threads cannot read or save memories. What is saved stays here.">
        <${Toggle} label="Use memory" checked=${enabled.on} disabled=${enabled.busy} onChange=${(on) => save('memory.enabled', on ? 'on' : 'off')} />
      </${Row}>
      ${enabled.on && html`<${Row} inline title="Suggest memories after compaction" desc=${enabled.utility
        ? 'The utility model reads what you said in the part that leaves a thread’s context, with credentials masked. Nothing is saved until you accept it.'
        : models('utility')}>
        <${Toggle} label="Suggest memories after compaction" checked=${enabled.suggest} disabled=${enabled.busy} onChange=${(on) => save('memory.consolidation', on ? 'suggest' : 'off')} />
      </${Row}>`}
      ${enabled.on && html`<${Row} inline title="Rerank memory search" desc=${enabled.rerankModel
        ? 'The rerank model puts search results in a better order.' : models('rerank')}>
        <${Toggle} label="Rerank memory search" checked=${enabled.rerank} disabled=${rerankLocked} onChange=${(on) => save('memory.rerank', on)} />
      </${Row}>`}
      <${Row} inline title="Nightly pass" desc=${maint.status === 'ready' ? maintenanceLine(maint.view) : maint.status === 'error' ? maint.error : 'Reading…'}>
        <${Button} kind="ghost" busy=${maintBusy} onClick=${runNow}>Run now</${Button}>
      </${Row}>
    </${Card}>`}
    <${MemoryReset} onChanged=${onReset} />
  </div>`;
}

// MemRefMenu is the hover "more" a memory card carries for its one action —
// the same popover the Files rows use. The button hides until the wrapper
// is hovered; the popover stays a sibling so an open menu does not vanish
// on pointer leave.
function MemRefMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="absolute top-2.5 end-1.5">
    <${IconButton} icon="more" size=${13} label=${'Memory actions: ' + name}
      class="size-7 text-faint invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Memory actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

function MemoryRow({ m, open, onEdit, onChanged }) {
  const s = useStore();
  const [busy, setBusy] = useState('');
  const [staling, setStaling] = useState(false);
  const [reason, setReason] = useState('');
  const where = scopeLabel(s, m.scope);
  const type = TYPES.find((t) => t.value === m.type);
  // A live memory with its server id is a reference source — action and R
  // key only, no drag: the composer is not on this page. Archived rows are
  // not candidates (the reference list reads active and stale only).
  const candidate = m.id && m.status !== 'archived'
    ? { kind: 'memory', id: m.id, name: m.name, detail: m.description || '' } : null;
  const act = async (action, why = '') => {
    setBusy(action);
    try { const v = await api.memoryAction(m.id, action, why); setStaling(false); setReason(''); onChanged(action, m, why, v); }
    catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const remove = async () => {
    const yes = await askConfirm({ title: `Delete ${m.name} for good?`, body: 'It cannot be restored. Forget it instead to keep it restorable for 30 days.', confirm: 'Delete', danger: true });
    if (!yes) return;
    setBusy('delete');
    try { await api.deleteMemory(m.id); toast(`Deleted ${m.name}.`); onChanged('delete', m); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const live = m.status !== 'archived';

  const card = html`<div class="border-b border-line">
    <button type="button" class="w-full text-left ps-4 pe-10 py-2 flex items-start gap-3 hover:bg-hover" aria-expanded=${open}>
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2 min-w-0">
          <span class=${cx('font-mono text-sm truncate', !live && 'text-muted line-through decoration-faint')}>${m.name}</span>
          <${Freshness} m=${m} />
        </div>
        <div class="text-xs text-muted mt-0.5 ${open ? '' : 'truncate'}">${m.description}</div>
      </div>
      <span class="shrink-0 mt-0.5 flex flex-col items-end gap-0.5 text-2xs text-faint">
        <span>${type?.text || m.type}</span>
        ${placeLabels(s, m.scope, m.machine).map((l) => html`<span key=${l.icon} class="flex items-center gap-1"><${Icon} name=${l.icon} size=${11} /><span class="max-w-28 sm:max-w-36 truncate">${l.text}</span></span>`)}
      </span>
      <${Icon} name="chevronRight" size=${14} class=${cx("shrink-0 text-muted mt-0.5 transition-transform", open && "rotate-90")} />
    </button>
    ${open && html`<div class="px-4 pt-1 pb-3 flex flex-col gap-3" onClick=${(e) => e.stopPropagation()}>
      <div class="text-sm whitespace-pre-wrap break-words leading-relaxed">${m.body}</div>
      ${m.reason && html`<div class=${cx('text-xs rounded-lg px-3 py-2', live ? 'bg-warn/10 text-warn' : 'bg-raised text-muted')}>
        ${live ? 'Marked stale: ' : 'Why it was forgotten: '}${m.reason}</div>`}
      <div class="text-xs text-faint flex flex-wrap gap-x-3 gap-y-1">
        <span>${SOURCES[m.source] || 'Saved by a thread'}${m.origin && html` · <a class="text-accent hover:underline" href=${'#/c/' + encodeURIComponent(m.origin)}>open it</a>`}</span>
        <span>Updated ${relTime(m.updatedAt)}</span>
        <span>Verified ${relTime(m.verifiedAt)}</span>
        <span>${m.recalls ? `Read ${m.recalls}× · last ${relTime(m.recalledAt)}` : 'Never read yet'}</span>
        ${where.href && html`<a class="text-accent hover:underline" href=${where.href}>Thread-only memory</a>`}
      </div>
      ${staling && html`<form class="flex gap-2" onSubmit=${(e) => { e.preventDefault(); act('stale', reason); }}>
        <${TextInput} autofocus aria-label="Why it is stale" placeholder="Why it may no longer hold" value=${reason} onInput=${(e) => setReason(e.target.value)} />
        <${Button} type="submit" busy=${busy === 'stale'} disabled=${!reason.trim()}>Mark stale</${Button}>
        <${Button} kind="ghost" onClick=${() => setStaling(false)}>Cancel</${Button}>
      </form>`}
      <div class="flex flex-wrap items-center gap-1.5">
        ${live ? html`
          <${Button} busy=${busy === 'verify'} onClick=${() => act('verify')}><${Icon} name="check" size=${13} /> Still true</${Button}>
          ${m.status !== 'stale' && !staling && html`<${Button} kind="ghost" onClick=${() => setStaling(true)}><${Icon} name="alert" size=${13} /> Mark stale</${Button}>`}
          <${Button} kind="ghost" onClick=${onEdit}><${Icon} name="pencil" size=${13} /> Edit</${Button}>
          <${Button} kind="ghost" busy=${busy === 'archive'} onClick=${() => act('archive')}><${Icon} name="x" size=${13} /> Forget</${Button}>`
        : html`<${Button} busy=${busy === 'restore'} onClick=${() => act('restore')}><${Icon} name="undo" size=${13} /> Restore</${Button}>`}
        <${Button} kind="ghost" class="ml-auto text-bad" busy=${busy === 'delete'} onClick=${remove}><${Icon} name="trash" size=${13} /> Delete</${Button}>
      </div>
    </div>`}
  </div>`;
  return candidate
    ? html`<${ReferenceSource} candidate=${candidate} drag=${false}>${card}<${MemRefMenu} name=${m.name} candidate=${candidate} /></${ReferenceSource}>`
    : card;
}

function MemoryDialog({ memory: m, onClose, onSaved }) {
  const s = useStore();
  const open = !!m;
  const isNew = !!m?.isNew;
  const [f, setF] = useState(() => ({
    scope: m?.scope || 'global', type: m?.type || 'feedback', name: m?.name || '', description: m?.description || '', body: m?.body || '',
    // machine stays undefined until the owner picks: the select then
    // follows the type's default and moves with it.
    machine: undefined,
  }));
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const save = async () => {
    setErr(''); setBusy(true);
    try {
      const doc = { scope: f.scope, type: f.type, name: f.name.trim(), description: f.description.trim(), body: f.body.trim() };
      if (isNew && showHoldsOn) doc.machine = holdsOn;
      if (isNew) await api.createMemory(doc); else await api.updateMemory(m.id, doc);
      onSaved(); onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy(false);
  };
  const field = (label, body, hint) => html`<${Field} label=${label} hint=${hint}>${body}</${Field}>`;
  const count = (v, max) => html`<span class=${cx('tabular-nums', v.length > max && 'text-bad')}>${v.length}/${max}</span>`;
  const scopes = [{ value: 'global', text: 'Everywhere (global)' }, ...s.projects.items.map((p) => ({ value: 'project:' + p.id, text: 'Project · ' + p.name }))];
  const type = TYPES.find((t) => t.value === f.type);
  // "Holds on" exists only where a machine can tell memories apart. Until
  // the owner picks, it follows the type — who the owner is and how they
  // work hold everywhere, the work belongs to the machine it was learned
  // on — and a pick then stays whatever the type becomes.
  const machines = s.sshTargets?.items || [];
  const showHoldsOn = isNew && machines.length > 0;
  const holdsOn = f.machine ?? (f.type === 'project' || f.type === 'reference' ? 'local' : 'shared');
  const holdsOnOptions = [
    { value: 'shared', text: 'Every machine' },
    { value: 'local', text: 'This computer' },
    ...machines.map((t) => ({ value: 'ssh:' + t.id, text: t.name })),
  ];
  const places = placeLabels(s, m?.scope || 'global', m?.machine);

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'New memory' : `Edit ${m?.name || ''}`}
    footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy} onClick=${save}>${isNew ? 'Save' : 'Save changes'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); save(); }}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <div class="grid sm:grid-cols-2 gap-4">
        ${field('Type', html`<${Select} label="Type" value=${f.type} onChange=${set('type')} options=${TYPES.map((t) => ({ value: t.value, text: t.text }))} />`, type?.hint)}
        ${isNew
          ? field('Applies', html`<${Select} label="Applies" search=${scopes.length > 8} value=${f.scope} onChange=${set('scope')} options=${scopes} />`, 'A project memory reaches only that project’s threads.')
          : field('Applies', html`<div class="h-8 flex items-center gap-1.5 text-muted min-w-0">
              <span class="truncate">${places.map((l) => l.text).join(' · ')}</span>
            </div>`,
            machineLabel(s, m?.machine) ? 'Name, scope, and machine stay; forget it and write a new one to move it.' : 'Name and scope stay; forget it and write a new one to move it.')}
        ${showHoldsOn && field('Holds on', html`<${Select} label="Holds on" search=${holdsOnOptions.length > 8} value=${holdsOn} onChange=${set('machine')} options=${holdsOnOptions} />`,
          'A fact about one machine reaches only the threads that work there.')}
      </div>
      ${isNew && field('Name', html`<${TextInput} class="font-mono" value=${f.name} onInput=${(e) => set('name')(e.target.value.toLowerCase().replace(/\s+/g, '-'))} placeholder="prefers-short-replies" />`,
        'A short kebab-case slug, unique where it applies.')}
      ${field(html`<span class="flex justify-between">Description ${count(f.description, 200)}</span>`,
        html`<${TextInput} value=${f.description} onInput=${(e) => set('description')(e.target.value)} placeholder="Owner wants short replies without headings" />`,
        'The one line every thread sees. Say what it is and when it matters.')}
      ${field(html`<span class="flex justify-between">Body ${count(f.body, 4000)}</span>`,
        html`<${TextArea} class="h-36" value=${f.body} onInput=${(e) => set('body')(e.target.value)}
          placeholder=${f.type === 'feedback' || f.type === 'project' ? 'The fact.\n\nWhy: …\nHow to apply: …' : 'The fact, in a few sentences.'}></${TextArea}>`,
        'One fact. Never a password or key — those are refused.')}
    </form>
  </${Dialog}>`;
}

const OPS = {
  add: { text: 'New memory', cls: 'bg-accent/10 text-accent' },
  update: { text: 'Update', cls: 'bg-raised text-fg border border-line' },
  stale: { text: 'Mark stale', cls: 'bg-warn/10 text-warn' },
};

// Suggestions lists what compacted threads suggested remembering, for the
// owner to accept, edit and accept, or dismiss. One paged collection per
// status — the status is the collection key — so Waiting and Decided each
// keep their own pages; reloadKey re-reads the head after a reset emptied
// it, and onChanged lets the page refresh what a decision changed.
function Suggestions({ onPending, reloadKey, onChanged }) {
  const [status, setStatus] = useState(() => memoryView.suggestStatus || 'pending');
  const collsRef = useRef(null);
  if (!collsRef.current) collsRef.current = new Map();
  const statesRef = useRef(new Map());
  const metaRef = useRef(new Map());
  const patchedRef = useRef(new Map());
  const hiddenRef = useRef(new Set());
  const onPendingRef = useRef(onPending);
  onPendingRef.current = onPending;
  const statusRef = useRef(status);
  statusRef.current = status;

  const getColl = (st) => {
    const key = suggestionKey(st);
    let c = collsRef.current.get(key);
    if (!c) {
      c = createPagedCollection({
        key,
        paging: 'offset',
        pageSize: PAGE,
        keyOf: suggestionRowKey,
        fetchPage: async ({ offset, limit, signal }) => {
          const r = await api.memorySuggestions({ status: st, offset, limit }, signal);
          const items = Array.isArray(r?.data) ? r.data : null;
          if (items === null) throw new Error('The suggestions list did not come back as a list.');
          const total = typeof r?.page?.total === 'number' ? r.page.total : items.length;
          if (!signal.aborted) {
            metaRef.current.set(key, { answered: true, total });
            if (typeof r?.pending === 'number') onPendingRef.current?.(r.pending);
          }
          return { items, hasMore: offset + items.length < total };
        },
      });
      collsRef.current.set(key, c);
    }
    return c;
  };
  const [, setSnap] = useState(null);
  const activeKey = suggestionKey(status);

  useEffect(() => {
    const c = getColl(status);
    const push = () => {
      const st = c.getState();
      statesRef.current.set(activeKey, st);
      setSnap(st);
    };
    push();
    const unsub = c.subscribe(push);
    const st = c.getState();
    if (st.params === undefined) void c.loadFirst({ status });
    else void c.refreshHead();
    return unsub;
  }, [activeKey]);

  // A suggestion notice — or a broad memory write such as a reset —
  // re-reads the collection on screen: pending answers drop (they may
  // carry pre-change rows) and the head merges quietly; the response's
  // pending count reaches the badge through onPending. Both kinds share
  // one in-tick coalesced read.
  useEffect(() => {
    let queued = false;
    const kick = () => {
      if (queued) return;
      queued = true;
      Promise.resolve().then(() => {
        queued = false;
        const c = collsRef.current.get(suggestionKey(statusRef.current));
        if (!c) return;
        c.invalidatePending();
        return c.refreshHead();
      });
    };
    const offSug = onResourceChange('memory-suggestion', kick);
    const offMem = onResourceChange('memory', ({ all, changes }) => {
      if (!all && changes.some((p) => !p.id)) kick();
    });
    return () => { offSug(); offMem(); };
  }, []);

  useEffect(() => () => {
    for (const c of collsRef.current.values()) c.dispose();
    collsRef.current.clear();
  }, []);

  useEffect(() => { memoryView.suggestStatus = status; }, [status]);

  // A decision moves the row out of Waiting — or flips it to its decided
  // line under Decided — until the next head read replaces it.
  const decided = (action, p) => {
    if (status === 'pending') {
      hiddenRef.current.add(p.id);
      patchedRef.current.delete(p.id);
    } else {
      patchedRef.current.set(p.id, { status: action === 'accept' ? 'accepted' : 'dismissed', decidedAt: new Date().toISOString() });
    }
    void collsRef.current.get(suggestionKey(statusRef.current))?.refreshHead();
    onChanged?.();
  };
  const prevReload = useRef(reloadKey);
  useEffect(() => {
    if (reloadKey === prevReload.current) return;
    prevReload.current = reloadKey;
    void collsRef.current.get(suggestionKey(statusRef.current))?.refreshHead();
  }, [reloadKey]);

  const st = statesRef.current.get(activeKey) || null;
  const phase = st?.status || 'loading';
  const rows = st?.rows || EMPTY;
  const meta = metaRef.current.get(activeKey);
  const answered = !!meta?.answered;
  const total = meta?.total || 0;
  const hasMore = !!st?.hasMore;
  const items = useMemo(() => {
    const out = [];
    for (const r of rows) {
      if (hiddenRef.current.has(r.id)) continue;
      const p = patchedRef.current.get(r.id);
      out.push(p ? { ...r, ...p } : r);
    }
    if (hasMore) out.push(MORE);
    return out;
  }, [rows, hasMore]);
  const retryFirst = () => {
    const c = collsRef.current.get(activeKey);
    if (c) void c.loadFirst(c.getState().params || { status });
  };
  const retryNext = () => { void collsRef.current.get(activeKey)?.loadNext(); };
  const renderCard = (p) => (p.more
    ? html`<${MoreRow} phase=${phase} error=${st?.error || ''} title="Could not load more suggestions" onNext=${retryNext} />`
    : html`<div class="pb-3"><${SuggestionCard} p=${p} onDecided=${(action) => decided(action, p)} /></div>`);

  return html`<div class="flex-1 min-h-0 flex flex-col">
    <div class="shrink-0 flex items-center justify-between gap-3 mb-3">
      <${Segmented} label="Suggestions" value=${status} options=${[['pending', 'Waiting'], ['decided', 'Decided']]} onChange=${setStatus} />
      <span class="text-xs text-faint">${answered && (status === 'pending' ? `${total} waiting` : 'Kept 30 days')}</span>
    </div>
    ${phase === 'loading' && rows.length === 0 && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[120px] rounded-xl"></div>`)}</div>`}
    ${phase === 'error' && rows.length === 0 && html`<${ErrorBlock} title="Could not load suggestions" message=${st?.error || ''} onRetry=${retryFirst} />`}
    ${phase === 'idle' && answered && total === 0 && html`<${EmptyState} icon="spark"
      title=${status === 'pending' ? 'Nothing to review' : 'Nothing decided yet'}
      desc=${status === 'pending'
        ? 'When a thread compacts, what you said in the part that leaves its context is read for things worth remembering. They wait here until you decide.'
        : 'Suggestions you accept or dismiss are kept here for 30 days.'} />`}
    ${!(phase === 'loading' && rows.length === 0) && !(phase === 'error' && rows.length === 0) && !(phase === 'idle' && answered && total === 0) && html`<div class="flex-1 min-h-0"><${WindowedList}
      key=${activeKey} items=${items} keyOf=${suggestionItemKey} renderRow=${renderCard} height="100%" isSelectable=${notMore}
      estimateRowHeight=${150} restoreKey=${activeKey} ariaLabel="Suggestions"
      onEndReached=${() => { void collsRef.current.get(activeKey)?.loadNext(); }} /></div>`}
  </div>`;
}

function SuggestionCard({ p, onDecided }) {
  const s = useStore();
  const [busy, setBusy] = useState('');
  const [editing, setEditing] = useState(false);
  const [f, setF] = useState({ type: p.type, description: p.description, body: p.body, reason: p.reason });
  const op = OPS[p.op] || OPS.add;
  const type = TYPES.find((t) => t.value === p.type);
  const pending = p.status === 'pending';
  const decide = async (action) => {
    setBusy(action);
    try {
      const edit = action === 'accept' && editing
        ? (p.op === 'stale' ? { reason: f.reason.trim() } : { type: f.type, description: f.description.trim(), body: f.body.trim() })
        : undefined;
      await api.decideMemorySuggestion(p.id, action, edit);
      onDecided(action);
    } catch (e) { toast(errorText(e), 'error'); setBusy(''); }
  };
  const count = (v, max) => html`<span class=${cx('tabular-nums', v.length > max && 'text-bad')}>${v.length}/${max}</span>`;

  return html`<div class=${cx('rounded-xl border bg-panel', p.changed ? 'border-warn/40' : 'border-line')}>
    <div class="px-4 pt-3 pb-2 flex flex-wrap items-center gap-x-2 gap-y-1">
      <span class=${cx('text-2xs px-1.5 py-px rounded-md shrink-0', op.cls)}>${op.text}</span>
      <span class="font-mono text-sm min-w-0 truncate">${p.name}</span>
      ${p.op !== 'stale' && html`<span class="text-2xs px-1.5 py-px rounded-md bg-raised border border-line text-muted shrink-0">${type?.text || p.type}</span>`}
      <span class="ml-auto flex items-center gap-2 text-xs">
        ${placeLabels(s, p.scope, p.machine).map((l) => html`<span key=${l.icon} class=${cx('flex items-center gap-1', l.faint ? 'text-faint' : 'text-muted')}>
          <${Icon} name=${l.icon} size=${12} /><span class="max-w-36 truncate">${l.text}</span></span>`)}
      </span>
    </div>
    <div class="px-4 pb-3 flex flex-col gap-2.5">
      ${editing ? html`<div class="flex flex-col gap-2">
          ${p.op === 'stale'
            ? html`<${TextInput} aria-label="Why it is stale" value=${f.reason} onInput=${(e) => setF((x) => ({ ...x, reason: e.target.value }))} />`
            : html`
              <div class="flex gap-2 items-center">
                <${Select} label="Type" class="w-36" value=${f.type} onChange=${(v) => setF((x) => ({ ...x, type: v }))} options=${TYPES.map((t) => ({ value: t.value, text: t.text }))} />
                <span class="text-xs text-faint ml-auto">Description ${count(f.description, 200)}</span>
              </div>
              <${TextInput} aria-label="Description" value=${f.description} onInput=${(e) => setF((x) => ({ ...x, description: e.target.value }))} />
              <${TextArea} class="h-28" aria-label="Body" value=${f.body} onInput=${(e) => setF((x) => ({ ...x, body: e.target.value }))}></${TextArea}>`}
        </div>`
        : p.op === 'stale' ? html`<div class="text-sm">
            <div class="text-muted">${p.target?.description || 'The memory is gone.'}</div>
            <div class="text-xs rounded-lg px-3 py-2 mt-1.5 bg-warn/10 text-warn">Would be marked stale: ${p.reason}</div>
          </div>`
        : p.op === 'update' && p.target ? html`<div class="grid sm:grid-cols-2 gap-2 text-sm">
            <div class="rounded-lg bg-raised px-3 py-2 min-w-0">
              <div class="text-2xs text-faint mb-1">Now</div>
              <div class="text-muted">${p.target.description}</div>
              <div class="text-xs text-faint mt-1 whitespace-pre-wrap break-words line-clamp-4">${p.target.body}</div>
            </div>
            <div class="rounded-lg border border-accent/30 px-3 py-2 min-w-0">
              <div class="text-2xs text-accent mb-1">Suggested</div>
              <div>${p.description}</div>
              <div class="text-xs text-muted mt-1 whitespace-pre-wrap break-words">${p.body}</div>
            </div>
          </div>`
        : html`<div class="text-sm">
            <div>${p.description}</div>
            <div class="text-xs text-muted mt-1 whitespace-pre-wrap break-words">${p.body}</div>
          </div>`}
      <figure class="border-l-2 border-line pl-3">
        <blockquote class="text-sm italic text-muted break-words">“${p.evidence}”</blockquote>
        <figcaption class="text-xs text-faint mt-0.5">You said, in <a class="text-accent hover:underline" href=${'#/c/' + encodeURIComponent(p.conversationId)}>
          ${s.convs.items.find((c) => c.id === p.conversationId)?.title || 'a thread'}</a> · ${relTime(p.createdAt)}</figcaption>
      </figure>
      ${p.similar?.length > 0 && html`<div class="text-xs text-muted flex flex-wrap items-center gap-1.5">
        Close to: ${p.similar.map((m) => html`<span key=${m.id} class="font-mono px-1.5 rounded bg-raised border border-line" title=${m.description}>${m.name}</span>`)}
        <span class="text-faint">— maybe edit one of those instead.</span>
      </div>`}
      ${p.changed && html`<p class="text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${13} class="shrink-0 mt-px" />
        The memory was changed or forgotten since this was suggested, so it cannot be accepted. Dismiss it.</p>`}
      ${pending ? html`<div class="flex flex-wrap items-center gap-1.5 pt-1">
          <${Button} kind="primary" busy=${busy === 'accept'} disabled=${p.changed || !!busy} onClick=${() => decide('accept')}>
            <${Icon} name="check" size=${13} /> ${editing ? 'Save and accept' : 'Accept'}</${Button}>
          ${!editing && !p.changed && html`<${Button} kind="ghost" onClick=${() => setEditing(true)}><${Icon} name="pencil" size=${13} /> Edit first</${Button}>`}
          ${editing && html`<${Button} kind="ghost" onClick=${() => setEditing(false)}>Cancel edit</${Button}>`}
          <${Button} kind="ghost" class="ml-auto" busy=${busy === 'dismiss'} disabled=${!!busy} onClick=${() => decide('dismiss')}><${Icon} name="x" size=${13} /> Dismiss</${Button}>
        </div>`
        : html`<div class="text-xs text-faint">${p.status === 'accepted' ? 'Accepted' : 'Dismissed'} ${relTime(p.decidedAt)}</div>`}
    </div>
  </div>`;
}

// ShortTopics is the Short tab: the topics the nightly pass keeps — what
// the owner has been working on lately. The set is at most 50 rows in the
// order the server sends, so there is no paging and no search; Forget
// topic asks first, and forgetting is final — the pass adds a topic back
// when the owner keeps talking about it. The empty state names when the
// pass runs, read once from the maintenance status.
function ShortTopics() {
  const [st, setSt] = useState({ status: 'loading', topics: EMPTY, error: '' });
  const [maintAt, setMaintAt] = useState(null);
  const [forget, setForget] = useState(null);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState('');

  const load = () => api.memoryShort().then(
    (r) => setSt({ status: 'ready', topics: Array.isArray(r?.topics) ? r.topics : [], error: '' }),
    (e) => setSt((x) => ({ ...x, status: 'error', error: errorText(e) })),
  );
  useEffect(() => {
    void load();
    // The schedule only feeds the empty state's sentence; the page's own
    // status row owns the live maintenance read.
    api.memoryMaintenance().then((v) => setMaintAt(v?.at || '03:00'), () => setMaintAt('03:00'));
  }, []);

  const items = useMemo(() => st.topics, [st.topics]);

  const confirmForget = async () => {
    if (!forget || busy) return;
    setBusy(true); setFault('');
    try {
      await api.forgetShortTopic(forget.id);
      setSt((x) => ({ ...x, topics: x.topics.filter((t) => t.id !== forget.id) }));
      setForget(null);
      void load();
    } catch (e) {
      // A gone topic is already forgotten — re-read and close quietly. Any
      // other failure keeps the dialog open with its error line.
      if (e?.status === 404) { setForget(null); void load(); }
      else setFault(SHORT_FORGET_ERROR);
    }
    setBusy(false);
  };

  return html`<div>
    ${st.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[64px] rounded-xl"></div>`)}</div>`}
    ${st.status === 'error' && html`<${ErrorBlock} title="Could not load short memory" message=${st.error} onRetry=${load} />`}
    ${st.status === 'ready' && st.topics.length === 0 && (maintAt === null
      ? html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[64px] rounded-xl"></div>`)}</div>`
      : html`<${EmptyState} icon="layers" desc=${shortEmptyText(maintAt)} />`)}
    ${st.status === 'ready' && st.topics.length > 0 && html`<${Card}>
      ${items.map((t) => html`<${ShortRow} key=${t.id} t=${t} onForget=${() => setForget(t)} />`)}
    </${Card}>`}
    ${forget && html`<${Dialog} open=${true} onClose=${() => !busy && setForget(null)} title=${SHORT_FORGET_TITLE}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setForget(null)}>${SHORT_FORGET_CANCEL}</${Button}>
        <${Button} kind="danger" busy=${busy} onClick=${confirmForget}>${SHORT_FORGET_CONFIRM}</${Button}>`}>
      <div class="flex flex-col gap-3">
        <p class="text-muted text-sm">${SHORT_FORGET_BODY}</p>
        ${fault && html`<p role="alert" class="text-sm text-bad">${fault}</p>`}
      </div>
    </${Dialog}>`}
  </div>`;
}

function ShortRow({ t, onForget }) {
  return html`<div class="px-4 py-3 flex items-start gap-3">
    <div class="flex-1 min-w-0">
      <div class="text-sm font-medium">${t.label}</div>
      <div class="text-sm text-muted mt-0.5 line-clamp-1">${t.summary}</div>
      <div class="text-xs text-faint mt-1">${shortSeenLine(t.daysSeen)}</div>
    </div>
    <${Button} kind="ghost" class="shrink-0" onClick=${onForget}>Forget topic</${Button}>
  </div>`;
}

// MemoryReset is the Settings tab's danger action: it clears one project's
// memories and suggestions, or every scope's, after a dialog that names the
// counts. The summary is the server's — every status, whatever the filters —
// and it is read when the tab opens and after a reset, so the action's enabled
// state never describes rows that are already gone. The narrow branch is the
// default and "everything" takes an explicit click: a project intent never
// becomes a global one by itself, and a project that leaves the summary
// disables the confirm until another is chosen. A reset that gets no answer
// keeps the dialog open and offers a reload; it is never replayed
// automatically.
function MemoryReset({ onChanged }) {
  const [open, setOpen] = useState(false);
  const [sum, setSum] = useState({ status: 'loading', data: null, error: '' });
  const [pending, setPending] = useState(false);
  const seq = useRef(0);
  // scope null is not chosen yet: the project branch is the default, and
  // everything else takes an explicit click. A click pins the choice until
  // the dialog closes.
  const [scope, setScope] = useState(null);
  const [project, setProject] = useState('');
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState('');
  const [unknown, setUnknown] = useState(false);

  const load = async () => {
    const mine = ++seq.current;
    setPending(true);
    try {
      const d = await api.memoryResetSummary();
      if (mine !== seq.current) return;
      setSum({ status: 'ready', data: d, error: '' });
      // The first project is the default pick; a chosen id is kept even
      // when it leaves the summary — the dialog then asks for another.
      setProject((cur) => {
        const list = d.projects || [];
        if (list.some((p) => p.id === cur)) return cur;
        return cur === '' ? (list[0]?.id || '') : cur;
      });
    } catch (e) {
      if (mine !== seq.current) return;
      setSum((x) => ({ ...x, status: 'error', error: errorText(e) }));
    } finally {
      if (mine === seq.current) setPending(false);
    }
  };
  useEffect(() => { load(); }, []);

  const projects = sum.data?.projects || [];
  const total = (sum.data?.memories || 0) + (sum.data?.suggestions || 0);
  const empty = sum.status === 'ready' && total === 0;
  const ready = sum.status === 'ready' && !pending;

  const openDialog = () => {
    setFault(''); setUnknown(false); setScope(null);
    setOpen(true);
    load();
  };
  // The project branch is the default; everything else needs a click, so a
  // project intent can never widen to all scopes on its own.
  const effScope = scope ?? 'project';
  const target = effScope === 'project' ? projects.find((p) => p.id === project) : null;
  const projectMissing = effScope === 'project' && projects.length > 0 && project !== '' && !target;
  const noProjects = effScope === 'project' && projects.length === 0;
  const allCounts = resetCountsLine({ memories: sum.data?.memories || 0, suggestions: sum.data?.suggestions || 0 });
  const nothing = effScope === 'all' ? empty : !!target && target.memories === 0 && target.suggestions === 0;
  const canConfirm = ready && !busy && !unknown && !nothing && !projectMissing && !noProjects && (effScope === 'all' || !!target);
  // Inputs freeze while a reset is in flight or its outcome is unknown.
  const frozen = busy || unknown;

  const reload = () => { onChanged(); load(); };
  const confirm = async () => {
    if (!canConfirm) return;
    setBusy(true); setFault(''); setUnknown(false);
    try {
      const res = await api.resetMemories(effScope === 'project' ? { scope: 'project', project } : { scope: 'all' });
      setOpen(false);
      toast(resetNotice(res, target?.name));
      reload();
    } catch (err) {
      const f = resetFailure(err);
      setFault(f.message);
      if (f.kind === 'unknown') setUnknown(true);
    } finally {
      setBusy(false);
    }
  };

  return html`<div data-setting-row class="rounded-xl border border-bad/30 px-4 py-3.5 flex flex-col sm:flex-row sm:items-center gap-3">
    <div class="flex-1 min-w-0">
      <div class="text-sm font-medium">${RESET_ZONE}</div>
      <div class="text-xs text-muted mt-0.5">${RESET_ZONE_DESC}</div>
      ${sum.status === 'error' && html`<div class="mt-2"><${ErrorBlock} title="Could not read what would be reset" message=${sum.error} onRetry=${load} /></div>`}
    </div>
    <${Button} kind="danger" class="shrink-0" disabled=${sum.status !== 'ready' || pending || empty} onClick=${openDialog}>${RESET_ACTION}</${Button}>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${RESET_TITLE}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${RESET_CANCEL}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${!canConfirm} onClick=${confirm}>${RESET_CONFIRM}</${Button}>`}>
      <div class="flex flex-col gap-4">
        ${sum.status === 'loading' && html`<div class="flex items-center gap-2 text-sm text-muted"><${Spinner} size=${13} /> ${RESET_LOADING}</div>`}
        ${sum.status === 'error' && html`<${ErrorBlock} title="Could not read what would be reset" message=${sum.error} onRetry=${load} />`}
        ${sum.status === 'ready' && html`
          <${Segmented} label="Reset" value=${effScope} onChange=${setScope} disabled=${frozen}
            options=${[['project', 'This project'], ['all', 'Everything (all scopes)']]} />
          ${effScope === 'project' && html`
            ${projects.length > 0 && html`<${Select} label="Project" value=${project} onChange=${setProject} disabled=${frozen}
              options=${projects.map((p) => ({ value: p.id, text: `${p.name} — ${resetCountsLine(p)}` }))} />`}
            ${noProjects && html`<p class="text-sm text-muted">${RESET_NO_PROJECTS}</p>`}
            ${projectMissing && html`<p class="text-sm text-muted">${RESET_PROJECT_GONE}</p>`}
            ${!noProjects && !projectMissing && target && html`<p class="text-sm text-muted">${resetBody('project', target.name, resetCountsLine(target))}</p>`}
            ${nothing && html`<p class="text-sm text-muted">${RESET_EMPTY}</p>`}`}
          ${effScope === 'all' && html`
            <p class="text-sm text-muted">${resetBody('all', '', allCounts)}</p>
            ${empty && html`<p class="text-sm text-muted">${RESET_EMPTY}</p>`}`}
        `}
        ${fault && html`<p role="alert" class="text-sm text-bad">${fault}</p>`}
        ${unknown && html`<div><${Button} kind="ghost" disabled=${busy} onClick=${() => { setOpen(false); reload(); }}>${RESET_RELOAD}</${Button}></div>`}
      </div>
    </${Dialog}>`}
  </div>`;
}
