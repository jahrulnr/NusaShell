// The catalog of plugins that are not installed yet: what a marketplace's
// Browse and the page's own search show. The server searches, filters, and
// pages; this holds the pages the owner asked for and the filters beside them.
import { html, useEffect, useReducer, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api } from '../lib/api.js';
import { createPagedCollection } from '../lib/paged.js';
import { useFreshness } from '../lib/freshness.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, Disclosure, ErrorBlock, ExternalLink, Select, TextInput, fmtTokens } from './ui.js';

const arr = (x) => Array.isArray(x) ? x : [];
const PAGE = 50;
const SEARCH_WAIT = 200;
// A registry is asked over the internet, a page of it at a time.
const REGISTRY_PAGE = 25;
const REGISTRY_WAIT = 400;
const TIERS = { official: 'Official', verified: 'Verified', community: 'Community' };
const words = (key) => key.charAt(0).toUpperCase() + key.slice(1).replaceAll('_', ' ').replaceAll('-', ' ');
// Two publishers of a registry may use one name, so its rows go by reference.
export const entryKey = (e) => e.marketplace + ':' + (e.ref || e.name);

// kept holds each marketplace's filters while the page is away, beside the
// rows createPagedCollection keeps.
const kept = new Map();
const NO_FILTERS = { text: '', category: '', tier: '', all: false };
const NO_REGISTRY_FILTERS = { text: '', kind: 'plugin', category: '', all: false };

// useEntries reads one catalog query page by page. The counts beside the rows
// (total, hidden, categories, tiers) are the newest answer's. live is a
// registry's list: it tells where the next page starts, not how many there are.
function useEntries({ marketplace = '', uninstalled = false, live = false }, filters) {
  const [, redraw] = useReducer((n) => n + 1, 0);
  const coll = useRef(null);
  if (!coll.current) {
    const entry = { facts: null };
    entry.ctl = createPagedCollection({
      key: `plugin-entries:${marketplace}:${uninstalled}`,
      paging: live ? 'cursor' : 'offset',
      pageSize: live ? REGISTRY_PAGE : PAGE,
      keyOf: entryKey,
      fetchPage: async ({ offset, cursor, limit, params, signal }) => {
        const r = await api.pluginEntries({ marketplace, uninstalled: uninstalled || '', ...params, all: params?.all || '', offset, cursor, limit, signal });
        if (!signal.aborted) entry.facts = r;
        const items = arr(r.data);
        if (live) return { items, hasMore: !!r.next, nextCursor: r.next };
        return { items, hasMore: offset + items.length < (r.total || 0) };
      },
    });
    coll.current = entry;
  }
  const { ctl } = coll.current;
  useEffect(() => ctl.subscribe(redraw), []);
  const key = JSON.stringify(filters);
  const first = useRef(true);
  useEffect(() => {
    const same = JSON.stringify(ctl.getState().params) === key;
    // Typing waits for a pause; a first look and a picked filter do not.
    const wait = first.current || ctl.getState().params?.q === filters.q ? 0 : live ? REGISTRY_WAIT : SEARCH_WAIT;
    first.current = false;
    const timer = setTimeout(() => { void (same ? ctl.refreshHead(true) : ctl.loadFirst(filters)); }, wait);
    return () => clearTimeout(timer);
  }, [key]);
  useFreshness(['plugin'], () => { if (ctl.getState().params) void ctl.reload(); });
  return { ...ctl.getState(), facts: coll.current.facts, more: () => void ctl.loadNext(), retry: () => void ctl.loadFirst(filters) };
}

// Catalog lists one marketplace (market) or, for the page's search, every one.
// query is the page's own search text; without it the list brings its own box.
// empty is what stands in when nothing at all matches.
export function Catalog({ market, query, renderRow, empty }) {
  const own = query === undefined;
  const [filters, setFilters] = useState(() => (own && kept.get(market.name)) || NO_FILTERS);
  const { text, category, tier, all } = filters;
  const set = (change) => {
    const next = { ...filters, ...change };
    setFilters(next);
    if (own) kept.set(market.name, next);
  };
  const list = useEntries({ marketplace: market?.name || '', uninstalled: !own }, { q: (own ? text : query).trim(), category, tier, all });
  const facts = list.facts;
  const categories = Object.entries(facts?.categories || {}).sort(([a], [b]) => a.localeCompare(b));
  const tiers = Object.keys(TIERS).filter((k) => facts?.tiers?.[k]);
  const loading = list.status === 'loading' || (!facts && list.status !== 'error');
  const hidden = facts?.hidden || 0;
  const filtered = !!(category || tier);
  return html`<div>
    ${own && html`<${TextInput} class="mb-3" type="search" aria-label=${`Search ${market.name}`} placeholder=${`Search ${market.total || 0} plugins`} value=${text} onInput=${(e) => set({ text: e.target.value })} />`}
    ${(categories.length > 1 || tiers.length > 1 || filtered || hidden > 0 || all) && html`<div class="mb-3 grid grid-cols-2 sm:flex sm:flex-wrap items-center gap-x-4 gap-y-2 text-sm text-muted">
      ${(categories.length > 1 || category) && html`<${Select} class="min-w-0 sm:w-44" dense label="Category" value=${category} onChange=${(v) => set({ category: v })}
        options=${[{ value: '', text: 'All categories' }, ...categories.map(([k, n]) => ({ value: k, text: `${words(k)} (${n})` }))]} />`}
      ${(tiers.length > 1 || tier) && html`<${Select} class="min-w-0 sm:w-44" dense label="Review level" value=${tier} onChange=${(v) => set({ tier: v })}
        options=${[{ value: '', text: 'All review levels' }, ...Object.keys(TIERS).filter((k) => facts?.tiers?.[k] || k === tier).map((k) => ({ value: k, text: `${TIERS[k]} (${facts?.tiers?.[k] || 0})` }))]} />`}
      ${(hidden > 0 || all) && html`<div class="col-span-2"><${Checkbox} checked=${all} onChange=${(v) => set({ all: v })}>${all ? 'Show plugins that cannot run here' : `Show ${hidden} that cannot run here`}</${Checkbox}></div>`}
    </div>`}
    ${list.status === 'error' && !list.rows.length ? html`<${ErrorBlock} title="Could not load the plugins" message=${list.error} onRetry=${list.retry} />`
      : loading && !list.rows.length ? html`<div class="flex flex-col gap-2">${[64, 64, 64].map((h, i) => html`<div key=${i} class="skeleton rounded-xl" style=${`height:${h}px`}></div>`)}</div>`
      : !list.rows.length ? (hidden > 0 || filtered
        ? html`<p class="text-sm text-muted">${hidden > 0 ? `${hidden} match${hidden === 1 ? 'es' : ''}, but ${hidden === 1 ? 'it' : 'none of them'} can${hidden === 1 ? 'not' : ''} run in NusaShell.` : 'No plugins match these filters.'}</p>`
        : empty || html`<p class="text-sm text-muted">No plugins match.</p>`)
      : html`
        ${!own && facts && html`<div class="mb-3 text-xs text-muted">${facts.total} plugin${facts.total === 1 ? '' : 's'} to install</div>`}
        <div class="flex flex-col gap-2">${list.rows.map(renderRow)}</div>
        ${list.status === 'error' && html`<p class="mt-2 text-xs text-bad" role="alert">${list.error}</p>`}
        ${list.hasMore && html`<div class="mt-3"><${Button} busy=${list.status === 'more'} onClick=${list.more}>Show ${facts ? Math.min(PAGE, facts.total - list.rows.length) : PAGE} more</${Button}></div>`}`}
  </div>`;
}

const KINDS = [['plugin', 'Plugins'], ['skill', 'Skills']];

// RegistryCatalog lists a registry, which answers every search itself: there is
// no total, and a page's checks can take a few seconds. query is the page's own
// search text; without it the list brings its own box.
export function RegistryCatalog({ market, query, renderRow }) {
  const own = query === undefined;
  const [filters, setFilters] = useState(() => (own && kept.get(market.name)) || NO_REGISTRY_FILTERS);
  const { text, kind, category, all } = filters;
  const set = (change) => {
    const next = { ...filters, ...change };
    setFilters(next);
    if (own) kept.set(market.name, next);
  };
  const plugins = kind === 'plugin';
  const noun = plugins ? 'plugins' : 'skills';
  const list = useEntries({ marketplace: market.name, uninstalled: !own, live: true }, { q: (own ? text : query).trim(), kind, category, all: plugins && all });
  const facts = list.facts;
  const choices = arr(facts?.choices);
  const hidden = facts?.hidden || 0;
  const loading = list.status === 'loading' || (!facts && list.status !== 'error');
  return html`<div>
    ${own && html`<${TextInput} class="mb-3" type="search" aria-label=${`Search ${market.name}`} placeholder=${`Search ${noun}`} value=${text} onInput=${(e) => set({ text: e.target.value })} />`}
    <div class="mb-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-sm text-muted">
      <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Kind">
        ${KINDS.map(([k, label]) => html`<button key=${k} type="button" role="radio" aria-checked=${kind === k} class=${cx('px-2.5 h-7 rounded-md text-xs', kind === k ? 'bg-panel text-fg font-medium shadow-sm' : 'text-muted hover:text-fg')}
          onClick=${() => { if (kind !== k) set({ kind: k, category: '' }); }}>${label}</button>`)}
      </div>
      ${(choices.length > 1 || category) && html`<${Select} class="min-w-0 w-44" dense label="Category" value=${category} onChange=${(v) => set({ category: v })}
        options=${[{ value: '', text: 'All categories' }, ...choices.map((c) => ({ value: c.key, text: c.title }))]} />`}
      ${plugins && html`<${Checkbox} checked=${all} onChange=${(v) => set({ all: v })}>Show plugins made only for OpenClaw</${Checkbox}>`}
    </div>
    ${plugins && !all && own && !text.trim() && html`<p class="mb-3 text-xs text-faint">These are ClawHub's ready-made bundles. A plugin made for OpenClaw that also runs here shows up when you search.</p>`}
    ${list.status === 'error' && !list.rows.length ? html`<${ErrorBlock} title=${`Could not load the ${noun}`} message=${list.error} onRetry=${list.retry} />`
      : loading && !list.rows.length ? html`<div class="flex flex-col gap-2" aria-busy="true">${[64, 64, 64].map((h, i) => html`<div key=${i} class="skeleton rounded-xl" style=${`height:${h}px`}></div>`)}</div>`
      : html`
        ${!list.rows.length && !list.hasMore && html`<p class="text-sm text-muted">${hidden > 0
          ? `${hidden} match${hidden === 1 ? 'es' : ''}, but ${hidden === 1 ? 'it is' : 'all of them are'} made only for OpenClaw.` : `No ${own ? '' : 'other '}${noun} match.`}</p>`}
        <div class="flex flex-col gap-2">${list.rows.map(renderRow)}</div>
        ${list.status === 'error' && html`<p class="mt-2 text-xs text-bad" role="alert">${list.error}</p>`}
        ${list.hasMore && html`<div class="mt-3"><${Button} busy=${list.status === 'more'} onClick=${list.more}>Show more</${Button}></div>`}`}
  </div>`;
}

// SCAN words a registry's security scan. Only a clean one is calm: a missing or
// unfinished scan says nothing good about a package.
export const SCAN = {
  clean: { tag: 'Scan: clean', line: 'found nothing wrong with this version.', cls: 'bg-ok/10 text-ok' },
  review: { tag: 'Scan: needs a look', line: 'found something to look at in this version.', cls: 'bg-warn/10 text-warn' },
  malicious: { tag: 'Scan: malicious', line: 'calls this version malicious.', cls: 'bg-bad/10 text-bad' },
  none: { tag: 'No scan yet', line: 'has no finished result for this version.', cls: 'bg-warn/10 text-warn' },
};
export const scanWords = (scan) => SCAN[scan?.verdict] || SCAN.none;

// EntryRow is one plugin of the catalog. What the catalog says about it in
// full, and its warnings, open in place: the owner reads them before Install.
export function EntryRow({ entry, origin, children }) {
  const title = entry.title || entry.name;
  const notes = arr(entry.notes);
  const long = (entry.description || '').length > 160;
  const tier = entry.tier && entry.tier !== 'community' ? TIERS[entry.tier] : '';
  return html`<div class="rounded-xl border border-line bg-panel p-3 flex flex-col sm:flex-row gap-3 items-start">
    <div class="flex-1 min-w-0">
      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="font-medium text-sm">${title}</span>
        ${entry.publisher && html`<span class="text-2xs text-faint">by ${entry.publisher}</span>`}
        ${tier && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-ok/10 text-ok">${tier}</span>`}
        ${entry.category && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-muted">${entry.category}</span>`}
        ${entry.version && html`<span class="text-xs text-faint font-mono">${entry.version}</span>`}
        ${entry.scan && html`<span class=${cx('text-2xs px-1.5 py-0.5 rounded', scanWords(entry.scan).cls)}>${scanWords(entry.scan).tag}</span>`}
        ${origin && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-faint">${origin}</span>`}
      </div>
      ${entry.description && html`<p class="text-xs text-muted mt-1 line-clamp-2">${entry.description}</p>`}
      ${entry.ref && (entry.homepage || entry.downloads > 0) && html`<p class="text-xs text-faint mt-1 flex flex-wrap gap-x-3">
        ${entry.downloads > 0 && html`<span>${fmtTokens(entry.downloads)} download${entry.downloads === 1 ? '' : 's'}</span>`}
        ${entry.homepage && html`<${ExternalLink} href=${entry.homepage} rel="noreferrer" class="text-accent hover:underline">Open on ClawHub</${ExternalLink}>`}
      </p>`}
      ${!entry.installable && entry.reason && html`<p class="text-xs text-warn mt-1">${entry.reason}</p>`}
      ${entry.installable && entry.unchecked && html`<p class="text-xs text-faint mt-1">Not checked yet. NusaShell looks whether it can run this plugin before it installs anything.</p>`}
      ${entry.limit && html`<${CatalogLimit} text=${entry.limit} class="mt-1 text-xs" />`}
      ${arr(entry.missing).map((m) => html`<p key=${m.name} class="mt-1 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px shrink-0" /><span>${m.hint || m.name}</span></p>`)}
      ${(long || notes.length > 0) && html`<${Disclosure} class="mt-1.5" label=${notes.length ? `Details and ${notes.length} warning${notes.length === 1 ? '' : 's'}` : 'Details'}>
        <div class="mt-1.5 flex flex-col gap-2 text-xs text-muted">
          ${long && html`<p class="whitespace-pre-line break-words">${entry.description}</p>`}
          <${CatalogNotes} notes=${notes} />
          ${!entry.ref && entry.homepage && html`<p><${ExternalLink} href=${entry.homepage} rel="noreferrer" class="text-accent hover:underline">About this plugin</${ExternalLink}></p>`}
        </div>
      </${Disclosure}>`}
    </div>
    ${children}
  </div>`;
}

// CatalogLimit says what of a plugin that can be installed will not work here.
export function CatalogLimit({ text, class: cls = '' }) {
  return html`<p class=${cx('text-warn flex gap-1.5', cls)}><${Icon} name="alert" size=${14} class="mt-px shrink-0" /><span>${text}</span></p>`;
}

// CatalogNotes are a catalog's own warnings about one plugin, in its words.
export function CatalogNotes({ notes, class: cls = '' }) {
  if (!arr(notes).length) return null;
  return html`<ul class=${cx('flex flex-col gap-1 pl-4 list-disc break-words', cls)}>${notes.map((n) => html`<li key=${n}>${n}</li>`)}</ul>`;
}
