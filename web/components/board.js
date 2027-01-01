// The project board in a thread's side pane: a filterable ticket list built
// for a narrow column, a one-column ticket view with its timeline and
// composer, and an inline new-ticket form. Tickets are the project's shared
// memory of work — the owner reads and edits them here, threads work them
// through their board tools, and `resource.changed` socket notices keep
// every open pane current without a poll.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText, ticketRef } from '../lib/api.js';
import { state, useStore, emit, toast, askConfirm, currentRoomId } from '../lib/store.js';
import { loadProjectThreads, PROJECT_THREADS } from '../lib/chat.js';
import { createTicketDetail } from '../lib/ticket-detail.js';
import { ticketCandidate, filterQuery, refQuery, activeFilterChips, defaultFilters, blockedSummary, threadName, actorLabel, actorHref, noteActorWire, refreshActorStatus, STATUS, KIND, PRIORITY, STATUS_ORDER, KIND_ORDER, PRIORITY_ORDER } from '../lib/board.js';
import { onResourceChange } from '../lib/freshness.js';
import { neighbour, recentTickets, recordRecent } from '../lib/board-nav.js';
import { useAutoGrow } from '../lib/autogrow.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';
import { openPreview, openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { MdEditor, dropReferenceText } from './mdeditor.js';
import { readDrag, dragKind, DRAG_KINDS } from '../lib/dnd.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, IconButton, Popover, Select, Spinner, TextInput, Toggle, ShowMoreBar, relTime } from './ui.js';

const PAGE = 50;
// MAX_FILES is what one request carries; MAX_TICKET_FILES is what a ticket's
// description may hold in all (the server's aggregate cap).
const MAX_FILES = 10;
const MAX_TICKET_FILES = 20;
const MAX_FILE_BYTES = 25 * 1024 * 1024;


const fmtSize = (n) => (n < 1024 ? n + ' B' : n < 1 << 20 ? (n / 1024).toFixed(1) + ' KB' : (n / (1 << 20)).toFixed(1) + ' MB');

// assigneeName renders one actor view for rows and fields.
function actorName(a) {
  if (!a) return 'Unassigned';
  if (a.kind === 'owner') return 'Owner';
  return a.name ? (a.id ? '@' + a.name.replace(/^@/, '') : a.name) : 'a thread';
}

function Markdown({ text, class: cls }) {
  const ref = useRef();
  const conversationId = currentRoomId();
  useLayoutEffect(() => { if (ref.current) renderInto(ref.current, text || '', { conversationId }); }, [text, conversationId]);
  useEffect(() => () => ref.current && disposeTree(ref.current), []);
  return html`<div ref=${ref} class=${cx('md', cls)} onClick=${(e) => { if (!openFileLink(e) && !openDiagramLink(e)) handleCopyClick(e); }} onKeyDown=${openDiagramKey}></div>`;
}

// useThreads makes sure the project's thread list is loaded (assignee
// choices, watcher names) and answers it.
function useThreads(pid) {
  useStore();
  useEffect(() => { if (pid && !state.projectThreads[pid]) loadProjectThreads(pid); }, [pid]);
  return state.projectThreads[pid] || [];
}

// ---------- the pane root ----------

// normalizeTicketRef folds the spellings one ticket answers to — '#7',
// '7', '0007' — into the list's canonical number, so a transcript shortcut
// and an open detail compare equal however either side wrote the ref.
const normalizeTicketRef = (ref) => ticketRef(ref).replace(/^0+(?=\d+$)/, '');

export function BoardPane({ projectId, open, room, active = true }) {
  useStore();
  const gen = useRef(0);
  const dgen = useRef(0);
  const detailRef = useRef('');
  // ctlRef holds the opened ticket's detail controller — one per ticket,
  // disposed on back, forget, ticket change, and unmount.
  const ctlRef = useRef({ ref: '', ctl: null });
  const root = useRef();
  const listScroll = useRef(null);
  const scrollTopRef = useRef(0);
  // listReturn is where Back lands the list: the keyboard-active row's ref
  // and the scroll offset, captured when a ticket opens from the list view
  // and consumed by the restore effect once the list is back.
  const listReturn = useRef(null);
  const latest = useRef(null);
  // kept is the room's board slice as this mount finds it — projectId must
  // match or the slice belongs to another board and is ignored. When the
  // view document is still in flight it is not here yet; the effect below
  // applies it once r.view.ready lands.
  const keptRaw = room?.panes?.board;
  const kept = keptRaw && typeof keptRaw === 'object' && keptRaw.projectId === projectId ? keptRaw : null;
  // A transcript shortcut (room.boardOpen) wins over the kept ticket.
  const keptTicket = kept?.view?.name === 'ticket' && typeof kept.view.ref === 'string' && kept.view.ref && !room?.boardOpen?.ref
    ? normalizeTicketRef(kept.view.ref) : '';
  const [view, setView] = useState(() => {
    if (keptTicket) {
      detailRef.current = keptTicket;
      return { name: 'ticket', ref: keptTicket };
    }
    return { name: 'list' };
  });
  const [filters, setFilters] = useState(() => (kept?.filters && typeof kept.filters === 'object' ? { ...defaultFilters(), ...kept.filters } : defaultFilters()));
  const [list, setList] = useState({ status: 'loading', tickets: [], total: 0, counts: null, error: null });
  const [refreshing, setRefreshing] = useState(false);
  const [detail, setDetail] = useState({ status: 'idle', ref: '', data: null, error: null });
  // settled opens the first list load: it stays false while the view
  // document is in flight so api.tickets is never called with defaults
  // and then again with the kept filters.
  const [settled, setSettled] = useState(() => !(room?.view && !room.view.ready));
  const threads = useThreads(projectId);
  latest.current = { view, filters, detail };

  // keepBoard writes the pane's live state to the room's board slice —
  // the same emit→sync path the Files and Git slices take. Scroll is only
  // ever written by the unmount cleanup; change-writes carry scrollTop 0.
  const keepBoard = (patch = {}) => {
    if (!room || !projectId) return;
    const cur = latest.current || { view: { name: 'list' }, filters: defaultFilters() };
    room.panes = {
      ...(room.panes || {}),
      board: {
        projectId,
        view: patch.view || cur.view,
        filters: patch.filters || cur.filters,
        scrollTop: patch.scrollTop ?? 0,
      },
    };
    emit();
  };

  const loadList = async ({ quiet = false, more = false } = {}) => {
    const n = ++gen.current;
    setRefreshing(true);
    if (!more) setList((l) => (l.tickets.length ? { ...l, error: null } : { ...l, status: 'loading', error: null }));
    const offset = more ? list.tickets.length : 0;
    try {
      const res = await api.tickets(projectId, { ...filterQuery(latest.current.filters), limit: PAGE, offset });
      if (n !== gen.current) return;
      const fresh = res.tickets || [];
      const freshIDs = new Set(fresh.map((t) => t.id));
      setList((l) => {
        let tickets = fresh;
        if (more) tickets = [...l.tickets, ...fresh];
        else if (quiet && fresh.length === PAGE) {
          // A quiet first-page refresh keeps the held rows the fresh head
          // does not cover — everything after the last held row it does
          // name — so a row new arrivals pushed out of the head stays put
          // until a full reload or a page of its own.
          const boundary = l.tickets.findLastIndex((t) => freshIDs.has(t.id));
          tickets = [...fresh, ...l.tickets.slice(boundary + 1).filter((t) => !freshIDs.has(t.id))];
        }
        return { status: 'ready', error: null, total: res.total || 0, counts: res.counts || null, tickets };
      });
    } catch (e) {
      if (n !== gen.current) return;
      setList((l) => quiet && l.status === 'ready' ? l : { ...l, status: 'error', error: errorText(e) });
      if (quiet) toast('Could not refresh the board: ' + errorText(e), 'error');
    } finally {
      if (n === gen.current) setRefreshing(false);
    }
  };

  const back = () => {
    detailRef.current = '';
    dgen.current++;
    ctlRef.current.ctl?.dispose();
    ctlRef.current = { ref: '', ctl: null };
    setView({ name: 'list' });
    keepBoard({ view: { name: 'list' } });
  };
  // forgetTicket retires every pointer at a ticket that is gone: the
  // transcript shortcut that opened it and the detail view itself.
  const forgetTicket = (ref) => {
    const gone = normalizeTicketRef(ref);
    if (room?.boardOpen && normalizeTicketRef(room.boardOpen.ref) === gone) {
      delete room.boardOpen;
      emit();
    }
    if (detailRef.current === gone) back();
  };

  // loadDetail drives the ticket-detail controller: the first load of a
  // ticket is one open() — the response primes both paged collections —
  // and every quiet reload is one refresh(). detail.data stays
  // { ticket, watchers } read back from the controller.
  const loadDetail = async (ref, { quiet = false } = {}) => {
    if (detailRef.current !== ref) return;
    const n = ++dgen.current;
    const same = ctlRef.current.ref === ref && ctlRef.current.ctl;
    if (!same) {
      ctlRef.current.ctl?.dispose();
      ctlRef.current = {
        ref,
        ctl: createTicketDetail({
          projectId, ref,
          read: (opts) => api.ticket(projectId, ref, opts),
          readComment: (cid) => api.getTicketComment(projectId, ref, cid),
          onActors: noteActorWire,
        }),
      };
    }
    const ctl = ctlRef.current.ctl;
    if (!quiet) setDetail((d) => ({ status: 'loading', ref, data: d.ref === ref ? d.data : null, error: null }));
    try {
      const opened = !(quiet && same);
      if (quiet && same) await ctl.refresh();
      else await ctl.open({ seen: !quiet });
      if (opened) {
        const tk = ctl.ticket;
        if (tk?.ref && typeof tk.title === 'string') recordRecent(projectId, { ref: tk.ref, title: tk.title });
      }
      if (n !== dgen.current) return;
      setDetail({ status: 'ready', ref, data: { ticket: ctl.ticket, watchers: ctl.watchers }, error: null });
    } catch (e) {
      if (n !== dgen.current) return;
      // A deleted ticket is not an error to retry: forget every pointer
      // at it and show the list it belongs to again.
      if (e.code === 'not_found') {
        forgetTicket(ref);
        toast('This ticket no longer exists.');
        if (!quiet) loadList({ quiet: true });
        return;
      }
      if (quiet) { toast('Could not refresh the ticket: ' + errorText(e), 'error'); return; }
      setDetail({ status: 'error', ref, data: null, error: errorText(e) });
    }
  };

  const openTicket = (ref) => {
    const wanted = normalizeTicketRef(ref);
    // An open from the list view remembers where Back returns: the row that
    // held keyboard focus (a #N link or the Recent row leaves it empty) and
    // the scroll offset. Opens from the ticket view — next/previous,
    // dependency links — keep the older capture.
    if (latest.current?.view?.name === 'list') {
      const row = document.activeElement?.closest?.('[data-ticket-row]');
      listReturn.current = { ref: row?.dataset?.ticketRow || '', scrollTop: scrollTopRef.current };
    }
    if (detailRef.current !== wanted) {
      dgen.current++;
      detailRef.current = wanted;
      setDetail({ status: 'loading', ref: wanted, data: null, error: null });
    }
    setView({ name: 'ticket', ref: wanted });
    keepBoard({ view: { name: 'ticket', ref: wanted } });
  };

  // A "#N" link in a message asks the pane to open that ticket — each new
  // open stamp opens it again, even the same ref twice.
  useEffect(() => { if (open?.ref != null && open?.at) openTicket(open.ref); }, [open?.at]);

  // The kept board slice lands with the view document; the lazy state
  // initializers above already applied it when it was there at mount, so
  // this pass is the same writes again — openTicket and setFilters are
  // idempotent for an unchanged ref and an equal filter object.
  useEffect(() => {
    if (room?.view && !room.view.ready) return;
    if (!settled) setSettled(true);
    const raw = room?.panes?.board;
    if (!raw || typeof raw !== 'object' || raw.projectId !== projectId) return;
    if (!room?.boardOpen?.ref) {
      const v = raw.view;
      if (v?.name === 'ticket' && typeof v.ref === 'string' && v.ref) openTicket(v.ref);
    }
    if (raw.filters && typeof raw.filters === 'object' && !Array.isArray(raw.filters)) {
      setFilters({ ...defaultFilters(), ...raw.filters });
    }
  }, [room?.view?.ready, projectId]);

  // The kept scroll lands once, on the first ready list — the browser
  // clamps it, and the owner scrolling afterwards is never overridden.
  const scrollDone = useRef(false);
  useEffect(() => {
    if (scrollDone.current || list.status !== 'ready' || view.name !== 'list') return;
    const el = listScroll.current;
    if (!el) return;
    scrollDone.current = true;
    if (kept?.scrollTop) el.scrollTop = kept.scrollTop;
  }, [list.status, view.name, kept?.scrollTop]);

  // Back restores the list exactly: list.tickets was never reset, so the
  // rows are already here — this only puts the scroll offset and the
  // keyboard focus back where the open found them, once, then forgets.
  // A layout effect, not a passive one: the fresh ListPane's scroll ref is
  // only attached by commit time, and a deferred effect can still see the
  // unmounted pane's stale node.
  useLayoutEffect(() => {
    if (view.name !== 'list' || list.status !== 'ready' || !listReturn.current) return;
    const r = listReturn.current;
    listReturn.current = null;
    const el = listScroll.current;
    if (el && r.scrollTop) el.scrollTop = r.scrollTop;
    if (r.ref) {
      root.current?.querySelector(`[data-ticket-row="${r.ref}"]`)?.focus?.();
    } else {
      el?.focus?.();
    }
  }, [view.name, list.status]);

  // The initial list load and every filter change. The search input debounces
  // itself; other filter writes land at once.
  useEffect(() => { if (projectId && settled) loadList(); }, [projectId, JSON.stringify(filterQuery(filters)), settled]);
  useEffect(() => () => {
    detailRef.current = '';
    gen.current++;
    dgen.current++;
    ctlRef.current.ctl?.dispose();
    ctlRef.current = { ref: '', ctl: null };
    // Unmount is the one place scroll is written — change-writes carry 0.
    keepBoard({ scrollTop: scrollTopRef.current });
  }, []);
  // A reload never runs the unmount cleanup, so the scroll is also written
  // on the way out: beforeunload and pagehide, and a tab hidden mid-session.
  // beforeunload must lead — the emit only schedules views' debounced save,
  // and the pagehide flush (registered before this pane mounts) is what
  // carries a still-pending save to the server with keepalive.
  useEffect(() => {
    const write = () => keepBoard({ scrollTop: scrollTopRef.current });
    const onVis = () => { if (document.visibilityState === 'hidden') write(); };
    addEventListener('beforeunload', write);
    addEventListener('pagehide', write);
    document.addEventListener('visibilitychange', onVis);
    return () => {
      removeEventListener('pagehide', write);
      removeEventListener('beforeunload', write);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, []);

  // Opening a ticket loads it owner-seen.
  useEffect(() => { if (view.name === 'ticket') loadDetail(view.ref); }, [view.name, view.ref]);

  // Live updates: a change in this project quietly reloads the list; a change
  // to the open ticket quietly reloads it. Quiet means no skeleton — the rows
  // and the draft stay exactly where they are. freshness.js coalesces the
  // burst into one batch per flush.
  useEffect(() => onResourceChange('ticket', ({ all, changes }) => {
    const local = changes.filter((p) => !p.projectId || p.projectId === projectId);
    if (!all && !local.length) return;
    loadList({ quiet: true });
    // Read the committed detail through latest, not this render's
    // closure: a notice landing between the ready commit and this
    // effect's re-subscribe must still see the loaded ticket.
    const ref = detailRef.current;
    const d = latest.current.detail;
    if (!ref || d.ref !== ref) return;
    const ticketId = d.data?.ticket?.id;
    const hits = ticketId ? local.filter((p) => p.id === ticketId) : [];
    // A change that names no ticket (a broad notice) cannot say whether
    // the open one moved, so the detail reloads; only a change naming it
    // earns comment patches below.
    if (!(all || hits.length || local.some((p) => !p.id))) return;
    const ctl = ctlRef.current.ref === ref ? ctlRef.current.ctl : null;
    const patches = [];
    for (const p of hits) {
      if (!p.commentChange) continue;
      // The frame carries {id, deleted} only — an edit fetches the
      // comment itself when its row is loaded. Notices without
      // commentChange take exactly the old path.
      const applied = ctl?.applyCommentChange(p.commentChange);
      // A failed comment fetch keeps the displayed row; its rejection
      // takes the same quiet-refresh error path a failed reload does.
      if (applied && typeof applied.catch === 'function') {
        patches.push(applied.catch((e) => toast('Could not refresh the ticket: ' + errorText(e), 'error')));
      }
    }
    void (async () => {
      // Every comment patch lands before the quiet refresh: refreshHead
      // only refetches the newest page, so a change on an older loaded
      // comment would otherwise stay stale — and the patches order the
      // paged flight the refresh starts.
      await Promise.all(patches);
      if (detailRef.current !== ref) return;
      loadDetail(ref, { quiet: true });
    })();
  }), [projectId]);

  // loadedActorIds names the thread actors the open ticket's loaded
  // comment and history pages carry — the ids actor-status revalidation
  // re-checks. Reads go through ctlRef so a notice landing between renders
  // still sees the live controller.
  const loadedActorIds = () => {
    const ctl = ctlRef.current.ctl;
    if (!ctl) return [];
    const ids = new Set();
    for (const row of ctl.comments.getState().rows) {
      if (row.author?.kind === 'thread' && row.author.id) ids.add(row.author.id);
    }
    for (const row of ctl.history.getState().rows) {
      if (row.actor?.kind === 'thread' && row.actor.id) ids.add(row.actor.id);
    }
    return [...ids];
  };

  // Conversation changes and full passes (reconnect, wake) re-validate the
  // removed status of the thread actors the loaded comment and history
  // pages name, through the server's actor-status endpoint — never a guess
  // from the thread list's first page or a bare 404, since a detached room
  // answers 404 while stored and ids can be re-created. A change re-asks
  // only the loaded actors it names; a full pass re-asks them all. Answers
  // land in state.actorStatus and rows update in place — pages, scroll,
  // focus, and drafts stay. Probes run only while the pane is actually
  // showing — a retained controller is not proof of visibility — and a
  // hidden stretch is reconciled the moment it shows again. Fresh reads
  // feed the same map through onActors, so a reopen never waits on a
  // probe for truth the wire already carried.
  useEffect(() => {
    const off = onResourceChange('conversation', ({ all, changes }) => {
      if (!active || document.hidden) return;
      if (!ctlRef.current.ctl) return;
      if (all) {
        refreshActorStatus(projectId, loadedActorIds());
        return;
      }
      const wanted = new Set(changes.map((c) => c.id).filter(Boolean));
      if (!wanted.size) return;
      const ids = loadedActorIds().filter((id) => wanted.has(id));
      if (ids.length) refreshActorStatus(projectId, ids);
    });
    // Becoming visible — the board tab shown again — reconciles what
    // loaded or changed while hidden.
    if (active && !document.hidden && ctlRef.current.ctl) {
      refreshActorStatus(projectId, loadedActorIds());
    }
    return off;
  }, [projectId, active]);

  // Pane-scoped keys: Escape walks back, '/' focuses the search.
  const onKeyDown = (e) => {
    const editable = e.target instanceof HTMLElement && /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (e.key === 'Escape' && !editable) {
      if (view.name === 'ticket' || view.name === 'new') { e.stopPropagation(); back(); }
    }
  };

  // j/k walk the loaded list while a ticket is open — the same openTicket
  // path the header arrows use, so a neighbour that is not loaded simply
  // does nothing. Typing targets and a hidden pane are out; the check is
  // duck-typed because the test DOM has no HTMLElement global.
  useEffect(() => {
    if (view.name !== 'ticket') return;
    const paneShown = () => {
      for (let n = root.current; n; n = n.parentElement) {
        if (n.classList?.contains('hidden')) return false;
      }
      return true;
    };
    const onKey = (e) => {
      if (e.key !== 'j' && e.key !== 'k') return;
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const el = e.target;
      if (el && typeof el.tagName === 'string' && (/^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) || el.isContentEditable)) return;
      if (!paneShown()) return;
      const cur = detail.data?.ticket?.ref || (view.ref ? '#' + view.ref : '');
      const next = neighbour(list.tickets, cur, e.key === 'j' ? 1 : -1);
      if (!next) return;
      e.preventDefault();
      openTicket(next);
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  });

  // Optimistic field edits and rollbacks leave the watcher list and timeline intact.
  const mutateTicket = (ticket) => setDetail((d) => d.data?.ticket.id === ticket.id
    ? { ...d, data: { ...d.data, ticket } } : d);

  // changeFilters is the setFilters the list gets: every owner change also
  // lands on the room's board slice. The updater form keeps rapid
  // successive patches from losing each other.
  const changeFilters = (up) => setFilters((f) => {
    const next = typeof up === 'function' ? up(f) : up;
    keepBoard({ filters: next });
    return next;
  });

  const changeWatch = async (ticketId, threadId, add) => {
    const ref = detailRef.current;
    const updated = await (add ? api.watchTicket : api.unwatchTicket)(projectId, ticketId, threadId);
    if (!ref || ref !== detailRef.current) return;
    // Paint the confirmed watchers without replacing an unrelated ticket edit.
    setDetail((d) => d.ref === ref && d.data?.ticket.id === updated.ticket.id
      ? { ...d, data: { ...d.data, watchers: updated.watchers } } : d);
    // A socket read may already be in flight. Start a fresh one so an older
    // response can't regress the watchers or swallow concurrent field edits.
    loadDetail(ref, { quiet: true });
  };

  // Previous/next walk the loaded list in display order; a ticket that is
  // not one of the loaded rows — a #N link to an unloaded page — has none.
  const openRef = view.name === 'ticket' ? detail.data?.ticket?.ref || '' : '';
  const prevRef = openRef ? neighbour(list.tickets, openRef, -1) : '';
  const nextRef = openRef ? neighbour(list.tickets, openRef, 1) : '';

  if (!projectId) {
    return html`<div class="flex-1 flex flex-col items-center justify-center gap-2 p-6 text-center">
      <${Icon} name="board" size=${28} class="text-faint" />
      <p class="text-sm text-muted max-w-64">The board belongs to projects. Move this thread into a project to use it.</p>
    </div>`;
  }

  return html`<div ref=${root} class="flex-1 min-h-0 flex flex-col" onKeyDown=${onKeyDown}>
    ${view.name === 'list' && html`<${ListPane}
      list=${list} filters=${filters} setFilters=${changeFilters} refreshing=${refreshing}
      reload=${loadList} onOpen=${openTicket} onNew=${() => setView({ name: 'new' })}
      threads=${threads} projectId=${projectId} onDeleted=${forgetTicket}
      scrollRef=${listScroll} onScroll=${(e) => { scrollTopRef.current = e.target.scrollTop; }} />`}
    ${view.name === 'ticket' && html`<${TicketPane} key=${view.ref}
      detail=${detail} projectId=${projectId} threads=${threads} onOpenTicket=${openTicket}
      reload=${() => loadDetail(view.ref)} reloadQuiet=${() => loadDetail(view.ref, { quiet: true })}
      mutateTicket=${mutateTicket} changeWatch=${changeWatch} reloadList=${() => loadList({ quiet: true })}
      onBack=${back} onDeleted=${(ref) => { forgetTicket(ref); loadList({ quiet: true }); }}
      prevRef=${prevRef} nextRef=${nextRef}
      ctl=${ctlRef.current?.ref === view.ref ? ctlRef.current.ctl : null} />`}
    ${view.name === 'new' && html`<${NewTicket}
      projectId=${projectId} threads=${threads} onCancel=${back}
      onCreated=${(t) => { loadList({ quiet: true }); openTicket(t.number); }} />`}
  </div>`;
}

// ---------- small shared pieces ----------

function KindIcon({ kind, size = 13 }) {
  const k = KIND[kind] || KIND.task;
  return html`<${Icon} name=${k.icon} size=${size} class=${cx('shrink-0', k.cls)} title=${k.label} />`;
}

function StatusPill({ status }) {
  const s = STATUS[status] || STATUS.backlog;
  return html`<span class=${cx('shrink-0 whitespace-nowrap inline-flex items-center h-[18px] px-1.5 rounded border text-2xs font-medium', s.pill)}>${s.label}</span>`;
}

function PriorityMark({ priority }) {
  if (priority !== 'high' && priority !== 'urgent') return null;
  const p = PRIORITY[priority];
  return html`<span class=${cx('inline-flex items-center gap-0.5 text-2xs font-semibold uppercase tracking-wide', p.cls)} title=${p.label + ' priority'}>
    <${Icon} name="alert" size=${11} />${priority === 'urgent' ? 'Urgent' : 'High'}
  </span>`;
}

function Skeleton() {
  return html`<div class="py-1" aria-label="Loading tickets">
    ${[0, 1, 2, 3, 4].map((i) => html`<div key=${i} class="px-3 py-2">
      <div class="h-3.5 rounded bg-hover animate-pulse mb-1.5" style=${{ width: (75 - i * 9) + '%' }}></div>
      <div class="h-2.5 rounded bg-hover/70 animate-pulse" style=${{ width: (45 + i * 7) + '%' }}></div>
    </div>`)}
  </div>`;
}

// ---------- the list ----------

// presetCounts derives the numbers the segmented control shows from the
// server's sparse byStatus map and the archived count.
function presetCounts(counts) {
  if (!counts) return {};
  const by = counts.byStatus || {};
  return {
    open: ['backlog', 'todo', 'in_progress', 'review'].reduce((n, s) => n + (by[s] || 0), 0),
    done: by.done || 0,
    canceled: by.canceled || 0,
    archived: counts.archived || 0,
  };
}

function ListPane({ list, filters, setFilters, refreshing, reload, onOpen, onNew, threads, projectId, onDeleted, scrollRef, onScroll }) {
  const [selected, setSelected] = useState([]);
  const [filterOpen, setFilterOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const searchRef = useRef();
  const rowsRef = useRef();
  const lastClick = useRef(-1);
  // draft is the box's text; filters.q is the committed search the list
  // request sends. They part only while a keystroke waits out the debounce.
  const [draft, setDraft] = useState(() => filters.q || '');

  const set = (patch) => { setSelected([]); setFilters((f) => ({ ...f, ...patch })); };
  // A filters.q written from outside the box — the kept slice on Back,
  // Clear filters, the empty state's Clear — is the newer truth and moves
  // the draft; a change the draft's own debounce sent is not external.
  const lastQ = useRef(filters.q || '');
  const selfWrite = useRef(false);
  useEffect(() => {
    const q = filters.q || '';
    if (q === lastQ.current) return;
    const ours = selfWrite.current;
    selfWrite.current = false;
    lastQ.current = q;
    if (!ours) setDraft(q);
  }, [filters.q]);
  // Typing narrows the list after a short pause, not on every key — the
  // committed filters.q is what the request sends, the draft only the box.
  useEffect(() => {
    if (draft === (filters.q || '')) return;
    const t = setTimeout(() => { selfWrite.current = true; set({ q: draft }); }, 250);
    return () => clearTimeout(t);
  }, [draft, filters.q]);
  const clearQuery = () => { setDraft(''); set({ q: '' }); };

  // '/' focuses the search while the pane has focus and the owner is not
  // already typing somewhere.
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== '/' || !(e.target instanceof HTMLElement)) return;
      if (/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) return;
      const root = rowsRef.current?.closest('.thread-sidepane');
      if (!root || !root.contains(e.target)) return;
      e.preventDefault();
      searchRef.current?.focus();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, []);

  const counts = presetCounts(list.counts);
  const presets = [
    ['open', 'Open', counts.open],
    ['done', 'Done', counts.done],
    ['canceled', 'Canceled', counts.canceled],
    ['archived', 'Archived', counts.archived],
    ['all', 'All', null],
  ];
  const chips = activeFilterChips(filters);
  const refNum = refQuery(filters.q);
  // The Recent strip offers the project's last opened tickets — hidden
  // while a search narrows the list, and only once the list is ready.
  const recents = !(filters.q || '').trim() && list.status === 'ready' ? recentTickets(projectId) : [];
  const dropChip = (chip) => {
    if (chip.key === 'status' || chip.key === 'kind' || chip.key === 'priority') {
      set({ [chip.key]: filters[chip.key].filter((v) => v !== chip.value) });
    } else if (chip.key === 'assignee') set({ assignee: '' });
    else if (chip.key === 'label') set({ label: '' });
    else if (chip.key === 'unread') set({ unread: false });
    else if (chip.key === 'sort') set({ sort: 'updated' });
  };
  const clearFilters = () => set({ status: [], kind: [], priority: [], assignee: '', label: '', unread: false, sort: 'updated', q: '' });

  // ---- selection ----
  const refs = list.tickets.map((t) => t.ref);
  const isSel = (ref) => selected.includes(ref);
  const toggleRow = (t, e, idx) => {
    let next;
    if (e.shiftKey && lastClick.current >= 0 && selected.length) {
      const [a, b] = [Math.min(lastClick.current, idx), Math.max(lastClick.current, idx)];
      const range = refs.slice(a, b + 1);
      next = [...new Set([...selected, ...range])];
    } else {
      next = isSel(t.ref) ? selected.filter((r) => r !== t.ref) : [...selected, t.ref];
    }
    lastClick.current = idx;
    setSelected(next);
  };

  const bulk = async (what, value) => {
    const refsAt = [...selected];
    const go = async () => {
      let done = 0, failed = 0;
      for (const ref of refsAt) {
        try {
          if (what === 'status') await api.updateTicket(projectId, ref, { status: value });
          else if (what === 'archive') await api.archiveTicket(projectId, ref);
          else if (what === 'restore') await api.restoreTicket(projectId, ref);
          else if (what === 'delete') { await api.deleteTicket(projectId, ref); onDeleted(ref); }
          done++;
        } catch { failed++; }
      }
      setSelected([]);
      setBusy(false);
      const n = `${done} ticket${done === 1 ? '' : 's'}`;
      const verb = what === 'status' ? `Moved ${n} to ${STATUS[value]?.label || value}`
        : what === 'delete' ? `Deleted ${n}` : what === 'archive' ? `Archived ${n}` : `Restored ${n}`;
      toast(failed ? `${verb} — ${failed} failed` : verb, failed ? 'error' : 'success');
      reload({ quiet: true });
    };
    if (what === 'delete') {
      const yes = await askConfirm({
        title: `Delete ${refsAt.length} ticket${refsAt.length === 1 ? '' : 's'} permanently?`,
        body: 'Comments and files go too. This cannot be undone.', confirm: 'Delete', danger: true,
      });
      if (!yes) return;
    }
    setBusy(true);
    go();
  };

  // Arrow keys walk the rows; Enter is the button's own activation.
  const onRowsKey = (e) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    const rows = [...(rowsRef.current?.querySelectorAll('[data-ticket-row]') || [])];
    const at = rows.indexOf(document.activeElement);
    if (at < 0) return;
    e.preventDefault();
    rows[Math.max(0, Math.min(rows.length - 1, at + (e.key === 'ArrowDown' ? 1 : -1)))]?.focus();
  };

  const selecting = selected.length > 0;
  return html`<div class="flex-1 min-h-0 flex flex-col">
    ${selecting ? html`
      <div class="flex items-center gap-1.5 min-h-11 px-2 py-1.5 border-b border-line shrink-0 flex-wrap window-drag">
        <span class="text-sm font-medium px-1">${selected.length} selected</span>
        <div class="flex-1"></div>
        <${BulkStatusMenu} onPick=${(v) => bulk('status', v)} disabled=${busy} />
        ${filters.preset === 'archived'
          ? html`<${Button} class="h-8" disabled=${busy} onClick=${() => bulk('restore')}>Restore<//>`
          : html`<${Button} class="h-8" disabled=${busy} onClick=${() => bulk('archive')}>Archive<//>`}
        <${IconButton} icon="trash" size=${15} label="Delete selected" disabled=${busy} onClick=${() => bulk('delete')} class="size-8 text-bad" />
        <${IconButton} icon="x" size=${15} label="Clear selection" onClick=${() => setSelected([])} class="size-8" />
      </div>` : html`
      <div class="flex items-center gap-1.5 h-11 px-2 border-b border-line shrink-0 window-drag">
        <div class="relative flex-1 min-w-0">
          <${Icon} name="search" size=${13} class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
          <${TextInput} inputRef=${searchRef} class=${cx('pl-7', draft && 'pr-8')} placeholder="Search tickets or #12" aria-label="Search tickets"
            value=${draft} onInput=${(e) => setDraft(e.target.value)} />
          ${draft !== '' && html`<${IconButton} icon="x" size=${13} label="Clear search" onClick=${clearQuery}
            class="absolute right-1 top-1/2 -translate-y-1/2 size-6" />`}
        </div>
        <${Button} kind="primary" class="h-8 px-2.5 shrink-0" onClick=${onNew} title="New ticket"><${Icon} name="plus" size=${14} />New<//>
        <span class="relative shrink-0">
          <${IconButton} icon="sliders" size=${15} label="Filters" active=${filterOpen || chips.length > 0} aria-pressed=${filterOpen}
            onClick=${() => setFilterOpen(!filterOpen)} class="size-8" />
          <${FilterPopover} open=${filterOpen} onClose=${() => setFilterOpen(false)} filters=${filters} set=${set} threads=${threads} />
        </span>
        ${refreshing
          ? html`<span class="size-8 inline-flex items-center justify-center"><${Spinner} size=${13} /></span>`
          : html`<${IconButton} icon="refresh" size=${15} label="Refresh" onClick=${() => reload()} class="size-8" />`}
      </div>`}
    ${!selecting && chips.length > 0 && html`<div class="flex items-center gap-1 px-2 py-1.5 border-b border-line flex-wrap shrink-0">
      ${chips.map((chip) => html`<button key=${chip.key + chip.value} type="button" onClick=${() => dropChip(chip)}
        class="inline-flex items-center gap-1 h-6 pl-2 pr-1 rounded-full bg-hover text-2xs text-muted hover:text-fg" title="Remove this filter">
        ${chip.key === 'assignee' && chip.value !== 'owner' && chip.value !== 'none' ? threadName(threads.find((t) => t.id === chip.value)) : chip.text}
        <${Icon} name="x" size=${11} />
      </button>`)}
      <button type="button" class="text-2xs text-faint hover:text-fg px-1" onClick=${clearFilters}>Clear</button>
    </div>`}
    ${!selecting && html`<div class="flex items-center gap-1 px-2 py-1.5 border-b border-line shrink-0" role="radiogroup" aria-label="Ticket preset">
      ${presets.map(([v, text, n]) => html`<button key=${v} type="button" role="radio" aria-checked=${filters.preset === v}
        class=${cx('px-2 h-6.5 py-1 rounded-md text-xs inline-flex items-center gap-1', filters.preset === v && !filters.status.length ? 'bg-hover text-fg font-medium' : 'text-muted hover:text-fg')}
        onClick=${() => set({ preset: v, status: [] })}>${text}${n != null && html`<span class="text-faint text-2xs">${n}</span>`}</button>`)}
    </div>`}
    ${!selecting && recents.length > 0 && html`<div class="flex items-center gap-1.5 px-2 py-1.5 border-b border-line shrink-0 overflow-x-auto">
      <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint shrink-0">Recent</span>
      ${recents.map((t) => html`<button key=${t.ref} type="button" onClick=${() => onOpen(t.ref)}
        class="inline-flex items-center h-6 px-2 rounded-full bg-hover text-2xs text-muted hover:text-fg whitespace-nowrap shrink-0">
        <span class="truncate max-w-44">${t.ref} ${t.title}</span></button>`)}
    </div>`}
    <div ref=${(el) => { rowsRef.current = el; if (scrollRef) scrollRef.current = el; }} tabindex="-1" class="flex-1 min-h-0 overflow-y-auto py-1 outline-none" onKeyDown=${onRowsKey} onScroll=${onScroll}>
      ${list.status === 'loading' && !list.tickets.length && html`<${Skeleton} />`}
      ${list.status === 'error' && !list.tickets.length && html`<div class="p-3"><${ErrorBlock} title="Could not load the board" message=${list.error} onRetry=${() => reload()} /></div>`}
      ${list.status === 'ready' && !list.tickets.length && (chips.length || filters.q.trim() || filters.preset !== 'open' ? (refNum ? html`
        <div class="flex flex-col items-center gap-2 py-10 px-4 text-center">
          <${Icon} name="search" size=${24} class="text-faint" />
          <p class="text-sm text-muted">No ticket #${refNum} in this project.</p>
        </div>` : html`
        <div class="flex flex-col items-center gap-2 py-10 px-4 text-center">
          <${Icon} name="search" size=${24} class="text-faint" />
          <p class="text-sm text-muted">No tickets match these filters.</p>
          <${Button} class="h-8" onClick=${() => setFilters(defaultFilters())}>Clear filters<//>
        </div>`) : (list.counts?.live || 0) > 0 ? html`
        <div class="flex flex-col items-center gap-2 py-10 px-4 text-center">
          <${Icon} name="check" size=${24} class="text-faint" />
          <p class="text-sm text-muted max-w-60">Nothing is open. Every live ticket is done or canceled.</p>
          <${Button} class="h-8" onClick=${() => set({ preset: 'all', status: [] })}>Show all<//>
        </div>` : html`
        <div class="flex flex-col items-center gap-2 py-10 px-4 text-center">
          <${Icon} name="board" size=${24} class="text-faint" />
          <p class="text-sm text-muted max-w-60">No tickets yet. Create one, or ask a thread to open one with its board tools.</p>
          <${Button} kind="primary" class="h-8" onClick=${onNew}><${Icon} name="plus" size=${14} /> New ticket<//>
        </div>`)}
      ${list.tickets.map((t, idx) => html`<${TicketRow} key=${t.id} t=${t} idx=${idx} selected=${isSel(t.ref)} anySelected=${selecting}
        onOpen=${() => onOpen(t.ref)} onToggle=${(e) => toggleRow(t, e, idx)} />`)}
      ${list.tickets.length > 0 && list.tickets.length < list.total && html`<div class="px-3 py-2 text-center">
        <${Button} class="h-8 w-full" disabled=${refreshing} onClick=${() => reload({ more: true })}>Load more<//>
        <div class="text-2xs text-faint mt-1">Showing ${list.tickets.length} of ${list.total}</div>
      </div>`}
      ${list.tickets.length > 0 && list.tickets.length >= list.total && list.total > 0 && html`
        <div class="text-2xs text-faint text-center py-2">Showing ${list.tickets.length} of ${list.total}</div>`}
    </div>
  </div>`;
}

// BulkStatusMenu is a plain popover of status buttons — a Select would
// commit a value the owner never picked when the empty selection failed to
// match an option.
function BulkStatusMenu({ onPick, disabled }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative">
    <${Button} class="h-8" disabled=${disabled} aria-expanded=${open} onClick=${() => setOpen(!open)}>
      Set status <${Icon} name="chevronDown" size=${12} />
    <//>
    <${Popover} open=${open} onClose=${() => setOpen(false)} placement="bottom-start" label="Set status" class="sm:w-44">
      <div class="py-1 text-sm">
        ${STATUS_ORDER.map((v) => html`<button key=${v} type="button" class="w-full flex items-center gap-2 px-3 h-8 hover:bg-hover text-left"
          onClick=${() => { setOpen(false); onPick(v); }}>
          <${StatusPill} status=${v} /></button>`)}
      </div>
    </${Popover}>
  </span>`;
}

// TicketRow is one file-manager row: a fixed leading slot carries the kind
// icon and swaps to the selection checkbox on hover, focus, or while any row
// is selected — same box, no overlap, no layout shift. Line 2 starts under
// the reference, not under the slot, because the content column is one flex
// child. The slot always toggles selection (shift-click ranges); everything
// else opens the ticket.
function TicketRow({ t, selected, anySelected, onOpen, onToggle }) {
  const labels = t.labels || [];
  const [menu, setMenu] = useState(false);
  const candidate = ticketCandidate(t);
  const boxCls = anySelected ? 'flex' : 'hidden group-hover/row:flex group-focus-within/row:flex';
  const iconCls = anySelected ? 'hidden' : 'flex group-hover/row:hidden group-focus-within/row:hidden';
  return html`<${ReferenceSource} candidate=${candidate}
    class=${cx('group/row flex items-start gap-1.5 px-3 py-2 border-b border-line/60 last:border-b-0 hover:bg-hover focus-within:bg-hover',
      selected && 'bg-accent/10 hover:bg-accent/10')}>
    <button type="button" role="checkbox" aria-checked=${selected} aria-label=${'Select ' + t.ref} title="Select"
      onClick=${(e) => { e.stopPropagation(); onToggle(e); }}
      class="w-5 h-5 shrink-0 inline-flex items-center justify-center rounded outline-none focus-visible:ring-2 focus-visible:ring-accent/60">
      <span class=${cx(iconCls, 'items-center justify-center w-5 h-5')}><${KindIcon} kind=${t.kind} /></span>
      <span class=${cx(boxCls, 'size-4 rounded border items-center justify-center transition-colors',
        selected ? 'bg-accent border-accent text-accent-fg' : 'bg-raised border-line hover:border-accent text-transparent')}>
        <${Icon} name="check" size=${12} />
      </span>
    </button>
    <button type="button" data-ticket-row=${t.ref} onClick=${onOpen}
      class="flex-1 min-w-0 text-left rounded outline-none focus-visible:ring-2 focus-visible:ring-accent/60">
      <span class="flex items-center gap-1.5 min-w-0">
        <span class="text-2xs text-faint font-mono shrink-0">${t.ref}</span>
        <span class=${cx('truncate text-sm min-w-0 flex-1', t.status === 'done' || t.status === 'canceled' ? 'text-muted' : 'text-fg')}>${t.title}</span>
        <${PriorityMark} priority=${t.priority} />
        ${t.ownerUnread && html`<span class="size-1.5 rounded-full bg-accent shrink-0" title="Unread"></span>`}
      </span>
      <span class="flex items-center gap-1.5 min-w-0 text-2xs text-muted mt-0.5">
        <${StatusPill} status=${t.status} />
        <span class="shrink-0 max-w-32 truncate" title=${actorName(t.assignee)}>${actorName(t.assignee)}</span>
        ${t.blocked && html`<span class="shrink-0 inline-flex items-center gap-0.5 text-warn" title=${blockedTip(t)}><${Icon} name="alert" size=${10} />blocked</span>`}
        ${labels.slice(0, 2).map((l) => html`<span key=${l} class="min-w-0 truncate px-1 rounded border border-line text-muted" title=${l}>${l}</span>`)}
        ${labels.length > 2 && html`<span class="shrink-0 text-faint">+${labels.length - 2}</span>`}
        <span class="flex-1"></span>
        <span class="shrink-0 text-faint">${relTime(t.updatedAt)}</span>
      </span>
    </button>
    <span class="relative pt-1 shrink-0">
      <${IconButton} icon="more" size=${14} label=${'Ticket actions: ' + t.ref}
        class="size-7 invisible group-hover/row:visible group-focus-within/row:visible [@media(pointer:coarse)]:visible"
        onClick=${(e) => { e.stopPropagation(); setMenu(!menu); }} />
      <${Popover} open=${menu} onClose=${() => setMenu(false)} layer="top" placement="bottom-end" label="Ticket actions" class="sm:w-52 py-1">
        <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setMenu(false)} />
      </${Popover}>
    </span>
  </${ReferenceSource}>`;
}

// blockedTip is the list badge's hover text: the active blockers by ref,
// then the manual reason when there is one.
function blockedTip(t) {
  const by = (t.blockedBy || []).map((b) => b.ref || ('#' + b.number));
  let tip = by.length ? 'Blocked by ' + by.join(', ') : 'Blocked';
  if (t.blockedReason) tip += ' — ' + t.blockedReason;
  return tip;
}

// FilterPopover holds the narrowing controls. Status is a multi checkbox
// group whose first pick overrides the preset; everything else writes one
// filter key. The popover panel is the one scroll owner.
function FilterPopover({ open, onClose, filters, set, threads }) {
  const flip = (key, v) => {
    const cur = filters[key];
    set({ [key]: cur.includes(v) ? cur.filter((x) => x !== v) : [...cur, v] });
  };
  const group = (label, key, order, meta) => html`<div class="px-3 pt-2.5" key=${key}>
    <div class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint mb-1">${label}</div>
    <div class="flex flex-wrap gap-x-3 gap-y-1">
      ${order.map((v) => html`<label key=${v} class="inline-flex items-center gap-1.5 text-xs text-muted hover:text-fg cursor-pointer py-0.5">
        <${Checkbox} checked=${filters[key].includes(v)} onChange=${() => flip(key, v)} />${meta[v]?.label || v}
      </label>`)}
    </div>
  </div>`;
  const assigneeOptions = [
    { value: '', text: 'Anyone' },
    { value: 'owner', text: 'Owner' },
    { value: 'none', text: 'Unassigned' },
    ...threads.map((t) => ({ value: t.id, text: threadName(t) })),
  ];
  return html`<${Popover} open=${open} onClose=${onClose} placement="bottom-end" label="Filter tickets" class="sm:w-72">
    <div class="py-1 pb-3">
      ${group('Status', 'status', STATUS_ORDER, STATUS)}
      ${group('Kind', 'kind', KIND_ORDER, KIND)}
      ${group('Priority', 'priority', PRIORITY_ORDER, PRIORITY)}
      <div class="px-3 pt-2.5 grid grid-cols-2 gap-2">
        <div>
          <div class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint mb-1">Assignee</div>
          <${Select} dense label="Assignee" value=${filters.assignee} options=${assigneeOptions} onChange=${(v) => set({ assignee: v })} />
        </div>
        <div>
          <div class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint mb-1">Sort</div>
          <${Select} dense label="Sort" value=${filters.sort} onChange=${(v) => set({ sort: v })}
            options=${[{ value: 'updated', text: 'Recently updated' }, { value: 'created', text: 'Newest' }, { value: 'priority', text: 'Priority' }, { value: 'number', text: 'Number' }]} />
        </div>
      </div>
      <div class="px-3 pt-2.5">
        <div class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint mb-1">Label</div>
        <${TextInput} value=${filters.label} placeholder="exact label" aria-label="Filter by label"
          onInput=${(e) => set({ label: e.target.value })} />
      </div>
      <label class="flex items-center gap-2 px-3 pt-2.5 text-xs text-muted hover:text-fg cursor-pointer">
        <${Checkbox} checked=${filters.unread} onChange=${(v) => set({ unread: v })} /> Only unread
      </label>
    </div>
  </${Popover}>`;
}

// ---------- the ticket ----------

// patchTicket applies one optimistic PATCH: the view flips at once, the
// server confirms, and a failure puts the old value back with a toast. It
// resolves with the ticket view (null on failure) so a caller can watch a
// slow write; newAgentError on it is a committed write's partial failure —
// the ticket changed but the new agent's room never came up — so it warns
// rather than rolls back.
function patchTicket(projectId, ref, t, mutateTicket, reloadQuiet, reloadList, patch) {
  mutateTicket({ ...t, ...optimisticFields(patch) });
  return api.updateTicket(projectId, ref, patch).then((saved) => {
    if (saved?.newAgentError) toast(saved.newAgentError, 'warning');
    reloadQuiet();
    reloadList();
    // The spawned room may postdate the project thread list — refresh it so
    // the assignee picker can name who just joined (also covers a spawn that
    // committed but failed to assign).
    if (patch.assignee === 'new') loadProjectThreads(projectId);
    return saved;
  }, (e) => {
    mutateTicket(t);
    toast('Could not save: ' + errorText(e), 'error');
    return null;
  });
}

// optimisticFields maps a patch to the ticket fields it changes, for the
// optimistic overlay. Labels/assignee need care: assignee patches resolve
// server-side, so only plain fields are flipped here; clear names the fields
// an empty value cannot carry.
function optimisticFields(patch) {
  const out = {};
  // blocked patches the manual flag only; the effective state is the
  // server's to compute from the links, so the overlay moves blockedManual
  // and leaves blocked for the confirming read.
  for (const k of ['title', 'body', 'kind', 'status', 'priority', 'labels', 'blockedReason']) {
    if (patch[k] !== undefined) out[k] = patch[k];
  }
  if (patch.blocked !== undefined) out.blockedManual = patch.blocked;
  for (const name of patch.clear || []) {
    if (name === 'body') out.body = '';
    if (name === 'labels') out.labels = [];
  }
  return out;
}

function TicketPane({ detail, projectId, threads, onOpenTicket, reload, reloadQuiet, mutateTicket, changeWatch, reloadList, onBack, onDeleted, prevRef, nextRef, ctl }) {
  const scrollRef = useRef();
  if (detail.status === 'loading' && !detail.data) {
    return html`<div class="flex-1 flex items-center justify-center gap-2 text-muted text-sm"><${Spinner} size=${14} /> Loading the ticket…</div>`;
  }
  if (detail.status === 'error') {
    return html`<div class="p-3 flex flex-col gap-2 items-start">
      <${IconButton} icon="arrowLeft" size=${15} label="Back to the list" onClick=${onBack} class="size-8" />
      <${ErrorBlock} title="Could not load the ticket" message=${detail.error} onRetry=${reload} />
    </div>`;
  }
  if (!detail.data) return null;
  return html`<${TicketBody} key=${detail.data.ticket.id} detail=${detail.data} projectId=${projectId} threads=${threads}
    onOpenTicket=${onOpenTicket} ctl=${ctl}
    reloadQuiet=${reloadQuiet} mutateTicket=${mutateTicket} changeWatch=${changeWatch} reloadList=${reloadList}
    onBack=${onBack} onDeleted=${onDeleted} prevRef=${prevRef} nextRef=${nextRef} scrollRef=${scrollRef} />`;
}

function TicketBody({ detail, projectId, threads, onOpenTicket, reloadQuiet, mutateTicket, changeWatch, reloadList, onBack, onDeleted, prevRef, nextRef, ctl, scrollRef }) {
  const t = detail.ticket;
  const archived = t.archived;
  const blocked = blockedSummary(t);
  const [menuOpen, setMenuOpen] = useState(false);
  const [editingTitle, setEditingTitle] = useState(false);
  const [busy, setBusy] = useState(false);
  const [newAgent, setNewAgent] = useState(false);
  const [depsOpen, setDepsOpen] = useState(() => !!blocked || (t.blockedBy || []).length > 0 || (t.blocks || []).length > 0);
  const [detailsOpen, setDetailsOpen] = useState(() => (t.labels || []).length > 0);
  const depsRef = useRef();
  // posted is set by the composer and spent by the replies that draw the row.
  const posted = useRef(false);
  const spawnSeq = useRef(0);

  // assignee:"new" waits on the room spawn — the pick is not a stored value,
  // so the select stays disabled and says so until the write answers. The
  // seq keeps a second pick from clearing the first one's pending state.
  const patch = (p) => {
    const done = patchTicket(projectId, t.number, t, mutateTicket, reloadQuiet, reloadList, p);
    if (p.assignee !== 'new') return done;
    const seq = ++spawnSeq.current;
    setNewAgent(true);
    return done.finally(() => { if (seq === spawnSeq.current) setNewAgent(false); });
  };

  const copyRef = () => {
    navigator.clipboard?.writeText(`${t.ref} ${t.title}`).then(() => toast('Reference copied', 'success'), () => toast('Could not copy', 'error'));
  };
  const remove = async () => {
    const yes = await askConfirm({
      title: `Delete ${t.ref} permanently?`,
      body: 'Comments and files go too. This cannot be undone.', confirm: 'Delete', danger: true,
    });
    if (!yes) return;
    setBusy(true);
    try {
      await api.deleteTicket(projectId, t.number);
      onDeleted(t.number);
    } catch (e) {
      setBusy(false);
      toast('Could not delete: ' + errorText(e), 'error');
    }
  };
  const toggleArchive = async () => {
    setBusy(true);
    try {
      if (archived) await api.restoreTicket(projectId, t.number); else await api.archiveTicket(projectId, t.number);
      reloadQuiet();
      reloadList();
    } catch (e) { toast('Could not ' + (archived ? 'restore' : 'archive') + ': ' + errorText(e), 'error'); }
    setBusy(false);
  };

  const readonly = archived || busy;
  return html`<div class="flex-1 min-h-0 flex flex-col">
    <div class="flex items-center gap-1 h-11 px-2 border-b border-line shrink-0 window-drag">
      <${IconButton} icon="arrowLeft" size=${15} label="Back to the list" onClick=${onBack} class="size-8" />
      <${ReferenceSource} candidate=${ticketCandidate(t)} class="inline-flex items-center">
        <span class="text-xs text-faint font-mono px-1 inline-flex items-center gap-1"><${Icon} name="more" size=${11} class="opacity-60" />${t.ref}</span>
      </${ReferenceSource}>
      <div class="flex-1"></div>
      <${IconButton} icon="chevronUp" size=${15} label="Previous ticket" disabled=${!prevRef}
        onClick=${() => prevRef && onOpenTicket(prevRef)} class="size-8" />
      <${IconButton} icon="chevronDown" size=${15} label="Next ticket" disabled=${!nextRef}
        onClick=${() => nextRef && onOpenTicket(nextRef)} class="size-8" />
      <span class="relative">
        <${IconButton} icon="more" size=${15} label="Ticket actions" active=${menuOpen} onClick=${() => setMenuOpen(!menuOpen)} class="size-8" />
        <${Popover} open=${menuOpen} onClose=${() => setMenuOpen(false)} placement="bottom-end" label="Ticket actions" class="sm:w-52">
          <div class="py-1 text-sm">
            <button type="button" class="w-full flex items-center gap-2 px-3 h-8 hover:bg-hover text-left" onClick=${() => { setMenuOpen(false); copyRef(); }}>
              <${Icon} name="copy" size=${14} class="text-muted" /> Copy reference</button>
            <${ReferenceMenuItem} candidate=${ticketCandidate(t)} onDone=${() => setMenuOpen(false)} />
            <button type="button" class="w-full flex items-center gap-2 px-3 h-8 hover:bg-hover text-left" onClick=${() => { setMenuOpen(false); toggleArchive(); }}>
              <${Icon} name=${archived ? 'undo' : 'compress'} size=${14} class="text-muted" /> ${archived ? 'Restore' : 'Archive'}</button>
            <button type="button" class="w-full flex items-center gap-2 px-3 h-8 hover:bg-hover text-left text-bad" onClick=${() => { setMenuOpen(false); remove(); }}>
              <${Icon} name="trash" size=${14} /> Delete</button>
          </div>
        </${Popover}>
      </span>
    </div>
    <div ref=${scrollRef} class="flex-1 min-h-0 overflow-y-auto">
      ${archived && html`<div class="shrink-0 flex items-center gap-2 mx-3 mt-3 px-3 py-2 rounded-lg border border-line bg-raised text-xs text-muted">
        <${Icon} name="compress" size=${14} class="shrink-0 text-faint" />
        <span class="flex-1">Archived — restore it to make changes</span>
        <${Button} class="h-7 text-xs" disabled=${busy} onClick=${toggleArchive}>Restore<//>
      </div>`}
      <div class="px-3 pt-2.5 pb-3 flex flex-col gap-3">
        <${TitleLine} t=${t} readonly=${readonly} patch=${patch} editing=${editingTitle} setEditing=${setEditingTitle} />
        <div class="text-xs text-faint">Reported by ${t.reporter?.kind === 'owner' ? 'you' : actorName(t.reporter)} · created ${relTime(t.createdAt)} · updated ${relTime(t.updatedAt)}</div>
        <${FieldsGrid} t=${t} readonly=${readonly} patch=${patch} threads=${threads} newAgent=${newAgent} />
        ${blocked && html`<button type="button" aria-controls="ticket-dependencies" aria-expanded=${depsOpen}
          class="self-start inline-flex items-center gap-1 text-xs text-warn hover:underline"
          onClick=${() => { setDepsOpen(true); depsRef.current?.scrollIntoView?.({ block: 'nearest' }); }}>
          <${Icon} name="alert" size=${11} />${blocked.text}</button>`}
        <${DependenciesSection} t=${t} readonly=${readonly} patch=${patch} onOpenTicket=${onOpenTicket}
          open=${depsOpen} onToggle=${setDepsOpen} sectionRef=${depsRef} />
        <${DetailsSection} t=${t} watchers=${detail.watchers} threads=${threads} projectId=${projectId}
          readonly=${readonly} patch=${patch} changeWatch=${changeWatch} open=${detailsOpen} onToggle=${setDetailsOpen} />
        <${Description} t=${t} projectId=${projectId} readonly=${readonly} patch=${patch} reloadQuiet=${reloadQuiet} reloadList=${reloadList} />
      </div>
      <div class="border-t border-line"></div>
      <${Discussion} ctl=${ctl} projectId=${projectId} t=${t} threads=${threads} scrollRef=${scrollRef} posted=${posted} reloadQuiet=${reloadQuiet} />
    </div>
    ${!archived && html`<${Composer} projectId=${projectId} t=${t} posted=${posted} reloadQuiet=${reloadQuiet} reloadList=${reloadList} />`}
  </div>`;
}

function TitleLine({ t, readonly, patch, editing, setEditing }) {
  const [draft, setDraft] = useState(t.title);
  const save = () => {
    const title = draft.trim();
    setEditing(false);
    if (title && title !== t.title) patch({ title });
  };
  if (editing && !readonly) {
    return html`<${TextInput} autofocus class="font-medium text-lg! h-9!" value=${draft} aria-label="Ticket title"
      onInput=${(e) => setDraft(e.target.value)}
      onKeyDown=${(e) => { if (e.key === 'Enter') save(); if (e.key === 'Escape') { setDraft(t.title); setEditing(false); } e.stopPropagation(); }}
      onBlur=${save} />`;
  }
  return html`<h2 class=${cx('text-lg font-medium text-fg leading-snug break-words', !readonly && 'cursor-text rounded hover:bg-hover -mx-1 px-1')}
    title=${readonly ? undefined : 'Click to edit'}
    onClick=${() => { if (!readonly) { setDraft(t.title); setEditing(true); } }}>${t.title}</h2>`;
}

function FieldsGrid({ t, readonly, patch, threads, newAgent }) {
  const assigneeOptions = [
    { value: 'none', text: 'Unassigned' },
    { value: 'owner', text: 'Owner' },
    { value: 'new', text: 'New agent' },
    ...threads.map((x) => ({ value: x.id, text: threadName(x) })),
  ];
  // The project thread list can lag a fresh spawn; the ticket's own actor
  // view still names the assignee, so offer it rather than show a blank.
  if (t.assignee?.kind === 'thread' && t.assignee.id && !threads.some((x) => x.id === t.assignee.id)) {
    assigneeOptions.push({ value: t.assignee.id, text: actorName(t.assignee) });
  }
  const assigneeValue = !t.assignee ? 'none' : t.assignee.kind === 'owner' ? 'owner' : t.assignee.id || 'none';
  const field = (label, inner) => html`<label class="flex flex-col gap-1 min-w-0">
    <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">${label}</span>${inner}
  </label>`;
  return html`<div class="flex flex-col gap-2.5">
    <div class="grid grid-cols-2 sm:grid-cols-4 gap-2">
      ${field('Status', html`<${Select} dense label="Status" disabled=${readonly} value=${t.status}
        options=${STATUS_ORDER.map((v) => ({ value: v, text: STATUS[v].label }))} onChange=${(v) => patch({ status: v })} />`)}
      ${field('Priority', html`<${Select} dense label="Priority" disabled=${readonly} value=${t.priority}
        options=${PRIORITY_ORDER.map((v) => ({ value: v, text: PRIORITY[v].label }))} onChange=${(v) => patch({ priority: v })} />`)}
      ${field('Kind', html`<${Select} dense label="Kind" disabled=${readonly} value=${t.kind}
        options=${KIND_ORDER.map((v) => ({ value: v, text: KIND[v].label }))} onChange=${(v) => patch({ kind: v })} />`)}
      ${field('Assignee', html`<div class="flex flex-col gap-1">
        <${Select} dense label="Assignee" deferSelection disabled=${readonly || newAgent} value=${assigneeValue}
          options=${assigneeOptions} onChange=${(v) => patch({ assignee: v })} />
        ${newAgent && html`<span class="inline-flex items-center gap-1 text-2xs text-faint"><${Spinner} size=${11} /> Starting a new agent…</span>`}
      </div>`)}
    </div>
  </div>`;
}

// DependenciesSection gathers every dependency fact — the manual block,
// its reason, and the blocked-by/blocks links — behind one disclosure.
// The header's blocked indicator opens it; it starts open whenever the
// ticket carries any dependency fact.
function DependenciesSection({ t, readonly, patch, onOpenTicket, open, onToggle, sectionRef }) {
  const empty = !t.blockedManual && !t.blockedReason && (t.blockedBy || []).length === 0 && (t.blocks || []).length === 0;
  return html`<div id="ticket-dependencies" ref=${sectionRef} class="flex flex-col gap-1.5">
    <button type="button" aria-expanded=${open} aria-controls="ticket-dependencies-panel"
      class="self-start inline-flex items-center gap-1 text-2xs font-semibold uppercase tracking-[0.08em] text-faint hover:text-fg"
      onClick=${() => onToggle(!open)}>
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${11} />${empty ? 'Dependencies · None' : 'Dependencies'}</button>
    ${open && html`<div id="ticket-dependencies-panel" class="flex flex-col gap-2.5">
      <span class="flex items-center gap-2 text-xs text-muted">
        <${Toggle} label="Blocked manually" disabled=${readonly} checked=${!!t.blockedManual}
          onChange=${(v) => patch(v ? (t.blockedReason ? { blocked: true, blockedReason: t.blockedReason } : { blocked: true }) : { blocked: false })} />
        Blocked manually
      </span>
      ${t.blockedManual && html`<${BlockedReason} t=${t} readonly=${readonly} patch=${patch} />`}
      <${LinksSection} t=${t} readonly=${readonly} patch=${patch} onOpenTicket=${onOpenTicket} />
    </div>`}
  </div>`;
}

// DetailsSection folds labels, reporter/dates, and watchers behind a
// one-line toggle; it starts open when the ticket has labels.
function DetailsSection({ t, watchers, threads, projectId, readonly, patch, changeWatch, open, onToggle }) {
  return html`<div class="flex flex-col gap-1.5">
    <button type="button" aria-expanded=${open} aria-controls="ticket-details-panel"
      class="self-start inline-flex items-center gap-1 text-2xs font-semibold uppercase tracking-[0.08em] text-faint hover:text-fg"
      onClick=${() => onToggle(!open)}>
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${11} />Details</button>
    ${open && html`<div id="ticket-details-panel" class="flex flex-col gap-2.5">
      <${LabelsEditor} labels=${t.labels || []} readonly=${readonly} onSave=${(next) => patch(next.length ? { labels: next } : { clear: ['labels'] })} />
      <${MetaLine} t=${t} watchers=${watchers} threads=${threads} projectId=${projectId} readonly=${readonly} changeWatch=${changeWatch} />
    </div>`}
  </div>`;
}

// BlockedReason edits the reason locally and PATCHes on blur or Enter —
// never one request per keystroke. An empty reason is refused by the server
// (only unblocking clears it), so emptying the draft explains that instead
// of sending a value that cannot land.
function BlockedReason({ t, readonly, patch }) {
  const [draft, setDraft] = useState(t.blockedReason || '');
  useEffect(() => setDraft(t.blockedReason || ''), [t.blockedReason]);
  const saved = t.blockedReason || '';
  const next = draft.trim();
  const clearing = next === '' && saved !== '';
  const save = () => { if (next !== '' && next !== saved) patch({ blocked: true, blockedReason: next }); };
  return html`<div class="flex flex-col gap-1">
    <${TextInput} disabled=${readonly} value=${draft} placeholder="Why it is blocked" aria-label="Blocked reason"
      onInput=${(e) => setDraft(e.target.value)} onBlur=${save}
      onKeyDown=${(e) => { if (e.key === 'Enter') save(); e.stopPropagation(); }} />
    ${clearing && html`<span class="text-2xs text-faint">An empty reason cannot be saved — turn Blocked off to clear it.</span>`}
  </div>`;
}

// LinksSection edits the blocked-by set and shows the reverse Blocks row.
// Chips carry the server's resolved number, status, and title; add and
// remove send the whole replacement set of refs and the server's refusal
// (cycle, finished blocker, unknown ref) comes back through patchTicket's
// toast verbatim. Rendering is only what the detail sent — effective
// blocked is never inferred here.
function LinksSection({ t, readonly, patch, onOpenTicket }) {
  const [draft, setDraft] = useState('');
  const blockers = t.blockedBy || [];
  const blocks = t.blocks || [];
  const refOf = (b) => b.ref || ('#' + b.number);
  const refs = () => blockers.map(refOf);
  const save = (next) => patch({ blockedBy: next });
  const add = () => {
    const ref = draft.trim();
    if (!ref) return;
    save([...refs(), ref]).then((saved) => { if (saved) setDraft(''); });
  };
  const chip = (b, removable) => html`<span key=${b.id} class="inline-flex items-center gap-1 h-6 pl-2 pr-1 rounded-full border border-line bg-raised text-xs max-w-full">
    <button type="button" class="shrink-0 text-accent hover:underline" aria-label=${'Open ticket ' + refOf(b)} onClick=${() => onOpenTicket?.(refOf(b))}>${refOf(b)}</button>
    <span class="shrink-0 text-faint">${STATUS[b.status]?.label || b.status}</span>
    ${b.title && html`<span class="min-w-0 truncate text-muted" title=${b.title}>${b.title}</span>`}
    ${removable && html`<button type="button" class="shrink-0 hover:text-fg p-0.5" aria-label=${'Remove blocker ' + refOf(b)}
      onClick=${() => save(refs().filter((r) => r !== refOf(b)))}><${Icon} name="x" size=${11} /></button>`}
  </span>`;
  return html`<div class="flex flex-col gap-1.5">
    <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Blocked by</span>
    <div class="flex flex-wrap items-center gap-1">
      ${blockers.length === 0 && html`<span class="text-xs text-faint">None</span>`}
      ${blockers.map((b) => chip(b, !readonly))}
      ${!readonly && html`<input class="h-6 min-w-20 flex-1 bg-transparent outline-none text-xs px-1" value=${draft}
        placeholder="Add #12…" aria-label="Add a blocker"
        onInput=${(e) => setDraft(e.target.value)}
        onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } e.stopPropagation(); }}
        onBlur=${add} />`}
    </div>
    <div class="flex flex-col gap-1">
      <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Blocks</span>
      <div class="flex flex-wrap items-center gap-1">
        ${blocks.length === 0 && html`<span class="text-xs text-faint">None</span>`}
        ${blocks.map((b) => chip(b, false))}
      </div>
    </div>
  </div>`;
}

function LabelsEditor({ labels, readonly, onSave }) {
  const [draft, setDraft] = useState('');
  const add = () => {
    const parts = draft.split(',').map((x) => x.trim().toLowerCase()).filter(Boolean);
    if (!parts.length) return;
    onSave([...new Set([...labels, ...parts])]);
    setDraft('');
  };
  return html`<div class="flex flex-col gap-1">
    <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Labels</span>
    <div class="flex flex-wrap items-center gap-1">
      ${labels.map((l) => html`<span key=${l} class="inline-flex items-center gap-0.5 h-6 pl-2 pr-1 rounded-full bg-hover text-xs text-muted">
        ${l}${!readonly && html`<button type="button" class="hover:text-fg p-0.5" aria-label=${'Remove label ' + l}
          onClick=${() => onSave(labels.filter((x) => x !== l))}><${Icon} name="x" size=${11} /></button>`}
      </span>`)}
      ${!readonly && html`<input class="h-6 min-w-16 flex-1 bg-transparent outline-none text-xs px-1" value=${draft}
        placeholder="Add label…" aria-label="Add a label"
        onInput=${(e) => setDraft(e.target.value)}
        onKeyDown=${(e) => { if (e.key === 'Enter' || e.key === ',') { e.preventDefault(); add(); } e.stopPropagation(); }}
        onBlur=${add} />`}
    </div>
  </div>`;
}

function MetaLine({ t, watchers, threads, projectId, readonly, changeWatch }) {
  return html`<div class="text-xs text-faint flex flex-col gap-1">
    <${TicketWatchers} ticketId=${t.id} watchers=${watchers || []} threads=${threads} projectId=${projectId} readonly=${readonly} changeWatch=${changeWatch} />
  </div>`;
}

// The owner edits watches here; the chips change only when the server confirms.
function TicketWatchers({ ticketId, watchers, threads, projectId, readonly, changeWatch }) {
  const pending = useRef(false);
  const [saving, setSaving] = useState(false);
  const [more, setMore] = useState(null);
  const [retry, setRetry] = useState(0);
  const firstPage = !readonly && threads.length === PROJECT_THREADS ? threads : null;
  useEffect(() => {
    if (!firstPage) return;
    let active = true;
    // The sidebar stops at one page. Read all pages from the same fresh scan:
    // combining cached page one with live offsets can skip a reordered thread.
    const load = async () => {
      const all = [];
      for (let offset = 0; ; ) {
        const { data, page } = await api.conversations(offset, PROJECT_THREADS, { projectId });
        if (!active) return;
        all.push(...data);
        if (!page.hasMore || !data.length) break;
        offset += data.length;
      }
      setMore({ firstPage, threads: all, error: '' });
    };
    load().catch((e) => {
      if (active) setMore({ firstPage, threads: null, error: errorText(e) });
    });
    return () => { active = false; };
  }, [firstPage, projectId, retry]);
  const rest = firstPage && more?.firstPage === firstPage ? more : null;
  const byID = new Map((rest?.threads ?? threads).map((t) => [t.id, t]));
  const watching = new Set(watchers);
  const choices = [...byID.values()].filter((t) => !watching.has(t.id))
    .map((t) => ({ value: t.id, text: threadName(t) }));
  const update = async (threadId, add) => {
    if (readonly || pending.current) return;
    pending.current = true;
    setSaving(true);
    try {
      await changeWatch(ticketId, threadId, add);
    } catch (e) {
      toast('Could not ' + (add ? 'add' : 'remove') + ' watcher: ' + errorText(e), 'error');
    } finally {
      pending.current = false;
      setSaving(false);
    }
  };
  return html`<div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1" aria-label="Ticket watchers" role="group" aria-busy=${saving}>
    ${watchers.length ? html`<span>Watched by</span>` : html`<span>No thread watches this ticket — a change will not wake anyone.</span>`}
    ${watchers.map((id) => {
      const name = byID.has(id) ? threadName(byID.get(id)) : id;
      const label = 'Remove watcher ' + name;
      return html`<span key=${id} class="inline-flex min-w-0 max-w-full items-center gap-0.5 rounded-full bg-hover pl-2 pr-1 py-0.5 text-muted">
        <span class="min-w-0 [overflow-wrap:anywhere]">${name}</span>
        ${!readonly && html`<button type="button" class="inline-grid size-6 shrink-0 place-items-center rounded-full hover:text-bad focus-visible:text-bad disabled:opacity-40"
          aria-label=${label} title=${label} disabled=${saving} onClick=${() => update(id, false)}><${Icon} name="x" size=${12} /></button>`}
      </span>`;
    })}
    ${!readonly && html`<${Select} dense search deferSelection label="Add watcher" class="w-32 max-w-full"
      value="" options=${[{ value: '', text: 'Add watcher', placeholder: true }, ...choices]}
      disabled=${saving || !choices.length} onChange=${(id) => update(id, true)} />`}
    ${saving && html`<span role="status">Saving watchers...</span>`}
    ${firstPage && !rest && html`<span role="status">Loading more threads...</span>`}
    ${rest?.error && html`<span class="text-bad">Could not load more threads: ${rest.error}
      <button type="button" class="underline" onClick=${() => { setMore(null); setRetry((n) => n + 1); }}>Retry</button></span>`}
  </div>`;
}

// Description is the ticket's markdown body and its own attachments. Files
// attach to the ticket the moment they are picked — while reading or while
// editing — so a draft never holds bytes the server has not taken.
// descOverflows estimates whether the body renders past the nine-line
// clamp: ~90 characters per line of 13px prose plus one per hard break.
// It only decides whether the toggle appears — the saved text and the
// editor are untouched.
const descOverflows = (body) => (body || '').split('\n')
  .reduce((n, l) => n + Math.max(1, Math.ceil(l.length / 90)), 0) > 9;

function Description({ t, projectId, readonly, patch, reloadQuiet, reloadList }) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const [uploading, setUploading] = useState(false);
  const picker = useRef();
  const files = t.files || [];
  const save = () => {
    setEditing(false);
    const current = t.body || '';
    if (draft === current) return;
    // The server refuses an empty body; erasing the description is a clear,
    // and a whitespace-only draft reads as empty.
    if (!draft.trim()) {
      if (current.trim()) patch({ clear: ['body'] });
      return;
    }
    patch({ body: draft });
  };
  const attach = async (list) => {
    const picked = [...list];
    if (!picked.length || readonly) return;
    if (files.length + picked.length > MAX_TICKET_FILES) {
      toast(`A ticket holds at most ${MAX_TICKET_FILES} files. Put more in a comment.`, 'error');
      return;
    }
    const big = picked.find((f) => f.size > MAX_FILE_BYTES);
    if (big) { toast(`${big.name} is over 25 MB.`, 'error'); return; }
    setUploading(true);
    try {
      for (let i = 0; i < picked.length; i += MAX_FILES) {
        const form = new FormData();
        for (const f of picked.slice(i, i + MAX_FILES)) form.append('files', f, f.name);
        await api.attachTicketFiles(projectId, t.number, form);
      }
    } catch (e) {
      toast('Could not attach: ' + errorText(e), 'error');
    }
    setUploading(false);
    reloadQuiet();
    reloadList();
  };
  const detach = async (f) => {
    const yes = await askConfirm({ title: `Remove ${f.name}?`, body: 'The file is deleted from this ticket.', confirm: 'Remove', danger: true });
    if (!yes) return;
    try {
      await api.detachTicketFile(projectId, t.number, f.id);
      reloadQuiet();
      reloadList();
    } catch (e) {
      toast('Could not remove: ' + errorText(e), 'error');
    }
  };
  const attachments = files.length > 0 || uploading
    ? html`<div class="flex flex-wrap items-center gap-1.5">
        <${FileChips} files=${files} projectId=${projectId} t=${t} onRemove=${readonly ? null : detach} />
        ${uploading && html`<span class="inline-flex items-center gap-1.5 h-8 px-2 text-xs text-faint"><${Spinner} size=${12} /> Uploading…</span>`}
      </div>`
    : null;

  if (editing && !readonly) {
    return html`<div class="flex flex-col gap-1.5">
      <${MdEditor} value=${draft} onInput=${setDraft} onSubmit=${save} onCancel=${() => setEditing(false)} onFiles=${attach}
        autofocus placeholder="What is the work? Use the toolbar, or write markdown." footer=${attachments} />
      <div class="flex gap-1.5 justify-end">
        <${Button} class="h-7 text-xs" onClick=${() => setEditing(false)}>Cancel<//>
        <${Button} kind="primary" class="h-7 text-xs" onClick=${save}>Save<//>
      </div>
    </div>`;
  }
  return html`<div class="flex flex-col gap-1.5"
    onDragOver=${(e) => { if (!readonly && [...(e.dataTransfer?.types || [])].includes('Files')) e.preventDefault(); }}
    onDrop=${(e) => { if (!readonly && e.dataTransfer?.files?.length) { e.preventDefault(); attach(e.dataTransfer.files); } }}>
    <div class="flex items-center gap-2">
      <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Description</span>
      ${!readonly && html`<button type="button" class="text-2xs text-faint hover:text-fg inline-flex items-center gap-0.5"
        onClick=${() => { setDraft(t.body || ''); setEditing(true); }}><${Icon} name="pencil" size=${11} /> Edit</button>
        <button type="button" class="text-2xs text-faint hover:text-fg inline-flex items-center gap-0.5" disabled=${uploading}
          onClick=${() => picker.current?.click()}><${Icon} name="paperclip" size=${11} /> Attach</button>
        <input ref=${picker} type="file" multiple class="hidden" aria-hidden="true" tabindex="-1"
          onChange=${(e) => { if (e.target.files?.length) attach(e.target.files); e.target.value = ''; }} />`}
    </div>
    ${(t.body || '').trim()
      ? html`<${Markdown} text=${t.body} class="text-sm" />`
      : html`<button type="button" class="text-sm text-faint hover:text-muted text-left" disabled=${readonly}
          onClick=${() => { setDraft(''); setEditing(true); }}>No description. Add one.</button>`}
    ${attachments}
  </div>`;
}

// FileChips renders stored attachments — a description's or a comment's:
// images as thumbnails, everything else as a chip; a click opens the file
// preview, whose dialog carries Open original and Download. onRemove, when
// given, puts a remove control on each.
function FileChips({ files, projectId, t, onRemove }) {
  return html`<div class="flex flex-wrap gap-1.5">
    ${files.map((f) => {
      const url = api.ticketFileURL(projectId, t.number, f.id);
      const remove = onRemove && html`<button type="button" aria-label=${'Remove ' + f.name} title="Remove"
        class="absolute -top-1.5 -right-1.5 size-5 grid place-items-center rounded-full bg-panel border border-line text-muted hover:text-bad hidden group-hover:grid group-focus-within:grid"
        onClick=${(e) => { e.preventDefault(); e.stopPropagation(); onRemove(f); }}><${Icon} name="x" size=${10} /></button>`;
      if (f.mediaType?.startsWith('image/')) {
        return html`<span key=${f.id} class="relative group shrink-0">
          <button type="button" class="size-20 rounded-lg overflow-hidden border border-line hover:border-accent bg-hover block"
            title=${f.name} onClick=${() => openPreview(url, f.name)}>
            <img src=${url} alt=${f.name} class="size-full object-cover" loading="lazy" />
          </button>${remove}
        </span>`;
      }
      return html`<span key=${f.id} class="relative group max-w-full">
        <button type="button"
          class="inline-flex items-center gap-1.5 h-8 px-2 rounded-lg border border-line bg-panel hover:border-accent text-xs max-w-full"
          title=${f.name} onClick=${() => openPreview(url, f.name)}>
          <${Icon} name=${fileIcon(f.mediaType)} size=${13} class="text-muted shrink-0" />
          <span class="truncate max-w-32">${f.name}</span>
          <span class="text-faint shrink-0">${fmtSize(f.size)}</span>
        </button>${remove}
      </span>`;
    })}
  </div>`;
}

// PendingFiles lists files picked but not yet sent, each removable.
function PendingFiles({ files, onRemove }) {
  return html`<div class="flex flex-wrap gap-1">
    ${files.map((f, i) => html`<span key=${i} class="inline-flex items-center gap-1 h-6 pl-2 pr-0.5 rounded-full bg-hover text-xs text-muted max-w-full">
      <${Icon} name="paperclip" size=${11} class="shrink-0" /><span class="truncate max-w-28">${f.name}</span>
      <span class="text-faint shrink-0">${fmtSize(f.size)}</span>
      <button type="button" class="hover:text-fg p-0.5" aria-label=${'Remove ' + f.name} onClick=${() => onRemove(i)}>
        <${Icon} name="x" size=${11} /></button>
    </span>`)}
  </div>`;
}

// ---------- timeline ----------

// Activity values arrive as raw enum strings; the timeline speaks in the
// same display labels the fields use.
const valueLabel = (kind, v) => {
  if (!v) return '—';
  if (kind === 'status') return STATUS[v]?.label || v;
  if (kind === 'priority') return PRIORITY[v]?.label || v;
  if (kind === 'kind') return KIND[v]?.label || v;
  return v;
};
const ACTIVITY_TEXT = {
  created: () => 'created the ticket',
  status: (a) => `changed status: ${valueLabel('status', a.from)} → ${valueLabel('status', a.to)}`,
  kind: (a) => `changed kind: ${valueLabel('kind', a.from)} → ${valueLabel('kind', a.to)}`,
  priority: (a) => `changed priority: ${valueLabel('priority', a.from)} → ${valueLabel('priority', a.to)}`,
  title: () => 'renamed the ticket',
  labels: (a) => ((a.to || '').trim() ? `changed labels to ${a.to}` : 'cleared the labels'),
  assignee: (a) => `reassigned: ${a.from || 'Unassigned'} → ${a.to || 'Unassigned'}`,
  blocked: (a) => {
    if (a.field === 'blockedBy') return `added blocker ${a.to}`;
    if (a.field === 'unblockedBy') return `removed blocker ${a.from}`;
    if (a.field === 'autoUnblocked') return `unblocked it — ${a.from} is done`;
    if (a.field === 'autoBlocked') return `blocked it again — ${a.to} reopened`;
    return a.field === 'blockedReason' && a.to ? `edited the blocked reason` : (a.to === 'true' || a.to === true ? 'marked it blocked' : 'cleared the block');
  },
  archived: (a) => (a.to === 'true' || a.to === true ? 'archived the ticket' : 'restored the ticket'),
  edited: (a) => (a.field === 'body' ? 'edited the description' : 'edited the ticket'),
  attached: (a) => `attached ${a.to}`,
  detached: (a) => `removed the attachment ${a.from}`,
};

function activityText(a) {
  const fn = ACTIVITY_TEXT[a.kind] || ACTIVITY_TEXT[a.field];
  if (fn) return fn(a);
  if (a.field && (a.from || a.to)) return `changed ${a.field}: ${a.from || '—'} → ${a.to || '—'}`;
  return a.kind || 'updated the ticket';
}

// activityVisible drops the rows a reader never needs: the comment card
// itself is the record of a comment, so `commented` activity is noise.
const activityVisible = (a) => a.kind !== 'commented';

function fileIcon(mediaType) {
  if (mediaType?.startsWith('image/')) return 'image';
  if (mediaType?.startsWith('video/')) return 'video';
  if (mediaType?.startsWith('audio/')) return 'volume';
  return 'file';
}

// ---------- discussion ----------

// Discussion is the ticket's replies: comments oldest-first above the
// composer, update history newest-first behind the toolbar switch. Both
// collections page through the ticket-detail controller — the toolbar's
// ‹ Earlier walks them backward, history also loads on the visible-row
// guard — and the view renders a bounded window of the loaded rows inside
// the pane's one scroll: the newest REPLY_WINDOW rows, "Show earlier"
// widening it by REPLY_STEP. The window is a view concern; the collections
// keep every loaded page.
const REPLY_WINDOW = 60;
const REPLY_STEP = 20;

function Discussion({ ctl, projectId, t, threads, scrollRef, posted, reloadQuiet }) {
  const [which, setWhich] = useState('comments');
  const [win, setWin] = useState({ comments: REPLY_WINDOW, history: REPLY_WINDOW });
  const [, bump] = useState(0);
  const anchor = useRef(null);
  // Subscribing in a layout effect, not an effect: a collection notify
  // that lands between commit and the deferred effect would be missed and
  // leave the toolbar and lists stale until the next change.
  useLayoutEffect(() => {
    if (!ctl) return undefined;
    const offC = ctl.comments.subscribe(() => bump((n) => n + 1));
    const offH = ctl.history.subscribe(() => bump((n) => n + 1));
    return () => { offC(); offH(); };
  }, [ctl]);
  const cst = ctl ? ctl.comments.getState() : null;
  const hst = ctl ? ctl.history.getState() : null;
  const crows = ctl ? ctl.chronologicalComments() : [];
  const hrows = (hst?.rows || []).filter(activityVisible);
  const ctotal = ctl?.comments.total || 0;
  const htotal = ctl?.history.total || 0;

  // The rendered window: comments take the newest win rows of the
  // chronological list (older loaded replies wait above "Show earlier"),
  // history takes the newest win of its newest-first rows.
  const cWin = crows.slice(Math.max(0, crows.length - win.comments));
  const hWin = hrows.slice(0, win.history);
  const rendered = which === 'comments' ? cWin : hWin;
  const rowKey = (r) => (which === 'comments' ? r.id : String(r.seq));
  const firstKey = rendered.length ? rowKey(rendered[0]) : '';
  const lastKey = rendered.length ? rowKey(rendered[rendered.length - 1]) : '';
  const replySig = () => [which, win[which], rendered.length, firstKey, lastKey].join('|');

  // A ticket opens on its post, at the top. Only the owner's own reply brings
  // the view to the end of the pane's one scroll, once its row has landed.
  useLayoutEffect(() => {
    if (!posted.current || which !== 'comments') return;
    const el = scrollRef?.current;
    if (!el) return;
    posted.current = false;
    el.scrollTop = el.scrollHeight;
  }, [which, lastKey]);

  // Pages that filter down to nothing still advance the cursor; keep
  // asking until ten visible rows exist or the history ends.
  useEffect(() => {
    if (!ctl || which !== 'history' || hrows.length >= 10 || !hst.hasMore || hst.status === 'more') return;
    ctl.loadEarlier('history');
  }, [ctl, which, hrows.length, hst?.hasMore, hst?.status]);

  // "‹ Earlier" and "Show earlier" can grow the list above the reader.
  // armAnchor remembers the scroll height and the rendered signature; the
  // layout effect adds the grown height to scrollTop once the rows land —
  // but only when the first rendered row changed, so growth at the bottom
  // (history's older pages, a new comment) never moves the view.
  const armAnchor = () => {
    const el = scrollRef?.current;
    anchor.current = el ? { h: el.scrollHeight, sig: replySig(), view: which, firstKey } : null;
  };
  useLayoutEffect(() => {
    const a = anchor.current;
    if (!a) return;
    const el = scrollRef?.current;
    if (!el || a.view !== which) { anchor.current = null; return; }
    const st = which === 'comments' ? cst : hst;
    if (replySig() === a.sig) {
      if (st?.status === 'idle' || st?.status === 'error') anchor.current = null;
      else a.h = el.scrollHeight;
      return;
    }
    anchor.current = null;
    if (firstKey !== a.firstKey) {
      const d = el.scrollHeight - a.h;
      if (d > 0) el.scrollTop += d;
    }
  });
  if (!ctl || !cst || !hst) return null;

  const total = which === 'comments' ? ctotal : htotal;
  const pager = (kind, state, emptyText) => state.status === 'error'
    ? html`<span class="truncate text-xs text-bad" title=${emptyText}>${emptyText}</span>
        <button type="button" class="shrink-0 text-xs text-accent hover:underline" onClick=${() => { armAnchor(); ctl.loadEarlier(kind); }}>Retry</button>`
    : state.hasMore && html`<button type="button" class="shrink-0 text-xs text-muted hover:text-fg disabled:opacity-50"
        disabled=${state.status === 'more'} onClick=${() => { armAnchor(); ctl.loadEarlier(kind); }}>${state.status === 'more' ? 'Loading…' : '‹ Earlier'}</button>`;
  const earlier = (kind) => html`<div class="py-1.5"><button type="button" class="text-xs text-muted hover:text-fg"
    onClick=${() => { armAnchor(); setWin((w) => ({ ...w, [kind]: w[kind] + REPLY_STEP })); }}>Show earlier</button></div>`;

  return html`<div>
    <div class="h-9 flex items-center gap-2 px-3 border-b border-line text-xs">
      <div class="flex-1 min-w-0 flex items-center gap-2">
        ${total > 0 && html`<span class="truncate text-faint" title=${`Showing ${rendered.length} of ${total}`}>Showing ${rendered.length} of ${total}</span>`}
        ${which === 'comments' ? pager('comments', cst, 'Could not load earlier comments') : pager('history', hst, 'Could not load earlier updates')}
      </div>
      <div class="flex items-center rounded-lg border border-line overflow-hidden shrink-0">
        ${['comments', 'history'].map((k) => html`<button key=${k} type="button" aria-pressed=${which === k}
          class=${cx('h-7 px-2.5 text-xs', which === k ? 'bg-accent/15 text-accent' : 'text-muted hover:text-fg')}
          onClick=${() => setWhich(k)}>${k === 'comments' ? 'Comments' : 'History'}</button>`)}
      </div>
    </div>
    ${which === 'comments' && (crows.length
      ? html`<div class="px-3 pt-3">
          ${crows.length > win.comments && earlier('comments')}
          ${cWin.map((c) => html`<div key=${c.id} class="pb-2" data-reply-row><${CommentItem} c=${c} projectId=${projectId} t=${t} threads=${threads} ctl=${ctl} reloadQuiet=${reloadQuiet} /></div>`)}
        </div>`
      : ctotal === 0 && html`<div class="px-3 py-3 text-xs text-faint">No comments yet.</div>`)}
    ${which === 'history' && (hrows.length
      ? html`<div class="px-3 pt-3">
          ${hWin.map((a) => html`<div key=${String(a.seq)} class="pb-1" data-reply-row><${ActivityItem} a=${a} threads=${threads} /></div>`)}
          ${hrows.length > win.history && earlier('history')}
        </div>`
      : htotal === 0 && html`<div class="px-3 py-3 text-xs text-faint">No updates yet.</div>`)}
  </div>`;
}

function CommentItem({ c, projectId, t, threads, ctl, reloadQuiet }) {
  useStore(); // an actor-status answer can mark this author removed while the row stays mounted
  const [expanded, setExpanded] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const area = useRef();
  const author = actorLabel(c.author, threads);
  const href = actorHref(c.author);
  const overflowing = descOverflows(c.body);
  const clamped = overflowing && !expanded;
  // Only the owner edits their own comments, and never on an archived
  // ticket — the server refuses both, so the controls stay hidden.
  const own = c.author?.kind === 'owner' && !t?.archived;

  useEffect(() => { if (editing) { area.current?.focus(); area.current?.select?.(); } }, [editing]);

  const beginEdit = () => { setDraft(c.body || ''); setError(''); setEditing(true); };
  const cancelEdit = () => { setEditing(false); setError(''); };
  const save = async () => {
    if (pending) return;
    setPending(true);
    setError('');
    try {
      const res = await api.editTicketComment(projectId, t.number, c.id, draft);
      ctl?.applyCommentChange({ id: c.id, body: res?.body ?? draft });
      setEditing(false);
      reloadQuiet?.();
    } catch (e) {
      setError(errorText(e));
    }
    setPending(false);
  };
  const remove = async () => {
    if (pending) return;
    const yes = await askConfirm({
      title: 'Delete comment?',
      body: 'This comment and its attachments will be permanently deleted.',
      confirm: 'Delete', danger: true,
    });
    if (!yes) return;
    setPending(true);
    setError('');
    try {
      await api.deleteTicketComment(projectId, t.number, c.id);
      ctl?.applyCommentChange({ id: c.id, deleted: true });
      reloadQuiet?.();
    } catch (e) {
      setError(errorText(e));
    }
    setPending(false);
  };

  return html`<div class="rounded-xl border border-line bg-raised overflow-hidden">
    <div class="flex items-center gap-1.5 px-2.5 py-1.5 text-xs border-b border-line/60 bg-hover/40">
      ${href
        ? html`<a href=${href} class="font-medium text-accent hover:underline">${author}</a>`
        : html`<span class="font-medium text-fg">${author}</span>`}
      <span class="text-faint">· ${relTime(c.createdAt)}</span>
      ${own && !editing && html`<span class="ml-auto flex items-center">
        <${IconButton} icon="pencil" size=${12} label="Edit comment" class="size-6" disabled=${pending} onClick=${beginEdit} />
        <${IconButton} icon="trash" size=${12} label="Delete comment" class="size-6" disabled=${pending} onClick=${remove} />
      </span>`}
    </div>
    <div class="px-2.5 py-2 flex flex-col gap-2">
      ${editing
        ? html`<div class="flex flex-col gap-1.5">
            <textarea ref=${area} rows=${3} value=${draft} disabled=${pending} aria-label="Edit comment"
              class="block w-full rounded-lg bg-raised border border-line px-2.5 py-1.5 text-sm outline-none focus:border-accent resize-none"
              onInput=${(e) => setDraft(e.target.value)} />
            <div class="flex gap-1.5 justify-end">
              <${Button} class="h-7 text-xs" disabled=${pending} onClick=${cancelEdit}>Cancel<//>
              <${Button} kind="primary" class="h-7 text-xs" busy=${pending} onClick=${save}>Save<//>
            </div>
          </div>`
        : html`${(c.body || '').trim() && html`<div class="relative">
              <div class=${clamped ? 'overflow-hidden max-h-[11rem]' : ''}>
                <${Markdown} text=${c.body} class="text-sm" />
              </div>
              ${clamped && html`<div aria-hidden="true" class="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-linear-to-t from-raised to-transparent"></div>`}
            </div>`}
          ${overflowing && html`<div class="-mx-2.5 -mb-2"><${ShowMoreBar} expanded=${expanded} onToggle=${() => setExpanded(!expanded)} /></div>`}
          ${(c.files || []).length > 0 && html`<${FileChips} files=${c.files} projectId=${projectId} t=${t} />`}`}
      ${error && html`<div class="text-xs text-bad">${error}</div>`}
    </div>
  </div>`;
}

function ActivityItem({ a, threads }) {
  useStore(); // an actor-status answer can mark this actor removed while the row stays mounted
  const who = actorLabel(a.actor, threads);
  return html`<div class="flex items-center gap-1.5 px-1 text-xs text-faint">
    <${Icon} name="clock" size=${11} class="shrink-0" />
    <span class="truncate">${who} ${activityText(a)}</span>
    <span class="shrink-0">· ${relTime(a.at)}</span>
  </div>`;
}

// ---------- composer ----------

function Composer({ projectId, t, posted, reloadQuiet, reloadList }) {
  const [text, setText] = useState('');
  const [files, setFiles] = useState([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const area = useRef();
  const mirror = useRef();
  const picker = useRef();
  const root = useRef();

  // auto-grow up to ~8 lines (lib/autogrow.js); the mirror shares the box so
  // wrapping measures the same, capped where the old grow stopped.
  useAutoGrow(area, mirror, text, projectId + ':' + t.number, 8 * 20 + 16);

  const addFiles = (list) => {
    setError('');
    const incoming = [...list];
    setFiles((cur) => {
      const next = [...cur];
      for (const f of incoming) {
        if (next.length >= MAX_FILES) { setError(`At most ${MAX_FILES} files.`); break; }
        if (f.size > MAX_FILE_BYTES) { setError(`${f.name} is over 25 MB.`); continue; }
        next.push(f);
      }
      return next;
    });
  };

  const send = async () => {
    const body = text.trim();
    if ((!body && !files.length) || busy) return;
    setBusy(true);
    setError('');
    try {
      const form = new FormData();
      form.set('body', body);
      for (const f of files) form.append('files', f, f.name);
      await api.commentTicket(projectId, t.number, form);
      setText('');
      setFiles([]);
      posted.current = true;
      reloadQuiet();
      reloadList();
    } catch (e) {
      setError(errorText(e));
    }
    setBusy(false);
  };

  // The box takes OS files and a dragged selection: the files attach, the
  // selection lands in the text by its referenceText. Anything else keeps the
  // browser's own cursor and its own drop.
  const takesDrag = (e) => [...(e.dataTransfer?.types || [])].includes('Files') || DRAG_KINDS.includes(dragKind(e.dataTransfer));
  return html`<div ref=${root} class="shrink-0 border-t border-line bg-panel px-2.5 py-2"
    onDragOver=${(e) => { if (takesDrag(e)) e.preventDefault(); }}
    onDrop=${(e) => {
      const c = readDrag(e.dataTransfer);
      if (c && DRAG_KINDS.includes(c.kind)) { e.preventDefault(); dropReferenceText(area.current, c, setText); return; }
      if (e.dataTransfer?.files?.length) { e.preventDefault(); addFiles(e.dataTransfer.files); }
    }}>
    ${files.length > 0 && html`<div class="mb-1.5"><${PendingFiles} files=${files} onRemove=${(i) => setFiles(files.filter((_, j) => j !== i))} /></div>`}
    ${error && html`<div class="text-xs text-bad mb-1">${error}</div>`}
    <div class="flex items-end gap-1.5">
      <${IconButton} icon="paperclip" size=${15} label="Attach files" class="size-8 shrink-0" disabled=${busy}
        onClick=${() => picker.current?.click()} />
      <input ref=${picker} type="file" multiple class="hidden" aria-hidden="true" tabindex="-1"
        onChange=${(e) => { addFiles(e.target.files); e.target.value = ''; }} />
      <div class="relative flex-1 min-w-0">
        <textarea ref=${area} rows=${1} value=${text} disabled=${busy}
          class="block w-full rounded-lg bg-raised border border-line px-2.5 py-1.5 text-sm outline-none focus:border-accent resize-none"
          placeholder="Comment, or attach evidence…" aria-label="Comment"
          onInput=${(e) => setText(e.target.value)}
          onPaste=${(e) => { if (e.clipboardData?.files?.length) { e.preventDefault(); addFiles(e.clipboardData.files); } }}
          onKeyDown=${(e) => {
            if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); }
            e.stopPropagation();
          }} />
        <textarea ref=${mirror} rows=${1} aria-hidden="true" tabIndex=${-1} readOnly
          class="absolute left-0 top-0 w-full rounded-lg bg-raised border border-line px-2.5 py-1.5 text-sm outline-none resize-none invisible pointer-events-none overflow-hidden"></textarea>
      </div>
      <${Button} kind="primary" class="h-8 px-3 shrink-0" busy=${busy} disabled=${busy || (!text.trim() && !files.length)} onClick=${send}>Send<//>
    </div>
  </div>`;
}

// ---------- new ticket ----------

function NewTicket({ projectId, threads, onCancel, onCreated }) {
  const [title, setTitle] = useState('');
  const [kind, setKind] = useState('task');
  const [priority, setPriority] = useState('medium');
  const [status, setStatus] = useState('backlog');
  const [assignee, setAssignee] = useState('');
  const [labels, setLabels] = useState([]);
  const [body, setBody] = useState('');
  const [files, setFiles] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  // Picked files wait here and go up with the ticket in one call; a create
  // carries one request's worth, and more can be attached once it exists.
  const addFiles = (list) => {
    setError('');
    const next = [...files];
    for (const f of list) {
      if (next.length >= MAX_FILES) { setError(`At most ${MAX_FILES} files on create. Attach more once the ticket exists.`); break; }
      if (f.size > MAX_FILE_BYTES) { setError(`${f.name} is over 25 MB.`); continue; }
      next.push(f);
    }
    setFiles(next);
  };

  const create = async () => {
    if (!title.trim() || busy) return;
    setBusy(true);
    setError('');
    try {
      const doc = { title: title.trim(), kind, priority, status, labels };
      if (body.trim()) doc.body = body;
      if (assignee) doc.assignee = assignee;
      let payload = doc;
      if (files.length) {
        payload = new FormData();
        payload.set('ticket', JSON.stringify(doc));
        for (const f of files) payload.append('files', f, f.name);
      }
      const t = await api.createTicket(projectId, payload);
      // newAgentError means the ticket committed but the new agent's room
      // did not spawn — warn about the assignment, the create itself landed.
      if (t?.newAgentError) toast(`${t.ref} created — ${t.newAgentError}`, 'warning');
      // Same refresh as the edit path: the spawned room may postdate the
      // project thread list the picker reads. It floats; navigation proceeds.
      if (assignee === 'new') loadProjectThreads(projectId);
      onCreated(t);
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  const field = (label, inner) => html`<label class="flex flex-col gap-1 min-w-0">
    <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">${label}</span>${inner}
  </label>`;
  const assigneeOptions = [
    { value: '', text: 'Unassigned' },
    { value: 'owner', text: 'Owner' },
    { value: 'new', text: 'New agent' },
    ...threads.map((x) => ({ value: x.id, text: threadName(x) })),
  ];
  return html`<div class="flex-1 min-h-0 flex flex-col">
    <div class="flex items-center gap-1 h-11 px-2 border-b border-line shrink-0 window-drag">
      <${IconButton} icon="arrowLeft" size=${15} label="Cancel" onClick=${onCancel} class="size-8" />
      <span class="text-sm font-medium px-1">New ticket</span>
    </div>
    <div class="flex-1 min-h-0 overflow-y-auto px-3 py-3 flex flex-col gap-3">
      <${TextInput} autofocus value=${title} placeholder="Title" aria-label="Title" required
        onInput=${(e) => setTitle(e.target.value)}
        onKeyDown=${(e) => { if (e.key === 'Enter' && title.trim()) create(); if (e.key === 'Escape') onCancel(); }} />
      <div>
        <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Kind</span>
        <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit text-sm mt-1" role="radiogroup" aria-label="Kind">
          ${KIND_ORDER.map((v) => html`<button key=${v} type="button" role="radio" aria-checked=${kind === v}
            class=${cx('px-2.5 h-7 rounded-md flex items-center gap-1.5 text-xs', kind === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
            onClick=${() => setKind(v)}><${KindIcon} kind=${v} size=${12} />${KIND[v].label}</button>`)}
        </div>
      </div>
      <div class="grid grid-cols-2 gap-2">
        ${field('Priority', html`<${Select} dense label="Priority" value=${priority}
          options=${PRIORITY_ORDER.map((v) => ({ value: v, text: PRIORITY[v].label }))} onChange=${setPriority} />`)}
        ${field('Status', html`<${Select} dense label="Status" value=${status}
          options=${STATUS_ORDER.map((v) => ({ value: v, text: STATUS[v].label }))} onChange=${setStatus} />`)}
        ${field('Assignee', html`<${Select} dense label="Assignee" value=${assignee} options=${assigneeOptions} onChange=${setAssignee} />`)}
      </div>
      <${LabelsEditor} labels=${labels} readonly=${false} onSave=${setLabels} />
      <div class="flex flex-col gap-1 min-w-0">
        <span class="text-2xs font-semibold uppercase tracking-[0.08em] text-faint">Description</span>
        <${MdEditor} value=${body} onInput=${setBody} onSubmit=${create} onFiles=${addFiles} rows=${7} disabled=${busy}
          placeholder="What is the work? Use the toolbar, or write markdown."
          footer=${files.length > 0 ? html`<${PendingFiles} files=${files} onRemove=${(i) => setFiles(files.filter((_, j) => j !== i))} />` : null} />
      </div>
      ${error && html`<div class="text-xs text-bad">${error}</div>`}
    </div>
    <div class="shrink-0 border-t border-line px-3 py-2 flex justify-end gap-1.5">
      <${Button} class="h-8" disabled=${busy} onClick=${onCancel}>Cancel<//>
      <${Button} kind="primary" class="h-8" busy=${busy} disabled=${busy || !title.trim()} onClick=${create}>Create ticket<//>
    </div>
  </div>`;
}
