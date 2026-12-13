// Leaderboard page state and rules: the two tabs' ids, the loaders over
// lib/api.js, and the pure helpers the views need — basis labels, search,
// numeric sort, model grouping, source-state selection, and the refresh
// poll decision. Rendering lives in components/leaderboard.js; this
// module owns meaning, not markup. The client never computes a tier or
// a score — both come from the server's verdict.
import { api } from './api.js';

export const TABS = [
  { id: 'mine', label: 'Model saya', icon: 'bot' },
  { id: 'all', label: 'Semua leaderboard', icon: 'layers' },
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
// page gives each its own "belum pernah fetch" note while the others
// render their data.
export const unfetchedSources = (sources) => (sources || []).filter((s) => !s.fetchedAt);

// staleSources are the sources whose last refresh failed; each gets a
// stale banner and the old data stays visible.
export const staleSources = (sources) => (sources || []).filter((s) => s.lastError);

// ---------- model rows ----------

// modelName is the row's display name: the catalog's name when it has
// one, the model id otherwise — a display fallback, never a state.
export const modelName = (m) => m.modelName || m.modelId;

// modelDetail is the row's second line: the provider always, plus the
// match id when a friendlier name already took the first line.
export const modelDetail = (m) => (m.modelName ? `${m.providerName} · ${m.modelId}` : m.providerName);

// groupModels splits the configured models into the judged rows and the
// explicitly unmapped ones — unmatched rows are grouped under their own
// header, never dropped.
export function groupModels(models) {
  const mapped = [];
  const unmatched = [];
  for (const m of models || []) (m.reason === 'unmatched' ? unmatched : mapped).push(m);
  return { mapped, unmatched };
}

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

// basisLabel is the verdict's basis line, built only from server
// fields: the reason picks the label and score/source/harness fill it.
// The three unknown reasons stay distinct — a missing threshold, no
// benchmark match, and a source never fetched ask the owner for
// different actions.
export function basisLabel(m) {
  switch (m.reason) {
    case 'override':
      return 'Owner override';
    case 'swebench':
      return `SWE-bench · ${fmtScore('swebench', m.score)}${m.harness ? ' · ' + m.harness : ''}`;
    case 'arena':
      return `LMArena · ${fmtScore('arena', m.score)}`;
    case 'threshold_unset': {
      const name = m.source === 'arena' ? 'LMArena' : m.source === 'swebench' ? 'SWE-bench' : '';
      return name ? `${name} ${fmtScore(m.source, m.score)} · ambang belum disetel` : 'Ambang belum disetel';
    }
    case 'unmatched':
      return 'Tidak terpetakan';
    case 'not_fetched':
      return 'Belum pernah fetch';
    default:
      return '';
  }
}

// ---------- leaderboard rows ----------

// searchEntries narrows leaderboard rows by display name,
// case-insensitive — the one query both sections of "Semua leaderboard"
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

// fmtStamp renders a cache timestamp as "Dec 13, 14:03" — the stale
// banner's fetched-at and last-error times. Unparseable input is ''.
export function fmtStamp(iso) {
  const d = new Date(iso);
  if (!iso || Number.isNaN(d.getTime())) return '';
  try {
    return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(d);
  } catch {
    return iso;
  }
}
