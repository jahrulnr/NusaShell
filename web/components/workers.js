// The side pane's Workers tab: a parent thread's worker rooms, grouped by
// workerGroup and sortable, each row the sidebar's own ThreadRow. A row
// opens the worker's transcript inside the pane — read-only, no composer —
// and "Open as thread" is the way through to the full room.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { isBusy, loadHistory, loadWorkers, navigate, openRoom, room, rowStatus, watching } from '../lib/chat.js';
import { useFollow } from '../lib/follow.js';
import { Transcript } from './transcript.js';
import { ThreadRow } from './sidebar.js';
import { Icon } from './icons.js';
import { cx, ErrorBlock, IconButton, Spinner } from './ui.js';

const SORTS = [
  ['recent', 'Recent activity'],
  ['oldest', 'Oldest first'],
  ['status', 'Status'],
];

const ms = (v) => {
  const t = Date.parse(v || '');
  return Number.isNaN(t) ? 0 : t;
};

// sortWorkers orders a parent's worker rows for one sort mode without
// mutating the input. 'recent': updatedAt newest first. 'oldest': createdAt
// oldest first. 'status': running first (watching(x)), then failed, then
// interrupted, then approval, then every other lifecycle; ties by updatedAt
// newest first.
export function sortWorkers(items, mode) {
  const rows = [...items];
  if (mode === 'oldest') return rows.sort((a, b) => ms(a.createdAt) - ms(b.createdAt) || ms(b.updatedAt) - ms(a.updatedAt));
  if (mode === 'status') {
    const rank = (x) => {
      if (watching(x)) return 0;
      const life = x.lifecycle || '';
      if (life === 'failed') return 1;
      if (life === 'interrupted') return 2;
      if (life === 'approval') return 3;
      return 4;
    };
    return rows.sort((a, b) => rank(a) - rank(b) || ms(b.updatedAt) - ms(a.updatedAt));
  }
  return rows.sort((a, b) => ms(b.updatedAt) - ms(a.updatedAt));
}

// groupWorkers splits sorted rows into [{ key, label, items }] by workerGroup,
// keeping the row order inside each group; a group's position is its first
// row's position. An empty workerGroup is the group labelled 'Ungrouped'.
export function groupWorkers(sorted) {
  const groups = [];
  const byKey = new Map();
  for (const x of sorted) {
    const key = x.workerGroup || '';
    let g = byKey.get(key);
    if (!g) {
      g = { key, label: key || 'Ungrouped', items: [] };
      byKey.set(key, g);
      groups.push(g);
    }
    g.items.push(x);
  }
  return groups;
}

function GroupHead({ group, open, onToggle }) {
  return html`<button type="button" onClick=${onToggle} aria-expanded=${open}
    class="w-full flex items-center gap-1.5 h-8 pl-1.5 pr-1 rounded-lg hover:bg-hover text-[13px] text-left">
    <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
    <span class="flex-1 truncate">${group.label}</span>
    <span class="text-[11px] text-faint tabular-nums">${group.items.length}</span>
  </button>`;
}

// WorkerDetail is the pane's read-only view of one worker room: the same
// transcript the full room shows, without its composer. openRoom attaches
// a turn already running, so a live worker streams here like anywhere.
function WorkerDetail({ room: wr, row, onBack }) {
  const scroller = useRef();
  const follow = useFollow(scroller, { key: wr.id });
  useEffect(() => { openRoom(wr.id); }, [wr.id]);
  // A turn this pane never watched still lands in history: the stale mark
  // an activity frame leaves is the cue to read it again. A watched turn
  // refreshes itself at its terminal frame, so live skips the read.
  useEffect(() => {
    if (wr.histStale && !wr.live) loadHistory(wr);
  }, [wr.histStale, wr.live]);
  const info = wr.info || row || {};
  const status = rowStatus(info);
  const failed = info.lifecycle === 'failed' && !watching(wr);
  const title = wr.info?.title || row?.title || 'Untitled thread';
  return html`<div class="flex-1 min-h-0 flex min-w-0 flex-col">
    <div class="flex items-center gap-1 h-12 px-2 border-b border-line shrink-0 window-drag">
      <${IconButton} icon="chevronLeft" label="Back to workers" onClick=${onBack} />
      <div class="flex-1 min-w-0">
        <div class="truncate text-[13px] leading-5">${title}</div>
        ${status && html`<div class=${cx('truncate text-[11px]', failed ? 'text-bad' : 'text-faint')}>${status}</div>`}
      </div>
      <${IconButton} icon="expand" label="Open as thread" onClick=${() => navigate('#/c/' + encodeURIComponent(wr.id))} />
    </div>
    <div class="flex-1 min-h-0 min-w-0 flex flex-col">
      <div ref=${scroller} class="flex-1 min-h-0 overflow-y-auto">
        <div class="mx-auto w-full px-4">
          <${Transcript} room=${wr} scroller=${scroller} />
        </div>
      </div>
      ${follow.away && html`<div class="relative h-0 shrink-0">
        <button type="button" onClick=${follow.jump}
          class="absolute bottom-3 left-1/2 -translate-x-1/2 h-8 pl-2.5 pr-3 inline-flex items-center gap-1.5 rounded-full border border-line bg-raised text-[13px] text-fg shadow-pop hover:bg-hover">
          <${Icon} name="chevronDown" size=${15} /> ${isBusy(wr) ? 'Follow latest' : 'Jump to latest'}
        </button>
      </div>`}
    </div>
  </div>`;
}

export function WorkersPane({ room: r }) {
  useStore();
  const w = r.workers;
  const [sort, setSort] = useState('recent');
  const [open, setOpen] = useState(null);
  const [shut, setShut] = useState({});
  const openRow = open ? w.items.find((x) => x.id === open) : null;
  // A reload that drops the open worker returns to the list — its row is
  // gone, so there is nothing left to show.
  useEffect(() => {
    if (open && w.status === 'ready' && !openRow) setOpen(null);
  }, [open, openRow, w.status]);
  if (open && !(w.status === 'ready' && !openRow)) {
    return html`<${WorkerDetail} room=${room(open)} row=${openRow} onBack=${() => setOpen(null)} />`;
  }
  const groups = groupWorkers(sortWorkers(w.items, sort));
  return html`
    <div class="flex items-center gap-1 px-2 py-1.5 border-b border-line shrink-0" role="radiogroup" aria-label="Sort workers">
      ${SORTS.map(([v, label]) => html`<button key=${v} type="button" role="radio" aria-checked=${sort === v}
        class=${cx('px-2 h-6.5 py-1 rounded-md text-[12px]', sort === v ? 'bg-hover text-fg font-medium' : 'text-muted hover:text-fg')}
        onClick=${() => setSort(v)}>${label}</button>`)}
    </div>
    <div class="flex-1 min-h-0 overflow-y-auto py-1">
      ${!w.items.length && w.status === 'error' && html`<div class="px-3 py-2"><${ErrorBlock} title="Could not load workers" message=${w.error} onRetry=${() => loadWorkers(r)} /></div>`}
      ${!w.items.length && w.status === 'ready' && html`<p class="px-3 py-3 text-[13px] text-muted">No workers yet.</p>`}
      ${!w.items.length && (w.status === 'idle' || w.status === 'loading') && html`<div class="flex items-center gap-2 px-3 py-3 text-[13px] text-muted"><${Spinner} size=${12} /> Loading workers…</div>`}
      ${groups.map((g) => html`<div key=${g.key || 'ungrouped'}>
        <${GroupHead} group=${g} open=${!shut[g.key]} onToggle=${() => setShut((s) => ({ ...s, [g.key]: !s[g.key] }))} />
        ${!shut[g.key] && g.items.map((x) => html`<${ThreadRow} key=${x.id} thread=${x} onOpen=${setOpen} actions=${false} />`)}
      </div>`)}
    </div>`;
}
