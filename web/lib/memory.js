// The Memory page's rules that are not rendering: what a reset removes,
// how its failure is reported, and the sentences the owner reads. The
// server owns the counts and the scopes; these only name them.

import { ApiError, errorText } from './api.js';

// memoryKey and suggestionKey are the paged collections' cache keys: one
// collection per filter combination, so each keeps its own loaded pages.
// The JSON is built in a fixed key order with empty values dropped, so
// two spellings of the same filters share one entry. memoryView remembers
// the last combination — and the open row — so leaving and returning the
// page restores them; the collections' cache entries hold the rows.
export const memoryView = { filters: null, openKey: null, openId: null, suggestStatus: null };

const FILTER_ORDER = ['scope', 'machine', 'type', 'status', 'q'];
export function memoryKey(f) {
  const o = {};
  for (const k of FILTER_ORDER) {
    const v = f?.[k];
    if (v) o[k] = v;
  }
  return 'memory:memories:' + JSON.stringify(o);
}
export function suggestionKey(status) {
  return 'memory:suggestions:' + (status || 'pending');
}

// Row identity for both collections and their windowed lists: the id the
// server guarantees unique.
export const memoryRowKey = (row) => row?.id || '';
export const suggestionRowKey = (row) => row?.id || '';

export const RESET_ACTION = 'Reset memories';
export const RESET_TITLE = 'Reset memory?';
export const RESET_ZONE = 'Reset memory';
export const RESET_ZONE_DESC = 'Permanently delete memories and suggestions — including forgotten ones and decided suggestions. This cannot be undone.';
export const RESET_CANCEL = 'Cancel';
export const RESET_CONFIRM = 'Reset';
export const RESET_LOADING = 'Reading what would be reset…';
export const RESET_EMPTY = 'Nothing to reset — there is no memory or suggestion here.';
export const RESET_NO_PROJECTS = 'No project holds memories or suggestions — choose Everything to reset the other scopes.';
export const RESET_PROJECT_GONE = 'The chosen project no longer holds memories or suggestions — choose another project, or Everything.';
export const RESET_RELOAD = 'Reload lists';
export const RESET_UNKNOWN = 'The result is not known: the server did not answer, so the reset may or may not have happened. Reload the lists to see what is left.';
export const RESET_REFUSED = 'The reset did not go through.';

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// resetCountsLine is what a scope holds, all statuses: "2 memories and
// 1 suggestion".
export function resetCountsLine(c) {
  return `${plural(c?.memories || 0, 'memory', 'memories')} and ${plural(c?.suggestions || 0, 'suggestion', 'suggestions')}`;
}

// resetBody is the dialog's permanence sentence for the chosen scope,
// with the exact totals it would remove.
export function resetBody(scope, name, counts) {
  if (scope === 'project') {
    return `This permanently deletes ${counts} belonging to ${name} — including forgotten (archived) memories and suggestions, whether they are waiting for review or already decided. Memories and suggestions everywhere else stay. The deleted memories and suggestions cannot be restored.`;
  }
  return `This permanently deletes ${counts} in every scope — everywhere, each project, and each thread. Forgotten (archived) memories and suggestions count too, whether they are waiting for review or already decided. Threads keep working and can save new memories afterwards. The deleted memories and suggestions cannot be restored.`;
}

// A reset that got no answer — the connection dropped, or a gateway's
// 502/504 that may have passed it on — has an unknown outcome: the server
// may have written before the answer was lost. Our own problem document
// is a definite answer. Same rule as a skill's delete or level move.
export function resetUnknown(err) {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 0) return true;
  return (err.status === 502 || err.status === 504) && !err.problem;
}

// Any other failure is a definite refusal and keeps the server's own
// sentence; an unknown outcome gets the sentence that says so.
export function resetFailure(err) {
  if (resetUnknown(err)) return { kind: 'unknown', message: RESET_UNKNOWN };
  return { kind: 'refused', message: errorText(err) || RESET_REFUSED };
}

// resetNotice is the toast after a confirmed reset.
export function resetNotice(res, projectName = '') {
  const removed = `${plural(res?.memoriesRemoved || 0, 'memory', 'memories')} and ${plural(res?.suggestionsCleared || 0, 'suggestion', 'suggestions')} removed`;
  return res?.scope === 'all' ? `Reset all memory: ${removed}.` : `Reset ${projectName || res?.scope || 'project'}: ${removed}.`;
}

// The nightly pass's one status line: the last result — or that it has
// not run — then the next scheduled run while the schedule is on. Times
// are the owner's local clock, like every other stamp the page shows.
const MAINTENANCE_TIME = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
export function maintenanceTime(ms) {
  return ms ? MAINTENANCE_TIME.format(new Date(ms)) : '';
}

// maintenanceLine is the sentence Settings → Memory shows for the pass.
// An "off" schedule still allows a manual run, so it names that instead
// of a next run.
export function maintenanceLine(v) {
  if (v?.at === 'off') return 'Nightly run is off';
  const status = v?.lastRunStatus === 'ok' ? `Last run ${maintenanceTime(v.lastRunAt)}`
    : v?.lastRunStatus === 'skipped' ? 'Skipped: memory is off or no utility model is set.'
    : v?.lastRunStatus === 'failed' ? `Failed: ${v.lastRunError || ''}`.trimEnd()
    : 'Has not run yet';
  return v?.nextRunAt ? `${status} · Next run ${maintenanceTime(v.nextRunAt)}` : status;
}

// Short memory — the topics the nightly pass keeps: what the owner has
// been working on lately. The owner reads the set and can forget a
// topic; forgetting is final — the pass adds it back when the owner
// keeps talking about it.

// shortSeenLine is the row's "Seen on" count: the days the pass reported
// the topic, singular for one.
export function shortSeenLine(days) {
  return days === 1 ? 'Seen on 1 day' : `Seen on ${days} days`;
}

// shortEmptyText is the empty state's sentence; at is the pass's schedule
// from GET /api/memory/maintenance ('off' or 'HH:MM').
export function shortEmptyText(at) {
  if (at === 'off') return 'Nothing yet. Short memory is built from your messages once the nightly run is on.';
  return `Nothing yet. Short memory is built from your messages each night at ${at}.`;
}

export const SHORT_FORGET_TITLE = 'Forget this topic?';
export const SHORT_FORGET_BODY = 'It returns if you keep talking about it.';
export const SHORT_FORGET_CONFIRM = 'Forget';
export const SHORT_FORGET_CANCEL = 'Cancel';
export const SHORT_FORGET_ERROR = 'Could not forget this topic. Try again.';
