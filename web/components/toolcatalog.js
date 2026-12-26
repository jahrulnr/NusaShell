// The Tool catalog tab of Settings → Tools: every registered tool, grouped by
// the MCP server that provides it. A group opens on a click and shows its rows
// fifty at a time; a search opens the groups that hold a match.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { searchItems } from '../lib/search.js';
import { Icon } from './icons.js';
import { cx, Button, Card, EmptyState, ErrorBlock, TabIntro, TextInput } from './ui.js';

const PAGE = 50;
const toolText = (x) => x.name + ' ' + (x.description || '');
const groupLabel = (g) => (g.external ? g.server : g.server ? g.server.charAt(0).toUpperCase() + g.server.slice(1) : 'NusaShell');

// NusaShell's own tools first, then its built-in servers, then the owner's.
const rank = (g) => (g.external ? 2 : g.server ? 1 : 0);

// toolGroups keeps the order tools come in, so a search's best match leads
// its group.
export function toolGroups(tools) {
  const groups = new Map();
  for (const x of tools) {
    const key = (x.external ? 'external:' : 'built-in:') + (x.server || '');
    if (!groups.has(key)) groups.set(key, { key, server: x.server || '', external: !!x.external, tools: [] });
    groups.get(key).tools.push(x);
  }
  return [...groups.values()].sort((a, b) => rank(a) - rank(b) || a.server.localeCompare(b.server));
}

// What the owner left here comes back with the page: the tools read last, the
// search, and the open groups. shown is how many rows a group mounts.
const kept = { tools: null, query: '', groups: {}, shown: {}, tool: null };

function ToolRow({ tool, open, onToggle }) {
  return html`<div>
    <button type="button" onClick=${onToggle} aria-expanded=${open} class="w-full px-4 py-2.5 text-left hover:bg-hover">
      <span class="flex items-center gap-2">
        <span class="font-mono text-sm break-all">${tool.name}</span>
        ${tool.permission === 'system' && html`<span class="shrink-0 text-2xs text-faint border border-line rounded px-1.5">App only</span>`}
        ${!tool.enabled && html`<span class="shrink-0 text-2xs text-faint border border-line rounded px-1.5">Off</span>`}
      </span>
      ${!open && tool.description && html`<span class="block mt-0.5 text-xs text-muted truncate">${tool.description}</span>`}
    </button>
    ${open && html`<div class="px-4 pt-1.5 pb-3 flex flex-col gap-2">
      ${tool.description && html`<p class="text-sm text-muted whitespace-pre-wrap break-words">${tool.description}</p>`}
      ${tool.parameters && html`<pre class="rawtext" aria-label="Parameters">${JSON.stringify(tool.parameters, null, 2)}</pre>`}
    </div>`}
  </div>`;
}

export function ToolCatalog() {
  const [view, setView] = useState(kept);
  const [read, setRead] = useState({ status: kept.tools ? 'ready' : 'loading' });
  const change = (patch) => { Object.assign(kept, patch); setView({ ...kept }); };
  const seq = useRef(0);
  const run = (quiet) => {
    const mine = ++seq.current;
    if (!quiet && !kept.tools) setRead({ status: 'loading' });
    api.tools().then((r) => {
      if (mine !== seq.current) return;
      change({ tools: r.data || [] });
      setRead({ status: 'ready' });
    }, (e) => {
      if (mine !== seq.current) return;
      // A quiet failure keeps the held catalog; only a bare read errors.
      setRead((rd) => (quiet && kept.tools ? rd : { status: 'error', error: errorText(e), notFound: e.status === 404 }));
    });
  };
  const load = () => run(false);
  useEffect(load, []);
  // Tools come from agents, MCP servers, providers, and settings — any of
  // those changing elsewhere re-reads the catalog quietly. The search, open
  // groups, and expanded rows live in `kept`, untouched by the answer.
  useFreshness(['agent', 'mcp-server', 'provider', 'setting'], () => run(true));
  const { tools, query } = view;
  const searching = !!query.trim();
  const groups = useMemo(() => toolGroups(searching ? searchItems(tools, query, { text: toolText }) : tools || []), [tools, query]);
  const shownOf = (g) => view.shown[g.key] || PAGE;

  return html`<div>
    <${TabIntro} desc="Every tool a model can call in a new thread. A tool’s input and output show in the transcript." />
    ${read.status === 'error' && html`<${ErrorBlock} class="mb-3" title=${read.notFound ? 'No tool catalog' : tools ? 'Could not refresh the tools' : 'Could not load tools'}
      message=${read.error} onRetry=${read.notFound ? null : load} />`}
    ${read.status === 'loading' && html`<div class="flex flex-col gap-2" aria-busy="true">
      <div class="skeleton h-8 rounded-lg mb-2"></div>${[1, 2, 3, 4].map((i) => html`<div key=${i} class="skeleton h-12 rounded-xl"></div>`)}</div>`}
    ${tools && !tools.length && html`<${EmptyState} title="No tools are registered" />`}
    ${tools && tools.length > 0 && html`
      <div class="relative mb-4">
        <span class="absolute left-2.5 top-2 text-faint pointer-events-none"><${Icon} name="search" size=${15} /></span>
        <${TextInput} class="pl-8" type="search" aria-label="Search tools" placeholder="Search tools" value=${query}
          onInput=${(e) => change({ query: e.target.value, shown: {} })} />
      </div>
      ${searching && !groups.length && html`<${EmptyState} title=${`No tools match “${query.trim()}”`} />`}
      <div class="flex flex-col gap-2">${groups.map((g) => {
        const open = searching || !!view.groups[g.key];
        const rows = open ? g.tools.slice(0, shownOf(g)) : [];
        const left = g.tools.length - rows.length;
        const head = html`
          <span class="text-sm font-medium truncate">${groupLabel(g)}</span>
          ${g.external && html`<span class="shrink-0 text-2xs text-faint border border-line rounded px-1.5">Added by you</span>`}
          <span class="flex-1"></span>
          <span class="shrink-0 text-xs text-muted">${g.tools.length} tool${g.tools.length === 1 ? '' : 's'}</span>`;
        return html`<${Card} key=${g.key} class="overflow-hidden">
          ${searching ? html`<div class="flex items-center gap-2 px-4 h-11">${head}</div>`
            : html`<button type="button" aria-expanded=${open} class="w-full flex items-center gap-2 px-4 h-11 text-left hover:bg-hover"
              onClick=${() => change({ groups: { ...view.groups, [g.key]: !open } })}>
              <${Icon} name="chevronRight" size=${14} class=${cx('shrink-0 text-muted transition-transform', open && 'rotate-90')} />${head}</button>`}
          ${rows.map((x) => html`<${ToolRow} key=${x.name} tool=${x} open=${view.tool === x.name}
            onToggle=${() => change({ tool: view.tool === x.name ? null : x.name })} />`)}
          ${open && left > 0 && html`<div class="p-2 text-center"><${Button} kind="ghost"
            onClick=${() => change({ shown: { ...view.shown, [g.key]: shownOf(g) + PAGE } })}>Show ${Math.min(PAGE, left)} more</${Button}></div>`}
        </${Card}>`;
      })}</div>`}
  </div>`;
}
