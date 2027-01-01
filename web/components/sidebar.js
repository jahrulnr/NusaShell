// Sidebar: the loose threads (Threads) grouped by recency, pinned first, then
// the rooms a chat answers (Channels), Automations, and projects (pinned
// projects lead — server order), each folding open onto its threads with the
// same pin-before-recency rule. Threads shows its newest few until the owner
// asks for more, so the sections below it stay in reach. Search filters every
// list by name, and a channel row also by the chat that answers it.
//
// Channels is a smart index, not a folder: one row per room however many chats
// answer it, drawn by the same ThreadRow as everywhere else, and a linked room
// that belongs to a project is also still in that project.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, setPref, state, emit, THREADS_HEAD } from '../lib/store.js';
import { loadConversations, loadAutomationRooms, automationRoomsLastOperationMore, setAutomationRoomsWindowStart, loadProjects, loadProjectThreads, loadChannelRooms, PROJECT_THREADS, AUTOMATION_PAGE, newThreadIn, annotateRoom, removeRoomById, watching, rowWorkTitle, rowStatus, isBossRoom } from '../lib/chat.js';
import { searchThreads, searchThreadsSoon } from '../lib/thread-search.js';
import { channelName, channelBadge } from '../lib/turn.js';
import { api, errorText } from '../lib/api.js';
import { toast } from '../lib/store.js';
import { Icon, Logo } from './icons.js';
import { cx, Spinner, ErrorBlock, IconButton, Popover, Dialog, Button, relTime, usePopoverTrigger, TextInput } from './ui.js';
import { editProject } from './projects.js';
import { bindingFact } from '../lib/binding.js';
import { slug } from '../lib/references.js';
import { roomAvatar } from '../lib/thread-avatar.js';
import { AvatarIcon } from './avatar-icons.js';
import { UsageRings } from './usage-rings.js';
import { readDrag, dragKind } from '../lib/dnd.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';
import { WindowedRows } from './windowed-rows.js';

const DAY = 864e5;

// The place a drag would land takes the composer's own accent tint.
const DROP_TARGET = 'rounded-lg bg-[color-mix(in_srgb,var(--accent)_10%,transparent)] ring-1 ring-accent';

// byPinThenRecent is the one client order for threads: pinned first, then
// newest updatedAt. Used when a project merges its pages and when the loose
// list is handed to groups() — groups itself only buckets, it does not sort.
export function byPinThenRecent(a, b) {
  const ap = a?.pinned ? 1 : 0;
  const bp = b?.pinned ? 1 : 0;
  if (ap !== bp) return bp - ap;
  return new Date(b?.updatedAt || 0) - new Date(a?.updatedAt || 0);
}

// groups splits threads outside any project into Pinned / Today /
// Yesterday / Earlier, keeping the list's own order inside each group.
export function groups(threads, now = Date.now()) {
  const today = new Date(now); today.setHours(0, 0, 0, 0);
  const t0 = today.getTime();
  const out = [['Pinned', []], ['Today', []], ['Yesterday', []], ['Earlier', []]];
  for (const c of threads) {
    const at = new Date(c.updatedAt).getTime();
    const g = c.pinned ? 0 : at >= t0 ? 1 : at >= t0 - DAY ? 2 : 3;
    out[g][1].push(c);
  }
  return out.filter(([, list]) => list.length);
}

// Threads opens on its newest THREADS_HEAD rows and adds THREADS_PAGE for each
// Load more. One press reads at most THREADS_READS server pages: the server
// pages every thread together, so a page can hold none that belongs here.
const THREADS_PAGE = 30;
const THREADS_READS = 5;

// looseThreads are the loaded threads the Threads section lists, pinned first,
// then newest. NusaBoss has its own fixed entry above the lists, never a row in
// them. A linked room is the Channels section's: Threads does not repeat it,
// while a project keeps the linked rooms assigned to it.
function looseThreads(items, projects) {
  const known = new Set(projects.map((p) => p.id));
  return items.filter((x) => !isBossRoom(x) && !known.has(x.projectId) && !x.links?.length && x.automationRoom !== true).sort(byPinThenRecent);
}
const threadRowKey = (row) => row.id || 'group:' + row.label;
// The heights the classes below give a row, until it is measured.
const threadRowHeight = (row) => (!row.id ? 25 : rowStatus(row) ? 41 : 29);

// mergeProjectThreads is the project's thread list after pages are combined:
// pinned first, then newest. Dedupes by id (later sources win).
export function mergeProjectThreads(lists) {
  const byId = new Map();
  for (const list of lists || []) {
    for (const x of list || []) if (x?.id) byId.set(x.id, x);
  }
  return [...byId.values()].sort(byPinThenRecent);
}

// mergeChannelRooms is the Channels index: every room a chat answers, merged
// by id across the sources the tab holds (the Channels read, the main list,
// the project lists) with later sources winning — the same rule
// mergeProjectThreads keeps. Only a row that carries its chats counts, so a
// staler copy of a room without them can never take the row away. One room
// answered by two chats is one row.
export function mergeChannelRooms(lists) {
  const byId = new Map();
  for (const list of lists || []) {
    for (const x of list || []) if (x?.id && x.links?.length) byId.set(x.id, x);
  }
  return [...byId.values()].sort(byPinThenRecent);
}

// chatSummary is a channel row's second line: the first chat that answers the
// room — its channel, its display name, whether it is a group, its topic —
// and how many more chats reach the room.
export function chatSummary(links) {
  const [first, ...rest] = links || [];
  if (!first) return '';
  const parts = [channelName(first.channel), first.display || first.chatId];
  if (first.group) parts.push('group');
  if (first.thread) parts.push('topic ' + first.thread);
  if (rest.length) parts.push(`+${rest.length} more`);
  return parts.join(' · ');
}

// chatTitles is a channel row's tooltip: every chat that answers the room, one
// per line — "WhatsApp — Bandung Mendadak (group)".
export function chatTitles(links) {
  return (links || [])
    .map((l) => `${channelName(l.channel)} — ${l.display || l.chatId}${l.group ? ' (group)' : ''}${l.thread ? ' · topic ' + l.thread : ''}`)
    .join('\n');
}

// compact is the desktop rail: the lists fold away and the fixed actions show as
// icons. onToggleCompact is passed on the desktop only, and its presence marks one.
export function Sidebar({ compact = false, onToggleCompact } = {}) {
  const s = useStore();
  const [q, setQ] = useState('');
  const [searching, setSearching] = useState(false);
  const [confirm, setConfirm] = useState(null); // thread pending delete
  const searchInput = useRef(null);
  const listEl = useRef(null);
  // savedScroll holds the list's scrollTop from the moment a search starts,
  // restored when the query clears — the unfiltered list comes back as it was.
  const savedScroll = useRef(null);
  // A search opened from the rail expands the sidebar first; its input takes focus once shown.
  const reveal = useRef(false);
  const threadsHeading = useRef(null);
  const focusThreads = useRef(false);
  const desktop = !!onToggleCompact;
  // The drop target under a thread drag: a project id, '' for the loose list, or null.
  const [over, setOver] = useState(null);
  const c = s.convs;
  const activeId = s.route.view === 'chat' ? s.route.id : null;
  const needle = q.trim().toLowerCase();
  const match = (t) => !needle || (t || '').toLowerCase().includes(needle);

  const projects = s.projects.items;
  const loose = useMemo(() => looseThreads(c.items, projects), [c.items, projects]);
  // One flat list of day labels and threads. The day is an input too: at
  // midnight Today becomes Yesterday.
  const looseRows = useMemo(() => groups(loose.slice(0, s.threadsShown)).flatMap(([label, list]) => [{ label }, ...list]),
    [loose, s.threadsShown, new Date().toDateString()]);
  const threadsOpen = s.prefs.threadsOpen !== false;
  const moreThreads = async () => {
    const want = state.threadsShown + THREADS_PAGE;
    state.threadsShown = want;
    emit();
    for (let i = 0; i < THREADS_READS && state.convs.hasMore; i++) {
      if (looseThreads(state.convs.items, state.projects.items).length >= want) return;
      const held = state.convs.items.length;
      await loadConversations(true);
      if (state.convs.items.length <= held) return;
    }
  };
  // Threads is the first section, so its head is at the top of the list.
  const fewerThreads = () => {
    state.threadsShown = THREADS_HEAD;
    emit();
    if (listEl.current) listEl.current.scrollTop = 0;
  };
  // Kept here, so the list a search replaced comes back at the same row.
  const threadHeights = useRef(new Map());
  // Channels: every room a chat answers, from the set the server answers whole
  // plus the rows the lists already carry — so a linked room shows at once,
  // before the Channels read lands. A row the owner searches for also matches
  // the chat that answers it.
  const channelRows = mergeChannelRooms([s.channelRooms.items, c.items, Object.values(s.projectThreads).flat()])
    .filter((x) => !isBossRoom(x));
  const matchChannel = (x) => !needle
    || (x.title || 'Untitled thread').toLowerCase().includes(needle)
    || (x.links || []).some((l) => (l.display || '').toLowerCase().includes(needle));
  const channelHits = channelRows.filter(matchChannel);
  const channelsVisible = channelHits.length > 0 || (s.channelRooms.status === 'error' && !channelRows.length);
  // A search opens the section: its hits are the only rows worth seeing then.
  const channelsOpen = needle ? true : s.prefs.channelsOpen === true;
  const automationRows = s.automationRooms.items;
  const automationsOpen = needle ? true : s.prefs.automationRoomsOpen === true;
  const lastAutomationPage = Math.max(0, Math.ceil(automationRows.length / AUTOMATION_PAGE) - 1) * AUTOMATION_PAGE;
  const automationStart = Math.min(s.automationRooms.windowStart, lastAutomationPage);
  const automationWindow = automationRows.slice(automationStart, automationStart + AUTOMATION_PAGE);
  const automationVisible = automationRows.length > 0 || s.automationRooms.status === 'loading' || s.automationRooms.status === 'error';
  const loadMoreAutomations = async () => {
    const nextStart = state.automationRooms.items.length;
    await loadAutomationRooms(true);
    if (state.automationRooms.items.length > nextStart) setAutomationRoomsWindowStart(Math.max(0, nextStart));
  };
  const collapsed = new Set(s.prefs.collapsedProjects || []);
  const toggle = (id) => {
    const next = new Set(collapsed);
    if (next.has(id)) next.delete(id); else next.add(id);
    setPref('collapsedProjects', [...next]);
  };
  // A thread dropped on a project, or on the loose list, takes that place: the
  // write "Move to project…" makes. Only a thread is accepted here, and a
  // resident thread stays put, as the menu keeps it out of projects.
  const aimThread = (e, target) => {
    if (dragKind(e.dataTransfer) !== 'conversation') return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    if (over !== target) setOver(target);
  };
  const leaveTarget = (e) => { if (!e.currentTarget.contains(e.relatedTarget)) setOver(null); };
  const dropThread = async (e, target) => {
    setOver(null);
    const moved = readDrag(e.dataTransfer);
    if (moved?.kind !== 'conversation') return;
    e.preventDefault();
    // A project that took a thread opens, so the thread is seen where it went.
    if (target && collapsed.has(target)) setPref('collapsedProjects', [...collapsed].filter((id) => id !== target));
    if (!target && !threadsOpen) setPref('threadsOpen', true);
    const x = c.items.find((t) => t.id === moved.id) || Object.values(s.projectThreads).flat().find((t) => t.id === moved.id);
    if (x?.resident || (x && (x.projectId || '') === target)) return;
    await annotateRoom(moved.id, { projectId: target });
    await loadProjects();
  };
  // A project's threads: the ones the main list paged in, plus its own
  // fetched list when it has more — pinned first, then newest.
  const projectThreads = (p) => mergeProjectThreads([
    (s.projectThreads[p.id] || []).filter((x) => x.projectId === p.id),
    c.items.filter((x) => x.projectId === p.id),
  ]);
  const shownProjects = projects
    .map((p) => {
      const threads = projectThreads(p);
      const hits = threads.filter((x) => match(x.title || 'Untitled thread'));
      return { p, threads: needle && !match(p.name) ? hits : threads, show: !needle || match(p.name) || hits.length > 0 };
    })
    .filter((x) => x.show);
  // An open project with threads the main list has not paged in fetches
  // its own list once; refreshes keep it current.
  useEffect(() => {
    if (compact || needle) return; // the lists are folded away or replaced by search results: nothing reads them
    for (const p of projects) {
      const open = !collapsed.has(p.id);
      if (open && !s.projectThreads[p.id] && (p.threads || 0) > c.items.filter((x) => x.projectId === p.id).length) loadProjectThreads(p.id);
    }
  });

  // A search opened from the rail takes focus once its input is on screen.
  useEffect(() => {
    if (reveal.current && searchInput.current) {
      reveal.current = false;
      searchInput.current.focus();
    }
  });
  // Clearing the query restores the scroll the search replaced.
  useEffect(() => {
    const el = listEl.current;
    if (!el || needle || savedScroll.current === null) return;
    el.scrollTop = savedScroll.current;
    savedScroll.current = null;
  });
  useEffect(() => {
    if (focusThreads.current && threadsHeading.current) {
      focusThreads.current = false;
      threadsHeading.current.focus();
    }
  });

  // chats is the room's linked chats, passed only from the Channels section:
  // the same row everywhere, with one extra line where a chat answers it.
  // project is the search row's muted project name — only search passes it.
  const thread = (x, nested, chats, project) => html`<${ThreadRow} key=${x.id} thread=${x} active=${x.id === activeId} compact=${nested} chats=${chats} project=${project}
    projects=${projects} onDelete=${() => setConfirm(x)} />`;

  // From the rail, search expands the sidebar and keeps any query it had; expanded,
  // it toggles and clears the query as it always has.
  const revealThreads = () => { focusThreads.current = true; onToggleCompact(); };
  const openSearch = () => {
    if (!compact) { setSearching(!searching); setQ(''); return; }
    reveal.current = true;
    onToggleCompact();
    setSearching(true);
  };

  // Search mode: the server owns title matching and ranking — the slice's
  // rows render flat in its order, a project thread carrying its project's
  // name in muted text, and they never merge into the loaded pages.
  const ts = s.threadSearch;
  const projectName = (x) => (x.projectId ? projects.find((p) => p.id === x.projectId)?.name : '') || '';
  const searchResults = html`
    ${ts.rows.length > 0 && html`<ul class="flex flex-col gap-px pt-1">
      ${ts.rows.map((x) => html`<li key=${x.id}>${thread(x, false, null, projectName(x))}</li>`)}
    </ul>`}
    ${!ts.rows.length && (ts.status === 'idle' || ts.status === 'loading') && html`<div class="flex flex-col gap-2 px-2 pt-4">
      ${[70, 85, 60, 78, 66].map((w) => html`<div key=${w} class="skeleton h-4" style=${{ width: w + '%' }}></div>`)}
    </div>`}
    ${!ts.rows.length && ts.status === 'error' && html`<${ErrorBlock} class="mx-1 mt-2" title="Threads unavailable" message=${ts.error} onRetry=${() => searchThreads(ts.q)} />`}
    ${!ts.rows.length && ts.status === 'ready' && html`<p class="px-2.5 py-2 text-sm text-faint">Nothing loaded matches “${q}”.</p>`}
    ${ts.hasMore && html`<button onClick=${() => searchThreads(ts.q, true)} disabled=${ts.more}
      class="mt-1 w-full flex items-center justify-center gap-2 h-8 rounded-lg text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-60">
      ${ts.more && html`<${Spinner} />`} Load more
    </button>`}`;

  // One badge for whichever update is newer news: Core's when both wait.
  const updateTag = s.update?.available ? `Update available · ${s.update.latest}`
    : s.desktopUpdate?.available ? `Desktop update · ${s.desktopUpdate.latest}` : null;

  return html`<nav aria-label="Threads" class="flex flex-col h-full w-full bg-panel">
    <div class=${cx('flex shrink-0 items-center gap-2 px-3 window-drag', compact ? 'flex-col py-2' : 'h-12', desktop && !compact && 'md:max-lg:gap-1 md:max-lg:px-2')}>
      <${Logo} size=${22} />
      <span class=${cx('min-w-0 truncate font-semibold tracking-tight', compact && 'hidden')}>NusaShell</span>
      <span class=${cx('size-1.5 shrink-0 rounded-full', !compact && 'ml-1', desktop && !compact && 'md:max-lg:ml-0', s.conn === 'open' ? 'bg-ok' : s.conn === 'connecting' ? 'bg-warn' : 'bg-bad')}
        title=${s.conn === 'open' ? 'Connected' : s.conn === 'connecting' ? 'Connecting…' : 'Disconnected — retrying'}></span>
      <div class=${cx('flex shrink-0', compact ? 'flex-col items-center gap-1' : 'ml-auto')}>
        <${IconButton} icon="search" label="Search threads and projects" active=${searching} onClick=${openSearch}
          class=${desktop && !compact ? 'md:max-lg:w-7' : ''} />
        ${desktop && compact && html`<${IconButton} icon="message" label="Conversations" aria-controls="thread-list" onClick=${revealThreads} />`}
        ${desktop && html`<${IconButton} icon="sidebar" label=${compact ? 'Expand sidebar' : 'Collapse sidebar'} aria-expanded=${!compact}
          aria-controls="thread-list" onClick=${onToggleCompact} class=${!compact ? 'md:max-lg:w-7' : ''} />`}
      </div>
    </div>

    <div class="px-2 flex flex-col gap-0.5">
      <${BossEntry} row=${c.items.find(isBossRoom)} boss=${s.boss} active=${!!activeId && (activeId === s.boss?.conversationId || isBossRoom(c.items.find((x) => x.id === activeId)))} compact=${compact} />
      <button type="button" onClick=${() => newThreadIn('')}
        aria-label=${compact ? 'New thread' : undefined} data-tip=${compact ? 'New thread' : undefined}
        class=${cx('flex items-center rounded-lg hover:bg-hover text-left', compact ? 'mx-auto size-8 justify-center' : 'gap-2.5 h-8 px-2.5', s.route.view === 'home' && !s.newProjectId && 'bg-hover')}>
        <${Icon} name="plus" /><span class=${compact ? 'hidden' : undefined}>New thread</span>
      </button>
    </div>

    ${searching && !compact && html`<div class="px-3 pt-3">
      <${TextInput} inputRef=${searchInput} autofocus value=${q} onInput=${(e) => {
        // The first keystroke of a search remembers the list's scroll; the
        // unfiltered list gets it back when the query clears.
        if (!needle && listEl.current) savedScroll.current = listEl.current.scrollTop;
        setQ(e.target.value);
        searchThreadsSoon(e.target.value);
      }} placeholder="Search threads and projects…" aria-label="Search threads and projects" />
    </div>`}

    <div ref=${listEl} id=${desktop ? 'thread-list' : undefined} class=${cx('flex-1 min-h-0 overflow-y-auto px-2 pb-2', compact && 'hidden')}>
      ${needle ? searchResults : html`
      <div class="flex flex-col gap-px pt-4">
      <div data-drop-project="" onDragEnter=${(e) => aimThread(e, '')} onDragOver=${(e) => aimThread(e, '')}
        onDragLeave=${leaveTarget} onDrop=${(e) => dropThread(e, '')}>
        <${ThreadsRow} rowRef=${threadsHeading} open=${threadsOpen} rows=${loose} more=${c.hasMore} dropOver=${over === ''} onToggle=${() => setPref('threadsOpen', !threadsOpen)} />
        ${c.status === 'error' && html`<${ErrorBlock} class="mx-1" title="Threads unavailable" message=${c.error} onRetry=${() => loadConversations()} />`}
        ${threadsOpen && html`<div id="loose-threads" class="ml-3 pl-2 border-l border-line my-0.5">
          ${c.status === 'loading' && html`<div class="flex flex-col gap-2 px-2 py-1">
            ${[70, 85, 60, 78, 66].map((w) => html`<div key=${w} class="skeleton h-4" style=${{ width: w + '%' }}></div>`)}
          </div>`}
          ${c.status === 'ready' && !loose.length && !c.hasMore && html`<p class="px-2.5 py-1 text-xs text-faint">${c.items.some((x) => !isBossRoom(x)) ? 'No threads outside your projects.' : 'No threads yet. Start one from New thread.'}</p>`}
          <${WindowedRows} rows=${looseRows} keyOf=${threadRowKey} estimateOf=${threadRowHeight} heights=${threadHeights.current} scroller=${listEl}
            renderRow=${(row) => (row.id
              ? html`<div class="pb-px">${thread(row, true)}</div>`
              : html`<div class="px-2.5 pt-2 pb-0.5 text-2xs text-faint">${row.label}</div>`)} />
          ${(loose.length > s.threadsShown || c.hasMore || s.threadsShown > THREADS_HEAD) && html`<div class="flex gap-1">
            ${(loose.length > s.threadsShown || c.hasMore) && html`<button type="button" onClick=${moreThreads} disabled=${c.more}
              class="flex-1 flex items-center justify-center gap-2 h-7 rounded-md text-xs text-muted hover:bg-hover hover:text-fg disabled:opacity-60">
              ${c.more && html`<${Spinner} size=${12} />`} Load more
            </button>`}
            ${s.threadsShown > THREADS_HEAD && loose.length > THREADS_HEAD && html`<button type="button" onClick=${fewerThreads}
              class="flex-1 h-7 rounded-md text-xs text-muted hover:bg-hover hover:text-fg">Show less</button>`}
          </div>`}
        </div>`}
      </div>

      ${channelsVisible && html`<div>
        ${channelHits.length > 0 ? html`<${ChannelsRow} open=${channelsOpen} rows=${channelHits} onToggle=${() => setPref('channelsOpen', !channelsOpen)} />
          ${channelsOpen && html`<ul id="channel-rooms" class="ml-3 pl-2 border-l border-line flex flex-col gap-px my-0.5">
            ${channelHits.map((x) => html`<li key=${x.id}>${thread(x, true, x.links)}</li>`)}
          </ul>`}`
          : html`<div class="flex items-center gap-2 h-8 px-2.5 text-sm text-faint">
              <span>Channels unavailable</span>
              <button type="button" onClick=${() => loadChannelRooms()} class="text-accent hover:underline focus-visible:ring-1 ring-accent rounded">Retry</button>
            </div>`}
      </div>`}

      ${automationVisible && html`<div class="pb-1">
        <${AutomationsRow} open=${automationsOpen} count=${s.automationRooms.hasMore && s.automationRooms.total > automationRows.length ? `${automationRows.length}/${s.automationRooms.total}` : automationRows.length} onToggle=${() => setPref('automationRoomsOpen', !automationsOpen)} />
        ${s.automationRooms.status === 'error' && html`<div class="flex items-center gap-2 h-8 px-2.5 text-sm text-faint">
          <span>Automations unavailable</span>
          <button type="button" onClick=${() => (automationRoomsLastOperationMore() ? loadMoreAutomations() : loadAutomationRooms())} class="text-accent hover:underline focus-visible:ring-1 ring-accent rounded">Retry</button>
        </div>`}
        ${automationsOpen && html`<div id="automation-rooms">
          ${s.automationRooms.status === 'loading' && html`<div class="flex flex-col gap-2 px-2 pt-1 ml-3">
            ${[64, 76, 58].map((w) => html`<div key=${w} class="skeleton h-4" style=${{ width: w + '%' }}></div>`)}
          </div>`}
          ${automationStart > 0 && html`<button type="button" onClick=${() => setAutomationRoomsWindowStart(Math.max(0, automationStart - AUTOMATION_PAGE))}
            class="w-full h-7 rounded-md text-xs text-muted hover:bg-hover hover:text-fg">Show earlier</button>`}
          <ul class="ml-3 pl-2 border-l border-line flex flex-col gap-px my-0.5">
            ${automationWindow.map((x) => html`<li key=${x.id}>${thread(x, true)}</li>`)}
          </ul>
          ${automationStart + AUTOMATION_PAGE < automationRows.length && html`<button type="button" onClick=${() => setAutomationRoomsWindowStart(automationStart + AUTOMATION_PAGE)}
            class="w-full h-7 rounded-md text-xs text-muted hover:bg-hover hover:text-fg">Show later</button>`}
          ${s.automationRooms.hasMore && automationStart + AUTOMATION_PAGE >= automationRows.length && html`<button type="button" onClick=${loadMoreAutomations} disabled=${s.automationRooms.more}
            class="w-full flex items-center justify-center gap-2 h-8 rounded-lg text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-60">
            ${s.automationRooms.more && html`<${Spinner} />`} Load more
          </button>`}
        </div>`}
      </div>`}
      </div>

      <div class="flex items-center justify-between pl-2 pr-1 pt-5 pb-1 text-xs text-faint">
        <span>Projects</span>
        <${IconButton} icon="plus" size=${14} label="New project" class="size-6" onClick=${() => editProject({ isNew: true })} />
      </div>
      ${s.projects.status === 'loading' && html`<div class="flex flex-col gap-2 px-2 pt-1">${[60, 45].map((w) => html`<div key=${w} class="skeleton h-4" style=${{ width: w + '%' }}></div>`)}</div>`}
      ${s.projects.status === 'error' && html`<${ErrorBlock} class="mx-1" title="Projects unavailable" message=${s.projects.error} onRetry=${loadProjects} />`}
      ${s.projects.status === 'ready' && !projects.length && html`<button type="button" onClick=${() => editProject({ isNew: true })}
        class="w-full text-left px-2.5 py-1.5 text-sm text-faint hover:text-fg">Group threads by folder — create a project.</button>`}
      <ul class="flex flex-col gap-px">
        ${shownProjects.map(({ p, threads }) => {
          const open = needle ? true : !collapsed.has(p.id);
          return html`<li key=${p.id} data-drop-project=${p.id} onDragEnter=${(e) => aimThread(e, p.id)} onDragOver=${(e) => aimThread(e, p.id)}
            onDragLeave=${leaveTarget} onDrop=${(e) => dropThread(e, p.id)}>
            <${ProjectRow} project=${p} open=${open} count=${needle ? threads.length : Math.max(p.threads || 0, threads.length)} onToggle=${() => toggle(p.id)}
              target=${s.route.view === 'home' && s.newProjectId === p.id} dropOver=${over === p.id} />
            ${open && html`<ul class="ml-3 pl-2 border-l border-line flex flex-col gap-px my-0.5">
              ${threads.map((x) => html`<li key=${x.id}>${thread(x, true)}</li>`)}
              ${!needle && (p.threads || 0) > threads.length && threads.length >= PROJECT_THREADS && html`<li class="px-2 py-1 text-xs text-faint">${p.threads - threads.length} older threads not shown.</li>`}
              <li><button type="button" onClick=${() => newThreadIn(p.id)}
                class="w-full flex items-center gap-2 h-7 px-2 rounded-md text-xs text-faint hover:text-fg hover:bg-hover">
                <${Icon} name="plus" size=${13} /> New thread
              </button></li>
            </ul>`}
          </li>`;
        })}
      </ul>
      `}
    </div>

    ${updateTag && html`<a href="#/settings/about" aria-label=${compact ? updateTag : undefined}
      data-tip=${compact ? updateTag : undefined}
      class=${cx('flex items-center rounded-lg text-sm text-accent hover:bg-hover shrink-0', compact ? 'mx-auto mt-1 size-8 justify-center' : 'gap-2 mx-2 mt-1 px-3 h-9')}>
      <${Icon} name="download" /><span class=${compact ? 'hidden' : undefined}>${updateTag}</span>
    </a>`}

    <div class=${cx('shrink-0 border-t border-line px-2 pt-1.5 pb-[max(0.5rem,env(safe-area-inset-bottom))]', compact && 'mt-auto')}>
      <${UsageRings} compact=${compact} />
      <a href="#/leaderboard" aria-label=${compact ? 'Leaderboard' : undefined} data-tip=${compact ? 'Leaderboard' : undefined}
        class=${cx('flex items-center rounded-lg hover:bg-hover text-muted hover:text-fg', compact ? 'mx-auto size-8 justify-center' : 'gap-2.5 h-8 px-2.5', s.route.view === 'leaderboard' && 'bg-hover text-fg')}>
        <${Icon} name="trophy" /><span class=${compact ? 'hidden' : undefined}>Leaderboard</span>
      </a>
      <a href="#/telemetry" aria-label=${compact ? 'Telemetry' : undefined} data-tip=${compact ? 'Telemetry' : undefined}
        class=${cx('flex items-center rounded-lg hover:bg-hover text-muted hover:text-fg', compact ? 'mx-auto size-8 justify-center' : 'gap-2.5 h-8 px-2.5', s.route.view === 'telemetry' && 'bg-hover text-fg')}>
        <${Icon} name="pulse" /><span class=${compact ? 'hidden' : undefined}>Telemetry</span>
      </a>
      <a href="#/settings" aria-label=${compact ? 'Settings' : undefined} data-tip=${compact ? 'Settings' : undefined}
        class=${cx('flex items-center rounded-lg hover:bg-hover text-muted hover:text-fg', compact ? 'mx-auto size-8 justify-center' : 'gap-2.5 h-8 px-2.5', s.route.view === 'settings' && 'bg-hover text-fg')}>
        <${Icon} name="settings" /><span class=${compact ? 'hidden' : undefined}>Settings</span>
      </a>
    </div>

    <${Dialog} open=${!!confirm} onClose=${() => setConfirm(null)} title="Delete this thread?"
      footer=${html`<${Button} kind="ghost" autofocus onClick=${() => setConfirm(null)}>Keep</${Button}>
        <${Button} kind="danger" onClick=${() => { const id = confirm.id; setConfirm(null); removeRoomById(id); }}>Delete</${Button}>`}>
      <p class="text-muted">“${confirm?.title || 'Untitled thread'}” and its history are removed permanently.</p>
    </${Dialog}>
  </nav>`;
}

// ThreadsRow is the Threads section's header, like the two below it. The count
// is the threads loaded so far, with a + while the server has more. The mark
// says that one is working, also while it sits below the head or the section is
// folded.
function ThreadsRow({ rowRef, open, rows, more, onToggle, dropOver }) {
  return html`<button ref=${rowRef} type="button" data-threads-row onClick=${onToggle} aria-expanded=${open} aria-controls="loose-threads"
    class=${cx('w-full flex items-center gap-1.5 h-8 rounded-lg hover:bg-hover pl-1.5 pr-1 text-sm text-left focus-visible:ring-1 ring-accent', dropOver && DROP_TARGET)}>
    <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
    <${Icon} name="listBullet" size=${14} class="text-muted" />
    <span class="flex-1 truncate">Threads</span>
    ${rows.some(watching) && html`<span class="orb live" title="Working"></span>`}
    ${(rows.length > 0 || more) && html`<span class="text-2xs text-faint tabular-nums">${rows.length}${more ? '+' : ''}</span>`}
  </button>`;
}

// ChannelsRow is the Channels section's header: the same metrics as a project
// row, plus what the section holds that a folder cannot show — which channels
// answer these rooms, whether one is working, and how many rows there are. It
// is a button, never a drop target: a thread does not belong to "a chat".
function ChannelsRow({ open, rows, onToggle }) {
  // Every channel any row is answered on, WhatsApp first as the links popover
  // orders its rows, so the header says what the section holds at a glance.
  const channels = [...new Set(rows.flatMap((x) => (x.links || []).map((l) => l.channel)).filter(Boolean))]
    .sort((a, b) => (a === 'whatsapp' ? -1 : b === 'whatsapp' ? 1 : a.localeCompare(b)));
  const live = rows.some(watching);
  return html`<button type="button" onClick=${onToggle} aria-expanded=${open} aria-controls="channel-rooms"
    class="w-full flex items-center gap-1.5 h-8 rounded-lg hover:bg-hover pl-1.5 pr-1 text-sm text-left focus-visible:ring-1 ring-accent">
    <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
    <${Icon} name="message" size=${14} class="text-muted" />
    <span class="flex-1 truncate">Channels</span>
    ${live && html`<span class="orb live" title="Working"></span>`}
    ${channels.map((c) => html`<span key=${c} title=${channelName(c)}
      class="text-2xs leading-4 px-1 rounded border border-line text-faint">${channelBadge(c)}</span>`)}
    <span class="text-2xs text-faint tabular-nums">${rows.length}</span>
  </button>`;
}

function AutomationsRow({ open, count, onToggle }) {
  return html`<button type="button" onClick=${onToggle} aria-expanded=${open} aria-controls="automation-rooms"
    class="w-full flex items-center gap-1.5 h-8 rounded-lg hover:bg-hover pl-1.5 pr-1 text-sm text-left focus-visible:ring-1 ring-accent">
    <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
    <${Icon} name="clock" size=${14} class="text-muted" />
    <span class="flex-1 truncate">Automations</span>
    <span class="text-2xs text-faint tabular-nums">${count}</span>
  </button>`;
}

function ProjectRow({ project: p, open, count, onToggle, target, dropOver }) {
  const [menu, setMenu] = useState(false);
  const press = usePopoverTrigger(menu, setMenu);
  const pin = async () => {
    setMenu(false);
    try { await api.pinProject(p.id, !p.pinned); await loadProjects(); } catch (err) { toast('Could not update the project: ' + errorText(err), 'error'); }
  };
  const candidate = { kind: 'project', id: p.id, name: slug(p.name), detail: p.name };
  return html`<${ReferenceSource} candidate=${candidate} data-project-row=${p.id}
    class=${cx('group flex items-center rounded-lg hover:bg-hover', target && 'bg-hover', dropOver && DROP_TARGET)}>
    <button type="button" onClick=${onToggle} aria-expanded=${open} title=${p.folders.join('\n')}
      class="flex-1 min-w-0 flex items-center gap-1.5 h-8 pl-1.5 pr-1 text-sm text-left">
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
      <${Icon} name="layers" size=${14} class="text-muted" />
      <span class="flex-1 truncate">${p.name}</span>
      ${p.pinned && html`<${Icon} name="pin" size=${12} class="text-faint" />`}
      ${count > 0 && html`<span class="text-2xs text-faint tabular-nums group-hover:hidden">${count}</span>`}
    </button>
    <${IconButton} icon="more" size=${14} label=${'Project actions: ' + p.name} class="size-7 opacity-0 max-md:opacity-100 group-hover:opacity-100 focus:opacity-100"
      onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} />
    <${Popover} open=${menu} onClose=${() => setMenu(false)} layer="top" placement="bottom-end" label="Project actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setMenu(false)} />
      <${MenuItem} icon="plus" onClick=${() => { setMenu(false); newThreadIn(p.id); }}>New thread</${MenuItem}>
      <${MenuItem} icon="pin" onClick=${pin}>${p.pinned ? 'Unpin' : 'Pin to top'}</${MenuItem}>
      <${MenuItem} icon="pencil" onClick=${() => { setMenu(false); editProject(p); }}>Edit project</${MenuItem}>
    </${Popover}>
  </${ReferenceSource}>`;
}

// bossLine is the one line under NusaBoss's name: what most needs the owner
// first — an urgent incident, then work in progress, then the heartbeat.
export function bossLine(boss, row, now = Date.now()) {
  if (boss?.enabled === false) return { tone: 'faint', text: 'Off' };
  const urgent = (boss?.incidents || []).filter((i) => i.severity === 'urgent').length;
  if (urgent) return { tone: 'bad', text: urgent === 1 ? '1 urgent incident' : `${urgent} urgent incidents` };
  if (row && watching(row)) return { tone: 'muted', text: 'Working…' };
  const hb = boss?.heartbeat;
  if (!boss) return { tone: 'faint', text: 'Resident assistant' };
  if (!hb?.on) return { tone: 'faint', text: 'Heartbeat off' };
  if (hb.needsModel) return { tone: 'warn', text: 'Heartbeat needs a model' };
  const next = hb.nextAt ? new Date(hb.nextAt) : null;
  if (next && next.getTime() > now) {
    return { tone: 'faint', text: 'Next check ' + next.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) };
  }
  return { tone: 'faint', text: 'Heartbeat on' };
}

// BossEntry is NusaBoss's permanent place in the sidebar: always there, never
// in a project, never deleted. Its line says what needs the owner.
function BossEntry({ row, boss, active, compact }) {
  const id = row?.id || boss?.conversationId;
  if (!id) return null;
  const line = bossLine(boss, row);
  const live = row && watching(row);
  // Padding and icon slot match New thread / Settings (10 + 16 + 10 → text at 36px).
  // A 16px relative wrap anchors the incident dot without a tinted 24px badge.
  // In the rail the name and its line move to the tooltip; the urgent dot stays on the icon.
  return html`<a href=${'#/c/' + encodeURIComponent(id)} data-boss-entry aria-current=${active ? 'page' : undefined}
    aria-label=${compact ? 'NusaBoss' : undefined} data-tip=${compact ? 'NusaBoss · ' + line.text : undefined}
    class=${cx('flex items-center rounded-lg hover:bg-hover', compact ? 'mx-auto size-8 justify-center' : 'gap-2.5 min-h-10 py-1 px-2.5', active ? 'bg-hover text-fg' : 'text-muted hover:text-fg')}>
    <span class="relative size-4 shrink-0">
      <${Icon} name="shield" />
      ${line.tone === 'bad' && html`<span class="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-bad ring-2 ring-panel" aria-hidden="true"></span>`}
    </span>
    <span class=${cx('min-w-0 flex-1 leading-tight', compact && 'hidden')}>
      <span class="block text-sm font-medium text-fg">NusaBoss</span>
      <span class=${cx('block truncate text-2xs', line.tone === 'bad' ? 'text-bad' : line.tone === 'warn' ? 'text-warn' : line.tone === 'muted' ? 'text-muted' : 'text-faint')}>${line.text}</span>
    </span>
    ${live && !compact && html`<span class="orb live" title="Working"></span>`}
  </a>`;
}

// chats is optional: the linked chats of a room the Channels section lists.
// Every other list passes none, and the row reads exactly as it always has.
export function ThreadRow({ thread: x, active, compact, projects, onDelete, chats, project }) {
  const s = useStore();
  const [menu, setMenu] = useState(false);
  const press = usePopoverTrigger(menu, setMenu);
  const [moving, setMoving] = useState(false);
  const close = () => { setMenu(false); setMoving(false); };
  const deleting = s.deleting.includes(x.id);
  // A metadata write in flight: the row keeps working and says so in its time's place.
  const saving = !!s.writing[x.id];
  const work = rowWorkTitle(x);
  const status = rowStatus(x);
  // A channel row says what answers it when the room itself says nothing:
  // the turn's status wins, because it is happening now.
  const chatLine = !status && chats?.length ? chatSummary(chats) : '';
  // A failed last turn marks the row until the next turn runs — the server's
  // lifecycle is the fact, so the dot and the bad-toned status stay while the
  // record says failed and clear when a turn starts, not when the room opens.
  const failed = x.lifecycle === 'failed' && !watching(x);
  // A row carries the server's binding fact; the badge says it, and the
  // sentence is the same words the room uses. No extra read: the list
  // projection already carries bindingStatus.
  const bindFact = bindingFact(x);
  // A thread with no label cannot be named in a message: no drag, no action.
  const candidate = x.label ? { kind: 'conversation', id: x.id, name: x.label, detail: x.title || '' } : null;
  const avatar = roomAvatar(x);
  const body = html`<a href=${'#/c/' + encodeURIComponent(x.id)} aria-current=${active ? 'page' : undefined} data-thread-row=${x.id}
      title=${chats?.length ? chatTitles(chats) : undefined}
      class=${cx('flex-1 min-w-0 flex items-center gap-2 pl-2.5 pr-1 text-sm', status || chatLine ? 'min-h-8 py-1' : compact ? 'h-7' : 'h-8', active ? 'text-fg' : 'text-muted hover:text-fg')}>
      ${watching(x) ? html`<span class="orb live" title="Working"></span>` : failed ? html`<span class="size-2 shrink-0 rounded-full bg-bad" title="Last turn failed"></span>` : work ? html`<span class="orb idle" title=${work}></span>` : compact ? null : html`<span class="size-2 shrink-0"></span>`}
      <span data-avatar aria-hidden="true" class="flex size-5 shrink-0 items-center justify-center rounded-md bg-raised text-xs leading-none text-muted">${avatar.kind === 'icon' ? html`<${AvatarIcon} name=${avatar.name} size=${14} />` : avatar.text}</span>
      <span class="min-w-0 flex-1 flex flex-col">
        <span class="truncate flex items-center gap-1.5">
          ${x.title || 'Untitled thread'}
        </span>
        ${status
          ? html`<span class=${cx('truncate text-2xs', failed ? 'text-bad' : 'text-faint')}>${status}</span>`
          : (project || chatLine) ? html`<span class="truncate text-2xs text-faint">${project || chatLine}</span>` : null}
      </span>
      ${bindFact && html`<span data-binding-badge role="img" aria-label=${bindFact} title=${bindFact}
        class="size-1.5 shrink-0 rounded-full bg-warn"></span>`}
      ${x.pinned && compact && html`<${Icon} name="pin" size=${12} class="text-faint" />`}
      ${deleting
        ? html`<span class="flex items-center gap-1 text-2xs text-faint shrink-0"><${Spinner} size=${11} /> Deleting</span>`
        : saving
          ? html`<span title="Saving: a busy thread takes the change when its turn ends" class="flex items-center gap-1 text-2xs text-faint shrink-0"><${Spinner} size=${11} /> Saving…</span>`
          : html`<span class=${cx('text-2xs text-faint shrink-0 max-md:hidden', menu ? 'hidden' : 'group-hover:hidden group-focus-within:hidden')}>${relTime(x.updatedAt)}</span>`}
    </a>
    <span class=${cx(deleting ? 'hidden' : menu ? 'flex' : 'hidden max-md:flex group-hover:flex group-focus-within:flex')}>
      <${IconButton} icon="more" size=${14} label=${'Thread actions: ' + (x.title || 'Untitled thread')} class="size-7"
        onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} />
    </span>
    <${Popover} open=${menu} onClose=${close} layer="top" placement="bottom-end" label="Thread actions" class="sm:w-56 py-1">
      ${moving
        ? html`<div class="px-3 pt-1.5 pb-1 text-2xs text-faint">Move to</div>
          ${projects.map((p) => html`<${MenuItem} key=${p.id} icon="layers" disabled=${x.projectId === p.id}
            onClick=${() => { close(); annotateRoom(x.id, { projectId: p.id }); }}>${p.name}</${MenuItem}>`)}
          ${x.projectId && html`<${MenuItem} icon="x" onClick=${() => { close(); annotateRoom(x.id, { projectId: '' }); }}>No project</${MenuItem}>`}
          ${!projects.length && html`<p class="px-3 py-1.5 text-xs text-faint">No projects yet.</p>`}`
        : html`${candidate && html`<${ReferenceMenuItem} candidate=${candidate} onDone=${close} />`}
          <${MenuItem} icon="pin" onClick=${() => { close(); annotateRoom(x.id, { pinned: !x.pinned }); }}>${x.pinned ? 'Unpin' : 'Pin to top'}</${MenuItem}>
          ${!x.resident && html`<${MenuItem} icon="layers" onClick=${() => setMoving(true)}>Move to project…</${MenuItem}>`}
          <${MenuItem} icon="shield" onClick=${() => { close(); annotateRoom(x.id, { memoryOff: !x.memoryOff }); }}>${x.memoryOff ? 'Use memory here' : 'Keep memory out of here'}</${MenuItem}>
          <div class="my-1 border-t border-line"></div>
          <${MenuItem} icon="trash" danger onClick=${() => { close(); onDelete(); }}>Delete thread</${MenuItem}>`}
    </${Popover}>`;
  const rowClass = cx('group relative flex items-center rounded-lg', active ? 'bg-hover' : 'hover:bg-hover', deleting && 'opacity-50 pointer-events-none');
  const busy = deleting || saving || undefined;
  return candidate
    ? html`<${ReferenceSource} candidate=${candidate} class=${rowClass} aria-busy=${busy}>${body}</${ReferenceSource}>`
    : html`<div class=${rowClass} aria-busy=${busy}>${body}</div>`;
}

function MenuItem({ icon, children, onClick, danger, disabled }) {
  return html`<button type="button" onClick=${onClick} disabled=${disabled}
    class=${cx('w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover disabled:opacity-40 disabled:hover:bg-transparent', danger && 'text-bad')}>
    <${Icon} name=${icon} size=${15} /><span class="truncate">${children}</span>
  </button>`;
}
