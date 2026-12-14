// Leaderboard page state and rules: the two tabs' ids, the loaders over
// lib/api.js, and the pure helpers the views need — basis labels, search,
// model grouping, the source state, and the refresh poll
// decision. Rendering lives in components/leaderboard.js; this module
// owns meaning, not markup. The client never computes a tier or a score
// — both come from the server's verdict. LMArena is the only benchmark
// source.
import { api } from './api.js';
import { createPagedCollection } from './paged.js';

export const TABS = [
  { id: 'mine', label: 'My models', icon: 'bot' },
  { id: 'all', label: 'LMArena', icon: 'layers' },
];
export const TAB_IDS = TABS.map((t) => t.id);
export const DEFAULT_TAB = 'mine';

// The refresh watcher polls the snapshot while the server reports a
// fetch in flight, every ~2 s, and gives up after ~5 min so a stuck flag
// cannot poll forever — the page then shows a note instead.
export const POLL_INTERVAL_MS = 2000;
export const POLL_LIMIT_MS = 5 * 60 * 1000;

export const startLeaderboardRefresh = () => api.refreshLeaderboard();

// ---------- paged collections ----------

// LB_PAGE is the contract page the tab collections ask for.
export const LB_PAGE = 100;

// leaderboardKey is a collection's cache key: one collection per tab,
// query, mapped filter, tier, and arena sort, so each keeps its own
// loaded pages. The tab id 'all' is the page's name for the arena tab;
// empty mapped reads as 'all'. A nonempty tier gets its own 'mine-tier'
// prefix — a free query could otherwise spell the same 'tier=…' text and
// collide — and a nonempty arena sort gets 'arena-sort', so the cache
// order's key never mixes with a sorted one. Mine never carries a sort.
export function leaderboardKey(tab, q, mapped, tier = '', sort = '') {
  if (tab === 'all' || tab === 'arena') {
    if (sort) return `leaderboard:arena-sort:${sort}:${q || ''}`;
    return `leaderboard:arena:${q || ''}`;
  }
  const m = mapped === 'mapped' || mapped === 'unmapped' ? mapped : 'all';
  if (tier) return `leaderboard:mine-tier:${m}:${tier}:${q || ''}`;
  return `leaderboard:mine:${m}:${q || ''}`;
}

// Row identity for refreshHead's merge: a mine row is one model at one
// effort, an arena row one (key, effort) — the server's dedup unit.
const mineRowKey = (m) => `${m?.providerId || ''}${m?.modelId || ''}${m?.effort || ''}`;
const arenaRowKey = (e) => `${e?.key || ''}${e?.effort || ''}`;

// metas carries each collection's last response envelope — page,
// counts, sources, refreshing — under the collection's key, so a
// controller rebuilt from the LRU still exposes them before its head
// refresh lands.
const metas = new Map();

// createLeaderboardCollection builds the paged controller for one tab
// and filter combination. tab is 'mine' or the arena tab ('arena', or
// the page's 'all' id); q is taken as given; mapped and tier apply to
// the mine tab only and are never sent on arena; sort applies to arena
// only. The caller owns the instance — loadFirst on a fresh combination,
// refreshHead on a cached one.
export function createLeaderboardCollection({ tab = DEFAULT_TAB, q = '', mapped = 'all', tier = '', sort = '' } = {}) {
  const arena = tab === 'all' || tab === 'arena';
  const wireTab = arena ? 'arena' : 'mine';
  const key = leaderboardKey(tab, q, mapped, tier, sort);
  const c = createPagedCollection({
    key,
    paging: 'offset',
    pageSize: LB_PAGE,
    place: 'append',
    keyOf: arena ? arenaRowKey : mineRowKey,
    fetchPage: async ({ offset, limit, signal }) => {
      const read = async (off) => {
        const r = await api.getLeaderboard({
          tab: wireTab,
          q,
          ...(wireTab === 'mine' && (mapped === 'mapped' || mapped === 'unmapped') ? { mapped } : {}),
          ...(wireTab === 'mine' && tier ? { tier } : {}),
          ...(arena && sort ? { sort } : {}),
          offset: off,
          limit,
        }, signal);
        const items = arena ? r?.arena : r?.models;
        if (!Array.isArray(items)) throw new Error('The leaderboard page did not come back as a list.');
        return { r, items };
      };
      let { r, items } = await read(offset);
      let at = offset;
      let replace = false;
      if (arena) {
        // A landed fetch rewrites the whole snapshot: rows read under the
        // old stamp must never append behind the new head. The stamp is
        // the source's fetchedAt from the last response this key
        // applied; a changed one turns the page into a replacement —
        // the offset-0 answer itself, or a fresh offset-0 read when the
        // discovery came from a later page.
        const stamp = r?.sources?.[0]?.fetchedAt;
        if (stamp !== metas.get(key)?.sources?.[0]?.fetchedAt) {
          replace = true;
          if (offset > 0) {
            if (signal?.aborted) return { items: [], hasMore: false };
            ({ r, items } = await read(0));
            at = 0;
          }
        }
      }
      if (signal?.aborted) return { items: [], hasMore: false };
      metas.set(key, { page: r?.page, counts: r?.counts, sources: r?.sources, refreshing: r?.refreshing });
      const total = typeof r?.page?.total === 'number' ? r.page.total : items.length;
      const hasMore = typeof r?.page?.hasMore === 'boolean' ? r.page.hasMore : at + items.length < total;
      return { items, hasMore, ...(replace ? { replace: true } : {}) };
    },
  });
  return {
    ...c,
    getState: () => {
      const st = c.getState();
      const m = metas.get(key);
      return { ...st, page: m?.page, counts: m?.counts, sources: m?.sources, refreshing: m?.refreshing };
    },
  };
}

// ---------- view state ----------

// leaderboardView remembers the last tab, query, mapped filter, tier,
// and arena sort so leaving and returning the page restores them; the
// collections' cache entries hold the rows. Functions, not a shared
// object, so a caller cannot swap the holder's identity.
let leaderboardViewState = { tab: DEFAULT_TAB, q: '', mapped: 'all', tier: '', sort: '' };
export function leaderboardView() {
  return { ...leaderboardViewState };
}
export function setLeaderboardView(patch) {
  leaderboardViewState = { ...leaderboardViewState, ...(patch || {}) };
}

// ---------- source state ----------

// neverFetched reports whether the one source has ever produced a
// snapshot — the page's first-run state, distinct from a fetch that
// failed. The source's lastError carries a first-fetch failure's reason.
export const neverFetched = (source) => !source?.fetchedAt;

// ---------- model rows ----------

// UNMAPPED_REASONS are the verdicts that land a row in the Unmapped
// section — every other reason is a judged row. threshold_unset stays
// mapped: the source matched, only its cutoffs are missing.
const UNMAPPED_REASONS = new Set(['unmatched', 'not_fetched', 'alias_not_found', 'ambiguous_match']);

// groupModels splits the server's effort rows into judged and unmapped
// model groups, preserving server order — the default row first, then
// catalog effort order. A group is one configured model inside one
// section: a model whose rows split across the boundary gets a header
// in each, carrying only that section's rows.
export function groupModels(models) {
  const out = { mapped: [], unmapped: [] };
  const seen = { mapped: new Map(), unmapped: new Map() };
  for (const m of models || []) {
    const sec = UNMAPPED_REASONS.has(m.reason) ? 'unmapped' : 'mapped';
    const key = `${m.providerId}${m.modelId}`;
    let g = seen[sec].get(key);
    if (!g) {
      g = { key, providerId: m.providerId, providerName: m.providerName, modelId: m.modelId, modelName: m.modelName || '', rows: [] };
      seen[sec].set(key, g);
      out[sec].push(g);
    }
    g.rows.push(m);
  }
  return out;
}

// unmappedCount is the Unmapped header's number: effort rows, not
// models — the section lists rows.
export const unmappedCount = (unmapped) => (unmapped || []).reduce((n, g) => n + g.rows.length, 0);

// ---------- basis ----------

// fmtRating renders an Arena rating rounded to a whole number; null is
// the empty cell.
export function fmtRating(score) {
  if (score == null || Number.isNaN(score)) return '—';
  return String(Math.round(score));
}

const TIER_LABELS = { frontier: 'Frontier', mid: 'Mid', small: 'Small', unknown: 'Unknown' };
export const tierLabel = (tier) => TIER_LABELS[tier] || tier || 'Unknown';

// ---------- effort ----------

// EFFORT_LABELS names each wire effort value; "default" and the empty
// string are both the effort-unset row.
const EFFORT_LABELS = {
  '': 'Default effort', default: 'Default effort',
  none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium',
  high: 'High', xhigh: 'xHigh', max: 'Max',
};
export const effortLabel = (e) => EFFORT_LABELS[e] || e || 'Default effort';

// ---------- rating interval and votes ----------

const fmtNum = (v) => String(Math.round(v));

// ratingCi renders an Arena rating interval "1498–1530"; empty when the
// source reported no bounds.
const ratingCi = (a) => (a && a.ratingLower != null && a.ratingUpper != null
  ? `${fmtNum(a.ratingLower)}–${fmtNum(a.ratingUpper)}` : '');

const fmtVotes = (n) => `${n.toLocaleString('en-US')} votes`;

// arenaDetail is the CI + vote line under an Arena rating — display
// text only, never an input to any tier.
export function arenaDetail(a) {
  if (!a) return '';
  return [ratingCi(a), a.voteCount != null ? fmtVotes(a.voteCount) : ''].filter(Boolean).join(' · ');
}

// entryDetail is the subtitle under an "LMArena" row: the effort plus
// its rating interval and votes.
export function entryDetail(e) {
  return [effortLabel(e.effort), ratingCi(e), e.voteCount != null ? fmtVotes(e.voteCount) : ''].filter(Boolean).join(' · ');
}

// candidateDetail is the muted tail of a candidate line — the fields
// that tell rival Arena rows apart: effort, the rating, and the
// upstream publish date when present.
export function candidateDetail(c) {
  return [
    effortLabel(c.effort),
    fmtRating(c.score),
    c.submitted ? `Published ${c.submitted}` : '',
  ].filter(Boolean).join(' · ');
}

// ---------- basis ----------

// basisLabel is the verdict's basis line, built only from server
// fields: the reason picks the label and score/effort/candidates fill
// it. Every unknown reason stays distinct — a missing threshold, no
// benchmark match, an ambiguous candidate set, a pinned name absent
// from the fetch, and a source never fetched ask the owner for
// different actions.
export function basisLabel(m) {
  switch (m.reason) {
    case 'override':
      return 'Owner override';
    case 'arena':
      return `LMArena · ${fmtRating(m.score)} · ${effortLabel(m.effort)}`;
    case 'threshold_unset':
      return m.source === 'arena' ? 'LMArena: threshold not set' : 'Threshold not set';
    case 'unmatched':
      return 'No benchmark match';
    case 'not_fetched':
      return 'Never fetched';
    case 'ambiguous_match':
      return `Ambiguous: ${(m.candidates || []).length} candidates. Check leaderboard.aliases.`;
    case 'alias_not_found':
      return 'Pinned name not in the latest fetch. Check leaderboard.aliases.';
    default:
      return '';
  }
}

// ---------- leaderboard rows ----------

// searchEntries narrows leaderboard rows by display name,
// case-insensitive.
export function searchEntries(entries, query) {
  const q = (query || '').trim().toLowerCase();
  const rows = entries || [];
  if (!q) return rows;
  return rows.filter((e) => (e.modelDisplay || '').toLowerCase().includes(q));
}

// ---------- refresh polling ----------

// pollStep is the refresh watcher's decision after each snapshot read:
// 'poll' schedules another GET, 'stop' ends the watch, 'note' ends it and
// shows the still-running note. elapsedMs is the time since refreshing
// was first seen true.
export function pollStep(refreshing, elapsedMs) {
  if (!refreshing) return 'stop';
  return elapsedMs >= POLL_LIMIT_MS ? 'note' : 'poll';
}

// ---------- stamps ----------

// fmtStamp renders a cache timestamp as "Dec 13, 13:19" — the fetch
// warning's times, always English regardless of the browser locale.
// Unparseable input is ''.
export function fmtStamp(iso) {
  const d = new Date(iso);
  if (!iso || Number.isNaN(d.getTime())) return '';
  try {
    return new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(d);
  } catch {
    return iso;
  }
}
