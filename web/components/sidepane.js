// A thread's side pane: its live browser, a file view of the folders the
// thread works in, a terminal there, the source control of those
// folders, and the project's board. Tabs stay mounted once opened so a
// terminal keeps its session while another tab shows.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { state } from '../lib/store.js';
import { Icon } from './icons.js';
import { cx, ErrorBlock, IconButton } from './ui.js';
import { PaneSplitter } from './splitter.js';
import { BrowserPanel } from './browser.js';
import { TerminalPane } from './terminal.js';
import { BoardPane } from './board.js';
import { GitPane } from './git.js';
import { FilesPane } from './filespane.js';
import { hasMissingGit, repoChoices, useGitRepos } from '../lib/git.js';
import { placeContainer, placeParams, paneProjectId, remotePlace } from '../lib/place.js';
import { loadInfo } from '../lib/chat.js';

const TABS = [
  { id: 'browser', icon: 'globe', label: 'Browser' },
  { id: 'files', icon: 'folder', label: 'Files' },
  { id: 'git', icon: 'branch', label: 'Git' },
  { id: 'board', icon: 'board', label: 'Board' },
  { id: 'terminal', icon: 'terminal', label: 'Terminal' },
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

// paneTabs lists the tabs this place offers: the board only inside a project,
// and Git when the server reports a repository, the host is missing Git, or
// the server's scan was cut short — the truncated empty state still needs
// its tab. A remote place drops the tabs that only this computer can serve.
// A container always offers Git: looking for a repository would start it.
const LOCAL_PANE_TABS = new Set(['files', 'git', 'terminal']);
export function paneTabs(projectId, repos, remote = false, inside = false) {
  const git = !remote && (inside || repoChoices(repos?.roots).length > 0 || hasMissingGit(repos?.roots) || Boolean(repos?.truncated));
  return TABS.filter((t) => (!remote || !LOCAL_PANE_TABS.has(t.id))
    && (t.id !== 'board' || projectId) && (t.id !== 'git' || git));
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
  const inside = !!placeContainer(r);
  const repos = useGitRepos(placeParams(r), !remotePlace(r) && !inside);
  return html`${paneTabs(pid, repos, remotePlace(r), inside).slice(1).map((t) => html`<${IconButton} key=${t.id} icon=${t.icon} label=${t.label} active=${pane === t.id}
    aria-pressed=${pane === t.id} onClick=${() => setPane(pane === t.id ? null : t.id)} />`)}`;
}

export function SidePane({ room: r, browser, pane, setPane }) {
  const [mounted, setMounted] = useState({ scope: '', tabs: {} });
  const aside = useRef();
  const place = placeParams(r);
  const scope = scopeKey(r);
  const pid = paneProjectId(r);
  const remote = remotePlace(r);
  const container = placeContainer(r);
  const repos = useGitRepos(place, !remote && (!container || pane === 'git'));
  const tabs = mounted.scope === scope ? mounted.tabs : {};
  const shown = paneTabs(pid, repos, remote, !!container);
  // A pane open on a tab this place no longer offers — the room moved to a
  // machine, or the folder it read went away — switches to the first tab
  // still offered, or closes when none is.
  // A saved Board can restore before its room's project is known. Keep the
  // selected pane, but don't mount a Board with a guessed project.
  const waitingForBoard = pane === 'board' && pid === undefined;
  const offeredPane = waitingForBoard ? null : shown.some((t) => t.id === pane) ? pane : (shown[0]?.id || null);
  useEffect(() => {
    if (pane && !waitingForBoard && offeredPane !== pane) setPane(offeredPane);
  }, [pane, offeredPane, waitingForBoard, setPane]);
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
    ${waitingForBoard && html`<div class="px-3 py-4">
      ${r.infoStatus === 'error'
        ? html`<${ErrorBlock} title="Could not load the board" message=${r.infoError} onRetry=${() => loadInfo(r, { force: true })} />`
        : html`<div aria-busy="true" aria-label="Loading the board" class="space-y-3">
            <div class="skeleton h-8 w-full rounded-md"></div>
            <div class="skeleton h-12 w-full rounded-md"></div>
          </div>`}
    </div>`}
    ${offeredPane === 'browser' && html`<${BrowserPanel} room=${r} browser=${browser} />`}
    ${(tabs.files || offeredPane === 'files') && html`<div key=${'files' + scope + container} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'files' ? 'flex' : 'hidden')}><${FilesPane} room=${r} place=${place} roots=${roots} container=${container} active=${offeredPane === 'files'} /></div>`}
    ${(tabs.git || offeredPane === 'git') && html`<div key=${'git' + scope + container} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'git' ? 'flex' : 'hidden')}><${GitPane} place=${place} room=${r} roots=${roots} /></div>`}
    ${(tabs.board || offeredPane === 'board') && html`<div key=${'board' + pid} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'board' ? 'flex' : 'hidden')}><${BoardPane} room=${r} projectId=${pid} open=${r.boardOpen} active=${offeredPane === 'board'} /></div>`}
    ${(tabs.terminal || offeredPane === 'terminal') && html`<div key=${'terminal' + scope + container} class=${cx('flex-1 min-h-0 flex-col', offeredPane === 'terminal' ? 'flex' : 'hidden')}><${TerminalPane} room=${r} place=${place} roots=${roots} active=${offeredPane === 'terminal'} /></div>`}
  </aside>`;
}
