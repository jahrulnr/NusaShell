// Tickets: a "#10" in a message names a board ticket. ticketIndex resolves a
// project's ticket numbers so linkTickets can link the ones that exist —
// "langkah #3" stays text when the project has no ticket 3. The walk rules are
// mentions.js's: code, links, chips, and non-prose never link.

import { api } from './api.js';
import { onResourceChange } from './freshness.js';
import { emit, state } from './store.js';
import { BEFORE, fnv, precedingText, proseText, shielded } from './mentions.js';

const PAGE = 200;

// A ticket link is "#" and 1–6 digits, never followed by a word character —
// "#10abc" is not ticket 10, and "+1#10" is not either (the boundary rule
// below refuses a letter or digit before the "#").
const RUN = /#(\d{1,6})(?![0-9A-Za-z_])/g;

// entries caches one project's number set. numbers stays live while a reload
// runs, so a quiet refresh never blanks links mid-render; key is what a
// rendered block compares to decide whether to render again.
const entries = new Map();

const EMPTY = { key: '', has: () => false };

// ticketIndex answers { key, has(n) } for one project. Before the first load
// completes has() is false: nothing links until the numbers are known.
export function ticketIndex(projectId) {
  if (!projectId) return EMPTY;
  let e = entries.get(projectId);
  if (!e) {
    e = { numbers: new Set(), key: '', gen: 0 };
    entries.set(projectId, e);
    load(projectId, e);
  }
  return {
    key: e.key,
    has: (n) => e.numbers.has(Number(n)),
  };
}

// load pages the project's live and archived tickets into the number set.
// A board change reloads quietly — the old set serves until the new one lands.
async function load(projectId, e) {
  const gen = ++e.gen;
  const numbers = new Set();
  try {
    for (const archived of [false, true]) {
      let offset = 0;
      let total = Infinity;
      while (offset < total) {
        const res = await api.tickets(projectId, {
          limit: PAGE, offset, sort: 'number',
          ...(archived ? { archived: '1' } : {}),
        });
        for (const t of res.tickets || []) {
          const n = Number(t.number);
          if (Number.isFinite(n)) numbers.add(n);
        }
        total = res.total || 0;
        offset += PAGE;
        if (!(res.tickets || []).length) break;
      }
    }
  } catch {
    return; // a failed load keeps the last good set — or none
  }
  if (gen !== e.gen) return; // a newer load owns the entry now
  const sorted = [...numbers].sort((a, b) => a - b);
  const key = fnv(sorted.join(','));
  if (key !== e.key) {
    e.numbers = numbers;
    e.key = key;
    emit(); // rendered blocks re-render through the key
  }
}

// A ticket change in a project the index already loaded reloads it
// quietly. A full pass refreshes only the project on screen — every
// other index stays cached until its own notice or next look.
onResourceChange('ticket', ({ all, changes }) => {
  const pids = new Set();
  for (const p of changes) if (p?.projectId) pids.add(p.projectId);
  if (all) {
    const pid = state.route?.projectId || state.rooms[state.route?.id]?.info?.projectId;
    if (pid) pids.add(pid);
  }
  for (const pid of pids) {
    const e = entries.get(pid);
    if (e) load(pid, e);
  }
});

// linkTickets links every "#N" the index knows inside rendered prose. It
// never touches code, an existing link, a chip, or a number the project does
// not have, and the visible text stays as written.
export function linkTickets(root, index) {
  if (!root || !index || shielded(root)) return;
  for (const node of proseText(root, [])) linkTicketText(node, index);
}

// linkTicketText replaces one text node with the same text, its ticket
// mentions wrapped in links — the mentions.js shape, ticket output.
function linkTicketText(node, index) {
  const text = node.data;
  const hits = [];
  for (const m of text.matchAll(RUN)) {
    const before = m.index > 0 ? text[m.index - 1] : precedingText(node);
    if (before && !BEFORE.test(before)) continue;
    if (index.has(m[1])) hits.push({ at: m.index, run: m[0], n: m[1] });
  }
  if (!hits.length) return;
  const doc = node.ownerDocument;
  const parts = [];
  let last = 0;
  for (const h of hits) {
    if (h.at > last) parts.push(doc.createTextNode(text.slice(last, h.at)));
    const a = doc.createElement('a');
    a.className = 'mention ticket';
    a.setAttribute('data-ticket', h.n);
    a.setAttribute('href', '#');
    a.setAttribute('title', 'Open ticket #' + h.n);
    a.appendChild(doc.createTextNode(h.run));
    parts.push(a);
    last = h.at + h.run.length;
  }
  if (last < text.length) parts.push(doc.createTextNode(text.slice(last)));
  const parent = node.parentNode;
  for (const p of parts) parent.insertBefore(p, node);
  parent.removeChild(node);
}
