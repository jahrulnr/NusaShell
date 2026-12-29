import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, state, emit, toast } from '../lib/store.js';
import { room, freshRoom, rename, removeRoom, runCommand, isBusy, openRoom, navigate, annotateRoom, watching, rowWorkTitle, rowStatus, isBossRoom, personaOf, setStudioMode, setStudioKindDraft, studioKind, studioEntryKind, studioSeedMissing, studioTaskState, STUDIO_TASKS, selection } from '../lib/chat.js';
import { BossStrip } from './boss.js';
import { useCommands } from '../lib/commands.js';
import { Icon, Logo } from './icons.js';
import { cx, Popover, IconButton, Dialog, Button, ErrorBlock, Spinner } from './ui.js';
import { LogoWave } from './wave.js';
import { Transcript, RoomLine, Markdown } from './transcript.js';
import { latestReview } from '../lib/turn.js';
import { useFollow } from '../lib/follow.js';
import { SetupWizard, needsSetup } from './setup.js';
import { setupWizardVisible } from '../lib/setup.js';
import { takeSetupSignInResult } from '../lib/keysignin.js';
import { Composer } from './composer.js';
import { PersonaChips, personaHeading } from './personas.js';
import { LabelChip, LinksMenu } from './links.js';
import { useBrowser } from './browser.js';
import { SidePane, paneTabs } from './sidepane.js';
import { useGitRepos } from '../lib/git.js';
import { placeParams, paneProjectId, remotePlace } from '../lib/place.js';
import { SelectionBar } from './selectionbar.js';
import { WindowControls } from './window-controls.js';

export function MenuButton() {
  return html`<${IconButton} icon="sidebar" label="Open sidebar" class="md:hidden" onClick=${() => { state.sidebarOpen = true; emit(); }} />`;
}

// PaneToggle is the header's one pane control: it closes an open side
// pane and reopens it on the last tab used (browser when none was, or
// when that tab is no longer offered here — a kept pane can outlive the
// folder it belonged to). A remembered Board is kept even while the
// thread's project is still unknown: the record has not landed, so Board
// is not offered yet — that is a wait, not a removal.
function PaneToggle({ room: r, pane, setPane }) {
  const remote = remotePlace(r);
  const repos = useGitRepos(placeParams(r), !remote);
  const pid = paneProjectId(r);
  const offered = paneTabs(pid, repos, remote);
  const known = offered.some((t) => t.id === r.paneLast) || (r.paneLast === 'board' && pid === undefined);
  const last = r.paneLast && known ? r.paneLast : 'browser';
  return html`<${IconButton} icon="panelRight" size=${15} label="Toggle right panel" title="Right panel"
    aria-pressed=${!!pane} active=${!!pane}
    onClick=${() => setPane(pane ? null : last)} />`;
}

export function Header({ room: r, pane, setPane }) {
  const [menu, setMenu] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const [confirm, setConfirm] = useState(false);
  const titleInput = useRef();
  // settle records that this edit already ended: Enter closes the field and
  // its own blur must not save it a second time.
  const settle = useRef('');
  useEffect(() => { if (editing) { titleInput.current?.focus(); titleInput.current?.select(); } }, [editing]);
  const title = r.info?.title || 'Untitled thread';
  const ws = r.info?.workspace;
  // A room on an SSH machine names the machine before the folder — the
  // path alone reads like a local one. Local rooms keep the folder chip.
  const sel = selection(r);
  const machine = sel.environment === 'ssh'
    ? (state.sshTargets?.items || []).find((t) => t.id === sel.environmentTargetId) : null;
  const machinePlace = sel.environment === 'ssh'
    ? `${machine?.name || 'SSH machine'} · ${ws || machine?.workspace || '~'}` : '';
  // Compact in this menu is the native action. An agent-reported compact is
  // a turn the composer sends; this button does not run it.
  const compact = useCommands(r).find((c) => c.name === 'compact' && c.native);
  // NusaBoss is permanent: clear and compact are its resets, never delete.
  const boss = isBossRoom({ id: r.id, ...r.info });

  // The field holds what is being typed, not the room's record: a refresh
  // that lands mid-edit must not rewrite the text under the cursor, and the
  // name only reaches the room when the owner commits it.
  const editTitle = () => { settle.current = ''; setDraft(r.info?.title || ''); setEditing(true); };
  const closeTitle = (how) => {
    if (settle.current) return;
    settle.current = how;
    setEditing(false);
    const next = draft.trim();
    if (how === 'save' && next && next !== (r.info?.title || '')) rename(r, next);
  };
  return html`<header class="flex items-center gap-1 h-12 px-2 sm:px-3 border-b border-line shrink-0 window-drag">
    <${MenuButton} />
    <div class="flex-1 min-w-0 flex items-center gap-3">
      ${editing
        ? html`<input ref=${titleInput} value=${draft} aria-label="Thread title" enterkeyhint="done"
            onInput=${(e) => setDraft(e.target.value)}
            onKeyDown=${(e) => { if (e.key === 'Enter') closeTitle('save'); if (e.key === 'Escape') closeTitle('cancel'); }}
            onBlur=${() => closeTitle('save')}
            class="flex-1 min-w-0 h-8 rounded-lg bg-raised border border-accent px-2 outline-none text-lg sm:text-base" />`
        : html`<button type="button" onClick=${editTitle} title="Rename" class="min-w-0 truncate text-left font-medium hover:text-fg px-1 rounded">${title}</button>`}
      ${boss && html`<span class="hidden sm:inline-flex items-center gap-1 h-5 px-1.5 rounded-md bg-accent/15 text-accent text-2xs font-semibold uppercase tracking-[0.06em] shrink-0"
        title="The resident assistant — permanent, one per installation"><${Icon} name="shield" size=${11} /> Resident</span>`}
      <${LabelChip} room=${r} />
      ${r.info?.memoryOff && html`<span class="hidden sm:flex items-center gap-1 text-2xs text-faint shrink-0" title="Memory is off for this thread">
        <${Icon} name="shield" size=${12} /> No memory</span>`}
      ${r.info?.sandboxed && html`<span class="inline-flex items-center gap-1 h-5 px-1.5 rounded-md bg-accent/15 text-accent text-2xs font-semibold uppercase tracking-[0.06em] shrink-0 max-w-28 sm:max-w-none"
        title="Commands and file tools reach only this project's folders. No browser, computer use, plugins, memory, or your profile. The internet stays open."><span class="truncate">Sandboxed</span></span>`}
      ${r.info?.localModels?.only && html`<span class="inline-flex items-center gap-1 h-5 px-1.5 rounded-md bg-accent/15 text-accent text-2xs font-semibold shrink-0 max-w-28 sm:max-w-none"
        title="Commands, web tools, the browser, MCP servers, and chat channels can still send data out. What was sent before is not recalled."
        aria-label="Local models only"><${Icon} name="shield" size=${11} class="shrink-0" /><span class="truncate">Local models only</span></span>`}
      ${sel.environment === 'ssh'
        ? html`<span class="hidden sm:flex items-center gap-1.5 text-sm text-faint min-w-0" title=${machinePlace}>
          <${Icon} name="server" size=${14} /><span class="truncate max-w-56">${machinePlace}</span>
        </span>`
        : ws && html`<span class="hidden sm:flex items-center gap-1.5 text-sm text-faint min-w-0" title=${ws}>
          <${Icon} name="folder" size=${14} /><span class="truncate max-w-56">${ws.split('/').pop()}</span>
        </span>`}
    </div>
    ${!editing && html`<${PaneToggle} room=${r} pane=${pane} setPane=${setPane} />`}
    ${!editing && html`<div class="relative">
      <${IconButton} icon="more" label="Thread actions" onClick=${() => setMenu(!menu)} aria-expanded=${menu} />
      <${Popover} open=${menu} onClose=${() => setMenu(false)} placement="bottom-end" label="Thread actions" class="sm:w-56 py-1">
        <button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover" onClick=${() => { setMenu(false); editTitle(); }}>
          <${Icon} name="pencil" size=${15} /> Rename
        </button>
        ${compact && html`<button type="button" disabled=${compact.enabled === false || isBusy(r) || !!r.command}
          title=${compact.enabled === false ? (compact.reason || 'Not available now') : 'Summarize older history to free context'}
          class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover disabled:opacity-40 disabled:hover:bg-transparent"
          onClick=${() => { setMenu(false); runCommand(r, 'compact'); }}>
          <${Icon} name="compress" size=${15} /> Compact history
        </button>`}
        <button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover"
          title=${r.info?.memoryOff ? 'Let this thread read and save memories again' : 'This thread stops reading and saving memories; nothing is deleted'}
          onClick=${async () => { setMenu(false); const off = !r.info?.memoryOff; if (!await annotateRoom(r.id, { memoryOff: off })) return;
            toast(off ? 'Memory is off for this thread.' : 'Memory is back on for this thread.'); }}>
          <${Icon} name="shield" size=${15} /> ${r.info?.memoryOff ? 'Use memory here' : 'Keep memory out of here'}
        </button>
        <a href=${`/api/conversations/${encodeURIComponent(r.id)}/export`} download onClick=${() => setMenu(false)}
          title="Download the whole thread as JSON" class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover">
          <${Icon} name="download" size=${15} /> Export as JSON
        </a>
        <${LinksMenu} room=${r} />
        <div class="my-1 border-t border-line"></div>
        ${boss
          ? html`<button type="button" disabled=${isBusy(r) || !!r.command || !r.info?.messageCount}
              title=${!r.info?.messageCount ? 'Nothing to clear' : 'Start NusaBoss over with an empty history — it stays, only the conversation goes'}
              class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover text-bad disabled:opacity-40 disabled:hover:bg-transparent"
              onClick=${() => { setMenu(false); runCommand(r, 'clear'); }}>
              <${Icon} name="eraser" size=${15} /> Clear history
            </button>`
          : html`<button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 hover:bg-hover text-bad" onClick=${() => { setMenu(false); setConfirm(true); }}>
              <${Icon} name="trash" size=${15} /> Delete thread
            </button>`}
      </${Popover}>
    </div>`}
    <${WindowControls} />
    <${Dialog} open=${confirm} onClose=${() => setConfirm(false)} title="Delete this thread?"
      footer=${html`<${Button} kind="ghost" autofocus onClick=${() => setConfirm(false)}>Keep</${Button}>
        <${Button} kind="danger" onClick=${() => { setConfirm(false); removeRoom(r); }}>Delete</${Button}>`}>
      <p class="text-muted">“${title}” and its history are removed permanently. Running or queued turns in it stop.</p>
    </${Dialog}>
  </header>`;
}

export function ChatView({ id }) {
  useStore();
  const r = room(id);
  // The pane belongs to the room, so it is kept with the thread's view.
  // paneLast remembers the tab so the header toggle can reopen it.
  const pane = r.pane || null;
  const setPane = (p) => { if (p) r.paneLast = p; r.pane = p; emit(); };
  const browser = useBrowser(r, pane, setPane);
  const scroller = useRef();
  const follow = useFollow(scroller, { key: id, startAway: !!(r.scrollAnchor && !r.scrollAnchor.bottom) });

  if (r.infoStatus === 'notfound') {
    return html`<div class="flex flex-col h-full">
      <header class="flex items-center h-12 px-2 border-b border-line window-drag"><${MenuButton} /><div class="flex-1"></div><${WindowControls} /></header>
      <div class="flex-1 grid place-items-center p-6 text-center">
        <div>
          <p class="font-medium">Thread not found</p>
          <p class="text-muted text-sm mt-1">It may have been deleted in another tab.</p>
          <${Button} class="mt-4" onClick=${() => navigate('#/')}>Start a new thread</${Button}>
        </div>
      </div>
    </div>`;
  }

  if (state.deleting.includes(r.id)) {
    return html`<div class="flex flex-col h-full min-w-0">
      <${Header} room=${r} pane=${pane} setPane=${setPane} />
      <div class="flex-1 grid place-items-center p-6 text-center">
        <div class="flex items-center gap-2 text-muted"><${Spinner} /> Deleting thread…</div>
      </div>
    </div>`;
  }

  return html`<div class="flex h-full min-w-0">
  <div class="flex-1 flex flex-col h-full min-w-0">
    <${Header} room=${r} pane=${pane} setPane=${setPane} />
    ${isBossRoom({ id: r.id, ...r.info }) && html`<${BossStrip} room=${r} />`}
    ${r.info?.sidekickOf && html`<${SidekickStrip} />`}
    ${r.infoStatus === 'error' && html`<div class="px-4 pt-3"><${ErrorBlock} title="Could not load thread details" message=${r.infoError} onRetry=${() => openRoom(r.id)} /></div>`}
    <div ref=${scroller} class="flex-1 min-h-0 overflow-y-auto" style="overflow-anchor:none">
      <div class="mx-auto w-full max-w-3xl px-4 sm:px-6">
        <${Transcript} room=${r} scroller=${scroller} away=${follow.away} onAnchorLost=${follow.jump} />
      </div>
    </div>
    <${SelectionBar} room=${r} scroller=${scroller} onHold=${follow.hold} />
    ${follow.away && html`<div class="relative h-0">
      <button type="button" onClick=${follow.jump}
        class="absolute bottom-3 left-1/2 -translate-x-1/2 h-8 pl-2.5 pr-3 inline-flex items-center gap-1.5 rounded-full border border-line bg-raised text-sm text-fg shadow-pop hover:bg-hover">
        <${Icon} name="chevronDown" size=${15} /> ${isBusy(r) ? 'Follow latest' : 'Jump to latest'}
      </button>
    </div>`}
    <div class="mx-auto w-full max-w-3xl px-4 sm:px-6 empty:hidden"><${RoomLine} room=${r} /></div>
    <div class="mx-auto w-full max-w-3xl px-2 sm:px-4">
      <${Composer} room=${r} />
    </div>
  </div>
  <${SidePane} room=${r} browser=${browser} pane=${pane} setPane=${setPane} />
  </div>`;
}

// The Critic is a one-shot, not a room that accepts messages. Open uses the
// lead's normal room subscription to show the recorded exchange in order.
export function CriticConversation({ id }) {
  useStore();
  const r = room(id);
  const review = r.infoStatus === 'notfound' ? null : latestReview(r);
  const view = review?.view;
  const back = '#/c/' + encodeURIComponent(id);
  const error = r.hist.status === 'error' ? r.hist.error : r.infoStatus === 'error' ? r.infoError : '';
  return html`<div class="flex flex-col h-full min-w-0">
    <header class="flex items-center gap-2 h-12 px-2 sm:px-4 border-b border-line window-drag shrink-0">
      <${MenuButton} />
      <h1 class="font-semibold text-lg min-w-0 truncate flex-1">Critic conversation</h1>
      <a href=${back} class="text-xs text-accent hover:underline shrink-0 px-1 py-2">Lead thread</a>
      <${WindowControls} />
    </header>
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-3xl px-4 sm:px-6 py-4 flex flex-col gap-4">
        ${review ? html`
          ${view.message && html`<section class="min-w-0 ml-auto max-w-full rounded-xl bg-raised px-4 py-3">
            <h2 class="text-xs text-muted mb-1.5">Lead · Sent to the critic</h2>
            <${Markdown} text=${view.message} room=${r} />
          </section>`}
          <section class="min-w-0">
            <h2 class="text-xs text-muted mb-1.5" role="status">${review.state === 'stopped' ? 'Critic stopped' : view.verb}</h2>
            ${view.critique ? html`
              <${Markdown} text=${view.critique} room=${r} />
              ${view.cut && html`<p class="text-xs text-warn mt-2">The review was longer than this; the rest was cut.</p>`}`
              : html`<p class="text-sm text-muted whitespace-pre-wrap break-words">${review.state === 'stopped' ? 'The review stopped when the turn ended.' : view.note || (review.state === 'running' ? 'The critic is still working…' : 'No result recorded.')}</p>`}
          </section>`
          : r.infoStatus === 'notfound' ? html`<p class="text-sm text-muted">Lead thread not found.</p>`
            : error ? html`<${ErrorBlock} title="Could not load the review" message=${error} onRetry=${() => openRoom(id)} />`
              : r.hist.status === 'loading' ? html`<div role="status" aria-label="Loading the review" class="space-y-4">
                  <div class="skeleton h-14 w-2/3 ml-auto rounded-xl"></div><div class="skeleton h-8 w-1/2 rounded-lg"></div>
                </div>`
                : html`<p class="text-sm text-muted">No critic review is available in this thread.</p>`}
      </div>
    </div>
  </div>`;
}

// SidekickStrip marks a fusion's sidekick thread: it is reached from its
// lead, stays out of the thread list, and what the owner types here goes to
// the sidekick directly — the lead does not see it.
function SidekickStrip() {
  const full = 'Fusion sidekick. Its lead hands it work here; a message you type goes to the sidekick only.';
  // The long sentence clipped to "…a" on a phone and dropped the one fact
  // that matters there: what you type does not reach the lead. Mobile gets a
  // shorter line that says exactly that, and the strip grows to hold it
  // instead of squeezing it into the desktop bar height. The way back to the
  // lead lives in the composer tray, beside the field it explains.
  return html`<div class="flex items-start sm:items-center gap-2 px-3 sm:px-4 py-1.5 sm:py-0 sm:h-9 border-b border-line bg-raised text-xs shrink-0">
    <${Icon} name="link" size=${13} class="text-accent shrink-0 mt-0.5 sm:mt-0" />
    <span class="flex-1 min-w-0 text-muted leading-snug sm:truncate" title=${full}>
      <span class="sm:hidden">Sidekick thread — what you type here goes to the sidekick, not the lead.</span>
      <span class="hidden sm:inline">${full}</span>
    </span>
  </div>`;
}

// MissingView answers an address the app cannot route. The server serves
// the shell for a browser navigation to an unknown path, so the visitor
// sees what happened — and a way back — instead of a dead page or the
// home screen under a URL that never resolves.
export function MissingView({ path }) {
  return html`<div class="flex flex-col h-full">
    <header class="flex items-center h-12 px-2 border-b border-line window-drag"><${MenuButton} /><div class="flex-1"></div><${WindowControls} /></header>
    <div class="flex-1 grid place-items-center p-6 text-center">
      <div class="w-full max-w-md">
        <${LogoWave} />
        <h1 class="mt-4 text-xl font-semibold tracking-tight">Page not found</h1>
        <p class="text-muted text-sm mt-1">Nothing lives at this address.</p>
        ${path && html`<p class="mt-2 font-mono text-xs text-faint break-all">${path}</p>`}
        <${Button} kind="primary" class="mt-5" onClick=${() => navigate('#/')}>Go to threads</${Button}>
      </div>
    </div>
  </div>`;
}

// STUDIO_TASK_META is the presentation half of the four creation tasks;
// availability and model facts come from studioTaskState, never from here.
const STUDIO_TASK_META = {
  image: { label: 'Image', icon: 'image' },
  video: { label: 'Video', icon: 'video' },
  speech: { label: 'Speech', icon: 'volume' },
  music: { label: 'Music', icon: 'music' },
};
const STUDIO_SETTINGS_HREF = { image: '#/settings/models/image', video: '#/settings/models/video', speech: '#/settings/models/audio', music: '#/settings/models/audio' };

// StudioTasks is the creation-task choice inside the Studio entry: one
// radio per task, each naming the model that would serve it right now —
// the room's effective selection for the active task, the seed preview
// for the rest — so a task never implies generation its declared
// capability data cannot back. A task with no usable model stays
// selectable: choosing it surfaces the linked next step here and the
// composer simply cannot send, which is clearer than hiding the task.
function StudioTasks({ room }) {
  const kind = studioKind(room);
  const states = STUDIO_TASKS.map((task) => studioTaskState(room, task));
  const active = states.find((t) => t.active);
  const pick = (task) => {
    if (task === kind) return;
    const cleared = setStudioKindDraft(room, kind, task);
    setStudioMode(room, task);
    if (cleared) toast(cleared, 'info');
  };
  return html`<div class="mb-5 px-1">
    <div role="radiogroup" aria-label="Studio task" class="grid grid-cols-2 gap-2 sm:grid-cols-4">
      ${states.map((t) => {
        const meta = STUDIO_TASK_META[t.kind];
        const on = t.active;
        const line = t.checking ? 'Checking…'
          : t.available ? (t.model?.name || t.modelId)
          : 'No model';
        const detail = t.available && t.provider ? `${t.provider.name || t.provider.id} / ${t.model?.name || t.modelId}` : line;
        return html`<button key=${t.kind} type="button" role="radio" aria-checked=${on} onClick=${() => pick(t.kind)}
          title=${detail}
          class=${cx('min-w-0 rounded-xl border px-3 py-2 text-left transition-colors',
            on ? 'border-[color-mix(in_srgb,var(--accent)_55%,var(--line))] bg-[color-mix(in_srgb,var(--accent)_12%,transparent)]'
              : 'border-line hover:bg-hover',
            !t.available && !t.checking && !on && 'opacity-60')}>
          <span class="flex items-center gap-1.5 text-sm font-medium">
            <${Icon} name=${meta.icon} size=${15} class=${on ? 'text-accent' : 'text-muted'} />
            <span class="truncate">${meta.label}</span>
          </span>
          <span class=${cx('mt-0.5 block truncate text-2xs', on ? 'text-muted' : 'text-faint')}>${line}</span>
        </button>`;
      })}
    </div>
    ${active && studioSeedMissing(room) && !active.checking && html`<p class="mt-2 text-xs text-muted">
      No ${active.kind} model is available. <a href=${STUDIO_SETTINGS_HREF[active.kind]} class="text-accent hover:underline">Configure one in Settings → Models</a>.
    </p>`}
  </div>`;
}

export function HomeView() {
  const s = useStore();
  const r = s.mintingRoom || freshRoom();
  const recent = s.convs.items.slice(0, 4);
  const [held, setHeld] = useState(false);
  // A key sign-in callback parks its result for the wizard; it is taken
  // once here, as state, so a providers reload cannot drop the resume.
  const [resume, setResume] = useState(() => takeSetupSignInResult(globalThis.sessionStorage));
  const setup = setupWizardVisible({ held, needsSetup: needsSetup(s), resultPending: resume !== null });
  // Both lists still loading on a first visit: hold the composer back so a
  // fresh install does not flash it before the wizard.
  const waiting = !setup && !s.providers.items.length && !s.agents.items.length
    && (s.providers.status === 'loading' || s.agents.status === 'loading');
  const controls = !setup && !waiting;
  const pane = controls ? r.pane || null : null;
  const setPane = (p) => { if (p) r.paneLast = p; r.pane = p; emit(); };
  const browser = useBrowser(r, pane, setPane);
  // The new thread is already a conversation: it keeps the thread view's
  // scroller and composer row, so the first send draws the transcript in
  // place and the address turning into #/c/<id> moves nothing.
  const scroller = useRef();
  const kind = studioKind(r);
  const headings = { image: 'What should we draw?', video: 'What should we film?', speech: 'What should it say?', music: 'What should it sound like?' };
  // The top-level choice is the path, not the medium: Agent stays its own
  // mode; the four media tasks live inside the Studio entry.
  const modes = [{ id: '', label: 'Agent' }, { id: 'studio', label: 'Studio' }];
  // shown: the room the home draws as a conversation. It is the fresh room
  // once its first message is on its way, and for the one frame after the
  // server mints the id it is the room itself — the address change has not
  // landed yet, and the fresh room the store now holds is empty. Either way
  // the empty state gives way to the same Transcript the thread renders, in
  // the same container, so the swap paints one uninterrupted frame.
  const shown = r.live || r.pendingOpen;
  // The empty home is a page to read from its top; only a conversation follows,
  // from its first message on, wherever the home was scrolled.
  const follow = useFollow(scroller, { key: shown ? r.key : '', enabled: controls && !!shown });
  return html`<div class="flex h-full min-w-0">
    <div class="flex-1 min-w-0 flex flex-col h-full">
      <header class=${cx('flex items-center gap-1 h-12 px-2 sm:px-3 shrink-0 window-drag', controls && 'border-b border-line', !controls && 'md:hidden')}>
        <${MenuButton} />
        <div class="flex-1"></div>
        ${controls && html`<${PaneToggle} room=${r} pane=${pane} setPane=${setPane} />`}
        <${WindowControls} />
      </header>
      ${!controls && html`<div class="flex-1 min-h-0 overflow-y-auto">
        ${setup ? html`<${SetupWizard} resume=${resume} onHold=${() => setHeld(true)} onDone=${() => { setResume(null); setHeld(false); }} />`
        : html`<div class="min-h-full flex flex-col justify-center mx-auto w-full max-w-2xl px-3 sm:px-4 py-10"><div class="flex items-center justify-center gap-2 text-muted"><${Spinner} /> Loading…</div></div>`}
      </div>`}
      ${controls && html`<div ref=${scroller} class="flex-1 min-h-0 overflow-y-auto" style="overflow-anchor:none">
        ${shown
          ? html`<div class="mx-auto w-full max-w-3xl px-4 sm:px-6"><div class="fade-in"><${Transcript} room=${r} scroller=${scroller} away=${follow.away} /></div></div>`
          : html`<div class="min-h-full flex flex-col mx-auto w-full max-w-3xl px-4 sm:px-6">
          <div data-home-empty class="flex-1 flex flex-col justify-center py-10">
            ${!r.sideOf && html`<div class="flex justify-center mb-5">
              <div role="radiogroup" aria-label="Thread type" class="inline-flex items-center rounded-full border border-line bg-raised p-0.5 shadow-sm">
                ${modes.map((m) => {
                  const on = m.id === 'studio' ? !!kind : !kind;
                  return html`<button key=${m.id || 'agent'} type="button" role="radio" aria-checked=${on}
                  onClick=${() => {
                    if (m.id === 'studio') {
                      if (kind) return;
                      const task = studioEntryKind(r);
                      const cleared = setStudioKindDraft(r, '', task);
                      setStudioMode(r, task);
                      if (cleared) toast(cleared, 'info');
                    } else {
                      if (!kind) return;
                      const cleared = setStudioKindDraft(r, kind, '');
                      setStudioMode(r, '');
                      if (cleared) toast(cleared, 'info');
                    }
                  }}
                  class=${'h-7 px-3.5 rounded-full text-sm transition-colors ' + (on ? 'bg-accent text-accent-fg font-medium' : 'text-muted hover:text-fg')}>${m.label}</button>`;
                })}
              </div>
            </div>`}
            ${!r.sideOf && kind && html`<${StudioTasks} room=${r} />`}
            <div class="flex items-center gap-2.5 mb-5 px-1">
              <${Logo} size=${28} />
              <h1 class="text-xl font-semibold tracking-tight">${r.sideOf ? 'Side chat' : headings[kind] || personaHeading(personaOf(r))}</h1>
            </div>
            ${!r.sideOf && !kind && html`<${PersonaChips} room=${r} />`}
            ${recent.length > 0 && html`<div class="mt-8 px-1">
              <div class="text-xs text-faint mb-2">Recent</div>
              <div class="grid sm:grid-cols-2 gap-2">
                ${recent.map((c) => {
                  const work = rowWorkTitle(c);
                  const status = rowStatus(c);
                  return html`<a key=${c.id} href=${'#/c/' + encodeURIComponent(c.id)}
                  class="flex items-center gap-2 rounded-xl border border-line px-3 py-2.5 text-sm hover:bg-hover min-w-0">
                  ${watching(c) ? html`<span class="orb live" title="Working"></span>` : work ? html`<span class="orb idle" title=${work}></span>` : html`<${Icon} name="chevronRight" size=${14} class="text-faint" />`}
                  ${c.runtime === 'studio' && html`<${Icon} name=${c.studio === 'speech' ? 'volume' : c.studio} size=${14} class="text-accent shrink-0" />`}
                  <span class="min-w-0 flex-1">
                    <span class="block truncate">${c.title || 'Untitled thread'}</span>
                    ${status && html`<span class="block truncate text-2xs text-faint">${status}</span>`}
                  </span>
                </a>`;
                })}
              </div>
            </div>`}
          </div>
        </div>`}
      </div>
      ${follow.away && html`<div class="relative h-0">
        <button type="button" onClick=${follow.jump}
          class="absolute bottom-3 left-1/2 -translate-x-1/2 h-8 pl-2.5 pr-3 inline-flex items-center gap-1.5 rounded-full border border-line bg-raised text-sm text-fg shadow-pop hover:bg-hover">
          <${Icon} name="chevronDown" size=${15} /> ${isBusy(r) ? 'Follow latest' : 'Jump to latest'}
        </button>
      </div>`}
      <div class="mx-auto w-full max-w-3xl px-2 sm:px-4">
        ${r.sideOf && html`<div class="flex items-center gap-2 mb-2 pl-3 pr-1 h-9 rounded-xl border border-line bg-panel text-sm text-muted min-w-0">
          <${Icon} name="sideChat" size=${15} class="text-accent" />
          <span class="shrink-0">From</span>
          <a href=${'#/c/' + encodeURIComponent(r.sideOf.id)} title="Back to that thread" class="min-w-0 truncate text-fg hover:underline">${r.sideOf.title}</a>
          <span class="flex-1"></span>
          <${IconButton} icon="x" size=${14} label="Discard the side chat" class="size-7 shrink-0"
            onClick=${() => { r.sideOf = null; r.draft = ''; r.refs = []; r.lostRefs = []; r.quotes = []; emit(); }} />
        </div>`}
        <${Composer} room=${r} />
      </div>`}
    </div>
    <${SidePane} room=${r} browser=${browser} pane=${pane} setPane=${setPane} />
  </div>`;
}
