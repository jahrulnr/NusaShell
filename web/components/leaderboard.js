// Leaderboard page: the owner's configured models against the cached
// LMArena snapshot — the only benchmark source. "My models" joins the
// server's verdicts to the provider catalog; "LMArena" searches and
// sorts the fetched rows themselves. All rules — basis labels, grouping,
// the source state, the poll decision — live in lib/leaderboard.js; this
// file renders them and never computes a tier or a score.
import { html, useCallback, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { errorText } from '../lib/api.js';
import {
  TABS, TAB_IDS, DEFAULT_TAB, POLL_INTERVAL_MS,
  loadLeaderboard, startLeaderboardRefresh,
  neverFetched,
  groupModels, unmappedCount, basisLabel, tierLabel, effortLabel, fmtRating, fmtStamp,
  arenaDetail, entryDetail, candidateDetail,
  searchEntries, sortByScore, pollStep,
} from '../lib/leaderboard.js';
import { cx, Spinner, ErrorBlock, Button, IconButton, Tabs } from './ui.js';
import { Icon } from './icons.js';
import { MenuButton } from './chat.js';

// ---------- shared pieces ----------

function Card({ title, action, children, class: cls = '', flush = false }) {
  return html`<div class=${cx('rounded-xl border border-line bg-panel', cls)}>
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

// ---------- page shell ----------

export function LeaderboardView() {
  const s = useStore();
  const tab = TAB_IDS.includes(s.route.tab) ? s.route.tab : DEFAULT_TAB;
  const [view, setView] = useState({ phase: 'loading', data: null, error: null });
  const [posting, setPosting] = useState(false);
  const [actionError, setActionError] = useState(null);
  const [pollNote, setPollNote] = useState(false);
  const pollRef = useRef(null);
  const data = view.data;
  const source = data?.sources?.[0];

  const applySnapshot = useCallback((snap) => {
    setView({ phase: 'ready', data: snap, error: null });
    setActionError(null);
  }, []);

  // load reads the snapshot. poll=true is a watcher tick: the last good
  // data stays and a failure lands in actionError instead of the error
  // phase — only a first read or an explicit retry may take it over.
  const load = useCallback((poll = false) => {
    if (!poll) setView((v) => (v.data ? v : { phase: 'loading', data: null, error: null }));
    return loadLeaderboard().then(
      applySnapshot,
      (e) => {
        const msg = errorText(e);
        if (poll) setActionError(msg);
        else setView((v) => (v.data ? v : { phase: 'error', data: null, error: msg }));
      },
    );
  }, [applySnapshot]);

  useEffect(() => { load(); }, [load]);

  // The refresh watcher: while the server reports a fetch in flight,
  // re-read the snapshot every POLL_INTERVAL_MS — the flag on the wire
  // is the only "done" signal, never a timer. The chain reschedules
  // itself so a failed tick cannot stall it; the ~5 min bound ends it
  // with a note.
  useEffect(() => {
    if (!data?.refreshing) {
      pollRef.current = null;
      setPollNote(false);
      return;
    }
    if (!pollRef.current) pollRef.current = { since: Date.now() };
    let stopped = false;
    let timer;
    const tick = async () => {
      await load(true);
      if (stopped) return;
      if (pollStep(true, Date.now() - pollRef.current.since) === 'note') { setPollNote(true); return; }
      timer = setTimeout(tick, POLL_INTERVAL_MS);
    };
    timer = setTimeout(tick, POLL_INTERVAL_MS);
    return () => { stopped = true; clearTimeout(timer); };
  }, [data?.refreshing, load]);

  const refresh = async () => {
    if (posting || data?.refreshing) return;
    setPosting(true);
    setActionError(null);
    try {
      await startLeaderboardRefresh();
      // The POST only starts the fetch; this read observes refreshing:true
      // (or joins a flight already running) and arms the watcher. A failed
      // POST skips it — its own error must not be wiped by a clean GET.
      load(true);
    } catch (e) {
      setActionError(errorText(e));
    } finally {
      setPosting(false);
    }
  };

  const tabView = tab === 'all'
    ? html`<${ArenaTab} data=${data} />`
    : html`<${MineTab} data=${data} />`;

  return html`<div class="flex flex-col h-full">
    <header class="flex items-center gap-2 h-12 px-2 sm:px-4 border-b border-line shrink-0">
      <${MenuButton} />
      <span class="font-medium">Leaderboard</span>
      <span class="text-muted text-[13px] hidden sm:inline">Benchmark scores for your models</span>
      <span class="ml-auto flex items-center gap-2">
        ${data?.refreshing && html`<span class="text-xs text-muted inline-flex items-center gap-1"><${Spinner} size=${12} />Refreshing…</span>`}
        ${pollNote && html`<span class="text-xs text-faint hidden sm:inline">Server is still fetching</span>`}
        <${IconButton} icon="refresh" label="Refresh leaderboard" onClick=${refresh} disabled=${posting || !!data?.refreshing} />
      </span>
    </header>
    <${Tabs} label="Leaderboard" current=${tab}
      tabs=${TABS.map((t) => ({ ...t, href: `#/leaderboard/${t.id}` }))} class="px-2 sm:px-4 shrink-0" />
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-6xl px-4 sm:px-6 py-6">
        ${view.phase === 'ready' && html`<${Notices} source=${source} actionError=${actionError} />`}
        ${view.phase === 'loading' && html`<div>
          <${Skeleton} class="h-9 w-64 mb-4" />
          <${Skeleton} class="h-64" />
        </div>`}
        ${view.phase === 'error' && html`<${ErrorBlock} title="Could not load the leaderboard" message=${view.error} onRetry=${() => load()} />`}
        ${view.phase === 'ready' && (neverFetched(source)
          ? html`<${FirstRun} busy=${posting || !!data.refreshing} onFetch=${refresh} />`
          : tabView)}
        ${view.phase === 'ready' && html`<${Footer} source=${source} />`}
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

// ---------- My models ----------

function MineTab({ data }) {
  const models = data.models || [];
  const { mapped, unmapped } = groupModels(models);
  const unmappedN = unmappedCount(unmapped);
  return html`<div>
    ${!models.length
      ? html`<p class="text-muted text-[13px] py-8 text-center">No configured models.</p>`
      : html`${mapped.length > 0 && html`<${ModelTable} groups=${mapped} label="Your models" />`}
        ${unmapped.length > 0 && html`<div class=${mapped.length ? 'mt-6' : ''}>
          <div class="flex items-baseline gap-2 pb-2">
            <span class="text-xs font-medium text-faint">Unmapped</span>
            <span class="text-[11px] text-faint">${unmappedN} row${unmappedN === 1 ? '' : 's'}</span>
          </div>
          <${ModelTable} groups=${unmapped} label="Unmapped models" />
        </div>`}`}
  </div>`;
}

// ModelTable is one bordered block of model groups: a header row per
// configured model, then one sub-row per effort the server sent, in its
// order. The dense table at md and up, the same rows as stacked cards
// below it.
function ModelTable({ groups, label }) {
  return html`<div class="rounded-xl border border-line bg-panel overflow-hidden">
    <div class="hidden md:block overflow-x-auto" role="region" tabindex="0" aria-label=${label}>
      <table class="w-full text-[12px]">
        <thead>
          <tr class="border-b border-line text-left text-xs text-faint">
            <th scope="col" class="py-2 px-3 font-medium">Model</th>
            <th scope="col" class="py-2 px-3 font-medium text-right">LMArena</th>
            <th scope="col" class="py-2 px-3 font-medium">Tier</th>
            <th scope="col" class="py-2 px-3 font-medium">Basis</th>
          </tr>
        </thead>
        ${groups.map((g) => html`<${ModelGroup} key=${g.key} g=${g} />`)}
      </table>
    </div>
    <div class="md:hidden divide-y divide-line">${groups.map((g) => html`<${ModelGroupCards} key=${g.key} g=${g} />`)}</div>
  </div>`;
}

// ModelGroup is one model's tbody: the provider · model header, then an
// effort row per server row. Candidates of an ambiguous verdict expand
// inside the basis cell — they are detail, never rival rows.
function ModelGroup({ g }) {
  return html`<tbody>
    <tr class="border-b border-line bg-raised/40">
      <td colspan="4" class="py-1.5 px-3">
        <span class="font-medium text-[12px]">${g.providerName} · ${g.modelId}</span>
        ${g.modelName && html`<span class="text-[11px] text-faint ml-2">${g.modelName}</span>`}
      </td>
    </tr>
    ${g.rows.map((m) => html`<${EffortRow} key=${m.effort || 'default'} m=${m} />`)}
  </tbody>`;
}

function EffortRow({ m }) {
  const [open, setOpen] = useState(false);
  const cands = m.candidates || [];
  const showCands = m.reason === 'ambiguous_match' && cands.length > 0;
  const detail = arenaDetail(m.arena);
  const basis = basisLabel(m);
  return html`<tr class="border-b border-line last:border-0 hover:bg-hover">
    <td class="py-2 px-3">
      <div class="font-medium whitespace-nowrap">${effortLabel(m.effort)}</div>
    </td>
    <td class="py-2 px-3 text-right tabular-nums whitespace-nowrap">
      ${fmtRating(m.arena?.rating)}
      ${detail && html`<div class="text-[11px] text-faint font-normal whitespace-normal">${detail}</div>`}
    </td>
    <td class="py-2 px-3"><${TierBadge} m=${m} /></td>
    <td class="py-2 px-3 text-muted max-w-64">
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
    </td>
  </tr>`;
}

// ModelGroupCards is the narrow-screen form of ModelGroup: the same
// header, then one card per effort row.
function ModelGroupCards({ g }) {
  return html`<div>
    <div class="px-3 pt-2.5 pb-1 flex items-baseline gap-2 min-w-0">
      <span class="text-[12px] font-medium truncate">${g.providerName} · ${g.modelId}</span>
      ${g.modelName && html`<span class="text-[11px] text-faint truncate">${g.modelName}</span>`}
    </div>
    <div class="divide-y divide-line">${g.rows.map((m) => html`<${EffortCard} key=${m.effort || 'default'} m=${m} />`)}</div>
  </div>`;
}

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

function ArenaTab({ data }) {
  const [q, setQ] = useState('');
  const [dir, setDir] = useState('desc');
  const rows = sortByScore(searchEntries(data.arena, q), dir);
  const dirWord = dir === 'desc' ? 'descending' : 'ascending';
  // sortButton drives the one dir state from either layout — the dense
  // table's column header on md+, a compact control above the cards
  // below it. A function so each call yields a fresh vnode.
  const sortButton = () => html`<button type="button" onClick=${() => setDir(dir === 'desc' ? 'asc' : 'desc')}
    aria-label=${`Sort by rating ${dirWord}`}
    class="inline-flex items-center gap-1 hover:text-fg">
    Rating <${Icon} name=${dir === 'desc' ? 'arrowDown' : 'arrowUp'} size=${11} />
  </button>`;
  return html`<div>
    <div class="mb-4 max-w-sm">
      <input value=${q} onInput=${(e) => setQ(e.target.value)} placeholder="Search models…" aria-label="Search models"
        class="w-full h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent" />
    </div>
    <${Card} title="LMArena" flush=${true} class="overflow-hidden">
      ${!rows.length
        ? html`<p class="px-4 py-8 text-center text-muted text-[13px]">${(q || '').trim() ? 'No models match the search.' : 'No rows for this source yet.'}</p>`
        : html`
      <div class="hidden md:block overflow-x-auto" role="region" tabindex="0" aria-label="LMArena">
        <table class="w-full text-[12px] tabular-nums">
          <thead>
            <tr class="border-b border-line text-left text-xs text-faint">
              <th scope="col" class="py-2 px-3 font-medium">Model</th>
              <th scope="col" aria-sort=${dirWord} class="py-2 px-3 font-medium text-right">${sortButton()}</th>
            </tr>
          </thead>
          ${rows.map((e) => html`<${EntryRow} key=${rowKey(e)} e=${e} />`)}
        </table>
      </div>
      <div class="md:hidden">
        <div class="flex items-center justify-end border-b border-line px-3 py-1.5">${sortButton()}</div>
        <div class="divide-y divide-line" aria-label="LMArena">
          ${rows.map((e) => html`<${EntryCard} key=${rowKey(e)} e=${e} />`)}
        </div>
      </div>`}
    </${Card}>
  </div>`;
}

// rowKey is a React key fingerprint: upstream rows can share the
// server's normalized key, so the display fields tell rows apart.
const rowKey = (e) => [e.key, e.modelDisplay, e.effort || '', e.score, e.submitted || ''].join('|');

// EntryRow is one leaderboard row — display name, the Ambiguous badge
// the server set, and the effort/interval/votes detail line.
function EntryRow({ e }) {
  const detail = entryDetail(e);
  return html`<tr class="border-b border-line last:border-0 hover:bg-hover">
    <td class="py-2 px-3">
      <div class="flex items-center gap-1.5">
        <div class="font-medium truncate max-w-56">${e.modelDisplay}</div>
        ${e.ambiguous && html`<span class="inline-flex items-center rounded-full border border-warn/40 text-warn px-1.5 py-0.5 text-[10px] font-medium shrink-0">Ambiguous</span>`}
      </div>
      ${detail && html`<div class="text-[11px] text-faint truncate max-w-56">${detail}</div>`}
    </td>
    <td class="py-2 px-3 text-right whitespace-nowrap font-medium">${fmtRating(e.score)}</td>
  </tr>`;
}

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
