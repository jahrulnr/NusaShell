// The composer's reference picker: "@" offers threads and projects from
// what is loaded, "#" offers board tickets, and "/" offers the room's
// command catalog (native commands first, then its agent's) beside the
// server's file, folder, skill, MCP, browser-tab, memory and automation
// matches grouped into tabs.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { placeParams } from '../lib/place.js';
import { slug, KIND_LABEL } from '../lib/references.js';
import { tabLabel } from '../lib/browsertabs.js';
import { Icon } from './icons.js';
import { cx, Spinner } from './ui.js';

const KIND_ICON = { file: 'file', folder: 'folder', skill: 'spark', mcp: 'plug', command: 'slash', conversation: 'message', project: 'layers', browser_tab: 'globe', memory: 'layers', automation: 'clock', ticket: 'task' };

// SLASH_TABS is the "/" picker's fixed tab order and labels — the web's
// display order only; inside a tab the server's kind order stands. Commands
// is the room's catalog, not a server kind; Files groups folder and file.
const SLASH_TABS = [
  { key: 'commands', label: 'Commands' },
  { key: 'skills', label: 'Skills', kinds: ['skill'] },
  { key: 'mcp', label: 'MCP', kinds: ['mcp'] },
  { key: 'browser', label: 'Browser tabs', kinds: ['browser_tab'] },
  { key: 'memory', label: 'Memory', kinds: ['memory'] },
  { key: 'automations', label: 'Automations', kinds: ['automation'] },
  { key: 'files', label: 'Files', kinds: ['folder', 'file'] },
];

// PER_KIND mirrors the server's per-kind candidate cap: a tab holding that
// many rows of one kind may be the one the truncated flag is about.
const PER_KIND = 25;

// The tab the owner last picked on "/", kept for the session — module state
// survives the composer remounting; a reload forgets it.
let slashTab = '';

// stepSlashTab walks the tab strip for the arrow keys, wrapping at the ends.
export function stepSlashTab(tabs, from, step) {
  const i = tabs.findIndex((t) => t.key === from);
  const at = (((i < 0 ? 0 : i) + step) % tabs.length + tabs.length) % tabs.length;
  return tabs[at]?.key || '';
}

function mentionChoices(query, currentId) {
  const q = (query || '').toLowerCase();
  const rooms = state.convs.items
    .filter((c) => c.label && c.id !== currentId)
    .filter((c) => !q || c.label.toLowerCase().startsWith(q) || String(c.title || '').toLowerCase().includes(q))
    .slice(0, 8)
    .map((c) => ({ kind: 'conversation', id: c.id, name: c.label, detail: c.title || 'Untitled' }));
  const projects = state.projects.items
    .filter((p) => p.name && (!q || p.name.toLowerCase().includes(q) || slug(p.name).startsWith(q)))
    .slice(0, 4)
    .map((p) => ({ kind: 'project', id: p.id, name: slug(p.name), detail: p.name }));
  return [...rooms, ...projects];
}

// ticketRow folds the "/" answer's ticket shape into the one a board drag
// carries: the server names the row {name: title, detail: "#12"}, the drag
// {name: "#12", detail: title} — every ticket candidate reads the same.
const ticketRow = (c) => ({ ...c, name: c.detail || '', detail: c.name || '' });

// useReferenceChoices lists what the trigger at the caret can select.
// commands are the room's catalog rows (lib/commands.js), already ordered
// native first with their source and availability. For "/" it answers
// {items, message, loading, tabs, tab, setTab}: items/message/loading
// describe the active tab, tabs the strip, setTab the owner's pick.
export function useReferenceChoices(r, trigger, commands) {
  const [search, setSearch] = useState({ key: '', items: [], status: 'idle' });
  const [, setTabTick] = useState(0);
  // A draft not started yet has no conversation id: its browser id is the one
  // its first send will carry, and only the browser_tab rows read it.
  const place = { ...placeParams(r), ...(!r.id && r.draftBrowserId ? { browserId: r.draftBrowserId } : {}) };
  const key = trigger && trigger.prefix !== '@' ? JSON.stringify([trigger.prefix, place, trigger.query]) : '';
  const ctl = useRef(null);
  useEffect(() => {
    ctl.current?.abort();
    if (!key) { setSearch({ key: '', items: [], status: 'idle' }); return; }
    setSearch({ key, items: [], status: 'loading' });
    const c = new AbortController();
    ctl.current = c;
    const t = setTimeout(async () => {
      try {
        // "/" asks for the default kinds — the server's set already excludes
        // ticket; "#" narrows to tickets alone.
        const kinds = trigger.prefix === '#' ? 'ticket' : '';
        const res = await api.references({ ...place, q: trigger.query, ...(kinds ? { kinds } : {}) }, c.signal);
        if (!c.signal.aborted) setSearch({ key, items: res.items || [], truncated: res.truncated, status: 'ready' });
      } catch (e) {
        if (!c.signal.aborted) setSearch({ key, items: [], status: 'error', error: errorText(e) });
      }
    }, 180);
    return () => { clearTimeout(t); c.abort(); };
  }, [key]);
  if (!trigger) return { items: [], message: '' };
  if (trigger.prefix === '@') {
    const items = mentionChoices(trigger.query, r.id);
    return { items, message: items.length ? '' : 'No threads or projects match' };
  }
  if (trigger.prefix === '#') {
    const items = (search.key === key ? search.items : []).map(ticketRow);
    let message = '';
    if (search.key === key) {
      if (search.status === 'loading') message = 'Searching…';
      else if (search.status === 'error') message = search.error;
      else if (!items.length) message = 'No matches';
      else if (search.truncated) message = 'Showing the first matches — type more to narrow.';
    }
    return { items, message, loading: search.status === 'loading' && search.key === key };
  }
  const q = trigger.query.toLowerCase();
  // A command names the first line of the message; anywhere else a "/" is
  // just a path or prose, and the Commands tab is not shown at all.
  const atStart = trigger.start === 0;
  const cmds = atStart
    ? commands.filter((c) => c.name.toLowerCase().startsWith(q)).slice(0, 8)
    : null;
  // A browser tab's server row carries the raw page title, which a blank
  // page leaves empty — name it the way the strip does so the row stays
  // pickable. Every other row passes through as the server sent it.
  const found = (search.key === key ? search.items : [])
    .map((c) => (c.kind === 'browser_tab' ? { ...c, name: tabLabel({ title: c.name, url: c.detail }) } : c));
  const pending = search.key !== key || search.status === 'loading';
  const tabs = SLASH_TABS
    .filter((t) => t.key !== 'commands' || atStart)
    .map((t) => {
      const items = t.key === 'commands' ? (cmds || []) : found.filter((c) => t.kinds.includes(c.kind));
      // A tab is dimmed only once the answer says it is empty — while the
      // search is out the count is unknown, not zero.
      const dimmed = items.length === 0 && (t.key === 'commands' || !pending);
      return { key: t.key, label: t.label, kinds: t.kinds || [], items, count: items.length, dimmed };
    });
  const active = tabs.find((t) => t.key === slashTab) || tabs.find((t) => t.items.length) || tabs[0];
  const tabMessage = (t) => {
    if (t.key === 'commands') {
      // A catalog the server could not answer is said out loud rather than
      // passing for an empty list.
      if (!t.items.length && r.catalog?.status === 'error') return 'Commands are unavailable: ' + (r.catalog.error || 'the server did not answer');
      return t.items.length ? '' : 'No matches.';
    }
    if (search.key !== key) return '';
    if (search.status === 'loading') return 'Searching…';
    if (search.status === 'error') return search.error;
    if (!t.items.length) return 'No matches.';
    // The flag is answer-wide; a tab shows it when one of its kinds sits at
    // the per-kind cap — the only place truncation can have happened there.
    if (search.truncated && t.kinds.some((k) => t.items.filter((c) => c.kind === k).length >= PER_KIND)) {
      return 'Showing the first matches — type more to narrow.';
    }
    return '';
  };
  return {
    items: active.items,
    message: tabMessage(active),
    loading: active.key !== 'commands' && search.status === 'loading' && search.key === key,
    tabs,
    tab: active.key,
    setTab: (k) => { slashTab = k; setTabTick((n) => n + 1); },
  };
}

export function ReferenceMenu({ prefix, items, message, loading, active, onPick, tabs, tab, onTab }) {
  const list = useRef();
  useEffect(() => { list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' }); }, [active, tab]);
  if (!items.length && !message && !tabs) return null;
  return html`<div class="mx-3 mb-1 rounded-xl border border-line bg-panel shadow-pop py-1 max-h-64 overflow-y-auto">
    ${tabs && html`<div role="tablist" aria-label="Reference kinds" class="flex gap-1 px-2 pt-1 pb-1.5 border-b border-line sticky top-0 bg-panel">
      ${tabs.map((t) => html`<button key=${t.key} type="button" role="tab" aria-selected=${t.key === tab}
        data-tab=${t.key} onMouseDown=${(e) => { e.preventDefault(); onTab(t.key); }}
        class=${cx('px-2 py-1 rounded-md text-xs whitespace-nowrap',
          t.key === tab ? 'bg-hover text-fg' : 'text-muted hover:bg-hover', t.dimmed && 'opacity-50')}>
        ${t.label} <span class="text-faint">${t.count}</span>
      </button>`)}
    </div>`}
    <div id="reference-menu" role="listbox" aria-label="References" ref=${list} class="py-1">
    ${items.map((c, i) => {
      // A row the room cannot use keeps its place and says why; it is drawn
      // dimmed and cannot be picked, clicked or run.
      const off = c.enabled === false;
      return html`<button key=${c.kind + c.id} id=${'ref-opt-' + i} type="button" role="option"
        aria-selected=${i === active} aria-disabled=${off} disabled=${off}
        onMouseDown=${(e) => { e.preventDefault(); onPick(c); }}
        class=${cx('w-full flex items-center gap-2 px-3 py-1.5 text-left min-w-0',
          off ? 'opacity-50 cursor-default' : 'hover:bg-hover', i === active && !off && 'bg-hover')}>
        <${Icon} name=${c.icon || KIND_ICON[c.kind] || 'link'} size=${14} class="shrink-0 text-muted" />
        <span class="font-mono text-sm shrink-0 max-w-[45%] truncate">${c.kind === 'ticket' ? ticketLabel(c) : prefix + c.name}</span>
        <span class="text-xs text-faint shrink-0">${c.source || KIND_LABEL[c.kind] || c.kind}</span>
        ${off
          ? html`<span class="text-xs text-warn truncate min-w-0">${c.reason || 'Not available here'}</span>`
          : c.kind !== 'ticket' && c.detail && html`<span class="text-xs text-muted truncate min-w-0">${c.detail}</span>`}
      </button>`;
    })}
    ${message && html`<div class="flex items-center gap-2 px-3 py-1.5 text-xs text-muted">${loading && html`<${Spinner} size=${11} />`}${message}</div>`}
    </div>
  </div>`;
}

// ticketLabel is the "#123 - title" a ticket row shows: the normalized
// candidate names the ref and details the title.
const ticketLabel = (c) => c.name + (c.detail ? ' - ' + c.detail : '');
