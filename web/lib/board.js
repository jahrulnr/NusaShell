// Project-board client data: filter-state ↔ query-param mapping (pure, so
// tests pin it), the ticket metadata the pane draws with, and the tiny
// subscriber set `board.changed` socket frames fan out to. The fetch calls
// themselves live in lib/api.js; this module owns meaning, not transport.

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

// The socket frame fan-out. chat.js calls boardChanged for every
// board.changed frame; pane instances subscribe while mounted.
const subs = new Set();
export function onBoardChanged(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}
export function boardChanged(payload) {
  if (!payload || typeof payload.projectId !== 'string') return;
  for (const fn of [...subs]) {
    try { fn(payload); } catch { /* one pane's failure never silences another */ }
  }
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
