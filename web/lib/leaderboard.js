// Leaderboard page state and rules: the two tabs' ids, the loaders over
// lib/api.js, and the pure helpers the views need — basis labels, search,
// numeric sort, model grouping, source-state selection, and the refresh
// poll decision. Rendering lives in components/leaderboard.js; this
// module owns meaning, not markup. The client never computes a tier or
// a score — both come from the server's verdict.
import { api } from './api.js';

export const TABS = [
  { id: 'mine', label: 'My models', icon: 'bot' },
  { id: 'all', label: 'All leaderboards', icon: 'layers' },
];
export const TAB_IDS = TABS.map((t) => t.id);
export const DEFAULT_TAB = 'mine';

// The refresh watcher polls the snapshot while the server reports a
// fetch in flight, every ~2 s, and gives up after ~5 min so a stuck flag
// cannot poll forever — the page then shows a note instead.
export const POLL_INTERVAL_MS = 2000;
export const POLL_LIMIT_MS = 5 * 60 * 1000;

export const loadLeaderboard = () => api.getLeaderboard();
export const startLeaderboardRefresh = () => api.refreshLeaderboard();

// ---------- source states ----------

// neverFetched reports whether no source has ever produced a snapshot —
// the page's first-run state, distinct from a source that failed.
export const neverFetched = (sources) => (sources || []).every((s) => !s.fetchedAt);

// unfetchedSources are the sources with no successful fetch yet; the
// page gives each its own "has not been fetched yet" note while the
// others render their data.
export const unfetchedSources = (sources) => (sources || []).filter((s) => !s.fetchedAt);

// staleSources are the sources whose last refresh failed while holding
// data — each gets a stale banner and the old rows stay visible. A
// source that never fetched is not stale: its note carries the error.
export const staleSources = (sources) => (sources || []).filter((s) => s.lastError && s.fetchedAt);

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

// fmtScore renders a score in its source's own unit: percent resolved
// for SWE-bench, rating for LMArena. null is the empty cell.
export function fmtScore(source, score) {
  if (score == null || Number.isNaN(score)) return '—';
  if (source === 'swebench') {
    const v = Math.round(score * 10) / 10;
    return `${Number.isInteger(v) ? v : v.toFixed(1)}%`;
  }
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

// entryDetail is the subtitle under an "All leaderboards" row: the SWE
// submit date, or the Arena effort plus its CI and votes.
export function entryDetail(e, source) {
  if (source === 'swebench') return e.submitted ? `Submitted ${e.submitted}` : '';
  return [effortLabel(e.effort), ratingCi(e), e.voteCount != null ? fmtVotes(e.voteCount) : ''].filter(Boolean).join(' · ');
}

// candidateDetail is the muted tail of a candidate line — the fields
// that tell rival benchmark rows apart: effort (Arena only), the score
// in its own unit, and the SWE submit date when present.
export function candidateDetail(c) {
  return [
    c.source === 'arena' ? effortLabel(c.effort) : '',
    fmtScore(c.source, c.score),
    c.submitted ? `Submitted ${c.submitted}` : '',
  ].filter(Boolean).join(' · ');
}

// ---------- basis ----------

// basisLabel is the verdict's basis line, built only from server
// fields: the reason picks the label and score/source/harness/effort/
// candidates fill it. Every unknown reason stays distinct — a missing
// threshold, no benchmark match, an ambiguous candidate set, a pinned
// name absent from the fetch, and a source never fetched ask the owner
// for different actions.
export function basisLabel(m) {
  switch (m.reason) {
    case 'override':
      return 'Owner override';
    case 'swebench':
      return `SWE-bench · ${fmtScore('swebench', m.score)}${m.harness ? ' · ' + m.harness : ''}`;
    case 'arena':
      return `LMArena · ${fmtScore('arena', m.score)} · ${effortLabel(m.effort)}`;
    case 'threshold_unset': {
      const name = m.source === 'arena' ? 'LMArena' : m.source === 'swebench' ? 'SWE-bench' : '';
      return name ? `${name}: threshold not set` : 'Threshold not set';
    }
    case 'unmatched':
      return 'No benchmark match';
    case 'not_fetched':
      return 'Never fetched';
    case 'ambiguous_match':
      return `Ambiguous: ${(m.candidates || []).length} candidates. Pin one with leaderboard.aliases.`;
    case 'alias_not_found':
      return 'Pinned name not in the latest fetch. Check leaderboard.aliases.';
    default:
      return '';
  }
}

// ---------- leaderboard rows ----------

// searchEntries narrows leaderboard rows by display name,
// case-insensitive — the one query both sections of "All leaderboards"
// share.
export function searchEntries(entries, query) {
  const q = (query || '').trim().toLowerCase();
  const rows = entries || [];
  if (!q) return rows;
  return rows.filter((e) => (e.modelDisplay || '').toLowerCase().includes(q));
}

// sortByScore orders rows by their numeric score — 'desc' best-first,
// 'asc' worst-first; ties break on display name for a stable order. The
// server's own order is already best-first, so 'desc' matches it.
export function sortByScore(entries, dir) {
  const sign = dir === 'asc' ? 1 : -1;
  return [...(entries || [])].sort((a, b) =>
    sign * ((a.score || 0) - (b.score || 0)) || (a.modelDisplay || '').localeCompare(b.modelDisplay || ''));
}

// ambigKey is the (key, effort) bucket an ambiguous entry belongs to —
// the rows the server could not tell apart.
export const ambigKey = (e) => `${e.key}${e.effort || ''}`;

// ambiguousGroups buckets the flagged entries so an ambiguous row can
// name its rival candidates. Display grouping only: the client never
// picks a winner.
export function ambiguousGroups(entries) {
  const groups = new Map();
  for (const e of entries || []) {
    if (!e.ambiguous) continue;
    const key = ambigKey(e);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(e);
  }
  return groups;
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

// fmtStamp renders a cache timestamp as "Dec 13, 13:19" — the stale
// banner's and unfetched note's times, always English regardless of the
// browser locale. Unparseable input is ''.
export function fmtStamp(iso) {
  const d = new Date(iso);
  if (!iso || Number.isNaN(d.getTime())) return '';
  try {
    return new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(d);
  } catch {
    return iso;
  }
}
