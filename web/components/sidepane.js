// A thread's side pane: its live browser, a file view of the folders the
// thread works in, a terminal there, the source control of those
// folders, and the thread's workers. Tabs stay mounted once opened so a
// terminal keeps its session while another tab shows.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText, placeFileURL } from '../lib/api.js';
import { state, emit } from '../lib/store.js';
import { nearestListable } from '../lib/pane-state.js';
import { Icon } from './icons.js';
import { cx, IconButton, Spinner, ErrorBlock, Popover, Select } from './ui.js';
import { PaneSplitter } from './splitter.js';
import { BrowserPanel } from './browser.js';
import { TerminalPane } from './terminal.js';
import { BoardPane } from './board.js';
import { GitPane } from './git.js';
import { WorkersPane } from './workers.js';
import { rootOptions } from './pickers.js';
import { PathInput } from './folders.js';
import { repoChoices, useGitRepos } from '../lib/git.js';
import { openPreview } from './preview.js';
import { drivesAbove, placeParams, rootOf } from '../lib/place.js';
import { fileCandidate } from '../lib/references.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';
import { attachWorkspaceFile, studioIntakeState } from '../lib/chat.js';
import { intakeFor } from '../lib/studio-intake.js';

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
// Git tab at all.
export function paneTabs(projectId, repos, workerCount = 0) {
  const git = repoChoices(repos?.roots).length > 0;
  return TABS.filter((t) => (t.id !== 'board' || projectId) && (t.id !== 'git' || git) && (t.id !== 'workers' || workerCount > 0));
}

// TabButton is one pane tab. In a narrow pane its word drops and the icon
// stays (app.css, .sidepane-tab-label); the button's own label serves
// screen readers either way.
function TabButton({ tab, active, onClick, children }) {
  return html`<button type="button" role="tab" aria-selected=${active} onClick=${onClick} aria-label=${tab.label} title=${tab.label}
    class=${cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-md text-[13px] shrink-0', active ? 'bg-hover text-fg' : 'text-muted hover:text-fg hover:bg-hover')}>
    <${Icon} name=${tab.icon} size=${14} /><span class="sidepane-tab-label">${tab.label}</span>
    ${children}
  </button>`;
}

export function PaneButtons({ pane, setPane, room: r }) {
  const pid = paneProjectId(r);
  const repos = useGitRepos(placeParams(r));
  return html`${paneTabs(pid, repos, r.workers?.items?.length || 0).slice(1).map((t) => html`<${IconButton} key=${t.id} icon=${t.icon} label=${t.label} active=${pane === t.id}
    aria-pressed=${pane === t.id} onClick=${() => setPane(pane === t.id ? null : t.id)} />`)}`;
}

export function SidePane({ room: r, browser, pane, setPane }) {
  const [mounted, setMounted] = useState({ scope: '', tabs: {} });
  const aside = useRef();
  const place = placeParams(r);
  const scope = scopeKey(r);
  const pid = paneProjectId(r);
  const repos = useGitRepos(place);
  const tabs = mounted.scope === scope ? mounted.tabs : {};
  const shown = paneTabs(pid, repos, r.workers?.items?.length || 0);
  const roots = useRoots(r, pane === 'files' || pane === 'terminal' || pane === 'git');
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
  }, [pane, shown.length]);
  useEffect(() => { if (pane) setMounted((m) => ({ scope, tabs: { ...(m.scope === scope ? m.tabs : {}), [pane]: true } })); }, [pane, scope]);
  if (!pane) return null;
  return html`<aside id="thread-sidepane" ref=${aside} aria-label="Side pane"
    style=${state.prefs.threadSidePaneWidth ? { '--pane-width': `${state.prefs.threadSidePaneWidth}px` } : undefined}
    class="thread-sidepane fixed inset-0 z-30 flex min-w-0 flex-col bg-bg lg:relative lg:z-auto lg:shrink-0 lg:border-l lg:border-line">
    <${PaneSplitter} edge="right" label="Resize thread side pane" panelRef=${aside} pref="threadSidePaneWidth" />
    <div class="sidepane-head flex items-center gap-1 h-12 pr-2 border-b border-line shrink-0 window-drag">
      <div ref=${strip} role="tablist" aria-label="Side pane tabs" onWheel=${(e) => { e.currentTarget.scrollLeft += e.deltaY; }}
        class="sidepane-tabs flex items-center gap-1 flex-1 min-w-0 h-full px-2 overflow-x-auto overflow-y-hidden">
        ${shown.map((t) => html`<${TabButton} key=${t.id} tab=${t} active=${pane === t.id} onClick=${() => setPane(t.id)}>
          ${t.id === 'browser' && browser.open && html`<span class="size-1.5 rounded-full bg-ok"></span>`}
        <//>`)}
      </div>
      <${IconButton} icon="x" label="Close the side pane" class="shrink-0" onClick=${() => setPane(null)} />
    </div>
    ${pane === 'browser' && html`<${BrowserPanel} room=${r} browser=${browser} />`}
    ${(tabs.files || pane === 'files') && html`<div key=${'files' + scope} class=${cx('flex-1 min-h-0 flex-col', pane === 'files' ? 'flex' : 'hidden')}><${FilesPane} room=${r} place=${place} roots=${roots} /></div>`}
    ${(tabs.git || pane === 'git') && html`<div key=${'git' + scope} class=${cx('flex-1 min-h-0 flex-col', pane === 'git' ? 'flex' : 'hidden')}><${GitPane} place=${place} room=${r} roots=${roots} /></div>`}
    ${(tabs.board || pane === 'board') && html`<div key=${'board' + pid} class=${cx('flex-1 min-h-0 flex-col', pane === 'board' ? 'flex' : 'hidden')}><${BoardPane} room=${r} projectId=${pid} open=${r.boardOpen} /></div>`}
    ${(tabs.terminal || pane === 'terminal') && html`<div key=${'terminal' + scope} class=${cx('flex-1 min-h-0 flex-col', pane === 'terminal' ? 'flex' : 'hidden')}><${TerminalPane} room=${r} place=${place} roots=${roots} active=${pane === 'terminal'} /></div>`}
    ${(tabs.workers || pane === 'workers') && html`<div key=${'workers' + scope} class=${cx('flex-1 min-h-0 flex-col', pane === 'workers' ? 'flex' : 'hidden')}><${WorkersPane} room=${r} /></div>`}
  </aside>`;
}

const fmtSize = (n) => (n < 1024 ? n + ' B' : n < 1 << 20 ? (n / 1024).toFixed(1) + ' KB' : (n / (1 << 20)).toFixed(1) + ' MB');

// RowMenu is the "more" a Files row carries for its one action — the same
// ReferenceMenuItem every reference row offers. The reveal sits on the
// button alone: an open popover must not hide with the row's hover.
function RowMenu({ candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${14} label="Row actions"
      class="size-7 invisible group-hover/row:visible group-focus-within/row:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Row actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

export function FilesPane({ room: r, place, roots }) {
  const [path, setPath] = useState('');
  const [dir, setDir] = useState({ status: 'idle' });
  const [hidden, setHidden] = useState(false);
  const [typed, setTyped] = useState('');
  const [drives, setDrives] = useState(false);
  const [gone, setGone] = useState(false);
  const [decided, setDecided] = useState(false);
  const latest = useRef(0);
  const load = async (p = path) => {
    if (!p) return;
    const n = ++latest.current;
    setDir((d) => (d.path === p ? { ...d, status: 'loading' } : { status: 'loading', path: p }));
    try {
      const res = await api.list(p);
      if (n === latest.current) setDir({ status: 'ready', ...res });
    } catch (e) {
      if (n === latest.current) setDir({ status: 'error', path: p, error: errorText(e) });
    }
  };
  useEffect(() => { load(path); }, [path]);
  useEffect(() => () => { latest.current++; }, []);

  // writeFiles keeps the folder and the dotfile toggle on the room, so the
  // view save — sync() in views.js, fed by emit the way the composer's
  // draft changes reach it — carries them across a room switch and a
  // reload. There is no second save path.
  const writeFiles = (p, h) => {
    r.panes = { ...(r.panes || {}), files: { path: p || '', hidden: !!h } };
    emit();
  };
  // show is the one place a folder lands: state, the kept slice, and the
  // gone-note all move together. Owner navigation clears the note.
  const show = (p, h, note = false) => {
    setDecided(true);
    setGone(note);
    setHidden(h);
    setDrives(false);
    setPath(p);
    writeFiles(p, h);
  };
  const go = (p) => show(p, hidden);

  // The kept view decides the folder once, after the roots and the view
  // are in: a saved path inside a root is listed — walking up to the
  // nearest folder that still lists, with the note — anything else falls
  // back to the first root with no note. Once decided, the owner's own
  // navigation is never overridden.
  useEffect(() => {
    if (decided || roots.status !== 'ready') return;
    if (r.view && !r.view.ready) return;
    const saved = r.panes?.files;
    const h = saved?.hidden === true;
    const wanted = typeof saved?.path === 'string' ? saved.path : '';
    if (wanted && rootOf(roots.list, wanted)) {
      let live = true;
      nearestListable(wanted, api.list).then(({ path: p, note }) => {
        if (!live) return;
        if (p) show(p, h, note);
        else show(roots.list[0] || '', h, true);
      });
      return () => { live = false; };
    }
    show(roots.list[0] || '', h);
  }, [decided, roots.status, roots.list, r.view?.ready]);
  // shown is the folder the pane lists — the server's cleaned path once a
  // listing lands, the asked path while it loads or after it fails. typed
  // mirrors it: a landed listing or a navigation puts the shown path back
  // into the field, while text the owner is still typing survives a refresh
  // of the same folder.
  const shown = dir.path || path;
  useEffect(() => { setTyped(shown); }, [shown]);
  const preview = (f, candidate) => openPreview(placeFileURL(r, f.path, place), f.name, 0, null, candidate);
  // The Attach button asks the shared intake rule: a studio room takes the
  // file kinds its medium accepts — saved rooms included — and a chat room
  // takes none, its files being references instead.
  const intake = studioIntakeState(r);
  const canAttachFile = (f) => intakeFor(r, { kind: 'file', name: f.name, path: f.path }, intake).action === 'attach';
  const visible = (x) => hidden || !x.name.startsWith('.');
  if (roots.status === 'loading' && !path) return html`<div class="flex items-center gap-2 p-4 text-muted text-[13px]"><${Spinner} size=${12} /> Finding the thread's folders…</div>`;
  if (roots.status === 'error') return html`<div class="p-3"><${ErrorBlock} title="Could not find the thread's folders" message=${roots.error} onRetry=${roots.reload} /></div>`;
  const viewPending = !!(r.view && !r.view.ready);
  if (roots.status === 'ready' && (viewPending || !decided)) {
    return html`<div class="flex items-center gap-2 p-4 text-muted text-[13px]"><${Spinner} size=${12} /> Loading…</div>`;
  }
  if (!path) return html`<p class="p-4 text-[13px] text-muted">This thread has no folder to show. Pick a workspace for it first.</p>`;
  return html`
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <${IconButton} icon="chevronUp" size=${14} label="Up one folder" disabled=${drives || (!dir.parent && !drivesAbove(dir))}
        onClick=${() => { if (!dir.parent && drivesAbove(dir)) { setDrives(true); setTyped(''); } else go(dir.parent); }} class="size-7" />
      ${roots.list.length >= 2 && html`<${Select} dense label="Folder" class="w-32 shrink-0" value=${rootOf(roots.list, shown)} onChange=${go} options=${rootOptions(roots.list, shown)} />`}
      <${PathInput} value=${typed} shown=${drives ? '' : shown} onChange=${setTyped} onGo=${go} placeholder=${drives ? 'Drives' : undefined} class="flex-1 min-w-0" />
      <${IconButton} icon="eye" size=${14} label=${hidden ? 'Hide dotfiles' : 'Show dotfiles'} active=${hidden} aria-pressed=${hidden} onClick=${() => { const h = !hidden; setHidden(h); writeFiles(path, h); }} class="size-7" />
      <${IconButton} icon="refresh" size=${14} label="Refresh" onClick=${() => load()} class="size-7" />
    </div>
    ${gone && html`<p class="px-3 py-2 text-[12px] text-muted border-b border-line shrink-0">That folder is gone. Showing its nearest parent.</p>`}
    <div class="flex-1 min-h-0 overflow-y-auto py-1 text-[13px]">
      ${dir.status === 'loading' && !dir.dirs && html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} size=${12} /> Loading…</div>`}
      ${dir.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not open this folder" message=${dir.error} onRetry=${() => load()} /></div>`}
      ${drives && (dir.roots || []).map((d) => html`<div key=${d.path} class="flex items-center w-full rounded-lg hover:bg-hover">
        <button type="button" onClick=${() => go(d.path)} title=${d.path}
          class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 text-left"><${Icon} name="folder" size=${14} class="text-muted shrink-0" /><span class="truncate">${d.name}</span></button>
      </div>`)}
      ${!drives && dir.dirs && html`
        ${dir.dirs.filter(visible).map((d) => {
          const candidate = fileCandidate(roots, 'folder', d);
          return html`<${ReferenceSource} key=${d.path} candidate=${candidate} data-file-row=${d.path} class="group/row flex items-center w-full rounded-lg hover:bg-hover">
          <button type="button" onClick=${() => go(d.path)} title=${d.path}
            class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 text-left"><${Icon} name="folder" size=${14} class="text-muted shrink-0" /><span class="truncate">${d.name}</span></button>
          <${RowMenu} candidate=${candidate} />
        </${ReferenceSource}>`;
        })}
        ${dir.files.filter(visible).map((f) => {
          const candidate = fileCandidate(roots, 'file', f);
          return html`<${ReferenceSource} key=${f.path} candidate=${candidate} data-file-row=${f.path} class="group/row flex items-center min-w-0 rounded-lg hover:bg-hover">
          <button type="button" onClick=${() => preview(f, candidate)} title=${f.path}
            class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 text-left"><${Icon} name="file" size=${14} class="text-faint shrink-0" /><span class="flex-1 truncate">${f.name}</span><span class="text-xs text-faint shrink-0">${fmtSize(f.size)}</span></button>
          ${canAttachFile(f) && html`<${IconButton} icon="paperclip" size=${14} label=${'Attach ' + f.name} class="size-8 mr-1 shrink-0" onClick=${() => attachWorkspaceFile(r, f, place)} />`}
          <${RowMenu} candidate=${candidate} />
        </${ReferenceSource}>`;
        })}
        ${!dir.dirs.filter(visible).length && !dir.files.filter(visible).length && html`<p class="px-3 py-3 text-muted">This folder is empty.</p>`}
        ${dir.truncated && html`<p class="px-3 py-2 text-xs text-faint">Showing the first 1000 entries.</p>`}`}
    </div>`;
}
