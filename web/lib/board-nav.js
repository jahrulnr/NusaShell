// Board pane navigation that must survive the list↔ticket view switch
// (ticket #196, decision cm_5LROI37NEYKKEJCS7ABVNDAMSM): the last tickets
// the owner opened in a project — client prefs through setPref, the same
// mechanism model-prefs.js uses, so no contract changes — and the
// neighbour lookup the detail view's previous/next controls and j/k keys
// share. The server is not involved; a stored value that is not an array
// of {ref, title} objects reads as empty.

import { setPref, state } from './store.js';

export const RECENT_MAX = 8;

const prefKey = (projectId) => 'boardRecent:' + projectId;

const validEntry = (x) =>
  x && typeof x === 'object' && typeof x.ref === 'string' && x.ref !== '' && typeof x.title === 'string';

// recentTickets answers the project's opened tickets, most recent first.
// Absent or malformed storage reads [].
export function recentTickets(projectId) {
  const raw = state.prefs?.[prefKey(projectId)];
  if (!Array.isArray(raw)) return [];
  return raw.filter(validEntry).slice(0, RECENT_MAX);
}

// recordRecent moves {ref, title} to the front of the project's recents,
// drops any earlier entry with the same ref, and keeps RECENT_MAX. Empty
// refs or non-string titles are a no-op — nothing is written.
export function recordRecent(projectId, ticket) {
  if (!projectId || !ticket || typeof ticket.ref !== 'string' || !ticket.ref || typeof ticket.title !== 'string') return;
  const next = [{ ref: ticket.ref, title: ticket.title },
    ...recentTickets(projectId).filter((t) => t.ref !== ticket.ref)].slice(0, RECENT_MAX);
  setPref(prefKey(projectId), next);
}

// neighbour answers the ref of the ticket next to `ref` in `tickets` —
// the loaded list in display order — or '' when there is none, when `ref`
// is not in the list, or at an end. Refs compare as the list stores them
// (ticket.ref); dir is 1 for next, -1 for previous.
export function neighbour(tickets, ref, dir) {
  const list = Array.isArray(tickets) ? tickets : [];
  const at = list.findIndex((t) => t && t.ref === ref);
  if (at < 0) return '';
  const t = list[at + (dir === 1 ? 1 : -1)];
  return t && typeof t.ref === 'string' ? t.ref : '';
}
