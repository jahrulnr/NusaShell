// A thread's side pane: its live browser, a file view of the folders the
// thread works in, a terminal there, the source control of those
// folders, and the thread's workers. Tabs stay mounted once opened so a
// terminal keeps its session while another tab shows.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { state } from '../lib/store.js';
import { Icon } from './icons.js';
import { cx, IconButton } from './ui.js';
import { PaneSplitter } from './splitter.js';
import { BrowserPanel } from './browser.js';
import { TerminalPane } from './terminal.js';
import { BoardPane } from './board.js';
import { GitPane } from './git.js';
import { WorkersPane } from './workers.js';
import { FilesPane } from './filespane.js';
import { repoChoices, useGitRepos } from '../lib/git.js';
import { placeParams, remotePlace } from '../lib/place.js';

const TABS = [
  { id: 'browser', icon: 'globe', label: 'Browser' },
  { id: 'files', icon: 'folder', label: 'Files' },
  { id: 'git', icon: 'branch', label: 'Git' },
  { id: 'board', icon: 'board', label: 'Board' },
  { id: 'terminal', icon: 'terminal', label: 'Terminal' },
  { id: 'workers', icon: 'bot', label: 'Workers' },
];

// useRoots lists the folders the place works in, primary first. The place is
// the thread, or a draft's project or folder. The list loads while a tab that
// shows folders is open, and reloads when the place or the thread's folder or
// project changes; a reply for a place the owner has left is dropped.
const scopeKey = (r) => JSON.stringify([placeParams(r), r.info?.workspace || '', r.info?.projectId || '']);

export function useRoots(r, needed) {
  const place = placeParams(r);
  const key = scopeKey(r);
  const [got, setGot] = useState({ key: '', status: 'loading', list: [] });
  const gen = useRef(0);
  const seen = useRef('');
  const load = () => {
    const n = ++gen.current;
    setGot({ key, status: 'loading', list: [] });
    api.roots(place).then((res) => { if (n === gen.current) setGot({ key, status: 'ready', list: res.roots || [] }); },
      (e) => { if (n === gen.current) setGot({ key, status: 'error', list: [], error: errorText(e) }); });
  };
  useEffect(() => {
    if (seen.current !== key) { seen.current = key; gen.current++; }
    if (needed && got.key !== key) load();
  }, [needed, key]);
  useEffect(() => () => { gen.current++; }, []);
  return { ...(got.key === key ? got : { status: 'loading', list: [] }), reload: load };
}

// paneProjectId is the project the board tab belongs to: the place's own
// project for a draft, else the thread's. Empty means the board is not
// available here and its tab hides.
export function paneProjectId(r) {
  return placeParams(r).projectId ?? r.info?.projectId ?? '';
}

// paneTabs lists the tabs this place offers: the board only inside a project,
// Git only when the server reports a folder git serves, and Workers only
// while the room has worker rows. Availability is the server's answer — a
// place still loading, or one whose folders are not repositories, shows no
// Git tab at all. A remote place drops the tabs that only this computer
// can serve.
const LOCAL_PANE_TABS = new Set(['files', 'git', 'terminal']);
export function paneTabs(projectId, repos, workerCount = 0, remote = false) {
  const git = !remote && repoChoices(repos?.roots).length > 0;
  return TABS.filter((t) => (!remote || !LOCAL_PANE_TABS.has(t.id))
    && (t.id !== 'board' || projectId) && (t.id !== 'git' || git) && (t.id !== 'workers' || workerCount > 0));
}

// TabButton is one pane tab. In a narrow pane its word drops and the icon
// stays (app.css, .sidepane-tab-label); the button's own label serves
// screen readers either way.
function TabButton({ tab, active, onClick, children }) {
  return html`<button type="button" role="tab" aria-selected=${active} onClick=${onClick} aria-label=${tab.label} title=${tab.label}
    class=${cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-md text-sm shrink-0', active ? 'bg-hover text-fg' : 'text-muted hover:text-fg hover:bg-hover')}>
    <${Icon} name=${tab.icon} size=${14} /><span class="sidepane-tab-label">${tab.label}</span>
    ${children}
  </button>`;
}

export function PaneButtons({ pane, setPane, room: r }) {
  const pid = paneProjectId(r);
  const repos = useGitRepos(placeParams(r), !remotePlace(r));
  return html`${paneTabs(pid, repos, r.workers?.items?.length || 0, remotePlace(r)).slice(1).map((t) => html`<${IconButton} key=${t.id} icon=${t.icon} label=${t.label} active=${pane === t.id}
    aria-pressed=${pane === t.id} onClick=${() => setPane(pane === t.id ? null : t.id)} />`)}`;
}

export function SidePane({ room: r, browser, pane, setPane }) {
  const [mounted, setMounted] = useState({ scope: '', tabs: {} });
  const aside = useRef();
  const place = placeParams(r);
  const scope = scopeKey(r);
  const pid = paneProjectId(r);
  const remote = remotePlace(r);
  const repos = useGitRepos(place, !remote);
  const tabs = mounted.scope === scope ? mounted.tabs : {};
  const shown = paneTabs(pid, repos, r.workers?.items?.length || 0, remote);
  // A pane open on a tab this place no longer offers — the room moved to a
  // machine, or the folder it read went away — switches to the first tab
  // still offered, or closes when none is.
  const offeredPane = shown.some((t) => t.id === pane) ? pane : (shown[0]?.id || null);
  useEffect(() => {
    if (pane && offeredPane !== pane) setPane(offeredPane);
  }, [pane, offeredPane, setPane]);
  const roots = useRoots(r, offeredPane === 'files' || offeredPane === 'terminal' || offeredPane === 'git');
  // The tab strip shows no scrollbar: the wheel scrolls it, and the active
  // tab comes into view when the pane or the tab count changes, or when the
  // strip loses room.
  const strip = useRef(null);
  useEffect(() => {
    const el = strip.current;
    const show = () => el?.querySelector('[aria-selected="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
    show();
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(show);
    ro.observe(el);
    return () => ro.disconnect();
  }, [offeredPane, shown.length]);
  useEffect(() => { if (pane && offeredPane) setMounted((m) => ({ scope, tabs: { ...(m.scope === scope ? m.tabs : {}), [offeredPane]: true } })); }, [pane, offeredPane, scope]);
  if (!pane) return null;
  return html`<aside id="thread-sidepane" ref=${aside} aria-label="Side pane"
    style=${state.prefs.threadSidePaneWidth ? { '--pane-width': `${state.prefs.threadSidePaneWidth}px` } : undefined}
    class="thread-sidepane fixed inset-0 z-30 flex min-w-0 flex-col bg-bg lg:relative lg:z-auto lg:shrink-0 lg:border-l lg:border-line">
    <${PaneSplitter} edge="right" label="Resize thread side pane" panelRef=${aside} pref="threadSidePaneWidth" />
    <div class="sidepane-head flex items-center gap-1 h-12 pr-2 border-b border-line shrink-0 window-drag">
      <div ref=${strip} role="tablist" aria-label="Side pane tabs" onWheel=${(e) => { e.currentTarget.scrollLeft += e.deltaY; }}
        class="sidepane-tabs flex items-center gap-1 flex-1 min-w-0 h-full px-2 overflow-x-auto overflow-y-hidden">
        ${shown.map((t) => html`<${TabButton} key=${t.id} tab=${t} active=${offeredPane === t.id} onClick=${() => setPane(t.id)}>
          ${t.id === 'browser' && browser.open && html`<span class="size-1.5 rounded-full bg-ok"></span>`}
        <//>`)}
      </div>
      <${IconButton} icon="x" label="Close the side pane" class="shrink-0" onClick=${() => setPane(null)} />
    </div>
    ${offeredPane === 'browser' && html`<${BrowserPanel} room=${r} browser=${browser} />`}
    ${(tabs.files || offeredPane === 'files') && html`<div key=${'files' + scope} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'files' ? 'flex' : 'hidden')}><${FilesPane} room=${r} place=${place} roots=${roots} active=${offeredPane === 'files'} /></div>`}
    ${(tabs.git || offeredPane === 'git') && html`<div key=${'git' + scope} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'git' ? 'flex' : 'hidden')}><${GitPane} place=${place} room=${r} roots=${roots} /></div>`}
    ${(tabs.board || offeredPane === 'board') && html`<div key=${'board' + pid} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'board' ? 'flex' : 'hidden')}><${BoardPane} room=${r} projectId=${pid} open=${r.boardOpen} /></div>`}
    ${(tabs.terminal || offeredPane === 'terminal') && html`<div key=${'terminal' + scope} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'terminal' ? 'flex' : 'hidden')}><${TerminalPane} room=${r} place=${place} roots=${roots} active=${offeredPane === 'terminal'} /></div>`}
    ${(tabs.workers || offeredPane === 'workers') && html`<div key=${'workers' + scope} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'workers' ? 'flex' : 'hidden')}><${WorkersPane} room=${r} /></div>`}
  </aside>`;
}
