// Telemetry page state and rules: the shared filter object the tabs
// read (kept module-level so switching tabs keeps the owner's choices),
// the loaders over lib/api.js, and the pure helpers the charts and stat
// cards need. Rendering lives in components/telemetry.js and
// components/charts.js; this module owns meaning, not markup.
import { api, errorText } from './api.js';

export const TABS = [
  { id: 'overview', label: 'Overview', icon: 'pulse' },
  { id: 'requests', label: 'Requests', icon: 'queue' },
  { id: 'guard', label: 'Guard', icon: 'shield' },
  { id: 'server-log', label: 'Server log', icon: 'terminal' },
  { id: 'diagnostics', label: 'Diagnostics', icon: 'bug' },
  { id: 'activity', label: 'Cross-thread', icon: 'link' },
  { id: 'system', label: 'System', icon: 'server' },
];
export const TAB_IDS = TABS.map((t) => t.id);

export const RANGES = ['24h', '7d', '30d', '90d'];
export const RANGE_LABELS = { '24h': '24h', '7d': '7 days', '30d': '30 days', '90d': '90 days' };

export const PURPOSE_LABELS = {
  turn: 'Turn',
  compact: 'Compaction',
  keepalive: 'Cache keep-alive',
  title: 'Title',
  hello: 'Model check',
  commit_message: 'Commit message',
  enhance: 'Enhance',
  memory: 'Memory',
  agent_search: 'Agent web search',
  guard: 'Guard',
  utility: 'Utility',
  image: 'Image',
  video: 'Video',
  speech: 'Speech',
  transcription: 'Transcription',
  music: 'Music',
  embedding: 'Embedding',
  rerank: 'Rerank',
  search: 'Web search',
};

// UNIT_PURPOSES are the calls that may be billed by something other than
// tokens: where such a row counted no tokens, its provider reported none.
const UNIT_PURPOSES = new Set(['image', 'video', 'speech', 'transcription', 'music', 'embedding', 'rerank', 'search']);
export const RUNTIME_LABELS = { harness: 'Provider', agent: 'Agent' };

// SERVICE_LABELS names the billing service a call captured at dispatch —
// the server's closed set. Rows written before the column existed, and
// agent calls, read unknown; it never merges into either named service.
export const SERVICE_LABELS = {
  openai_api: 'OpenAI API',
  chatgpt_plan: 'ChatGPT plan',
  other: 'Other',
  unknown: 'Unknown',
};
export const serviceLabel = (s) => SERVICE_LABELS[s] || 'Unknown';
// serviceOf normalizes a row's service for identity math: a missing field
// (older fixture, folded row) reads unknown, same as the column default.
export const serviceOf = (row) => row?.service || 'unknown';

// filters is the one filter state every telemetry tab shares. runtimeId
// and model travel with runtime (a model pick sets all three); service
// travels with the model pick too — it is the fourth part of a group
// identity, cleared whenever the model triple is. status
// and conversation only narrow the requests listing, and the guard*
// keys only the guard listing.
export const filters = {
  range: '7d',
  runtime: '',
  runtimeId: '',
  model: '',
  service: '',
  purpose: '',
  status: '',
  conversation: '',
  conversationTitle: '',
  guardContact: '',
  guardCheckpoint: '',
  guardVerdict: '',
  modelQuery: '',
};

export function setFilters(patch) {
  Object.assign(filters, patch);
}

// modelValue encodes one usage.models row as a Select value; the four
// parts ride together because the server filters them as a tuple —
// service keeps a provider's ChatGPT-plan group apart from its
// OpenAI-API one under the same runtime id and model.
export const modelValue = (m) => [m.runtime, m.runtimeId, m.model, serviceOf(m)].map(encodeURIComponent).join('|');
export function parseModelValue(v) {
  if (!v) return { runtime: '', runtimeId: '', model: '', service: '' };
  const [runtime, runtimeId, model, service] = v.split('|').map((s) => decodeURIComponent(s || ''));
  return { runtime: runtime || '', runtimeId: runtimeId || '', model: model || '', service: service || '' };
}

// usageParams maps the shared filters to /usage query params, omitting
// empties so the server's defaults do the work. The thread filter is not
// among them: it belongs to the requests listing, and a page-wide total
// must never be narrowed by a filter it does not show.
export function usageParams(f = filters, extra = {}) {
  return {
    range: f.range || undefined,
    runtime: f.runtime || undefined,
    runtimeId: f.runtimeId || undefined,
    model: f.model || undefined,
    service: f.service || undefined,
    purpose: f.purpose || undefined,
    ...extra,
  };
}

// guardParams maps the guard tab's filters: the page's shared range plus
// its own contact, checkpoint, and verdict narrowing.
export function guardParams(f = filters, extra = {}) {
  return {
    range: f.range || undefined,
    contact: f.guardContact || undefined,
    checkpoint: f.guardCheckpoint || undefined,
    verdict: f.guardVerdict || undefined,
    ...extra,
  };
}

export function callsParams(f = filters, extra = {}) {
  return {
    ...usageParams(f),
    conversation: f.conversation || undefined,
    status: f.status || undefined,
    ...extra,
  };
}

// The loaders: thin compositions over api.js so components never build
// query strings themselves.
export const loadUsage = (f = filters, extra = {}) => api.telemetryUsage(usageParams(f, extra));

// ---------- usage models filter ----------

// modelsPage is the Usage tab's "Filter models" result set. The text
// itself rides on filters.modelQuery; the rows, match total, and fetch
// state live here so a tab switch or page return redraws them without
// a refetch. query is the q the current rows answer — '' means the
// filter is idle and the report's capped models render instead.
// state: idle | loading | ready | error; loadingMore marks a Load more
// fetch in flight (rows stay).
export const modelsPage = { query: '', rows: [], total: 0, state: 'idle', loadingMore: false, error: '' };

const modelsListeners = new Set();
export function onModelsPage(fn) {
  modelsListeners.add(fn);
  return () => modelsListeners.delete(fn);
}
const emitModels = () => { for (const fn of modelsListeners) fn(); };

const MODELS_DEBOUNCE_MS = 250;
const MODELS_PAGE = 50;
let modelsTimer = null;
let modelsSeq = 0;

// A response is stale when a newer query started (seq), the page's
// query moved on, or the range changed since it was sent.
const modelsStale = (seq, query, range) =>
  seq !== modelsSeq || modelsPage.query !== query || filters.range !== range;

const modelsIdle = () => {
  modelsPage.query = '';
  modelsPage.rows = [];
  modelsPage.total = 0;
  modelsPage.state = 'idle';
  modelsPage.loadingMore = false;
  modelsPage.error = '';
};

// setModelsQuery takes the input's raw text: trims it, debounces the
// fetch, and resets to idle on an empty query. Every call invalidates
// in-flight answers through modelsSeq.
export function setModelsQuery(text) {
  filters.modelQuery = text ?? '';
  if (modelsTimer) { clearTimeout(modelsTimer); modelsTimer = null; }
  const query = filters.modelQuery.trim();
  const seq = ++modelsSeq;
  if (!query) {
    modelsIdle();
    emitModels();
    return;
  }
  const range = filters.range;
  modelsPage.query = query;
  modelsPage.rows = [];
  modelsPage.total = 0;
  modelsPage.state = 'loading';
  modelsPage.loadingMore = false;
  modelsPage.error = '';
  emitModels();
  modelsTimer = setTimeout(() => {
    modelsTimer = null;
    api.telemetryUsageModels(range, query, 0, MODELS_PAGE).then(
      (page) => {
        if (modelsStale(seq, query, range)) return;
        modelsPage.rows = page?.data || [];
        modelsPage.total = page?.total ?? modelsPage.rows.length;
        modelsPage.state = 'ready';
        emitModels();
      },
      (e) => {
        if (modelsStale(seq, query, range)) return;
        modelsPage.state = 'error';
        modelsPage.error = errorText(e);
        emitModels();
      },
    );
  }, MODELS_DEBOUNCE_MS);
}

// loadMoreModels appends the next page of the active query — offset is
// the rows already held, q and range unchanged. It shares the query's
// sequence, so a newer query or a clear still drops its answer.
export function loadMoreModels() {
  const { query } = modelsPage;
  if (!query || modelsPage.state !== 'ready' || modelsPage.loadingMore) return;
  if (modelsPage.rows.length >= modelsPage.total) return;
  const range = filters.range;
  const offset = modelsPage.rows.length;
  const seq = modelsSeq;
  modelsPage.loadingMore = true;
  emitModels();
  api.telemetryUsageModels(range, query, offset, MODELS_PAGE).then(
    (page) => {
      if (modelsStale(seq, query, range)) return;
      modelsPage.rows = [...modelsPage.rows, ...(page?.data || [])];
      modelsPage.total = page?.total ?? modelsPage.total;
      modelsPage.loadingMore = false;
      emitModels();
    },
    () => {
      if (seq !== modelsSeq) return;
      modelsPage.loadingMore = false;
      emitModels();
    },
  );
}
export const loadCalls = (extra = {}, f = filters) => api.telemetryCalls(callsParams(f, extra));
export const loadGuard = (extra = {}, f = filters) => api.guardDecisions(guardParams(f, extra));
export const loadServerLog = (params) => api.telemetryServerLog(params);
export const loadDiagnostics = (params) => api.telemetryDiagnostics(params);
export const loadSystem = () => api.telemetrySystem();

// ---------- formatters ----------

const stripDecimal = (s) => (s.endsWith('.0') ? s.slice(0, -2) : s);

export function fmtCount(n) {
  if (n == null || Number.isNaN(n)) return '—';
  const abs = Math.abs(n);
  if (abs >= 1e9) return stripDecimal((n / 1e9).toFixed(1)) + 'B';
  if (abs >= 1e6) return stripDecimal((n / 1e6).toFixed(1)) + 'M';
  if (abs >= 1e3) return stripDecimal((n / 1e3).toFixed(1)) + 'K';
  return String(Math.round(n));
}

export function fmtUsd(v) {
  if (v == null) return '—';
  if (v === 0) return '$0.00';
  if (Math.abs(v) < 0.01) return '<$0.01';
  if (Math.abs(v) >= 100) return '$' + Math.round(v).toLocaleString('en-US');
  return '$' + v.toFixed(2);
}

// fmtCost marks a cost that includes an estimate with "~", and keeps the
// digits of a small one: a day of embeddings is a fraction of a cent.
export const fmtCost = (cost, estimated) => (cost != null && estimated ? '~' : '') + fmtUsdExact(cost);

// fmtUsdExact keeps the digits of a price too small for two decimals — one
// embedding costs a fraction of a cent.
export function fmtUsdExact(v) {
  if (v == null) return '—';
  if (v === 0 || Math.abs(v) >= 0.01) return fmtUsd(v);
  return '$' + Number(v.toPrecision(3)).toFixed(12).replace(/0+$/, '');
}

// costBasis says where a call's price comes from, so an estimate is never
// read as a bill.
export function costBasis(c) {
  if (c.costUsd == null) return 'Unknown — nobody reported a price, and no public price list names this model';
  if (!c.costEstimated) return 'Reported by the provider or agent, or its own price for the model';
  if (serviceOf(c) === 'chatgpt_plan') return 'Estimate — what this call would cost on the API. Your ChatGPT plan does not bill it';
  return 'Estimate — the public API price of this model. A subscription, a free tier, or a model on this machine does not bill it';
}

const plural = (n, one, many) => `${fmtCount(n)} ${n === 1 ? one : many}`;

// unitText names what a call or a total is billed by besides tokens:
// "2 images", "1.2K characters · 45 s". Empty when it counted none.
export function unitText(row) {
  if (!row) return '';
  return [
    row.images > 0 && plural(row.images, 'image', 'images'),
    row.characters > 0 && plural(row.characters, 'character', 'characters'),
    row.seconds > 0 && fmtMs(row.seconds * 1000),
    row.searches > 0 && plural(row.searches, 'search', 'searches'),
  ].filter(Boolean).join(' · ');
}

// tokensReported is false for a media, embedding, rerank, or search call
// whose provider said nothing about tokens: its zero is an absence.
export function tokensReported(c) {
  if (!UNIT_PURPOSES.has(c.purpose)) return true;
  return totalsMetric(c, 'tokens') > 0 || Object.values(c.rawUsage || {}).some((n) => n != null);
}

export function fmtBytes(n) {
  if (n == null) return '—';
  if (n < 1024) return `${Math.round(n)} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) { v /= 1024; u++; }
  return `${v.toFixed(1)} ${units[u]}`;
}

export function fmtMs(ms) {
  if (ms == null) return '—';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60_000) return stripDecimal((ms / 1000).toFixed(1)) + ' s';
  const totalSec = Math.floor(ms / 1000);
  const m = Math.floor(totalSec / 60);
  const s = totalSec % 60;
  return `${m}m ${String(s).padStart(2, '0')}s`;
}

export function fmtUptime(sec) {
  if (sec == null || sec < 0) return '—';
  const s = Math.floor(sec);
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  const r = s % 60;
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${String(r).padStart(2, '0')}s`;
  return `${r}s`;
}

export function fmtRate(v) {
  if (v == null || Number.isNaN(v)) return '—';
  return stripDecimal((v * 100).toFixed(1)) + '%';
}

// fmtPct renders a delta() percentage (already in percent units).
export function fmtPct(pct) {
  if (pct == null) return '—';
  const a = Math.abs(pct);
  return stripDecimal(a.toFixed(a >= 10 ? 0 : 1)) + '%';
}

// bucketLabel renders one axis bucket: "14:00" for hour buckets,
// "Dec 9" for day buckets, in the usage response's own zone.
export function bucketLabel(iso, bucket, zone) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  try {
    if (bucket === 'hour') {
      return new Intl.DateTimeFormat(undefined, { timeZone: zone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(d);
    }
    return new Intl.DateTimeFormat(undefined, { timeZone: zone, month: 'short', day: 'numeric' }).format(d);
  } catch {
    return iso.slice(0, 10);
  }
}

// bucketTitle is the tooltip's fuller bucket name.
export function bucketTitle(iso, bucket, zone) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  try {
    const opts = bucket === 'hour'
      ? { timeZone: zone, month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
      : { timeZone: zone, weekday: 'short', month: 'short', day: 'numeric', year: 'numeric' };
    return new Intl.DateTimeFormat(undefined, opts).format(d);
  } catch {
    return iso;
  }
}

// clockTime renders "HH:MM:SS" local from an ISO timestamp.
export function clockTime(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const p = (n, w = 2) => String(n).padStart(w, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// dayTime renders a log timestamp with its day when it is not today
// ("Dec 8 23:18:00"), time-only for today — a multi-day log must not
// read out of order. `now` is injectable for tests.
export function dayTime(iso, now = new Date()) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
  if (sameDay) return clockTime(iso);
  let day = '';
  try {
    day = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' }).format(d);
  } catch { day = iso.slice(0, 10); }
  return `${day} ${clockTime(iso)}`;
}

// niceAxis picks a readable axis for a data maximum: a step of
// 1/2/2.5/5 × 10^n giving 4–5 ticks, with the axis top the first nice
// tick at or above the data max. Ticks are clean numbers (0.25 steps
// for a ~$1 chart) so the caller's formatter reads naturally.
export function niceAxis(max) {
  if (!(max > 0)) return { step: 1, max: 1, ticks: [0, 1] };
  const steps = [1, 2, 2.5, 5, 10];
  const exp = Math.floor(Math.log10(max / 4));
  let step = 10 ** (exp + 1);
  for (const f of steps) {
    const candidate = f * 10 ** exp;
    if (candidate >= max / 4) { step = candidate; break; }
  }
  const axisMax = Math.ceil(max / step) * step;
  const ticks = [];
  for (let v = 0; v <= axisMax + step * 1e-9; v += step) ticks.push(Number(v.toFixed(10)));
  return { step, max: axisMax, ticks };
}

// ---------- metric rules ----------

export function totalsMetric(t, kind) {
  if (!t) return 0;
  switch (kind) {
    case 'tokens': return (t.input || 0) + (t.cacheRead || 0) + (t.cacheWrite || 0) + (t.output || 0);
    case 'requests': return t.requests || 0;
    case 'cost': return t.costUsd == null ? 0 : t.costUsd;
    case 'failed': return t.failed || 0;
    case 'cacheHitRate': {
      const denom = (t.input || 0) + (t.cacheRead || 0) + (t.cacheWrite || 0);
      return denom > 0 ? (t.cacheRead || 0) / denom : null;
    }
    case 'errorRate': return t.requests > 0 ? (t.failed || 0) / t.requests : null;
    case 'avgDurationMs': return t.avgDurationMs || 0;
    case 'avgTtftMs': return t.avgTtftMs || 0;
    default: return 0;
  }
}

// delta compares a current value with the previous period's. pct is in
// percent units (12.5 means +12.5%); a rise from nothing is `new`, not a
// percentage.
export function delta(cur, prev) {
  const c = cur == null ? 0 : cur;
  const p = prev == null ? 0 : prev;
  if (c === p) return { pct: 0, dir: 'flat' };
  if (p === 0) return c > 0 ? { pct: null, dir: 'new' } : { pct: 0, dir: 'flat' };
  return { pct: ((c - p) / p) * 100, dir: c > p ? 'up' : 'down' };
}

// speed is a call's token throughput: its output over the time the model had
// the work (modelMs), first-token wait included, since hidden reasoning runs
// in that wait and is part of the output. An embedding or a rerank writes
// nothing, so its speed is the input it read. null when either is missing.
export function speed(call) {
  if (!call || !(call.modelMs > 0)) return null;
  const reads = call.purpose === 'embedding' || call.purpose === 'rerank';
  const tokens = reads ? (call.input || 0) + (call.cacheRead || 0) : call.output;
  return tokens > 0 ? tokens / (call.modelMs / 1000) : null;
}

// ---------- series colours (by entity, stable within the session) ----------

const MAX_SLOTS = 8;
// SERIES_COLORS spells every series colour var out in full: the
// css-vars test scans for literal var() uses, so an interpolated name
// would read as undefined.
export const SERIES_COLORS = [
  'var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)',
  'var(--series-5)', 'var(--series-6)', 'var(--series-7)', 'var(--series-8)',
  'var(--series-other)',
];
export const seriesVar = (n) => SERIES_COLORS[(n - 1) % MAX_SLOTS];
const colorByKey = new Map();
let nextSlot = 0;

export const seriesColorFor = (key) => SERIES_COLORS[key % MAX_SLOTS];

// seriesColors registers keys in the given order (callers pass the
// range's models in total-token order) and answers each key's colour.
// A key keeps its slot for the session even when a later filter drops
// it from view, so survivors never repaint.
export function seriesColors(keys) {
  const out = {};
  for (const key of keys) {
    if (!colorByKey.has(key)) {
      colorByKey.set(key, seriesColorFor(nextSlot));
      nextSlot++;
    }
    out[key] = colorByKey.get(key);
  }
  return out;
}

export function seriesColor(key) {
  if (key === '__other') return 'var(--series-other)';
  return seriesColors([key])[key];
}

// resetSeriesColors is for tests; the page never resets mid-session.
export function resetSeriesColors() {
  colorByKey.clear();
  nextSlot = 0;
}

// modelKey is one usage group's chart/table identity — the same
// (runtime, runtime id, model, service) tuple the server groups by, so a
// harness call and an agent turn on the same model never merge into one
// series, and neither do a provider's ChatGPT-plan and OpenAI-API rows.
export const modelKey = (row) => JSON.stringify([row.runtime, row.runtimeId, row.model, serviceOf(row)]);

// modelTripleKey is the group identity without service — the key
// serviceAmbiguous groups rows under to decide which need a service
// label beside them.
export const modelTripleKey = (row) => JSON.stringify([row.runtime, row.runtimeId, row.model]);

// serviceAmbiguous answers the set of modelTripleKeys whose rows carry
// more than one service — the breakdown rows and select options under
// those keys need the service label to stay tellable apart.
export function serviceAmbiguous(rows) {
  const seen = new Map(); // triple → Set of services
  for (const row of rows || []) {
    const k = modelTripleKey(row);
    if (!seen.has(k)) seen.set(k, new Set());
    seen.get(k).add(serviceOf(row));
  }
  const out = new Set();
  for (const [k, svcs] of seen) if (svcs.size > 1) out.add(k);
  return out;
}

// NAMED_SERVICES are the billing routes whose label always shows: the
// plan/API choice is the reason the service identity exists, so those
// two name themselves even when no peer competes for the label — a lone
// OpenAI API series still says it bills as API. other and unknown stay
// quiet until a same-triple peer makes the service the tell.
const NAMED_SERVICES = new Set(['openai_api', 'chatgpt_plan']);

// serviceNamed answers whether a row's service is one of the
// always-labeled billing routes.
export const serviceNamed = (row) => NAMED_SERVICES.has(serviceOf(row));

// serviceVisible answers whether a breakdown row, select option, or
// filter-page row carries its service label: the named services always,
// every other service only when ambiguous peers share its
// runtime/runtimeId/model triple. `ambiguous` is serviceAmbiguous's set.
export const serviceVisible = (row, ambiguous) =>
  serviceNamed(row) || !!(ambiguous && ambiguous.has(modelTripleKey(row)));

// ---------- usage shaping ----------

// bucketTotals folds usage.series into one totals object per bucket,
// aligned to usage.buckets order (a bucket with no rows is zeros).
// Series rows carry per-row averages, so the bucket's average duration
// is the request-weighted mean of its rows'.
const bucketKey = (iso) => new Date(iso).getTime();

export function bucketTotals(usage) {
  const buckets = usage?.buckets || [];
  const zero = () => ({ requests: 0, failed: 0, input: 0, cacheRead: 0, cacheWrite: 0, output: 0, costUsd: 0, pricedRequests: 0, avgDurationMs: 0 });
  const byBucket = new Map(buckets.map((b) => [bucketKey(b), zero()]));
  for (const row of usage?.series || []) {
    const acc = byBucket.get(bucketKey(row.at));
    if (!acc) continue;
    for (const f of ['requests', 'failed', 'input', 'cacheRead', 'cacheWrite', 'output']) {
      acc[f] = (acc[f] || 0) + (row[f] || 0);
    }
    acc.costUsd = (acc.costUsd || 0) + (row.costUsd || 0);
    acc.pricedRequests = (acc.pricedRequests || 0) + (row.pricedRequests || 0);
    acc._weightedMs = (acc._weightedMs || 0) + (row.avgDurationMs || 0) * (row.requests || 0);
  }
  return buckets.map((b) => {
    const acc = byBucket.get(bucketKey(b));
    acc.avgDurationMs = acc.requests ? Math.round(acc._weightedMs / acc.requests) : 0;
    delete acc._weightedMs;
    return acc;
  });
}

const metricOf = (row, metric) => totalsMetric(row, metric);

// foldSeries builds the stacked-chart series for one metric: the top
// `top` model keys by that metric (summed over the window) plus an
// Other series folding the rest. Colours register in usage.models
// (total-tokens) order first, so a model keeps its colour across
// charts and ranges within the session.
export function foldSeries(usage, metric, top = 6) {
  const buckets = usage?.buckets || [];
  const models = usage?.models || [];
  // Register colours in total-tokens order; survivors keep their slots.
  seriesColors(models.map(modelKey));

  const sums = new Map();
  const perKey = new Map(); // key → Map(bucket → value)
  // The server's folded series row (model "other", empty runtime id) is
  // the report's own Other bucket, not a model: its per-bucket values
  // are kept aside and join the chart's Other series below.
  const serverOther = new Map(); // bucket → value
  for (const row of usage?.series || []) {
    const v = metricOf(row, metric);
    if (row.model === 'other' && !row.runtimeId) {
      serverOther.set(bucketKey(row.at), (serverOther.get(bucketKey(row.at)) || 0) + v);
      continue;
    }
    const key = modelKey(row);
    sums.set(key, (sums.get(key) || 0) + v);
    if (!perKey.has(key)) perKey.set(key, new Map());
    const m = perKey.get(key);
    m.set(bucketKey(row.at), (m.get(bucketKey(row.at)) || 0) + v);
  }
  // A models row with no series rows (cost chart on an unpriced model)
  // still counts as a candidate with a zero sum.
  for (const m of models) {
    const key = modelKey(m);
    if (!sums.has(key)) sums.set(key, metricOf(m, metric));
  }
  // A model with no signal for this metric (e.g. unpriced on the cost
  // chart) drops out entirely — colours stay registered by entity above,
  // so survivors keep their slots.
  for (const [k, v] of sums) if (v === 0) sums.delete(k);
  const ranked = [...sums.entries()].sort((a, b) => b[1] - a[1]);
  const shown = ranked.slice(0, top).map(([k]) => k);
  const folded = ranked.slice(top).map(([k]) => k);

  const rowByKey = new Map();
  for (const row of [...models, ...(usage?.series || [])]) {
    const key = modelKey(row);
    if (!rowByKey.has(key)) rowByKey.set(key, row);
  }
  const keyedRows = [...rowByKey.entries()];
  const labelOf = (key) => {
    const row = rowByKey.get(key);
    // An agent that names no model is known by its own id.
    const name = row?.model || row?.runtimeId || key;
    // The named billing services label themselves even as the only
    // series — the plan/API choice stays visible on the chart itself.
    const named = row ? serviceNamed(row) : false;
    const peers = keyedRows.filter(([k, r]) => k !== key && r.model === name && name !== '');
    if (!peers.length || !row) return named ? `${name} · ${serviceLabel(serviceOf(row))}` : name;
    // Same-name duplicates keep the runtime-id suffix; a peer sharing the
    // id differs by runtime or service, and each label joins only when it
    // is what tells the rows apart — a provider's ChatGPT-plan and
    // OpenAI-API rows of one model read "… · ChatGPT plan" / "… · OpenAI
    // API", while runtime twins keep "… · runtime".
    const sameId = peers.filter(([, r]) => r.runtimeId === row.runtimeId);
    let label = `${name} · ${row.runtimeId}`;
    if (sameId.some(([, r]) => r.runtime !== row.runtime)) label += ` · ${row.runtime}`;
    if (named || sameId.some(([, r]) => r.runtime === row.runtime && serviceOf(r) !== serviceOf(row))) {
      label += ` · ${serviceLabel(serviceOf(row))}`;
    }
    return label;
  };

  const series = shown.map((key) => ({
    key,
    label: labelOf(key),
    color: seriesColor(key),
    values: buckets.map((b) => perKey.get(key)?.get(bucketKey(b)) || 0),
  }));
  // Other shows the client's folded models plus whatever the server
  // already folded into its `other` row; it is pushed when either side
  // has something to show.
  const otherValues = buckets.map((b) =>
    folded.reduce((acc, k) => acc + (perKey.get(k)?.get(bucketKey(b)) || 0), 0) + (serverOther.get(bucketKey(b)) || 0));
  if (folded.length || otherValues.some((v) => v !== 0)) {
    series.push({
      key: '__other',
      label: 'Other',
      color: 'var(--series-other)',
      values: otherValues,
    });
  }
  return series;
}

// breakdownSeries is the fixed input/cache/output split: slots 1–4.
export function breakdownSeries(usage) {
  const buckets = usage?.buckets || [];
  const defs = [
    ['input', 'Input'],
    ['cacheRead', 'Cache read'],
    ['cacheWrite', 'Cache write'],
    ['output', 'Output'],
  ];
  const sums = new Map(buckets.map((b) => [bucketKey(b), { input: 0, cacheRead: 0, cacheWrite: 0, output: 0 }]));
  for (const row of usage?.series || []) {
    const acc = sums.get(bucketKey(row.at));
    if (!acc) continue;
    for (const [f] of defs) acc[f] += row[f] || 0;
  }
  return defs.map(([field, label], i) => ({
    key: field,
    label,
    color: SERIES_COLORS[i],
    values: buckets.map((b) => sums.get(bucketKey(b))[field]),
  }));
}
