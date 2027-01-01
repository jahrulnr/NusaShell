// Project-board client data: filter-state ↔ query-param mapping (pure, so
// tests pin it), the ticket metadata the pane draws with, and the
// actor-status revalidation scheduler. The fetch calls themselves live in
// lib/api.js — this module owns meaning, not transport.
import { state, emit } from './store.js';
import { api } from './api.js';

// STATUS, KIND, and PRIORITY carry every label/colour/icon the pane needs,
// keyed by the server's enum spellings.
export const STATUS = {
  backlog: { label: 'Backlog', cls: 'text-muted', pill: 'border-line text-muted' },
  todo: { label: 'To do', cls: 'text-fg', pill: 'border-line text-muted' },
  in_progress: { label: 'In progress', cls: 'text-accent', pill: 'bg-accent/10 text-accent border-accent/30' },
  review: { label: 'Review', cls: 'text-warn', pill: 'bg-warn/10 text-warn border-warn/30' },
  done: { label: 'Done', cls: 'text-ok', pill: 'bg-ok/10 text-ok border-ok/30' },
  canceled: { label: 'Canceled', cls: 'text-faint', pill: 'border-line text-faint' },
};
export const KIND = {
  bug: { label: 'Bug', icon: 'bug', cls: 'text-bad' },
  feature: { label: 'Feature', icon: 'spark', cls: 'text-accent' },
  task: { label: 'Task', icon: 'task', cls: 'text-muted' },
};
export const PRIORITY = {
  low: { label: 'Low' },
  medium: { label: 'Medium' },
  high: { label: 'High', cls: 'text-warn' },
  urgent: { label: 'Urgent', cls: 'text-bad' },
};

export const STATUS_ORDER = ['backlog', 'todo', 'in_progress', 'review', 'done', 'canceled'];
export const KIND_ORDER = ['bug', 'feature', 'task'];
export const PRIORITY_ORDER = ['low', 'medium', 'high', 'urgent'];

// statusGroups maps a preset to the status set it means. `open` is the
// working board — every status that is not terminal; `all` is every live
// ticket whatever its status. Archived is not a status — it flips the
// archived flag instead — so it has no entry.
export const statusGroups = {
  open: ['backlog', 'todo', 'in_progress', 'review'],
  done: ['done'],
  canceled: ['canceled'],
  all: [],
};

// defaultFilters is the state the list opens with: the Open preset, recently
// updated first, nothing else narrowed.
export const defaultFilters = () => ({
  q: '',
  preset: 'open',
  status: [],
  kind: [],
  priority: [],
  assignee: '',
  label: '',
  unread: false,
  sort: 'updated',
});

// filterQuery maps filter state to the server's query parameters, omitting
// defaults so the URL stays short and the server's zero-values do the work.
// An explicit status multi-select overrides the preset; the preset otherwise
// expands to its group — except `all` (no constraint) and `archived`
// (the flag, not a status list).
export function filterQuery(f) {
  const out = {};
  const qText = (f.q || '').trim();
  if (qText) out.q = qText;
  if (f.status?.length) {
    out.status = f.status.join(',');
  } else if (f.preset === 'archived') {
    out.archived = '1';
  } else {
    const group = statusGroups[f.preset || 'open'];
    if (group?.length) out.status = group.join(',');
  }
  if (f.kind?.length) out.kind = f.kind.join(',');
  if (f.priority?.length) out.priority = f.priority.join(',');
  if (f.assignee) out.assignee = f.assignee;
  const label = (f.label || '').trim();
  if (label) out.label = label;
  if (f.unread) out.unread = '1';
  if (f.sort && f.sort !== 'updated') out.sort = f.sort;
  return out;
}

// refQuery reports the ticket number a whole-query ref names ("#N" or "N",
// ASCII digits, no leading zero, N ≥ 1), or 0 — display-only: it picks the
// empty-state copy; the server owns the search rule.
export function refQuery(q) {
  const t = (q || '').trim().replace(/^#/, '');
  if (!/^[1-9]\d*$/.test(t)) return 0;
  const n = Number(t);
  return Number.isSafeInteger(n) ? n : 0;
}

// activeFilterChips describes what narrowings are on, for the removable chip
// row. The preset is not a chip — it has its own control. Pure for tests.
export function activeFilterChips(f) {
  const chips = [];
  for (const v of f.status || []) chips.push({ key: 'status', value: v, text: STATUS[v]?.label || v });
  for (const v of f.kind || []) chips.push({ key: 'kind', value: v, text: KIND[v]?.label || v });
  for (const v of f.priority || []) chips.push({ key: 'priority', value: v, text: PRIORITY[v]?.label || v });
  if (f.assignee) chips.push({ key: 'assignee', value: f.assignee, text: f.assignee === 'owner' ? 'Owner' : f.assignee === 'none' ? 'Unassigned' : f.assignee });
  if ((f.label || '').trim()) chips.push({ key: 'label', value: '', text: `Label: ${f.label.trim()}` });
  if (f.unread) chips.push({ key: 'unread', value: '', text: 'Only unread' });
  if (f.sort && f.sort !== 'updated') chips.push({ key: 'sort', value: '', text: 'Sort: ' + { created: 'Newest', priority: 'Priority', number: 'Number' }[f.sort] });
  return chips;
}

// ticketCandidate is what dragging a ticket carries: its id for the runtime,
// its board ref (#12) as the label the composer writes, its title as detail.
export function ticketCandidate(t) {
  return { kind: 'ticket', id: t.id, name: t.ref, detail: t.title };
}

// blockedSummary is the detail header's one-line account of the effective
// block, all of it server-computed: the manual flag/reason plus the active
// blockers in the server's order. Null when the ticket is not blocked.
export function blockedSummary(t) {
  if (!t?.blocked) return null;
  const manual = t.blockedManual ? (t.blockedReason || '') : null;
  const blockers = (t.blockedBy || []).map((b) => ({
    ref: b.ref || '#' + b.number,
    title: b.title,
    status: b.status,
    statusLabel: STATUS[b.status]?.label || b.status,
  }));
  const parts = [];
  if (manual !== null) parts.push(manual ? `Blocked: ${manual}` : 'Blocked manually');
  if (blockers.length) parts.push('Blocked by ' + blockers.map((b) => `${b.ref} (${b.statusLabel})`).join(', '));
  return { manual, blockers, text: parts.length ? parts.join(' · ') : 'Blocked' };
}

// threadName names a project thread the way tickets do: its @label when the
// allocator gave one, else its title.
export function threadName(t) {
  if (!t) return 'a thread';
  return t.label ? '@' + t.label : t.title || 'a thread';
}

// actorRemoved reports whether one actor view names a room the server
// currently says is gone. state.actorStatus carries the latest word —
// an actor-status answer or a fresh read's wire flag — and beats the
// row's own `removed` flag, because a later "still stored" clears an
// earlier removal: room ids can be re-created. With no answer yet the
// wire flag stands on its own.
function actorRemoved(a) {
  if (a?.kind !== 'thread' || !a.id) return false;
  const known = state.actorStatus[a.id];
  return known === undefined ? a.removed === true : known;
}

// removedActorName renders a deleted room's stored actor name the way the
// ticket asks: "@sample" reads "sample - room removed" — no @, so a removed
// room stays distinct from a new room that reused its label.
export function removedActorName(name) {
  const base = (name || '').replace(/^@/, '') || 'a thread';
  return base + ' - room removed';
}

// actorLabel resolves one board actor — a comment's author or an
// activity's actor — to the text its row shows. threads is the project's
// loaded first page only: a live room on it shows its current @label (or
// title), a removed room shows its stored name marked "room removed", and
// any other actor — a live room the page does not carry, an id-less actor —
// shows its stored snapshot verbatim. Owner reads "You" on the timeline.
export function actorLabel(a, threads) {
  if (a?.kind === 'owner') return 'You';
  if (actorRemoved(a)) return removedActorName(a?.name);
  const live = a?.id ? (threads || []).find((x) => x.id === a.id) : null;
  return live ? threadName(live) : a?.name || 'a thread';
}

// actorHref is the room link an actor row carries: thread actors link to
// their room while it might still exist; a removed room's link is dead, so
// it gets none. Owner and id-less actors never linked.
export function actorHref(a) {
  if (a?.kind !== 'thread' || !a.id || actorRemoved(a)) return null;
  return '#/c/' + encodeURIComponent(a.id);
}

// --- actor-status revalidation -----------------------------------------
//
// Two writers feed state.actorStatus, the client's record of the server's
// latest word on whether an actor's room still exists:
//
//   refreshActorStatus — conversation notices and full passes (reconnect,
//   wake, the pane becoming visible) re-check the rooms behind actors on
//   ticket rows already loaded, through the server's actor-status
//   endpoint: never a guess from the thread list's first page or a bare
//   404, since a detached room answers 404 while stored and ids can be
//   re-created.
//
//   noteActorWire — every accepted ticket read hands its actor views
//   here, so the wire's own `removed` flags — the freshest probe the
//   server ran — land in the same map and outrank anything older. The
//   flag is tri-state: true and false are definitive answers, while an
//   absent field means the server's lookup could not decide — that actor
//   is skipped entirely so a failed probe never clears a known answer.
//
// actorStatusSeq numbers each issuer and actorStatusGen keeps, per room
// id, the newest issuer's seq. A response applies only while it still
// owns the id, so a newer pass supersedes only the ids it re-asked — a
// notice during a 5,000-id sweep drops nothing unrelated — and a stale
// in-flight answer never overwrites a fresher read. A request carries at
// most 100 ids and at most two are in flight, so the board converges in
// batches without a burst and without refetching a page. A failed read
// decides nothing: previous answers stand.

const ACTOR_STATUS_BATCH = 100;
const ACTOR_STATUS_INFLIGHT = 2;

let actorStatusSeq = 0;
const actorStatusGen = {};
let actorStatusQueue = [];
let actorStatusActive = 0;

export function refreshActorStatus(projectID, ids) {
  const uniq = [...new Set((ids || []).filter((id) => typeof id === 'string' && id.trim()))];
  if (!projectID || !uniq.length) return;
  const seq = ++actorStatusSeq;
  for (const id of uniq) actorStatusGen[id] = seq;
  for (let i = 0; i < uniq.length; i += ACTOR_STATUS_BATCH) {
    actorStatusQueue.push({ seq, projectID, ids: uniq.slice(i, i + ACTOR_STATUS_BATCH) });
  }
  pumpActorStatus();
}

// noteActorWire records the removed flags one accepted ticket read
// carried. Each thread actor's wire flag is the server's newest word for
// its room — `removed: true` marks it gone, `removed: false` confirms it
// stored — and bumps the id's generation, so an actor-status answer
// still in flight cannot overwrite the fresher read. An absent flag is
// an undecided lookup: it says nothing, so it neither writes nor
// outranks a pending answer. Only thread actors are tracked: owner and
// id-less actors name no room to check.
export function noteActorWire(views) {
  const actors = (Array.isArray(views) ? views : [views]).filter(
    (a) => a?.kind === 'thread' && typeof a.id === 'string' && a.id && typeof a.removed === 'boolean',
  );
  if (!actors.length) return;
  const seq = ++actorStatusSeq;
  let next = null;
  for (const a of actors) {
    actorStatusGen[a.id] = seq;
    const flag = a.removed;
    if (state.actorStatus[a.id] === flag) continue;
    next = next || { ...state.actorStatus };
    next[a.id] = flag;
  }
  if (next) {
    state.actorStatus = next;
    emit();
  }
}

function pumpActorStatus() {
  while (actorStatusActive < ACTOR_STATUS_INFLIGHT && actorStatusQueue.length) {
    const batch = actorStatusQueue.shift();
    // A newer issuer may have re-asked some of these ids while the batch
    // waited — probe only the ids this pass still owns; the rest are
    // answered by the newer request or read.
    const ids = batch.ids.filter((id) => actorStatusGen[id] === batch.seq);
    if (!ids.length) continue;
    actorStatusActive += 1;
    api.actorStatus(batch.projectID, ids).then(
      (out) => applyActorStatus(batch.seq, out),
      () => {},
    ).finally(() => {
      actorStatusActive -= 1;
      pumpActorStatus();
    });
  }
}

function applyActorStatus(seq, out) {
  const removed = out?.removed;
  if (!removed || typeof removed !== 'object') return;
  let next = null;
  for (const [id, flag] of Object.entries(removed)) {
    // The answer counts only while this pass is still the id's newest
    // issuer — a newer pass re-asked it, or a fresher read already spoke.
    if (actorStatusGen[id] !== seq || typeof flag !== 'boolean' || state.actorStatus[id] === flag) continue;
    next = next || { ...state.actorStatus };
    next[id] = flag;
  }
  if (next) {
    state.actorStatus = next;
    emit();
  }
}
