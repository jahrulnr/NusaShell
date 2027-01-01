// Telemetry page: everything NusaShell records locally that the owner
// otherwise cannot see — model-call usage and requests, the server's
// own log, the diagnostic log, cross-thread activity, and a system
// snapshot. Filters live in lib/telemetry.js so tabs share them;
// loaders and pure rules do too.
import { html, useCallback, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import {
  TABS, RANGES, RANGE_LABELS, PURPOSE_LABELS, RUNTIME_LABELS, filters, setFilters,
  modelValue, parseModelValue, loadUsage, loadCalls, loadGuard, loadServerLog, loadDiagnostics, loadSystem,
  modelsPage, setModelsQuery, loadMoreModels, onModelsPage,
  fmtCount, fmtUsd, fmtUsdExact, fmtCost, costBasis, unitText, tokensReported, fmtBytes, fmtMs, fmtUptime, fmtRate, fmtPct, totalsMetric, delta, speed,
  seriesColor, seriesVar, modelKey, serviceAmbiguous, serviceLabel, serviceOf, serviceVisible,
  foldSeries, breakdownSeries, bucketTotals, bucketLabel, bucketTitle,
  clockTime, dayTime,
} from '../lib/telemetry.js';
import { cx, Button, ErrorBlock, IconButton, Select, Spinner, Tabs, TextInput, Toggle, relTime, fmtTokens } from './ui.js';

import { Icon } from './icons.js';
import { MenuButton } from './chat.js';
import { WindowControls } from './window-controls.js';
import { StackedBars, Sparkline } from './charts.js';
import { OptionSearch } from './option-search.js';

// ---------- shared pieces ----------

function Card({ title, action, children, class: cls = '', flush = false }) {
  return html`<div class=${cx('rounded-xl border border-line bg-panel', cls)}>
    <div class="flex items-center justify-between gap-3 px-4 py-3">
      <span class="text-sm font-medium">${title}</span>${action}
    </div>
    <div class=${flush ? '' : 'px-4 pb-4'}>${children}</div>
  </div>`;
}

function RangeSegmented({ value, onChange }) {
  return html`<div class="inline-flex rounded-lg border border-line p-0.5 gap-0.5" role="group" aria-label="Range">
    ${RANGES.map((r) => html`<button key=${r} type="button" aria-pressed=${value === r} onClick=${() => onChange(r)}
      class=${cx('h-7 px-2.5 rounded-md text-xs whitespace-nowrap', value === r ? 'bg-hover text-fg font-medium' : 'text-muted hover:text-fg')}>${RANGE_LABELS[r]}</button>`)}
  </div>`;
}

// Option lists are module constants: a fresh array per render would
// re-push slim-select data on every render (visible select flicker).
const PURPOSE_OPTIONS = [
  { value: '', text: 'All purposes' },
  ...Object.entries(PURPOSE_LABELS).map(([value, text]) => ({ value, text })),
];
const RUNTIME_OPTIONS = [
  { value: '', text: 'All runtimes' },
  { value: 'harness', text: 'Provider' },
  { value: 'agent', text: 'Agent' },
];
const OUTCOME_OPTIONS = [
  { value: '', text: 'All outcomes' },
  { value: 'ok', text: 'OK' },
  { value: 'error', text: 'Error' },
];
const STATUS_OPTIONS = [
  { value: '', text: 'All statuses' },
  { value: 'ok', text: 'OK' },
  { value: 'error', text: 'Errors' },
];
const CHECKPOINT_OPTIONS = [
  { value: '', text: 'All checkpoints' },
  { value: 'input', text: 'Input' },
  { value: 'tool', text: 'Tool' },
  { value: 'reply', text: 'Reply' },
];
const VERDICT_OPTIONS = [
  { value: '', text: 'All verdicts' },
  { value: 'allow', text: 'Allow' },
  { value: 'deny', text: 'Deny' },
];

// useModelOptions loads the model pick list from a usage read WITHOUT
// the model filter (a filtered read would collapse the list to the one
// chosen model). Re-runs when the surrounding filters change.
function useModelOptions(deps, extra = {}) {
  const [models, setModels] = useState([]);
  const key = deps.join('|');
  useEffect(() => {
    let alive = true;
    loadUsage({ ...filters, runtimeId: '', model: '', service: '' }, extra)
      .then((u) => { if (alive) setModels(u.models || []); })
      .catch(() => {});
    return () => { alive = false; };
  }, [key]);
  return models;
}

function ModelSelect({ models, bump }) {
  const value = filters.model ? modelValue({ runtime: filters.runtime, runtimeId: filters.runtimeId, model: filters.model, service: filters.service }) : '';
  // Groups sharing runtime id and model but differing by service get the
  // service label in their option text — the values already differ. The
  // two named billing services label themselves even alone.
  const ambiguous = useMemo(() => serviceAmbiguous(models), [models]);
  const options = useMemo(
    () => [{ value: '', text: 'All models' }, ...models.map((m) => {
      const svc = serviceVisible(m, ambiguous) ? ` · ${serviceLabel(serviceOf(m))}` : '';
      return { value: modelValue(m), text: `${m.model} · ${m.runtimeId}${svc}` };
    })],
    [models, ambiguous],
  );
  return html`<${Select} dense label="Model" value=${value} options=${options}
    onChange=${(v) => { setFilters(parseModelValue(v)); bump(); }} />`;
}

function FilterRow({ children }) {
  return html`<div class="flex flex-wrap items-center gap-2 mb-4">${children}</div>`;
}

function RangeControl({ bump }) {
  return html`<${RangeSegmented} value=${filters.range} onChange=${(range) => { setFilters({ range }); bump(); }} />`;
}

// DeltaMark renders one stat delta. tone: 'volume' (muted ink), 'inverse'
// (up is bad), 'good' (up is good).
function DeltaMark({ cur, prev, tone = 'volume' }) {
  const d = delta(cur, prev);
  if (d.dir === 'new') return html`<span class="text-faint">new</span>`;
  if (d.dir === 'flat') return html`<span class="text-faint">±0%</span>`;
  const wantBad = tone === 'volume' ? false : (tone === 'inverse') === (d.dir === 'up');
  const cls = tone === 'volume' ? 'text-faint' : (wantBad ? 'text-bad' : 'text-ok');
  return html`<span class=${cx('inline-flex items-center gap-0.5 tabular-nums', cls)}>
    <${Icon} name=${d.dir === 'up' ? 'arrowUp' : 'arrowDown'} size=${11} />${fmtPct(Math.abs(d.pct))}
  </span>`;
}

function StatCard({ label, value, sub, deltaCur, deltaPrev, tone, sparkValues, sparkColor }) {
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-3 min-w-0">
    <div class="text-xs text-faint">${label}</div>
    <div class="text-xl leading-tight font-semibold tabular-nums mt-0.5 truncate">${value}</div>
    <div class="flex items-center gap-1.5 text-xs mt-0.5 min-h-4 whitespace-nowrap">
      <${DeltaMark} cur=${deltaCur} prev=${deltaPrev} tone=${tone} />
      <span class="text-faint">vs prev ${filters.range}</span>
    </div>
    ${sub && html`<div class="text-2xs text-faint truncate mt-0.5">${sub}</div>`}
    <div class="mt-1.5"><${Sparkline} values=${sparkValues} color=${sparkColor} /></div>
  </div>`;
}

// ChartCard owns one chart's Table toggle on its header line, so the
// plot never pays a row of its own for the switch.
function ChartCard({ title, buckets, labels, series, format }) {
  const [table, setTable] = useState(false);
  return html`<${Card} title=${title}
    action=${html`<button type="button" onClick=${() => setTable((v) => !v)} aria-pressed=${table} title=${table ? 'Chart' : 'Table'}
      class="inline-flex items-center gap-1 text-xs text-muted hover:text-fg rounded-md px-1.5 py-1 hover:bg-hover">
      <${Icon} name="layers" size=${13} />${table ? 'Chart' : 'Table'}
    </button>`}>
    <${StackedBars} buckets=${buckets} labels=${labels} series=${series} format=${format} table=${table} onTableChange=${setTable} />
  </${Card}>`;
}

function Skeleton({ class: cls = '' }) {
  return html`<div class=${cx('skeleton rounded-xl', cls)}></div>`;
}

// ---------- page shell ----------

export function TelemetryView() {
  const s = useStore();
  const tab = s.route.tab || 'overview';
  const [nonce, setNonce] = useState(0);
  const [loadedAt, setLoadedAt] = useState(null);
  const onLoaded = useCallback(() => setLoadedAt(new Date()), []);
  const refresh = () => { setLoadedAt(null); setNonce((n) => n + 1); };
  const tabView = {
    overview: html`<${OverviewTab} key=${nonce} onLoaded=${onLoaded} />`,
    requests: html`<${RequestsTab} key=${nonce} onLoaded=${onLoaded} />`,
    guard: html`<${GuardTab} key=${nonce} onLoaded=${onLoaded} />`,
    'server-log': html`<${ServerLogTab} key=${nonce} onLoaded=${onLoaded} />`,
    diagnostics: html`<${DiagnosticsTab} key=${nonce} onLoaded=${onLoaded} />`,
    activity: html`<${ActivityTab} key=${nonce} onLoaded=${onLoaded} />`,
    system: html`<${SystemTab} key=${nonce} onLoaded=${onLoaded} />`,
  }[tab] || html`<${OverviewTab} key=${nonce} onLoaded=${onLoaded} />`;
  return html`<div class="flex flex-col h-full">
    <header class="flex items-center gap-2 h-12 px-2 sm:px-4 border-b border-line shrink-0 window-drag">
      <${MenuButton} />
      <span class="font-medium">Telemetry</span>
      <span class="text-muted text-sm hidden sm:inline">Recorded on this machine only</span>
      <span class="ml-auto flex items-center gap-1.5">
        ${loadedAt
          ? html`<span class="text-xs text-faint tabular-nums">Updated ${clockTime(loadedAt)}</span>`
          : html`<${Spinner} size=${13} />`}
        <${IconButton} icon="refresh" label="Refresh" onClick=${refresh} />
      </span>
      <${WindowControls} />
    </header>
    <${Tabs} label="Telemetry" current=${tab}
      tabs=${TABS.map((t) => ({ ...t, href: `#/telemetry/${t.id}` }))} class="px-2 sm:px-4 shrink-0" />
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-6xl px-4 sm:px-6 py-6">${tabView}</div>
    </div>
  </div>`;
}

// ---------- overview ----------

// The Top models columns. In a card narrower than 36rem the name takes its
// own line above the numbers; five fixed columns beside it would leave it no
// room.
const MODEL_GRID = 'grid grid-cols-5 @xl:grid-cols-[minmax(0,1fr)_3.25rem_3.5rem_3.5rem_3.75rem_4rem] gap-x-2 w-full px-1 -mx-1';
const MODEL_ROW = cx(MODEL_GRID, 'items-center gap-y-1 py-1.5 text-left text-sm');
const MODEL_NAME = 'col-span-5 @xl:col-span-1 flex items-baseline gap-2 min-w-0';

function ModelTableHead() {
  return html`<div class=${cx(MODEL_GRID, 'items-baseline text-2xs text-faint pb-1.5 whitespace-nowrap')}>
    <span class="hidden @xl:block">Model</span><span class="text-right">Requests</span><span class="text-right">Tokens</span>
    <span class="text-right">Cost</span><span class="text-right">Latency</span><span class="text-right">Errors</span>
  </div>`;
}

// purposeText sums one purpose: its requests, the tokens and units they
// counted, and their cost.
function purposeText(row) {
  return [
    fmtCount(row.requests),
    tokensReported(row) && `${fmtTokens(totalsMetric(row, 'tokens'))} tok`,
    unitText(row),
    row.costUsd != null && fmtCost(row.costUsd, row.estimatedRequests > 0),
  ].filter(Boolean).join(' · ');
}

// ModelTableRow is one model-group row of the Top models card — the
// report's capped rows and the filter page's rows share it. service is
// the label the parent resolved for rows whose runtime id + model carry
// more than one billing service; '' leaves the subtext as the id alone.
function ModelTableRow({ m, rank, onPick, service = '' }) {
  return html`<button type="button" onClick=${() => onPick(m)} class=${cx(MODEL_ROW, 'rounded-md hover:bg-hover')}>
    <span class=${MODEL_NAME}>
      <span class="text-faint tabular-nums shrink-0 text-2xs w-4 text-right">${rank}</span>
      <span class="size-2 rounded-sm shrink-0 self-center" style=${{ background: seriesColor(modelKey(m)) }}></span>
      <span class="flex-1 min-w-0 flex @xl:block items-baseline gap-2">
        <span class="block font-medium truncate shrink-0 max-w-full" title=${m.model}>${m.model}</span>
        <span class="block min-w-0 text-2xs text-faint truncate">${m.runtimeId}${service ? ` · ${service}` : ''}</span>
      </span>
    </span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtCount(m.requests)}</span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtTokens(totalsMetric(m, 'tokens'))}</span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtCost(m.costUsd, m.estimatedRequests > 0)}</span>
    <span class="tabular-nums text-muted text-right whitespace-nowrap">${fmtMs(m.avgDurationMs)}</span>
    <span class="text-right whitespace-nowrap">${m.failed > 0 && html`<span class="text-2xs text-bad tabular-nums">${m.failed === 1 ? '1 error' : `${m.failed} errors`}</span>`}</span>
  </button>`;
}

// ModelsOtherRow is the folded tail of the capped breakdown: the same
// columns as a model row, its totals summed, not clickable.
function ModelsOtherRow({ other }) {
  return html`<div class=${cx(MODEL_ROW, 'rounded-md')}>
    <span class=${MODEL_NAME}>
      <span class="text-faint tabular-nums shrink-0 text-2xs w-4 text-right"></span>
      <span class="size-2 rounded-sm shrink-0 self-center" style=${{ background: 'var(--series-other)' }}></span>
      <span class="flex-1 min-w-0">
        <span class="block font-medium truncate">Other · ${other.count} models</span>
      </span>
    </span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtCount(other.requests)}</span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtTokens(totalsMetric(other, 'tokens'))}</span>
    <span class="tabular-nums text-right whitespace-nowrap">${fmtCost(other.costUsd, other.estimatedRequests > 0)}</span>
    <span class="tabular-nums text-muted text-right whitespace-nowrap">${fmtMs(other.avgDurationMs)}</span>
    <span class="text-right whitespace-nowrap">${other.failed > 0 && html`<span class="text-2xs text-bad tabular-nums">${other.failed === 1 ? '1 error' : `${other.failed} errors`}</span>`}</span>
  </div>`;
}

// ModelsFilterRows renders the filter's page set in place of the
// report's capped models: spinner while the debounced fetch is out,
// the server's rows when ready, Load more while a page remains.
function ModelsFilterRows({ onPick }) {
  const mq = modelsPage;
  const ambiguous = serviceAmbiguous(mq.rows);
  const svc = (m) => (serviceVisible(m, ambiguous) ? serviceLabel(serviceOf(m)) : '');
  return html`<div class="@container">
    <${ModelTableHead} />
    ${mq.state === 'loading' && mq.rows.length === 0
      ? html`<div class="flex justify-center py-6"><${Spinner} size=${16} /></div>`
      : mq.state === 'error'
        ? html`<p class="text-muted text-sm py-6 text-center">${mq.error}</p>`
        : mq.rows.length === 0
          ? html`<p class="text-muted text-sm py-6 text-center">No models match.</p>`
          : mq.rows.map((m, i) => html`<${ModelTableRow} key=${modelKey(m)} m=${m} rank=${i + 1} onPick=${onPick} service=${svc(m)} />`)}
    ${mq.state === 'ready' && mq.rows.length > 0 && mq.rows.length < mq.total && html`
      <div class="pt-2 text-center">
        <${Button} kind="ghost" busy=${mq.loadingMore} onClick=${loadMoreModels}>Load more</${Button}>
      </div>`}
  </div>`;
}

function OverviewTab({ onLoaded }) {
  const [, setTick] = useState(0);
  const bump = useCallback(() => setTick((t) => t + 1), []);
  const [doc, setDoc] = useState({ status: 'loading' });
  const models = useModelOptions([filters.range, filters.runtime, filters.purpose]);
  // The models filter lives in lib/telemetry.js; subscribe so loader
  // answers re-render, and re-ask on a range change (the answer is
  // range-scoped, so the lib drops it as stale anyway).
  useEffect(() => onModelsPage(bump), [bump]);
  useEffect(() => {
    if ((filters.modelQuery || '').trim()) setModelsQuery(filters.modelQuery);
  }, [filters.range]);
  const load = useCallback(() => {
    setDoc((d) => (d.status === 'ready' ? { ...d, refreshing: true } : { status: 'loading' }));
    loadUsage().then(
      (u) => { setDoc({ status: 'ready', usage: u }); onLoaded(); },
      (e) => setDoc((d) => (d.status === 'ready' ? { ...d, refreshing: false } : { status: 'error', error: errorText(e) })),
    );
  }, [onLoaded]);
  useEffect(load, [load, filters.range, filters.runtime, filters.runtimeId, filters.model, filters.service, filters.purpose]);

  if (doc.status === 'loading') {
    return html`<div>
      <${FilterRow}><${RangeControl} bump=${bump} /></${FilterRow}>
      <div class="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-6 gap-3">
        ${[0, 1, 2, 3, 4, 5].map((i) => html`<${Skeleton} key=${i} class="h-28" />`)}
      </div>
      <${Skeleton} class="h-64 mt-3" />
    </div>`;
  }
  if (doc.status === 'error') {
    return html`<${ErrorBlock} title="Could not load usage" message=${doc.error} onRetry=${load} />`;
  }
  const u = doc.usage;
  const ambiguousModels = serviceAmbiguous(u.models || []);
  const modelSvc = (m) => (serviceVisible(m, ambiguousModels) ? serviceLabel(serviceOf(m)) : '');
  const labels = (u.buckets || []).map((b) => (u.bucket === 'hour' ? bucketTitle(b, 'hour', u.zone) : bucketLabel(b, 'day', u.zone)));
  const bt = bucketTotals(u);
  const spark = (kind) => bt.map((t) => totalsMetric(t, kind) ?? 0);
  const t = u.totals;
  const p = u.previous;
  const dim = doc.refreshing ? 'opacity-60 pointer-events-none' : '';
  const pickModel = (m) => { setFilters({ runtime: m.runtime, runtimeId: m.runtimeId, model: m.model, service: serviceOf(m) }); bump(); };

  return html`<div class=${dim}>
    <${FilterRow}>
      <${RangeControl} bump=${bump} />
      <${ModelSelect} models=${models} bump=${bump} />
      <${Select} dense label="Purpose" value=${filters.purpose} options=${PURPOSE_OPTIONS}
        onChange=${(purpose) => { setFilters({ purpose }); bump(); }} />
      <${Select} dense label="Runtime" value=${filters.runtime} options=${RUNTIME_OPTIONS}
        onChange=${(runtime) => { setFilters({ runtime, runtimeId: '', model: '', service: '' }); bump(); }} />
    </${FilterRow}>
    ${t.requests === 0 ? html`<${Card} title="Usage">
      <p class="text-muted text-sm py-6 text-center">No model calls in this range yet — NusaShell records each provider request and agent turn from this version on.</p>
    </${Card}>` : html`
    <div class="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-6 gap-3">
      <${StatCard} label="Requests" value=${fmtCount(t.requests)}
        deltaCur=${t.requests} deltaPrev=${p.requests} sparkValues=${spark('requests')} />
      <${StatCard} label="Tokens" value=${fmtTokens(totalsMetric(t, 'tokens'))}
        deltaCur=${totalsMetric(t, 'tokens')} deltaPrev=${totalsMetric(p, 'tokens')} sparkValues=${spark('tokens')} />
      <${StatCard} label="Cache hit rate" value=${fmtRate(totalsMetric(t, 'cacheHitRate'))}
        deltaCur=${totalsMetric(t, 'cacheHitRate') ?? 0} deltaPrev=${totalsMetric(p, 'cacheHitRate') ?? 0} tone="good"
        sparkValues=${spark('cacheHitRate')} />
      <${StatCard} label="Est. cost" value=${fmtCost(t.costUsd, t.estimatedRequests > 0)}
        sub=${t.pricedRequests < t.requests ? `${fmtCount(t.pricedRequests)} of ${fmtCount(t.requests)} priced` : null}
        deltaCur=${t.costUsd ?? 0} deltaPrev=${p.costUsd ?? 0} sparkValues=${spark('cost')} />
      <${StatCard} label="Error rate" value=${fmtRate(totalsMetric(t, 'errorRate'))}
        deltaCur=${totalsMetric(t, 'errorRate') ?? 0} deltaPrev=${totalsMetric(p, 'errorRate') ?? 0} tone="inverse"
        sparkValues=${spark('errorRate')} />
      <${StatCard} label="Avg latency" value=${fmtMs(t.avgDurationMs)} sub=${`TTFT ${fmtMs(t.avgTtftMs)}`}
        deltaCur=${t.avgDurationMs} deltaPrev=${p.avgDurationMs} tone="inverse" sparkValues=${spark('avgDurationMs')} />
    </div>

    ${t.estimatedRequests > 0 && html`<p class="mt-2 text-xs text-muted">~ marks an estimate at public API prices, not a bill: ${fmtUsdExact(t.estimatedCostUsd)} of this cost. A ChatGPT plan, another subscription, or a model on this machine does not charge it; compare it with what you pay.</p>`}

    <div class="mt-3">
      <${ChartCard} title="Tokens by model" buckets=${u.buckets} labels=${labels} series=${foldSeries(u, 'tokens')} format=${fmtTokens} />
    </div>

    <div class="grid lg:grid-cols-2 gap-3 mt-3">
      <${ChartCard} title="Requests by model" buckets=${u.buckets} labels=${labels} series=${foldSeries(u, 'requests')} format=${fmtCount} />
      <${ChartCard} title="Token breakdown" buckets=${u.buckets} labels=${labels} series=${breakdownSeries(u)} format=${fmtTokens} />
      ${t.pricedRequests === 0
        ? html`<${Card} title="Est. cost by model">
            <p class="text-muted text-sm py-8 text-center">No model in this range has a known price.</p>
          </${Card}>`
        : html`<${ChartCard} title="Est. cost by model" buckets=${u.buckets} labels=${labels} series=${foldSeries(u, 'cost')} format=${fmtUsd} />`}
      <${Card} title="Requests by purpose">
        ${(u.purposes || []).length === 0
          ? html`<p class="text-muted text-sm py-8 text-center">No calls recorded in this range.</p>`
          : html`<div class="flex flex-col gap-2.5 py-1">
            ${(u.purposes || []).map((row) => html`<div key=${row.purpose} class="flex items-center gap-3 text-sm">
              <span class="w-32 shrink-0 truncate">${PURPOSE_LABELS[row.purpose] || row.purpose}</span>
              <span class="flex-1 h-2 rounded-full bg-hover overflow-hidden">
                <span class="block h-full rounded-full" style=${{ width: `${t.requests ? Math.max(1.5, (row.requests / t.requests) * 100) : 0}%`, background: 'var(--accent)' }}></span>
              </span>
              <span class="tabular-nums text-muted text-right">${purposeText(row)}</span>
            </div>`)}
          </div>`}
      </${Card}>
    </div>

    <div class="grid lg:grid-cols-2 gap-3 mt-3">
      <${Card} title="Top models">
        <${TextInput} dense class="mb-2" value=${filters.modelQuery}
          placeholder="Filter models" aria-label="Filter models"
          onInput=${(e) => setModelsQuery(e.target.value)} />
        ${modelsPage.query !== ''
          ? html`<${ModelsFilterRows} onPick=${pickModel} />`
          : (u.models || []).length === 0
            ? html`<p class="text-muted text-sm py-6 text-center">No models recorded in this range.</p>`
            : html`<div class="@container">
              <${ModelTableHead} />
              ${(u.models || []).map((m, i) => html`<${ModelTableRow} key=${modelKey(m)} m=${m} rank=${i + 1} onPick=${pickModel} service=${modelSvc(m)} />`)}
              ${u.modelsOther && html`<${ModelsOtherRow} other=${u.modelsOther} />`}
            </div>`}
      </${Card}>
      <${Card} title="Top threads">
        ${(u.threads || []).length === 0
          ? html`<p class="text-muted text-sm py-6 text-center">No thread activity in this range.</p>`
          : html`<div>
            <div class="grid grid-cols-[minmax(0,1fr)_6rem_5rem_4.6rem] items-baseline gap-x-3 text-2xs text-faint pb-1.5">
              <span>Thread</span><span class="text-right">Tokens</span><span class="text-right">Requests</span><span></span>
            </div>
            ${(u.threads || []).map((th) => html`<div key=${th.conversationId}
              class="grid grid-cols-[minmax(0,1fr)_6rem_5rem_4.6rem] items-baseline gap-x-3 py-1.5 text-sm">
              ${th.deleted
                ? html`<span class="text-faint truncate">Deleted thread <span class="font-mono text-xs">${th.conversationId.slice(0, 8)}</span></span>`
                : html`<a class="text-accent hover:underline truncate" href=${`#/c/${encodeURIComponent(th.conversationId)}`}>${th.title || 'Untitled'}</a>`}
              <span class="tabular-nums text-right">${fmtTokens(totalsMetric(th, 'tokens'))}</span>
              <span class="tabular-nums text-muted text-right">${fmtCount(th.requests)}</span>
              <a class="text-accent hover:underline text-right whitespace-nowrap" href="#/telemetry/requests"
                onClick=${() => setFilters({ conversation: th.conversationId, conversationTitle: th.deleted ? '' : th.title })}>Requests →</a>
            </div>`)}
          </div>`}
      </${Card}>
    </div>`}
  </div>`;
}

// ---------- requests ----------

const fmtTok = (n) => fmtTokens(n || 0);
const fmtLocal = (iso) => {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  try {
    return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' }).format(d);
  } catch { return iso; }
};

function RequestsTab({ onLoaded }) {
  const [, setTick] = useState(0);
  const bump = useCallback(() => setTick((t) => t + 1), []);
  const [rows, setRows] = useState([]);
  const [next, setNext] = useState(null);
  const [status, setStatus] = useState('loading'); // loading | ready | error
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState(null);
  const [expanded, setExpanded] = useState(null);
  const models = useModelOptions([filters.range, filters.runtime, filters.purpose, filters.conversation], { conversation: filters.conversation || undefined });

  const rowsRef = useRef(rows);
  rowsRef.current = rows;
  const load = useCallback((before = null, append = false) => {
    if (append || rowsRef.current.length) setRefreshing(true);
    else setStatus('loading');
    loadCalls(before ? { before, limit: 50 } : { limit: 50 }).then(
      (r) => {
        setRows((cur) => (append ? [...cur, ...(r.calls || [])] : r.calls || []));
        setNext(r.next ?? null);
        setStatus('ready');
        setRefreshing(false);
        onLoaded();
      },
      (e) => {
        setRefreshing(false);
        setError(errorText(e));
        if (!append && !rowsRef.current.length) setStatus('error');
      },
    );
  }, [onLoaded]);
  useEffect(() => {
    setExpanded(null);
    setRows([]);
    setNext(null);
    load(null, false);
  }, [filters.range, filters.runtime, filters.runtimeId, filters.model, filters.service, filters.purpose, filters.status, filters.conversation]);

  if (status === 'error') {
    return html`<div>
      <${FilterRow}><${RangeControl} bump=${bump} /></${FilterRow}>
      <${ErrorBlock} title="Could not load requests" message=${error} onRetry=${() => load(null, false)} />
    </div>`;
  }

  const elapsedScope = (c) => c.runtime === 'agent'
    ? 'ACP agent turn elapsed; includes local tool execution and wait time'
    : 'Harness provider request elapsed';
  const ttftScope = (c) => c.runtime === 'agent'
    ? "Prompt write to the agent's first activity — a tool call counts, not only text"
    : 'Request sent to the first provider stream payload (a unary request records none)';
  const outputBasis = (c) => {
    if (!tokensReported(c)) return 'The provider reported no tokens for this call';
    if (c.runtime !== 'agent') return 'Provider-reported';
    if (c.outputEstimated) return 'Estimated — about four characters per token of the streamed reasoning, tool input, and answer, because the agent reported no usage';
    if (c.output > 0) return 'Provider-reported';
    // Neither a count nor an estimate: the agent reported no usage and streamed
    // nothing, so the zero is an absence, not a measurement.
    return 'Not reported — the turn carried no output count and streamed nothing';
  };
  const speedBasis = (c) => {
    if (!(c.modelMs > 0)) return 'Unmeasured — the model time is unknown, or the agent reported tokens for only part of the turn';
    if (c.runtime !== 'agent') return 'The whole provider request, first-token wait included';
    return `The model worked for ${fmtMs(c.modelMs)} — the turn without its tool runs and owner waits`;
  };
  const head = ['Time', 'Model', 'Thread', 'Purpose', 'Input', 'Cache read', 'Output', 'Cost', 'TTFT', 'Elapsed', 'Speed', 'Status'];
  const detailRow = (c) => {
    const rawTok = (n) => n == null ? 'Not reported' : String(n);
    const fields = [
      ['Elapsed scope', elapsedScope(c)],
      ['TTFT scope', ttftScope(c)],
      ['Output', outputBasis(c)],
      ['Cost', fmtUsdExact(c.costUsd)],
      ['Cost basis', costBasis(c)],
      ...(unitText(c) ? [['Units', unitText(c)]] : []),
      ...(c.resolution ? [['Resolution', c.resolution]] : []),
      ...(c.mediaInput > 0 ? [['Image and audio input', `${fmtTok(c.mediaInput)} tokens`]] : []),
      ['Speed basis', speedBasis(c)],
      ['Stream', c.stream ? 'yes' : 'no'],
      ['Status code', c.statusCode || '—'],
      ['Error kind', c.errorKind || '—'],
      ['Finish reason', c.finishReason || '—'],
      ['Cache write', fmtTok(c.cacheWrite)],
      ['Raw input', rawTok(c.rawUsage?.input)],
      ['Raw cache read', rawTok(c.rawUsage?.cacheRead)],
      ['Raw cache write', rawTok(c.rawUsage?.cacheWrite)],
      ['Raw cache creation input', rawTok(c.rawUsage?.cacheCreationInput)],
      ['Raw output', rawTok(c.rawUsage?.output)],
      ['Raw total', rawTok(c.rawUsage?.total)],
      ['Request bytes', fmtCount(c.requestBytes)],
      ['Messages', fmtCount(c.messages)],
      ['Tools', fmtCount(c.tools)],
      ['Tool schema bytes', fmtCount(c.toolSchemaBytes)],
      ['Runtime', `${RUNTIME_LABELS[c.runtime] || c.runtime} · ${c.runtimeId}`],
      ['Service', serviceLabel(serviceOf(c))],
    ];
    return html`<tr key=${c.id + 'd'}><td colspan="12" class="bg-raised/60 px-4 py-3">
      <div class="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-x-4 gap-y-2 text-xs">
        ${fields.map(([k, v]) => html`<div key=${k}><div class="text-faint">${k}</div><div class="tabular-nums break-words">${v}</div></div>`)}
        <div class="col-span-2 sm:col-span-3 lg:col-span-5"><div class="text-faint">Conversation</div>
          <div class="font-mono text-xs break-all">${c.conversationId || '—'}</div></div>
        ${c.error && html`<div class="col-span-2 sm:col-span-3 lg:col-span-5"><div class="text-faint">Error</div>
          <div class="break-words text-bad">${c.error}</div></div>`}
      </div>
    </td></tr>`;
  };

  return html`<div>
    <${FilterRow}>
      <${RangeControl} bump=${bump} />
      <${ModelSelect} models=${models} bump=${bump} />
      <${Select} dense label="Purpose" value=${filters.purpose} options=${PURPOSE_OPTIONS}
        onChange=${(purpose) => { setFilters({ purpose }); bump(); }} />
      <${Select} dense label="Runtime" value=${filters.runtime} options=${RUNTIME_OPTIONS}
        onChange=${(runtime) => { setFilters({ runtime, runtimeId: '', model: '', service: '' }); bump(); }} />
      <${Select} dense label="Status" value=${filters.status} options=${STATUS_OPTIONS}
        onChange=${(status) => { setFilters({ status }); bump(); }} />
      ${filters.conversation && html`<span class="inline-flex items-center gap-1.5 h-7 pl-2.5 pr-1 rounded-full border border-line text-xs bg-raised">
        ${filters.conversationTitle || 'Thread'}
        <button type="button" aria-label="Clear thread filter" class="rounded-full p-0.5 hover:bg-hover"
          onClick=${() => { setFilters({ conversation: '', conversationTitle: '' }); bump(); }}><${Icon} name="x" size=${12} /></button>
      </span>`}
    </${FilterRow}>
    ${error && status === 'ready' && html`<div class="mb-3"><${ErrorBlock} title="Could not refresh" message=${error} onRetry=${() => { setError(null); load(null, false); }} /></div>`}
    <${Card} title="Model calls" flush=${true} class="overflow-hidden">
      <div role="region" tabindex="0" aria-label="Model call records" class=${cx('overflow-x-auto', refreshing && 'opacity-60')}>
        <table class="w-full text-xs tabular-nums">
          <thead>
            <tr class="border-y border-line text-left text-xs text-faint">
              ${head.map((h) => html`<th key=${h} scope="col" class="sticky top-0 bg-panel font-medium py-2 px-2 whitespace-nowrap">${h}</th>`)}
            </tr>
          </thead>
          <tbody>
            ${status === 'loading' && [0, 1, 2, 3, 4].map((i) => html`<tr key=${i} class="border-b border-line"><td colspan="12" class="px-3 py-2"><div class="skeleton h-4 rounded"></div></td></tr>`)}
            ${rows.map((c) => html`
              <tr key=${c.id} onClick=${() => setExpanded(expanded === c.id ? null : c.id)}
                class=${cx('border-b border-line cursor-pointer hover:bg-hover', expanded === c.id && 'bg-hover')}>
                <td class="py-2 px-2 whitespace-nowrap text-muted">${fmtLocal(c.at)}</td>
                <td class="py-2 px-2 max-w-44"><div class="truncate">${c.model}</div><div class="text-2xs text-faint truncate">${c.runtimeId}</div></td>
                <td class="py-2 px-2 max-w-40">
                  ${!c.conversationId ? '—' : c.deleted
                    ? html`<span class="text-faint">Deleted</span>`
                    : html`<a class="text-accent hover:underline truncate block" href=${`#/c/${encodeURIComponent(c.conversationId)}`} onClick=${(e) => e.stopPropagation()}>${c.title || 'Untitled'}</a>`}
                </td>
                <td class="py-2 px-2 whitespace-nowrap"><span class="text-2xs border border-line rounded-full px-2 py-0.5 whitespace-nowrap">${PURPOSE_LABELS[c.purpose] || c.purpose}</span></td>
                <td class="py-2 px-2 whitespace-nowrap" title=${`${fmtCount(c.input)} input · ${fmtCount(c.cacheRead)} cache read · ${fmtCount(c.cacheWrite)} cache write`}>${tokensReported(c) ? fmtTok((c.input || 0) + (c.cacheRead || 0) + (c.cacheWrite || 0)) : '—'}</td>
                <td class="py-2 px-2 whitespace-nowrap">${tokensReported(c) ? fmtTok(c.cacheRead) : '—'}</td>
                <td class="py-2 px-2 whitespace-nowrap">
                  ${tokensReported(c) ? html`<div>${fmtTok(c.output)}</div>` : !unitText(c) && '—'}
                  ${unitText(c) && html`<div class=${tokensReported(c) ? 'text-2xs text-faint' : ''}>${unitText(c)}</div>`}
                </td>
                <td class="py-2 px-2 whitespace-nowrap" title=${costBasis(c)}>${fmtCost(c.costUsd, c.costEstimated)}</td>
                <td class="py-2 px-2 whitespace-nowrap">${c.ttftMs ? fmtMs(c.ttftMs) : '—'}</td>
                <td class="py-2 px-2 whitespace-nowrap">
                  <div>${fmtMs(c.durationMs)}</div>
                  <div class="text-2xs text-faint">${c.runtime === 'agent' ? 'agent turn' : 'provider request'}</div>
                </td>
                <td class="py-2 px-2 whitespace-nowrap" title=${c.runtime === 'agent'
                  ? 'Output over the turn without its tool runs and owner waits'
                  : c.purpose === 'embedding' || c.purpose === 'rerank'
                    ? 'Input read over the whole request'
                    : 'Provider-reported output over the whole request'}>${speed(c) != null ? `${c.runtime === 'agent' ? '~' : ''}${Math.round(speed(c))} tok/s` : '—'}</td>
                <td class="py-2 px-2 whitespace-nowrap">
                  ${c.failed
                    ? html`<span class="inline-flex items-center gap-1 text-2xs font-medium text-bad border border-bad/30 bg-bad/10 rounded-full px-2 py-0.5">${c.errorKind || 'failed'}</span>`
                    : c.finishReason === 'length'
                      ? html`<span class="text-warn">length</span>`
                      : html`<span class="text-faint">${c.finishReason || 'ok'}</span>`}
                </td>
              </tr>
              ${expanded === c.id && detailRow(c)}`)}
            ${status === 'ready' && rows.length === 0 && html`<tr><td colspan="12" class="px-4 py-10 text-center text-muted text-sm">No model calls match these filters in this range.</td></tr>`}
          </tbody>
        </table>
      </div>
      ${next != null && html`<div class="px-4 py-3 border-t border-line flex justify-center">
        <${Button} onClick=${() => load(next, true)} disabled=${refreshing}>${refreshing ? html`<${Spinner} size=${13} />` : null} Load older</${Button}>
      </div>`}
    </${Card}>
  </div>`;
}

// ---------- guard audit ----------

// guardUnavailable reports whether the audit listing is simply not on this
// server — a route that isn't registered (404) or a service that is off
// (503) — as opposed to a read that failed.
const guardUnavailable = (err) => err?.status === 404 || err?.status === 503;

// ALL_CONTACTS is the picker's pinned first row — picking it clears the
// contact filter.
const ALL_CONTACTS = { value: '', text: 'All contacts' };
const NO_ITEMS = [];

// GuardContactPicker filters the audit by contact. OptionSearch owns the
// popover, the search box, and the windowed rows; this component owns
// every read — one unfiltered page on each open, one page per settled
// (250 ms debounced, trimmed) query. inflight tracks the one request
// still allowed to paint, shown the last settled page; a slower stale
// answer is dropped by the sequence, never painted over a newer page.
function GuardContactPicker({ bump }) {
  const [query, setQuery] = useState('');
  const [result, setResult] = useState({ status: 'idle', items: [] });
  const [known, setKnown] = useState(null); // { id, name } — the last pick or restored-id resolution
  const knownRef = useRef(null);
  const seq = useRef(0);
  const timer = useRef(0);
  const inflight = useRef(null); // { q } — the authorized request still able to paint
  const shown = useRef({ status: 'idle', q: null, items: NO_ITEMS }); // the last settled page

  const invalidate = () => { seq.current++; inflight.current = null; };
  const note = (id, name) => {
    const entry = { id, name };
    knownRef.current = entry;
    setKnown(entry);
  };

  const load = (q) => {
    const my = ++seq.current;
    inflight.current = { q };
    setResult((r) => ({ status: 'loading', items: r.items }));
    api.contacts({ q, limit: 20 }).then((page) => {
      if (my !== seq.current) return;
      inflight.current = null;
      const items = (page.items || []).slice(0, 20);
      setResult({ status: 'ready', items });
      shown.current = { status: 'ready', q, items };
    }).catch(() => {
      if (my !== seq.current) return;
      inflight.current = null;
      setResult((r) => ({ status: 'error', items: r.items }));
      shown.current = { status: 'error', q, items: NO_ITEMS };
    });
  };

  // settleQuery runs when the debounce fires: a still-valid in-flight
  // request already covers the query; a shown page that already belongs
  // to it is restored exactly, never flashed back to loading; anything
  // else reads one page.
  const settleQuery = (q) => {
    if (inflight.current) return;
    const s = shown.current;
    if ((s.status === 'ready' || s.status === 'error') && s.q === q) {
      setResult({ status: s.status, items: s.items });
      return;
    }
    load(q);
  };

  // onOpen always reads one unfiltered page; onClose kills the pending
  // debounce and any in-flight read, so nothing lands after close.
  const onOpen = () => {
    clearTimeout(timer.current);
    setQuery('');
    load('');
  };
  const onClose = () => {
    clearTimeout(timer.current);
    setQuery('');
    invalidate();
  };

  const onQuery = (raw) => {
    const settled = raw.trim();
    setQuery(raw);
    // Only a normalized query that moves off the in-flight target
    // invalidates it — a whitespace-only edit keeps it alive.
    if (inflight.current && settled !== inflight.current.q) invalidate();
    clearTimeout(timer.current);
    timer.current = setTimeout(() => settleQuery(settled), 250);
  };

  const onRetry = () => {
    clearTimeout(timer.current);
    load(query.trim());
  };

  const onPick = (v) => {
    clearTimeout(timer.current);
    invalidate();
    setFilters({ guardContact: v });
    if (v) {
      const name = result.items.find((c) => c.id === v)?.name;
      if (name) note(v, name);
    }
    bump();
  };

  useEffect(() => () => {
    clearTimeout(timer.current);
    invalidate();
  }, []);

  // A restored filter id has no known name: read the record once; a failed
  // read leaves the label on the id itself. knownRef holds only the last
  // resolved id, so page results never restart this.
  useEffect(() => {
    const cid = filters.guardContact;
    if (!cid || knownRef.current?.id === cid) return;
    let alive = true;
    api.contact(cid).then((c) => {
      if (alive) note(cid, c?.name || cid);
    }).catch(() => {
      if (alive) note(cid, cid);
    });
    return () => { alive = false; };
  }, [filters.guardContact]);

  const items = useMemo(
    () => (result.status === 'error' ? NO_ITEMS : result.items.map((c) => ({ value: c.id, text: c.name }))),
    [result.items, result.status],
  );
  const label = filters.guardContact
    ? (known?.id === filters.guardContact ? known.name : filters.guardContact)
    : 'All contacts';

  return html`<div class="min-w-40 max-w-56">
    <${OptionSearch} label="Search contacts" value=${filters.guardContact} text=${label}
      none=${ALL_CONTACTS} items=${items} query=${query} onQuery=${onQuery}
      status=${result.status} onOpen=${onOpen} onClose=${onClose} onPick=${onPick} onRetry=${onRetry}
      placeholder="Search contacts" emptyText="No contacts match." errorText="Could not load contacts." />
  </div>`;
}

// GuardTab is the guard's audit listing (ADR-0015 §4): what the decision
// model was asked, what it answered, and what it cost — plus the owner's
// guard configuration changes recorded beside them. It renders the
// server's record and infers nothing beyond it.
function GuardTab({ onLoaded }) {
  const [, setTick] = useState(0);
  const bump = useCallback(() => setTick((t) => t + 1), []);
  const [rows, setRows] = useState([]);
  const [nextAt, setNextAt] = useState(null);
  const [status, setStatus] = useState('loading'); // loading | ready | error | unavailable
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState(null);

  const rowsRef = useRef(rows);
  rowsRef.current = rows;
  const load = useCallback((before = null, append = false) => {
    if (append || rowsRef.current.length) setRefreshing(true);
    else setStatus('loading');
    loadGuard(before ? { before, limit: 50 } : { limit: 50 }).then(
      (r) => {
        const page = r.decisions || [];
        setRows((cur) => (append ? [...cur, ...page] : page));
        setNextAt(page.length === 50 ? page[page.length - 1].at : null);
        setStatus('ready');
        setRefreshing(false);
        onLoaded();
      },
      (e) => {
        setRefreshing(false);
        setError(errorText(e));
        if (!append && !rowsRef.current.length) setStatus(guardUnavailable(e) ? 'unavailable' : 'error');
      },
    );
  }, [onLoaded]);
  useEffect(() => {
    setRows([]);
    setNextAt(null);
    setError(null);
    load(null, false);
  }, [filters.range, filters.guardContact, filters.guardCheckpoint, filters.guardVerdict]);

  // The model calls behind these decisions live on the requests listing,
  // narrowed to the guard purpose.
  const openGuardCalls = () => { setFilters({ purpose: 'guard' }); location.hash = '#/telemetry/requests'; };

  const head = html`<${FilterRow}>
    <${RangeControl} bump=${bump} />
    <${GuardContactPicker} bump=${bump} />
    <${Select} dense label="Checkpoint" value=${filters.guardCheckpoint} options=${CHECKPOINT_OPTIONS}
      onChange=${(checkpoint) => { setFilters({ guardCheckpoint: checkpoint }); bump(); }} />
    <${Select} dense label="Verdict" value=${filters.guardVerdict} options=${VERDICT_OPTIONS}
      onChange=${(verdict) => { setFilters({ guardVerdict: verdict }); bump(); }} />
  </${FilterRow}>`;

  const action = html`<button type="button" onClick=${openGuardCalls}
    class="inline-flex items-center gap-1 text-xs text-muted hover:text-fg rounded-md px-1.5 py-1 hover:bg-hover">
    <${Icon} name="queue" size=${13} /> Guard model calls →
  </button>`;

  if (status === 'unavailable') {
    return html`<div>
      ${head}
      <${Card} title="Guard decisions" action=${action}>
        <p class="text-sm text-muted py-6 text-center">Guard audit is not available on this server.</p>
      </${Card}>
    </div>`;
  }
  if (status === 'error') {
    return html`<div>
      ${head}
      <${ErrorBlock} title="Could not load guard decisions" message=${error} onRetry=${() => load(null, false)} />
    </div>`;
  }

  const verdictBadge = (d) => {
    const deny = d.decision === 'deny';
    const conf = d.failed ? '' : (typeof d.confidence === 'number' && d.confidence > 0 ? ` · ${d.confidence.toFixed(2)}` : '');
    return html`<span class=${cx('text-2xs px-1.5 py-0.5 rounded border whitespace-nowrap',
      deny ? 'border-bad text-bad' : 'border-ok text-ok')}>${d.decision || '—'}${conf}</span>`;
  };

  // A configuration-change row (#126) is not a decision: it carries the
  // actor, the scope, the checkpoint sets before and after, and whether a
  // guard model was assigned — never a verdict, a reason, or a cost. The
  // contact scope's label is the name the server resolved (scopeName),
  // falling back to the id when the record is gone.
  const checkpointSet = (c) => {
    const on = ['input', 'tool', 'reply'].filter((k) => c[k]);
    return on.length ? on.join(' + ') : 'off';
  };
  const changeRow = (d) => {
    // kind=change rows always carry the change payload — the server
    // projects it as a required object, so it is read as sent.
    const ch = d.change;
    const scope = ch.scopeKind === 'contact' && ch.scopeId
      ? `contact · ${ch.scopeName || ch.scopeId}`
      : [ch.scopeKind, ch.scopeId].filter(Boolean).join(' · ');
    return html`<div key=${d.id} class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 text-sm">
      <span class="text-faint text-xs whitespace-nowrap" title=${d.at}>${fmtLocal(d.at)}</span>
      <span class="text-2xs px-1.5 py-0.5 rounded border border-line text-muted whitespace-nowrap">Configuration change</span>
      <span class="text-muted">${ch.actor}</span>
      <span class="text-faint">${scope}</span>
      <span class="flex-1 min-w-40 text-muted break-words">${checkpointSet(ch.before)} → ${checkpointSet(ch.after)}</span>
      <span class="text-faint text-xs whitespace-nowrap">${ch.guardAssigned ? 'guard model assigned' : 'no guard model assigned'}</span>
    </div>`;
  };
  const decisionRow = (d) => html`<div key=${d.id} class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 text-sm">
    <span class="text-faint text-xs whitespace-nowrap" title=${d.at}>${fmtLocal(d.at)}</span>
    <span class="font-medium max-w-40 truncate">${d.contactName || d.contactId || 'Unknown sender'}</span>
    <span class="text-faint">${d.checkpoint}</span>
    ${verdictBadge(d)}
    ${d.failed && html`<span class="text-2xs text-warn">fail-closed</span>`}
    <span class="flex-1 min-w-40 text-muted break-words">${d.reason || ''}</span>
    <span class="text-faint text-xs whitespace-nowrap">${fmtMs(d.latencyMs)} · in ${fmtCount(d.inputTokens)} · out ${fmtCount(d.outputTokens)}</span>
    ${d.model && html`<span class="text-faint text-xs font-mono">${d.model}</span>`}
  </div>`;

  return html`<div>
    ${head}
    ${error && status === 'ready' && html`<div class="mb-3"><${ErrorBlock} title="Could not refresh" message=${error} onRetry=${() => { setError(null); load(null, false); }} /></div>`}
    <${Card} title="Guard decisions" action=${action} flush=${true}>
      ${status === 'loading'
        ? html`<div class="flex flex-col gap-2 px-4 pb-4">${[0, 1, 2, 3, 4].map((i) => html`<${Skeleton} key=${i} class="h-9" />`)}</div>`
        : html`<div class=${cx('divide-y divide-line', refreshing && 'opacity-60')}>
            ${rows.map((d) => (d.kind === 'change' ? changeRow(d) : decisionRow(d)))}
            ${rows.length === 0 && html`<div class="px-4 py-10 text-center">
              <p class="text-muted text-sm">No guard decisions in this range.</p>
              <p class="text-faint text-xs mt-1">The guard runs on contact turns with a checkpoint on.</p>
            </div>`}
            ${nextAt != null && html`<div class="px-4 py-3 flex justify-center">
              <${Button} onClick=${() => load(nextAt, true)} disabled=${refreshing}>${refreshing ? html`<${Spinner} size=${13} />` : null} Load older</${Button}>
            </div>`}
          </div>`}
    </${Card}>
  </div>`;
}

// ---------- server log ----------

function ServerLogTab({ onLoaded }) {
  const [doc, setDoc] = useState({ status: 'loading' });
  const [level, setLevel] = useState('debug');
  const [qInput, setQInput] = useState('');
  const [q, setQ] = useState('');
  const [follow, setFollow] = useState(false);
  const [expanded, setExpanded] = useState(null);
  const atNewest = useRef(true);

  useEffect(() => {
    const t = setTimeout(() => setQ(qInput.trim()), 300);
    return () => clearTimeout(t);
  }, [qInput]);

  const params = (extra = {}) => {
    const p = { level, limit: 100, ...extra };
    if (q) p.q = q;
    return p;
  };

  const load = useCallback((appendBefore = null) => {
    loadServerLog(params(appendBefore ? { before: appendBefore } : {}))
      .then((r) => {
        setDoc((d) => {
          if (appendBefore && d.status === 'ready') {
            return { ...d, entries: [...d.entries, ...(r.entries || [])], next: r.next ?? null };
          }
          return { status: 'ready', entries: r.entries || [], next: r.next ?? null, counts: r.counts, startedAt: r.startedAt, capacity: r.capacity };
        });
        onLoaded();
      })
      .catch((e) => setDoc((d) => (d.status === 'ready' ? d : { status: 'error', error: errorText(e) })));
  }, [level, q, onLoaded]);

  useEffect(() => {
    atNewest.current = true;
    setExpanded(null);
    setDoc({ status: 'loading' });
    load();
  }, [level, q]);

  // Follow: re-poll the newest page every 3 s while the tab is showing
  // its newest entries, merging anything newer in by seq.
  useEffect(() => {
    if (!follow) return undefined;
    const timer = setInterval(() => {
      if (document.hidden || !atNewest.current) return;
      loadServerLog(params({ limit: 100 })).then((r) => {
        setDoc((d) => {
          if (d.status !== 'ready') return d;
          const seen = new Set(d.entries.map((e) => e.seq));
          const fresh = (r.entries || []).filter((e) => !seen.has(e.seq));
          if (!fresh.length && JSON.stringify(r.counts) === JSON.stringify(d.counts)) return d;
          return { ...d, entries: [...fresh, ...d.entries].slice(0, 1000), next: r.next ?? d.next, counts: r.counts, startedAt: r.startedAt, capacity: r.capacity };
        });
      }).catch(() => {});
    }, 3000);
    return () => clearInterval(timer);
  }, [follow, level, q]);

  const levelBadge = (lv) => {
    const cls = {
      ERROR: 'text-bad border-bad/30 bg-bad/10',
      WARN: 'text-warn border-warn/30 bg-warn/10',
      INFO: 'text-muted border-line',
      DEBUG: 'text-faint border-line',
    }[lv] || 'text-muted border-line';
    return html`<span class=${cx('inline-block text-2xs font-semibold tracking-wide border rounded px-1.5 py-px w-12 text-center', cls)}>${lv}</span>`;
  };

  const counts = doc.counts || { debug: 0, info: 0, warn: 0, error: 0 };
  const chip = (label, n, lv, cls) => html`<button type="button" onClick=${() => setLevel(lv)} aria-pressed=${level === lv}
    class=${cx('inline-flex items-center gap-1.5 h-7 px-2.5 rounded-full border text-xs', level === lv ? 'border-accent text-fg bg-hover' : 'border-line text-muted hover:text-fg', cls)}>
    ${label} <span class="tabular-nums font-medium">${fmtCount(n)}</span></button>`;

  return html`<div>
    <div class="flex flex-wrap items-center gap-2 mb-3">
      ${chip('Errors', counts.error, 'error', 'text-bad')}
      ${chip('Warnings', counts.warn, 'warn', 'text-warn')}
      ${chip('Info', counts.info, 'info')}
      <span class="text-xs text-faint ml-auto">Since ${doc.startedAt ? fmtLocal(doc.startedAt) : '—'} · newest ${(doc.capacity || 5000).toLocaleString('en-US')} lines kept in memory</span>
    </div>
    <form noValidate onSubmit=${(e) => e.preventDefault()} class="flex flex-wrap items-center gap-2 mb-4">
      <div class="inline-flex rounded-lg border border-line p-0.5 gap-0.5" role="group" aria-label="Level">
        ${[['debug', 'All'], ['info', 'Info'], ['warn', 'Warn'], ['error', 'Error']].map(([v, l]) => html`
          <button key=${v} type="button" aria-pressed=${level === v} onClick=${() => setLevel(v)}
            class=${cx('h-7 px-2.5 rounded-md text-xs', level === v ? 'bg-hover text-fg font-medium' : 'text-muted hover:text-fg')}>${l}</button>`)}
      </div>
      <div class="relative min-w-44 flex-1 max-w-xs">
        <span class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint"><${Icon} name="search" size=${14} /></span>
        <${TextInput} value=${qInput} onInput=${(e) => setQInput(e.target.value)} placeholder="Search the log…"
          aria-label="Search the server log"
          class="pl-8 pr-2.5" />
      </div>
      <label class="inline-flex items-center gap-2 text-sm text-muted">
        <${Toggle} checked=${follow} onChange=${setFollow} label="Follow new entries" /> Follow
      </label>
    </form>
    ${doc.status === 'loading' && html`<div class="flex flex-col gap-2">${[0, 1, 2, 3, 4].map((i) => html`<${Skeleton} key=${i} class="h-9" />`)}</div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load the server log" message=${doc.error} onRetry=${() => { setDoc({ status: 'loading' }); load(); }} />`}
    ${doc.status === 'ready' && html`
      <${Card} title="Server log" flush=${true} class="overflow-hidden">
        ${doc.entries.length === 0
          ? html`<p class="text-muted text-sm px-4 py-10 text-center">No log lines match — the server writes here as it runs; lines appear within seconds.</p>`
          : html`<div class="font-mono text-xs">
            ${doc.entries.map((e) => html`
              <div key=${e.seq} class="border-b border-line last:border-b-0">
                <button type="button" onClick=${() => setExpanded(expanded === e.seq ? null : e.seq)}
                  class="w-full flex flex-wrap items-baseline gap-x-2.5 gap-y-1 px-3 py-1.5 text-left hover:bg-hover">
                  <span class="text-faint shrink-0 tabular-nums">${dayTime(e.at)}</span>
                  ${levelBadge(e.level)}
                  <span class="flex-1 basis-44 min-w-0 break-words">${e.message}</span>
                  <span class="flex flex-wrap gap-1 min-w-0 basis-full sm:basis-auto">
                    ${(e.attrs || []).map((a) => html`<span key=${a.key} class="text-2xs text-muted border border-line rounded px-1.5 py-px max-w-56 truncate">
                      <span class="text-faint">${a.key}=</span>${expanded === e.seq ? a.value : (a.value.length > 80 ? a.value.slice(0, 80) + '…' : a.value)}
                    </span>`)}
                  </span>
                </button>
              </div>`)}
          </div>`}
        ${doc.next != null && html`<div class="px-4 py-3 border-t border-line flex justify-center">
          <${Button} onClick=${() => { atNewest.current = false; load(doc.next); }}>Load older</${Button}>
        </div>`}
      </${Card}>`}
  </div>`;
}

// ---------- diagnostics ----------

function DiagnosticsTab({ onLoaded }) {
  const [doc, setDoc] = useState({ status: 'loading' });
  const [kind, setKind] = useState('');
  const [qInput, setQInput] = useState('');
  const [q, setQ] = useState('');
  const [expanded, setExpanded] = useState(null);

  useEffect(() => {
    const t = setTimeout(() => setQ(qInput.trim()), 300);
    return () => clearTimeout(t);
  }, [qInput]);

  const load = useCallback((before = null) => {
    const params = { limit: 100 };
    if (kind) params.kind = kind;
    if (q) params.q = q;
    if (before) params.before = before;
    loadDiagnostics(params).then(
      (r) => {
        setDoc((d) => ({
          status: 'ready',
          entries: before && d.status === 'ready' ? [...d.entries, ...(r.entries || [])] : r.entries || [],
          next: r.next ?? null,
          kinds: (r.kinds && r.kinds.length) ? r.kinds : (d.kinds || []),
        }));
        onLoaded();
      },
      (e) => setDoc((d) => (d.status === 'ready' ? d : { status: 'error', error: errorText(e) })),
    );
  }, [kind, q, onLoaded]);

  useEffect(() => {
    setExpanded(null);
    setDoc({ status: 'loading' });
    load();
  }, [kind, q]);

  const kinds = doc.kinds || [];
  const providerKinds = kinds.filter((k) => k.kind.startsWith('provider.')).length;
  const chip = (label, value, count) => html`<button type="button" onClick=${() => setKind(value)} aria-pressed=${kind === value}
    class=${cx('inline-flex items-center gap-1.5 h-7 px-2.5 rounded-full border text-xs font-mono', kind === value ? 'border-accent text-fg bg-hover' : 'border-line text-muted hover:text-fg')}>
    ${label}${count != null && html`<span class="tabular-nums text-faint">${fmtCount(count)}</span>`}
  </button>`;

  return html`<div>
    <p class="text-muted text-sm mb-3">Provider traffic diagnostics — bodies are never kept.</p>
    <div class="flex flex-wrap items-center gap-1.5 mb-3">
      ${chip('All', '', null)}
      ${kinds.map((k) => chip(k.kind, k.kind, k.count))}
      ${providerKinds >= 2 && chip('provider.*', 'provider.', kinds.filter((k) => k.kind.startsWith('provider.')).reduce((a, k) => a + k.count, 0))}
    </div>
    <form noValidate onSubmit=${(e) => e.preventDefault()} class="mb-4">
      <div class="relative min-w-44 max-w-xs">
        <span class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint"><${Icon} name="search" size=${14} /></span>
        <${TextInput} value=${qInput} onInput=${(e) => setQInput(e.target.value)} placeholder="Search the raw lines…"
          aria-label="Search diagnostics"
          class="pl-8 pr-2.5" />
      </div>
    </form>
    ${doc.status === 'loading' && html`<div class="flex flex-col gap-2">${[0, 1, 2, 3].map((i) => html`<${Skeleton} key=${i} class="h-9" />`)}</div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load diagnostics" message=${doc.error} onRetry=${() => { setDoc({ status: 'loading' }); load(); }} />`}
    ${doc.status === 'ready' && html`
      <${Card} title="Diagnostic log" flush=${true} class="overflow-hidden">
        ${doc.entries.length === 0
          ? html`<p class="text-muted text-sm px-4 py-10 text-center">No diagnostic records match — provider calls write here as they happen.</p>`
          : html`<div class="font-mono text-xs">
            ${doc.entries.map((e, i) => html`
              <div key=${i} class="border-b border-line last:border-b-0">
                <button type="button" onClick=${() => setExpanded(expanded === i ? null : i)}
                  class="w-full flex items-baseline gap-2.5 px-3 py-1.5 text-left hover:bg-hover">
                  <span class="text-faint shrink-0 tabular-nums">${dayTime(e.at)}</span>
                  <span class=${cx('shrink-0 border rounded px-1.5 py-px text-2xs', e.kind.endsWith('.error') ? 'text-bad border-bad/30 bg-bad/10' : 'border-line')}>${e.kind}</span>
                  <span class="truncate flex-1 min-w-0 text-muted">${JSON.stringify(e.data ?? null)}</span>
                </button>
                ${expanded === i && html`<pre class="rawtext mx-3 mb-3">${JSON.stringify(e.data ?? null, null, 2)}</pre>`}
              </div>`)}
          </div>`}
        ${doc.next != null && html`<div class="px-4 py-3 border-t border-line flex justify-center">
          <${Button} onClick=${() => load(doc.next)}>Load older</${Button}>
        </div>`}
      </${Card}>`}
  </div>`;
}

// ---------- cross-thread activity (moved from Settings → Tools) ----------

export function ControlActivity() {
  const s = useStore();
  const [doc, setDoc] = useState({ status: 'loading' });
  const [tool, setTool] = useState('');
  const [outcome, setOutcome] = useState('');
  const [q, setQ] = useState('');
  const load = useCallback(() => {
    setDoc({ status: 'loading' });
    api.controlActivity({ limit: 500 }).then(
      (d) => setDoc({ status: 'ready', entries: d.entries || [] }),
      (e) => setDoc({ status: 'error', error: errorText(e) }));
  }, []);
  useEffect(load, [load]);
  const ms = (v) => v < 1000 ? `${v} ms` : `${(v / 1000).toFixed(1)} s`;

  // Titles the client already knows ride beside the id; ids stand alone otherwise.
  const titleById = useMemo(() => {
    const m = new Map();
    for (const c of s.convs?.items || []) if (c?.id) m.set(c.id, c.title || '');
    return m;
  }, [s.convs?.items]);
  const peer = (id) => {
    const title = titleById.get(id);
    if (title) {
      return html`<span class="inline-flex items-baseline gap-1.5 min-w-0">
        <a class="text-accent hover:underline truncate" href=${'#/c/' + encodeURIComponent(id)} title=${id}>${title}</a>
        <span class="font-mono text-2xs text-faint truncate">${id}</span>
      </span>`;
    }
    return html`<a class="text-accent hover:underline font-mono truncate" href=${'#/c/' + encodeURIComponent(id)} title=${id}>${id}</a>`;
  };

  const entries = doc.entries || [];
  const stats = useMemo(() => {
    const errors = entries.filter((e) => e.outcome === 'error').length;
    const totalMs = entries.reduce((a, e) => a + (e.durationMs || 0), 0);
    const byTool = new Map();
    for (const e of entries) byTool.set(e.tool, (byTool.get(e.tool) || 0) + 1);
    let topTool = null;
    let topCount = 0;
    for (const [name, n] of byTool) if (n > topCount) { topTool = name; topCount = n; }
    return {
      calls: entries.length,
      errors,
      rate: entries.length ? errors / entries.length : null,
      avgMs: entries.length ? totalMs / entries.length : null,
      topTool, topCount, byTool,
    };
  }, [entries]);
  const toolOptions = useMemo(
    () => [{ value: '', text: 'All tools' }, ...[...stats.byTool.entries()].sort((a, b) => b[1] - a[1]).map(([value]) => ({ value, text: value }))],
    [stats.byTool],
  );
  const needle = q.trim().toLowerCase();
  const shown = entries.filter((e) =>
    (!tool || e.tool === tool)
    && (!outcome || e.outcome === outcome)
    && (!needle || [e.caller, e.target, e.tool, titleById.get(e.caller) || '', titleById.get(e.target) || '']
      .some((v) => String(v || '').toLowerCase().includes(needle))));

  const stat = (label, value, sub) => html`<div class="rounded-xl border border-line bg-panel px-4 py-3 min-w-0">
    <div class="text-xs text-faint">${label}</div>
    <div class="text-xl leading-tight font-semibold tabular-nums mt-0.5 truncate">${value}</div>
    ${sub && html`<div class="text-2xs text-faint truncate">${sub}</div>`}
  </div>`;

  return html`<div>
    ${doc.status === 'ready' && html`<div class="grid grid-cols-2 lg:grid-cols-4 gap-3 mb-3">
      ${stat('Calls', fmtCount(stats.calls), null)}
      ${stat('Errors', fmtCount(stats.errors), stats.rate != null ? `${fmtRate(stats.rate)} of calls` : null)}
      ${stat('Avg duration', stats.avgMs != null ? ms(stats.avgMs) : '—', null)}
      ${stat('Most used tool', stats.topTool || '—', stats.topCount ? `${fmtCount(stats.topCount)} calls` : null)}
    </div>`}
    <div class="flex flex-wrap items-center gap-2 mb-3">
      <${Select} dense label="Tool" value=${tool} options=${toolOptions} onChange=${setTool} />
      <${Select} dense label="Outcome" value=${outcome} options=${OUTCOME_OPTIONS} onChange=${setOutcome} />
      <div class="relative min-w-44 flex-1 max-w-xs">
        <span class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint"><${Icon} name="search" size=${14} /></span>
        <${TextInput} value=${q} onInput=${(e) => setQ(e.target.value)} placeholder="Search caller or target…"
          aria-label="Search cross-thread activity"
          class="pl-8 pr-2.5" />
      </div>
      <span class="ml-auto"><${Button} kind="ghost" onClick=${load}>Refresh</${Button}></span>
    </div>
    ${doc.status === 'loading' && html`<div class="skeleton h-32 rounded-xl"></div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load activity" message=${doc.error} onRetry=${load} />`}
    ${doc.status === 'ready' && entries.length === 0 && html`<${Card} title="Cross-thread activity"><p class="text-muted text-sm py-6 text-center">No cross-thread calls yet — they appear when one thread asks another to read or send.</p></${Card}>`}
    ${doc.status === 'ready' && entries.length > 0 && shown.length === 0 && html`<${Card} title="Cross-thread activity"><p class="text-muted text-sm py-6 text-center">No calls match these filters.</p></${Card}>`}
    ${doc.status === 'ready' && shown.length > 0 && html`
      <${Card} title="Cross-thread activity" flush=${true} class="overflow-hidden">
        <div>${shown.map((e, i) => html`<div key=${i} class="flex items-baseline gap-3 px-4 py-2 text-sm ${i ? 'border-t border-line' : ''}">
          <span class="text-faint shrink-0 w-40 truncate" title=${e.at}>${new Date(e.at).toLocaleString()}</span>
          <span class="shrink-0 max-w-56 truncate">${peer(e.caller)}</span>
          <span class="font-mono shrink-0 w-28 truncate" title=${e.tool}>${e.tool}</span>
          <span class="flex-1 truncate text-muted min-w-0">${e.target
            ? e.tool === 'create_project'
              ? html`<span class="font-mono" title=${e.target}>project ${e.target}</span>`
              : peer(e.target)
            : '—'}</span>
          <span class=${cx('shrink-0 w-14 text-right', e.outcome === 'error' ? 'text-bad' : 'text-ok')}>${e.outcome}</span>
          <span class="text-faint shrink-0 w-16 text-right">${ms(e.durationMs)}</span>
        </div>`)}</div>
      </${Card}>`}
  </div>`;
}

function ActivityTab({ onLoaded }) {
  useEffect(() => { onLoaded(); }, [onLoaded]);
  return html`<div>
    <p class="text-muted text-sm mb-4">Conversation tool calls made by threads — metadata only, never message text or arguments.</p>
    <${ControlActivity} />
  </div>`;
}

// ---------- system ----------

function SystemTab({ onLoaded }) {
  const [doc, setDoc] = useState({ status: 'loading' });
  const load = useCallback(() => {
    loadSystem().then(
      (sys) => { setDoc({ status: 'ready', sys }); onLoaded(); },
      (e) => setDoc({ status: 'error', error: errorText(e) }),
    );
  }, [onLoaded]);
  useEffect(load, [load]);

  if (doc.status === 'loading') {
    return html`<div class="grid md:grid-cols-3 gap-3">
      ${[0, 1, 2].map((i) => html`<${Skeleton} key=${i} class="h-52" />`)}
      <${Skeleton} class="h-56 md:col-span-3" />
    </div>`;
  }
  if (doc.status === 'error') {
    return html`<${ErrorBlock} title="Could not load the system snapshot" message=${doc.error} onRetry=${load} />`;
  }
  const sys = doc.sys;
  const row = (k, v, mono = false) => html`<div class="flex items-baseline justify-between gap-3 py-1 text-sm">
    <span class="text-faint">${k}</span><span class=${mono ? 'font-mono text-xs tabular-nums text-right break-all' : 'tabular-nums'}>${v}</span>
  </div>`;
  const parts = sys.storage || [];
  const segments = [];
  let otherBytes = 0;
  let otherFiles = 0;
  for (const p of parts) {
    if (p.name === 'other') { otherBytes += p.bytes; otherFiles += p.files; }
    else if (segments.length < 7) segments.push(p);
    else { otherBytes += p.bytes; otherFiles += p.files; }
  }
  if (otherBytes > 0 || otherFiles > 0) segments.push({ name: 'Other', bytes: otherBytes, files: otherFiles });
  const total = sys.storageTotal || parts.reduce((a, p) => a + p.bytes, 0);

  return html`<div class="flex flex-col gap-3">
    <div class="grid md:grid-cols-3 gap-3">
      <${Card} title="Process">
        ${row('Version', sys.version || '—')}
        ${row('Uptime', fmtUptime(sys.uptimeSec))}
        ${row('Started at', sys.startedAt ? `${fmtLocal(sys.startedAt)} (${relTime(sys.startedAt)} ago)` : '—')}
        ${row('PID', sys.pid)}
        ${row('Go version', sys.goVersion)}
        ${row('OS / Arch', `${sys.os} · ${sys.arch}`)}
      </${Card}>
      <${Card} title="Memory">
        ${row('Heap in use', fmtBytes(sys.heapInuse))}
        ${row('Heap alloc', fmtBytes(sys.heapAlloc))}
        ${row('System', fmtBytes(sys.sys))}
        ${row('GC runs', fmtCount(sys.numGc))}
        ${row('Last GC', sys.lastGc ? `${relTime(sys.lastGc)} ago` : '—')}
        ${row('Total pause', fmtMs(sys.pauseTotalMs))}
      </${Card}>
      <${Card} title="Goroutines">
        <div class="text-xl leading-tight font-semibold tabular-nums pt-2">${fmtCount(sys.goroutines)}</div>
        <p class="text-xs text-faint mt-1">Go routines running in this process right now.</p>
      </${Card}>
    </div>
    <${Card} title="Storage"
      action=${html`<span class="text-xs text-faint">Measured ${sys.measuredAt ? clockTime(sys.measuredAt) : '—'} · cached up to 60 s</span>`}>
      <div class="flex items-baseline gap-3 flex-wrap">
        <span class="text-xl font-semibold tabular-nums">${fmtBytes(total)}</span>
        <span class="font-mono text-xs text-muted break-all">${sys.storageDir}</span>
        <${Button} kind="ghost" onClick=${async () => { try { await navigator.clipboard.writeText(sys.storageDir || ''); } catch {} }}>
          <${Icon} name="copy" size=${13} /> Copy
        </${Button}>
      </div>
      ${parts.length === 0
        ? html`<p class="text-muted text-sm py-6">Nothing measured under the storage dir yet.</p>`
        : html`
        <div class="flex gap-[2px] h-3.5 rounded-full overflow-hidden mt-3" role="img" aria-label=${`Storage by part, ${fmtBytes(total)} total`}>
          ${segments.map((p, i) => html`<div key=${p.name} title=${`${p.name} · ${fmtBytes(p.bytes)}`}
            style=${{ flexGrow: Math.max(p.bytes, 1), flexBasis: 0, background: p.name === 'Other' ? 'var(--series-other)' : seriesVar(i + 1) }}></div>`)}
        </div>
        <div class="mt-3 flex flex-col">
          ${segments.map((p, i) => html`<div key=${p.name} class="flex items-center gap-2.5 py-1 text-sm">
            <span class="size-2 rounded-sm shrink-0" style=${{ background: p.name === 'Other' ? 'var(--series-other)' : seriesVar(i + 1) }}></span>
            <span class="font-medium truncate">${p.name}</span>
            <span class="ml-auto tabular-nums">${fmtBytes(p.bytes)}</span>
            <span class="tabular-nums text-faint w-16 text-right">${fmtCount(p.files)} files</span>
            <span class="tabular-nums text-muted w-14 text-right">${total ? ((p.bytes / total) * 100).toFixed(1) + '%' : '—'}</span>
          </div>`)}
        </div>`}
    </${Card}>
  </div>`;
}
