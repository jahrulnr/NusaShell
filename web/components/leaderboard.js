// Leaderboard page: the owner's configured models against the cached
// LMArena snapshot — the only benchmark source. "My models" joins the
// server's verdicts to the provider catalog; "LMArena" searches the
// fetched rows and lets the server order them by rating. All rules —
// basis labels, grouping, the source state, the poll decision — live in
// lib/leaderboard.js; this file renders them and never computes a tier
// or a score. Rows page on the server through lib/paged.js collections
// (one per tab, query, mapped filter, tier, and arena sort); Unmapped is
// collapsed until asked, its rows a separate mapped=unmapped collection
// under the same tier. One layout renders at a time — the dense grid at
// md and up, the cards below — picked by a width hook, never both.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { errorText } from '../lib/api.js';
import {
  TABS, TAB_IDS, DEFAULT_TAB, POLL_INTERVAL_MS,
  startLeaderboardRefresh, neverFetched,
  basisLabel, tierLabel, effortLabel, fmtRating, fmtStamp,
  arenaDetail, entryDetail, candidateDetail,
  pollStep,
  createLeaderboardCollection, leaderboardKey, leaderboardView, setLeaderboardView,
} from '../lib/leaderboard.js';
import { WindowedList } from './windowed-list.js';
import { cx, Spinner, ErrorBlock, Button, IconButton, Tabs, Select } from './ui.js';
import { Icon } from './icons.js';
import { MenuButton } from './chat.js';

// ---------- shared pieces ----------

function Card({ title, action, children, class: cls = '', flush = false, role }) {
  return html`<div role=${role} class=${cx('rounded-xl border border-line bg-panel', cls)}>
    <div class="flex items-center justify-between gap-3 px-4 py-3">
      <span class="text-[13px] font-medium">${title}</span>${action}
    </div>
    <div class=${flush ? '' : 'px-4 pb-4'}>${children}</div>
  </div>`;
}

const TIER_CLS = {
  frontier: 'border-ok/30 bg-ok/10 text-ok',
  mid: 'border-accent/30 bg-accent/10 text-accent',
  small: 'border-line bg-raised text-muted',
  unknown: 'border-line text-faint',
};

// TIER_FILTER_OPTIONS is the My models tier picker's option list — the
// contract's five values with All tiers first; the tier names come from
// the same tierLabel the row badges use.
const TIER_FILTER_OPTIONS = [
  { value: '', text: 'All tiers' },
  ...['frontier', 'mid', 'small', 'unknown'].map((t) => ({ value: t, text: tierLabel(t) })),
];

// TierBadge is the tier pill plus the visible "override" marker a row
// whose bucket came from the owner's config carries.
function TierBadge({ m }) {
  return html`<span class="inline-flex items-center gap-1.5 whitespace-nowrap">
    <span class=${cx('inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium', TIER_CLS[m.tier] || TIER_CLS.unknown)}>${tierLabel(m.tier)}</span>
    ${m.reason === 'override' && html`<span class="inline-flex items-center rounded-full border border-accent/40 text-accent px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide">override</span>`}
  </span>`;
}

function Skeleton({ class: cls = '' }) {
  return html`<div class=${cx('skeleton rounded-xl', cls)}></div>`;
}

// ---------- width ----------

// WIDE picks the dense grid at md and up; below it the cards render.
// One layout mounts at a time — the other is never in the DOM.
const WIDE = '(min-width: 768px)';
function useWide() {
  const [wide, setWide] = useState(() => matchMedia(WIDE).matches);
  useEffect(() => {
    const mq = matchMedia(WIDE);
    if (typeof mq.addEventListener !== 'function') return;
    const on = () => setWide(mq.matches);
    mq.addEventListener('change', on);
    return () => mq.removeEventListener('change', on);
  }, []);
  return wide;
}

// ---------- windowed items ----------

const EMPTY = [];

// groupRowsStats is the test seam for the grouping-memo rule: it counts
// real grouping runs, so a test can prove an unrelated re-render does
// not regroup the loaded rows.
export const groupRowsStats = { calls: 0 };

// groupRows groups effort rows under one header per model, server order
// kept. Unlike lib's groupModels it does not split by verdict reason —
// the server's mapped filter already decided the section, and an
// override row without an Arena match still belongs to Unmapped.
function groupRows(rows) {
  groupRowsStats.calls++;
  const out = [];
  const seen = new Map();
  for (const m of rows || []) {
    const key = `${m.providerId}${m.modelId}`;
    let g = seen.get(key);
    if (!g) {
      g = { key, providerId: m.providerId, providerName: m.providerName, modelId: m.modelId, modelName: m.modelName || '', rows: [] };
      seen.set(key, g);
      out.push(g);
    }
    g.rows.push(m);
  }
  return out;
}

// flattenGroups interleaves one header item per model with its effort
// rows — the shape WindowedList windows.
function flattenGroups(rows) {
  const out = [];
  for (const g of groupRows(rows)) {
    out.push({ kind: 'group', g });
    for (const m of g.rows) out.push({ kind: 'row', m });
  }
  return out;
}

const isRowItem = (it) => it.kind === 'row';
const anyItem = () => true;
const itemKey = (it) => (it.kind === 'group' ? `g:${it.g.key}` : `m:${it.m.providerId}${it.m.modelId}${it.m.effort || ''}`);
const arenaItemKey = (e) => `${e.key}${e.effort || ''}`;

// collState reads one collection's snapshot: loaded means a fetch has
// settled (params is the LRU's loaded marker, status 'loading' is the
// in-flight first page). Rows are the honest "has data" signal — the
// module-level response metas can outlive an evicted cache entry, so
// page meta alone must not stand in for rows.
const collState = (st) => ({
  phase: st?.status || 'loading',
  rows: st?.rows || EMPTY,
  loaded: st?.params !== undefined && st?.status !== 'loading',
});

// LB_GRID is the dense layout's column template — Model, LMArena,
// Tier, Basis — shared by the header and every row so they align. A
// real <table> cannot host the windowed scroller (its root must be the
// scroll element), so the dense rows are grid divs carrying the same
// cell markup the table cells had.
const LB_GRID = 'grid grid-cols-[minmax(0,1.7fr)_7rem_6rem_minmax(0,1.7fr)]';
const ARENA_GRID = 'grid grid-cols-[minmax(0,1fr)_5.5rem]';

// ---------- page shell ----------

export function LeaderboardView() {
  const s = useStore();
  const wide = useWide();
  const saved = useRef(null);
  if (!saved.current) saved.current = leaderboardView();
  // An explicit route tab wins; a bare #/leaderboard restores the last
  // visited one from the view holder.
  const tab = TAB_IDS.includes(s.route.tab)
    ? s.route.tab
    : TAB_IDS.includes(saved.current.tab) ? saved.current.tab : DEFAULT_TAB;
  const [query, setQuery] = useState(() => saved.current.q || '');
  const [q, setQ] = useState(() => saved.current.q || '');
  const [tier, setTier] = useState(() => saved.current.tier || '');
  const [sort, setSort] = useState(() => saved.current.sort || '');
  const [unmappedOpen, setUnmappedOpen] = useState(() => saved.current.mapped === 'unmapped');
  const [, setSnap] = useState(null);
  const [posting, setPosting] = useState(false);
  const [actionError, setActionError] = useState(null);
  const [pollNote, setPollNote] = useState(false);
  const pollRef = useRef(null);
  const collsRef = useRef(null);
  if (!collsRef.current) collsRef.current = new Map();
  const statesRef = useRef(new Map());

  // Typing narrows the list after a short pause, not on every key — the
  // debounced q is what the collections key on and send.
  useEffect(() => {
    const t = setTimeout(() => setQ(query.trim()), 250);
    return () => clearTimeout(t);
  }, [query]);

  // Remember the view for the next visit: the tab, the debounced query,
  // the tier, the arena sort, and whether Unmapped was open.
  useEffect(() => {
    setLeaderboardView({ tab, q, mapped: unmappedOpen ? 'unmapped' : 'mapped', tier, sort });
  }, [tab, q, unmappedOpen, tier, sort]);

  const arena = tab === 'all';
  const activeKey = leaderboardKey(arena ? 'all' : 'mine', q, arena ? 'all' : 'mapped', arena ? '' : tier, arena ? sort : '');
  const unmappedKey = leaderboardKey('mine', q, 'unmapped', tier);

  const getColl = (tabId, query2, mapped, tier2 = '', sort2 = '') => {
    const key = leaderboardKey(tabId, query2, mapped, tier2, sort2);
    let c = collsRef.current.get(key);
    if (!c) {
      c = createLeaderboardCollection({ tab: tabId, q: query2, mapped: mapped || 'all', tier: tier2, sort: sort2 });
      collsRef.current.set(key, c);
    }
    return c;
  };

  // The one rating control's cycle: untouched sends no sort (the server's
  // cache order); the first touch asks for low-first, then it toggles
  // high-first and low-first — there is no way back to cache once chosen.
  const cycleSort = () => setSort((s) => (s === '' ? 'rating-asc' : s === 'rating-asc' ? 'rating' : 'rating-asc'));

  // Subscribe to the active tab's collection: a never-visited one loads
  // its first page, a cached one refreshes its head quietly. params is
  // the loaded marker the LRU restores — without it every revisit would
  // loadFirst and drop the held pages.
  useEffect(() => {
    const c = getColl(arena ? 'all' : 'mine', q, arena ? 'all' : 'mapped', arena ? '' : tier, arena ? sort : '');
    const push = () => {
      statesRef.current.set(activeKey, c.getState());
      setSnap(c.getState());
    };
    push();
    const unsub = c.subscribe(push);
    const st = c.getState();
    if (st.params === undefined) void c.loadFirst({ q, mapped: arena ? 'all' : 'mapped', tier: arena ? '' : tier, sort: arena ? sort : '' });
    else void c.refreshHead();
    return unsub;
  }, [activeKey]);

  // Unmapped is its own collection, loaded only while the section is
  // open on the Mine tab — expanding it is the first mapped=unmapped
  // request, under the same tier as the mapped list. On the arena tab
  // the section stays closed to fetches even if it was left open.
  useEffect(() => {
    if (!unmappedOpen) {
      statesRef.current.delete(unmappedKey);
      return;
    }
    if (arena) return;
    const c = getColl('mine', q, 'unmapped', tier);
    const push = () => {
      statesRef.current.set(unmappedKey, c.getState());
      setSnap(c.getState());
    };
    push();
    const unsub = c.subscribe(push);
    const st = c.getState();
    if (st.params === undefined) void c.loadFirst({ q, mapped: 'unmapped', tier });
    else void c.refreshHead();
    return unsub;
  }, [unmappedOpen, unmappedKey, arena]);

  useEffect(() => () => {
    for (const c of collsRef.current.values()) c.dispose();
    collsRef.current.clear();
  }, []);

  const st = statesRef.current.get(activeKey) || null;
  const unmappedSt = unmappedOpen ? statesRef.current.get(unmappedKey) || null : null;
  const { phase, rows, loaded } = collState(st);
  const pagePhase = !loaded ? 'loading' : rows.length === 0 && phase === 'error' ? 'error' : 'ready';
  const source = st?.sources?.[0];
  const refreshing = !!st?.refreshing;

  const unmappedLoadNext = () => { void collsRef.current.get(unmappedKey)?.loadNext(); };
  const unmappedRetryFirst = () => {
    const c = collsRef.current.get(unmappedKey);
    if (c) void c.loadFirst(c.getState().params || { q, mapped: 'unmapped', tier });
  };

  // The collections a refresh read should touch: the active tab's, plus
  // Unmapped's while its section is open on Mine. Only loaded ones — a
  // collapsed, never-visited, or arena-tab collection must not fetch.
  const liveColls = () => {
    const out = [];
    const a = collsRef.current.get(activeKey);
    if (a && a.getState().params !== undefined) out.push(a);
    if (unmappedOpen && !arena) {
      const u = collsRef.current.get(unmappedKey);
      if (u && u.getState().params !== undefined) out.push(u);
    }
    return out;
  };

  // The refresh watcher: while the server reports a fetch in flight,
  // refresh the head of every live collection every POLL_INTERVAL_MS —
  // the flag on the wire is the only "done" signal, never a timer. The
  // chain reschedules itself so a failed tick cannot stall it; the
  // ~5 min bound ends it with a note.
  useEffect(() => {
    if (!refreshing) {
      pollRef.current = null;
      setPollNote(false);
      return;
    }
    if (!pollRef.current) pollRef.current = { since: Date.now() };
    let stopped = false;
    let timer;
    const tick = async () => {
      for (const c of liveColls()) await c.refreshHead();
      if (stopped) return;
      if (pollStep(true, Date.now() - pollRef.current.since) === 'note') { setPollNote(true); return; }
      timer = setTimeout(tick, POLL_INTERVAL_MS);
    };
    timer = setTimeout(tick, POLL_INTERVAL_MS);
    return () => { stopped = true; clearTimeout(timer);
    };
  }, [refreshing, activeKey, unmappedOpen, unmappedKey]);

  const refresh = async () => {
    if (posting || refreshing) return;
    setPosting(true);
    setActionError(null);
    try {
      await startLeaderboardRefresh();
      // The POST only starts the fetch; the head reads observe
      // refreshing:true and arm the watcher. A failed POST skips them —
      // its own error must not be wiped by a clean GET.
      for (const c of liveColls()) void c.refreshHead();
    } catch (e) {
      setActionError(errorText(e));
    } finally {
      setPosting(false);
    }
  };

  const loadNext = () => { void collsRef.current.get(activeKey)?.loadNext(); };
  const retryFirst = () => {
    const c = collsRef.current.get(activeKey);
    if (!c) return;
    void c.loadFirst(c.getState().params || { q, mapped: arena ? 'all' : 'mapped', tier: arena ? '' : tier, sort: arena ? sort : '' });
  };

  const tabView = arena
    ? html`<${ArenaTab} wide=${wide} st=${st} query=${query} sort=${sort}
        onShowMore=${loadNext} onRetryFirst=${retryFirst} restoreKey=${activeKey} />`
    : html`<${MineTab} wide=${wide} st=${st} unmappedSt=${unmappedSt} unmappedOpen=${unmappedOpen}
        onToggleUnmapped=${() => setUnmappedOpen((o) => !o)} query=${query} tier=${tier}
        onShowMore=${loadNext}
        onUnmappedShowMore=${unmappedLoadNext} onUnmappedRetryFirst=${unmappedRetryFirst}
        restoreKey=${activeKey} unmappedRestoreKey=${unmappedKey} />`;

  return html`<div class="flex flex-col h-full">
    <header class="flex items-center gap-2 h-12 px-2 sm:px-4 border-b border-line shrink-0">
      <${MenuButton} />
      <span class="font-medium">Leaderboard</span>
      <span class="text-muted text-[13px] hidden sm:inline">Benchmark scores for your models</span>
      <span class="ml-auto flex items-center gap-2">
        ${refreshing && html`<span class="text-xs text-muted inline-flex items-center gap-1"><${Spinner} size=${12} />Refreshing…</span>`}
        ${pollNote && html`<span class="text-xs text-faint hidden sm:inline">Server is still fetching</span>`}
        <${IconButton} icon="refresh" label="Refresh leaderboard" onClick=${refresh} disabled=${posting || refreshing} />
      </span>
    </header>
    <${Tabs} label="Leaderboard" current=${tab}
      tabs=${TABS.map((t) => ({ ...t, href: `#/leaderboard/${t.id}` }))} class="px-2 sm:px-4 shrink-0" />
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-6xl px-4 sm:px-6 py-6">
        ${pagePhase === 'ready' && html`<${Notices} source=${source} actionError=${actionError} />`}
        ${!arena && !(pagePhase === 'ready' && neverFetched(source)) && html`<${MineToolbar} query=${query} onQuery=${setQuery} tier=${tier} onTier=${setTier} />`}
        ${arena && !(pagePhase === 'ready' && neverFetched(source)) && html`<${ArenaToolbar} query=${query} onQuery=${setQuery} sort=${sort} onSort=${cycleSort} />`}
        ${pagePhase === 'loading' && html`<div>
          <${Skeleton} class="h-9 w-64 mb-4" />
          <${Skeleton} class="h-64" />
        </div>`}
        ${pagePhase === 'error' && html`<${ErrorBlock} title="Could not load the leaderboard" message=${st?.error || ''} onRetry=${retryFirst} />`}
        ${pagePhase === 'ready' && (neverFetched(source)
          ? html`<${FirstRun} busy=${posting || refreshing} onFetch=${refresh} />`
          : tabView)}
        ${pagePhase === 'ready' && html`<${Footer} source=${source} />`}
      </div>
    </div>
  </div>`;
}

// Notices stacks the page-level warnings above the tab content: the
// fetch-failure warning whenever the source's last refresh failed —
// covering both a first fetch that never produced a snapshot and a
// stale cached one — then any refresh/action failure.
function Notices({ source, actionError }) {
  return html`<div>
    ${source?.lastError && html`<${FetchWarning} source=${source} />`}
    ${actionError && html`<div role="alert" class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-[12px] text-warn mb-3">${actionError}</div>`}
  </div>`;
}

// FetchWarning is the one fetch-failure banner: it names the source,
// the error, and — only when a snapshot exists — the date of the data
// still being shown. A first fetch that failed has no snapshot, so no
// "Showing data" line and the first-run CTA stays below it.
function FetchWarning({ source }) {
  const at = fmtStamp(source.lastErrorAt);
  const fetched = fmtStamp(source.fetchedAt);
  return html`<div role="alert" class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-[13px] mb-3">
    <div class="flex items-start gap-2.5">
      <${Icon} name="alert" class="text-warn mt-0.5" />
      <div class="flex-1 min-w-0">
        <div class="font-medium">${source.name}: last fetch failed</div>
        <div class="text-muted mt-0.5 break-words">${at ? `${at} — ` : ''}${source.lastError}</div>
        ${source.fetchedAt && html`<div class="text-muted mt-0.5">Showing data from ${fetched}.</div>`}
      </div>
    </div>
  </div>`;
}

// FirstRun is the never-fetched state: what the page is and the one
// action that fills it — not an empty table.
function FirstRun({ busy, onFetch }) {
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-10 text-center max-w-lg mx-auto">
    <div class="flex justify-center text-muted mb-3"><${Icon} name="flask" size=${28} /></div>
    <div class="font-medium">Leaderboard</div>
    <p class="text-muted text-[13px] mt-1.5">
      Shows LMArena scores for the models you configure, with the tier the reviewer uses.
      Data comes from the official source and is stored locally — no snapshot has been cached yet.
    </p>
    <div class="mt-4"><${Button} kind="primary" onClick=${onFetch} busy=${busy}>Run first fetch</${Button}></div>
  </div>`;
}

// Footer is the attribution line: the linked source name followed by its
// upstream publication date when the source reports one.
function Footer({ source }) {
  if (!source) return null;
  return html`<div class="mt-6 pt-4 border-t border-line text-[12px] text-faint">
    Data: <a href=${source.sourceUrl} target="_blank" rel="noopener noreferrer" class="text-accent hover:underline">${source.name}</a>${source.upstreamDate ? ` (${source.upstreamDate})` : ''}
  </div>`;
}

// PageFooter is the paging tail every tab shares: a later-page failure
// keeps the loaded rows and offers Retry; Show more asks the server for
// the next page — the only paging control.
function PageFooter({ st, onShowMore }) {
  const phase = st?.status || 'idle';
  const hasMore = !!st?.hasMore;
  const rows = st?.rows || EMPTY;
  return html`<div>
    ${phase === 'error' && rows.length > 0 && html`<div class="mt-3"><${ErrorBlock} title="Could not load more rows" message=${st?.error || ''} onRetry=${onShowMore} /></div>`}
    ${hasMore && phase !== 'loading' && html`<div class="flex justify-center mt-4">
      <${Button} kind="ghost" busy=${phase === 'more'} onClick=${onShowMore}>Show more</${Button}>
    </div>`}
  </div>`;
}

// ---------- My models ----------

// SearchBox is the tab's one query input; the page debounces it into q.
function SearchBox({ value, onQuery, placeholder, class: cls = 'mb-4 max-w-sm' }) {
  return html`<div class=${cls}>
    <input value=${value} onInput=${(e) => onQuery(e.target.value)} placeholder=${placeholder} aria-label=${placeholder}
      class="w-full h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent" />
  </div>`;
}

// MineToolbar is the My models filter row — the search box and the tier
// picker together above every result phase, so changing a filter never
// unmounts the control the owner is using. It wraps at narrow widths
// rather than crushing the picker.
function MineToolbar({ query, onQuery, tier, onTier }) {
  return html`<div class="mb-4 flex flex-wrap items-end gap-x-3 gap-y-2">
    <${SearchBox} value=${query} onQuery=${onQuery} placeholder="Search models or providers" class="mb-0 min-w-48 flex-1" />
    <label class="flex flex-col gap-1">
      <span class="text-[10.5px] font-semibold uppercase tracking-[0.08em] text-faint">Tier</span>
      <${Select} dense label="Tier" value=${tier} options=${TIER_FILTER_OPTIONS} onChange=${onTier} class="w-40" />
    </label>
  </div>`;
}

// ArenaToolbar is the LMArena filter row — the search box and the one
// rating-sort control together above every result phase and both row
// layouts, so choosing a direction never unmounts the button that fired
// it: the sorted collection loads under a fresh key while the toolbar
// stays put. The button's name never changes; its description says
// whether the order is the server's cache order or an explicit rating
// direction, and the dense header's aria-sort carries the same state on
// wide screens.
function ArenaToolbar({ query, onQuery, sort, onSort }) {
  const desc = sort === 'rating-asc' ? 'Sorted by rating, lowest first'
    : sort === 'rating' ? 'Sorted by rating, highest first'
    : 'Sortable';
  return html`<div class="mb-4 flex flex-wrap items-end gap-x-3 gap-y-2">
    <${SearchBox} value=${query} onQuery=${onQuery} placeholder="Search LMArena models" class="mb-0 min-w-48 flex-1" />
    <${Button} onClick=${onSort} aria-label="Rating" aria-description=${desc}>Rating${sort !== '' && html`<${Icon} name=${sort === 'rating' ? 'arrowDown' : 'arrowUp'} size=${11} />`}</${Button}>
  </div>`;
}

function MineTab({ wide, st, unmappedSt, unmappedOpen, onToggleUnmapped, query, tier,
  onShowMore, onUnmappedShowMore, onUnmappedRetryFirst, restoreKey, unmappedRestoreKey }) {
  const { phase, rows, loaded } = collState(st);
  const counts = st?.counts || null;
  const unmappedN = counts?.unmapped || 0;
  return html`<div>
    ${!loaded && rows.length === 0 && phase !== 'error' && html`<div class="flex flex-col gap-2">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${loaded && counts?.mine === 0 && html`<p class="text-muted text-[13px] py-8 text-center">No configured models.</p>`}
    ${loaded && counts?.mine !== 0 && html`${rows.length === 0 && ((query || '').trim() || tier !== '')
      ? html`<p class="text-muted text-[13px] py-8 text-center">${tier !== '' ? 'No matched models fit these filters.' : 'No models match the search.'}</p>`
       : rows.length > 0 && html`<${ModelRows} wide=${wide} st=${st} label="Your models" restoreKey=${restoreKey} />`}
      ${unmappedN > 0 && html`<div class="mt-6">
        <div class="flex items-center justify-between gap-2 pb-2">
          <span class="text-[13px] font-medium">Unmapped · ${unmappedN}</span>
          <${Button} kind="ghost" onClick=${onToggleUnmapped} aria-expanded=${unmappedOpen}>${unmappedOpen ? 'Hide unmapped' : 'Show unmapped'}</${Button}>
        </div>
        ${unmappedOpen && html`<${UnmappedBody} wide=${wide} st=${unmappedSt} query=${query} tier=${tier} onShowMore=${onUnmappedShowMore}
          onRetryFirst=${onUnmappedRetryFirst} restoreKey=${unmappedRestoreKey} />`}
      </div>`}`}
    <${PageFooter} st=${st} onShowMore=${onShowMore} />
  </div>`;
}

// UnmappedBody is the collapsed section's collection: its own windowed
// rows, its own paging tail. It mounts only while open, under the same
// tier the mapped list is filtered by.
function UnmappedBody({ wide, st, query, tier, onShowMore, onRetryFirst, restoreKey }) {
  const { phase, rows, loaded } = collState(st);
  return html`<div>
    ${!loaded && rows.length === 0 && phase !== 'error' && html`<div class="skeleton h-24 rounded-xl"></div>`}
    ${phase === 'error' && rows.length === 0 && html`<${ErrorBlock} title="Could not load unmapped models" message=${st?.error || ''} onRetry=${onRetryFirst} />`}
    ${loaded && rows.length === 0 && ((query || '').trim() || tier !== '') && html`<p class="text-muted text-[13px] py-4 text-center">${tier !== '' ? 'No unmapped models fit these filters.' : 'No models match the search.'}</p>`}
    ${loaded && rows.length > 0 && html`<${ModelRows} wide=${wide} st=${st} label="Unmapped models" restoreKey=${restoreKey} />`}
    <${PageFooter} st=${st} onShowMore=${onShowMore} />
  </div>`;
}

// ModelRows windows one collection's effort rows for both layouts: the
// dense grid at md and up, the stacked cards below — never both. The
// items are group headers interleaved with rows, memoized on the rows'
// identity so an unrelated render does not regroup.
function ModelRows({ wide, st, label, restoreKey }) {
  const rows = st?.rows || EMPTY;
  const items = useMemo(() => flattenGroups(rows), [rows]);
  return wide
    ? html`<div role="table" class="lb-dense rounded-xl border border-line bg-panel overflow-hidden">
        <div class="overflow-x-auto" role="region" tabindex="0" aria-label=${label}>
          <div class="${LB_GRID} border-b border-line text-xs text-faint" role="row">
            <span role="columnheader" class="py-2 px-3 font-medium">Model</span>
            <span role="columnheader" class="py-2 px-3 font-medium text-right">LMArena</span>
            <span role="columnheader" class="py-2 px-3 font-medium">Tier</span>
            <span role="columnheader" class="py-2 px-3 font-medium">Basis</span>
          </div>
          <${WindowedList} items=${items} keyOf=${itemKey} renderRow=${renderDenseItem} isSelectable=${isRowItem}
            height="min(70vh, 44rem)" estimateRowHeight=${56} restoreKey=${restoreKey} ariaLabel=${label} />
        </div>
      </div>`
    : html`<div class="lb-cards rounded-xl border border-line bg-panel overflow-hidden">
        <${WindowedList} items=${items} keyOf=${itemKey} renderRow=${renderCardItem} isSelectable=${isRowItem}
          height="min(70vh, 44rem)" estimateRowHeight=${88} restoreKey=${restoreKey} ariaLabel=${label} />
      </div>`;
}

// renderDenseItem is the grid form of a windowed item: a full-width
// group header, or one effort row's four cells.
const renderDenseItem = (it) => (it.kind === 'group'
  ? html`<div role="row" class="${LB_GRID} border-b border-line bg-raised/40">
      <div role="cell" class="col-span-4 py-1.5 px-3 min-w-0">
        <span class="font-medium text-[12px]">${it.g.providerName} · ${it.g.modelId}</span>
        ${it.g.modelName && html`<span class="text-[11px] text-faint ml-2">${it.g.modelName}</span>`}
      </div>
    </div>`
  : html`<${EffortRowGrid} m=${it.m} />`);

// renderCardItem is the card form: the group header card, then one
// EffortCard per row.
const renderCardItem = (it) => (it.kind === 'group'
  ? html`<div class="px-3 pt-2.5 pb-1 flex items-baseline gap-2 min-w-0 border-b border-line">
      <span class="text-[12px] font-medium truncate">${it.g.providerName} · ${it.g.modelId}</span>
      ${it.g.modelName && html`<span class="text-[11px] text-faint truncate">${it.g.modelName}</span>`}
    </div>`
  : html`<div class="border-b border-line last:border-0"><${EffortCard} m=${it.m} /></div>`);

// EffortRowGrid is one effort row in the dense grid — the same cells the
// table row carried: effort, rating with its CI/votes detail, the tier
// badge, and the basis line with matched display and expandable
// candidates.
function EffortRowGrid({ m }) {
  const [open, setOpen] = useState(false);
  const cands = m.candidates || [];
  const showCands = m.reason === 'ambiguous_match' && cands.length > 0;
  const detail = arenaDetail(m.arena);
  const basis = basisLabel(m);
  return html`<div role="row" class="${LB_GRID} border-b border-line last:border-0 hover:bg-hover text-[12px]">
    <div role="cell" class="py-2 px-3 min-w-0">
      <div class="font-medium whitespace-nowrap">${effortLabel(m.effort)}</div>
    </div>
    <div role="cell" class="py-2 px-3 text-right tabular-nums whitespace-nowrap">
      ${fmtRating(m.arena?.rating)}
      ${detail && html`<div class="text-[11px] text-faint font-normal whitespace-normal">${detail}</div>`}
    </div>
    <div role="cell" class="py-2 px-3"><${TierBadge} m=${m} /></div>
    <div role="cell" class="py-2 px-3 text-muted min-w-0">
      <div class="truncate" title=${basis}>${basis}</div>
      ${m.matchedDisplay && html`<div class="text-[11px] text-faint truncate" title=${'Matched as: ' + m.matchedDisplay}>Matched as: ${m.matchedDisplay}</div>`}
      ${showCands && html`<button type="button" aria-expanded=${open} onClick=${() => setOpen(!open)}
        class="mt-0.5 inline-flex items-center gap-1 text-[11px] text-accent hover:underline">
        <${Icon} name="chevronRight" size=${11} class=${open ? 'rotate-90' : ''} />
        ${cands.length === 1 ? '1 candidate' : `${cands.length} candidates`}
      </button>`}
      ${open && showCands && html`<div class="mt-1 flex flex-col gap-1 text-[11px] border-l-2 border-line pl-2">
        ${cands.map((c, i) => html`<div key=${i} class="flex items-baseline gap-2">
          <span class="truncate">${c.modelDisplay}</span>
          <span class="text-faint truncate">${candidateDetail(c)}</span>
        </div>`)}
      </div>`}
    </div>
  </div>`;
}

// EffortCard is the narrow-screen form of an effort row — the same
// content as stacked blocks.
function EffortCard({ m }) {
  const [open, setOpen] = useState(false);
  const cands = m.candidates || [];
  const showCands = m.reason === 'ambiguous_match' && cands.length > 0;
  const detail = arenaDetail(m.arena);
  return html`<div class="px-3 py-2.5">
    <div class="flex items-start justify-between gap-2">
      <div class="font-medium min-w-0">${effortLabel(m.effort)}</div>
      <${TierBadge} m=${m} />
    </div>
    <div class="flex items-center gap-4 mt-1.5 text-[12px] tabular-nums">
      <span class="text-muted">LMArena <span class="text-fg font-medium">${fmtRating(m.arena?.rating)}</span></span>
    </div>
    ${detail && html`<div class="text-[11px] text-faint mt-0.5">${detail}</div>`}
    <div class="text-[11px] text-muted mt-1 break-words">${basisLabel(m)}</div>
    ${m.matchedDisplay && html`<div class="text-[11px] text-faint mt-0.5 break-words">Matched as: ${m.matchedDisplay}</div>`}
    ${showCands && html`<button type="button" aria-expanded=${open} onClick=${() => setOpen(!open)}
      class="mt-1 inline-flex items-center gap-1 text-[11px] text-accent hover:underline">
      <${Icon} name="chevronRight" size=${11} class=${open ? 'rotate-90' : ''} />
      ${cands.length === 1 ? '1 candidate' : `${cands.length} candidates`}
    </button>`}
    ${open && showCands && html`<div class="mt-1.5 flex flex-col gap-1 text-[12px] border-l-2 border-line pl-3">
      ${cands.map((c, i) => html`<div key=${i} class="flex items-baseline gap-2">
        <span class="truncate">${c.modelDisplay}</span>
        <span class="text-faint truncate">${candidateDetail(c)}</span>
      </div>`)}
    </div>`}
  </div>`;
}

// ---------- LMArena ----------

// ArenaTab renders the server-ordered rows exactly as they arrive — the
// rating direction is a collection parameter, never a client-side sort.
// The dense header keeps its "Rating" label and carries aria-sort only
// while an explicit direction is chosen; the toolbar button above holds
// the control itself.
function ArenaTab({ wide, st, query, sort, onShowMore, onRetryFirst, restoreKey }) {
  const { phase, rows, loaded } = collState(st);
  const ariaSort = sort === 'rating-asc' ? 'ascending' : sort === 'rating' ? 'descending' : undefined;
  return html`<div>
    ${!loaded && rows.length === 0 && phase !== 'error' && html`<div class="skeleton h-64 rounded-xl"></div>`}
    ${phase === 'error' && rows.length === 0 && html`<${ErrorBlock} title="Could not load the leaderboard" message=${st?.error || ''} onRetry=${onRetryFirst} />`}
    ${loaded && rows.length === 0 && html`<${Card} title="LMArena" flush=${true} class="overflow-hidden">
      <p class="px-4 py-8 text-center text-muted text-[13px]">${(query || '').trim() ? 'No models match the search.' : 'No rows for this source yet.'}</p>
    </${Card}>`}
    ${loaded && rows.length > 0 && (wide
      ? html`<${Card} title="LMArena" flush=${true} role="table" class="lb-dense overflow-hidden">
          <div class="overflow-x-auto" role="region" tabindex="0" aria-label="LMArena">
            <div class="${ARENA_GRID} border-b border-line text-xs text-faint" role="row">
              <span role="columnheader" class="py-2 px-3 font-medium">Model</span>
              <span role="columnheader" aria-sort=${ariaSort} class="py-2 px-3 font-medium text-right">Rating</span>
            </div>
            <${WindowedList} items=${rows} keyOf=${arenaItemKey} renderRow=${renderArenaDense} isSelectable=${anyItem}
              height="min(70vh, 44rem)" estimateRowHeight=${44} restoreKey=${restoreKey} ariaLabel="LMArena" />
          </div>
        </${Card}>`
      : html`<${Card} title="LMArena" flush=${true} class="lb-cards overflow-hidden">
          <${WindowedList} items=${rows} keyOf=${arenaItemKey} renderRow=${renderArenaCard} isSelectable=${anyItem}
            height="min(70vh, 44rem)" estimateRowHeight=${72} restoreKey=${restoreKey} ariaLabel="LMArena" />
        </${Card}>`)}
    <${PageFooter} st=${st} onShowMore=${onShowMore} />
  </div>`;
}

// renderArenaDense / renderArenaCard are the two layouts of one upstream
// row — display name with the server's Ambiguous badge and the
// effort/interval/votes detail, plus the rating.
const renderArenaDense = (e) => html`<div role="row" class="${ARENA_GRID} border-b border-line last:border-0 hover:bg-hover text-[12px] tabular-nums">
  <div role="cell" class="py-2 px-3 min-w-0">
    <div class="flex items-center gap-1.5">
      <div class="font-medium truncate">${e.modelDisplay}</div>
      ${e.ambiguous && html`<span class="inline-flex items-center rounded-full border border-warn/40 text-warn px-1.5 py-0.5 text-[10px] font-medium shrink-0">Ambiguous</span>`}
    </div>
    ${entryDetail(e) && html`<div class="text-[11px] text-faint truncate">${entryDetail(e)}</div>`}
  </div>
  <div role="cell" class="py-2 px-3 text-right whitespace-nowrap font-medium">${fmtRating(e.score)}</div>
</div>`;

const renderArenaCard = (e) => html`<div class="border-b border-line last:border-0"><${EntryCard} e=${e} /></div>`;

// EntryCard is the narrow-screen form of an Arena row.
function EntryCard({ e }) {
  const detail = entryDetail(e);
  return html`<div class="px-3 py-2.5">
    <div class="flex items-start justify-between gap-2">
      <div class="font-medium min-w-0 truncate">${e.modelDisplay}</div>
      <span class="tabular-nums font-semibold shrink-0">${fmtRating(e.score)}</span>
    </div>
    ${e.ambiguous && html`<span class="inline-flex items-center rounded-full border border-warn/40 text-warn px-1.5 py-0.5 text-[10px] font-medium mt-1">Ambiguous</span>`}
    ${detail && html`<div class="text-[11px] text-faint truncate mt-0.5">${detail}</div>`}
  </div>`;
}
