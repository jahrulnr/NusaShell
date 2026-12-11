// Labels for the Skills page, and the one sentence a level move gets when
// the skill is gone. A non-empty changedCause is the row's label, on every
// source. The words are the field. An empty cause is not a label. A
// builtin, global, or workspace skill is then Locked: the loop never writes
// those files. A source the page does not know is shown as the server sent
// it, and it cannot be moved.
import { ApiError, api, errorText } from './api.js';

export const SKILL_GONE = 'This skill changed since this page loaded. Reload the list to see its current state.';

export const UNTRACKED_REASON = 'The loop did not learn this skill, and it only edits skills it learned.';

// route_not_mounted means this server never mounted the skills routes.
// The detail is display text. A 404 not_found is a missing skill or skill change
// on a route that is there, even when the detail still says "no such route".
export function skillRouteMissing(err) {
  return err instanceof ApiError && err.status === 404 && err.code === 'route_not_mounted';
}

// unknown until the first read; missing hides the section; offered keeps it.
let skillsRoute = 'unknown';
let skillsRouteGen = 0;
const skillsRouteWatchers = new Set();

export function skillsRouteState() { return skillsRoute; }

export function watchSkillsRoute(fn) {
  skillsRouteWatchers.add(fn);
  return () => skillsRouteWatchers.delete(fn);
}

function publishSkillsRoute(next) {
  if (skillsRoute === next) return;
  skillsRoute = next;
  for (const fn of skillsRouteWatchers) fn(skillsRoute);
}

export function noteSkillsRoute(err) {
  publishSkillsRoute(skillRouteMissing(err) ? 'missing' : 'offered');
}

// One probe for the settings nav and the page. A later reset (tests) drops
// an answer that belongs to the probe it cancelled.
export function ensureSkillsRoute() {
  if (skillsRoute !== 'unknown') return;
  const gen = skillsRouteGen;
  if (ensureSkillsRoute.flight === gen) return;
  ensureSkillsRoute.flight = gen;
  api.skills().then(
    () => { if (gen === skillsRouteGen) noteSkillsRoute(); },
    (err) => { if (gen === skillsRouteGen) noteSkillsRoute(err); },
  );
}
ensureSkillsRoute.flight = -1;

export function resetSkillsRoute() {
  skillsRouteGen += 1;
  ensureSkillsRoute.flight = -1;
  publishSkillsRoute('unknown');
}

const LOCKED_SOURCES = new Set(['builtin', 'global', 'workspace']);

const SOURCE_LABEL = {
  builtin: 'Built in',
  nusashell: 'Learned',
  global: 'Global',
  workspace: 'This workspace',
};

export function sourceLabel(source) {
  if (Object.prototype.hasOwnProperty.call(SOURCE_LABEL, source)) return SOURCE_LABEL[source];
  return source || '';
}

export function skillLabel(row) {
  // changedCause is the label wherever it is set. The field is the sentence.
  // An empty cause is not a label.
  const cause = typeof row?.changedCause === 'string' ? row.changedCause : '';
  if (cause.trim()) return cause;
  if (LOCKED_SOURCES.has(row?.source)) return 'Locked';
  if (row?.level === 'agent') return 'Loop may change';
  if (row?.level === 'user') return 'Only you';
  return row?.level || '';
}

// A move is only offered where the server will accept one: a learned skill
// the loop already has a row for, at user or agent.
export function skillMovable(row) {
  return row?.source === 'nusashell' && row?.tracked === true && (row?.level === 'user' || row?.level === 'agent');
}

// Delete is only offered on a learned (nusashell) row. Builtin, global, and
// workspace rows render no delete at all — not a disabled one.
export function skillDeletable(row) {
  return row?.source === 'nusashell';
}

// Mode strip: the saved skills.improvement value and its one sentence each.
export const MODE_VALUES = ['off', 'observe', 'suggest'];
// The stored value `suggest` is the mode in which the loop learns: it applies
// what it learns at once, and the owner reverts. The label says what it does.
export const MODE_LABEL = { off: 'Off', observe: 'Observe', suggest: 'Learn' };
export const MODE_SENTENCE = {
  off: 'Off — nothing runs, and the loop learns nothing.',
  observe: 'Observe — the loop logs one line for each finished turn that shows a signal, and writes nothing.',
  suggest: 'Learn — the loop writes and improves skills on its own from your turns in the web UI. Revert any change below.',
};
export const MODE_SAVED = 'Saved. Skill improvement is read at start, so this applies after NusaShell restarts.';
export const MODE_NO_MODEL = 'Learning needs a utility model. None is assigned in Settings, so the loop learns nothing.';
export const MODE_READ_FAILED = 'Could not read the skill settings.';
export const MODE_SAVING = 'Saving…';
export const MODE_STILL_SAVING = 'Still saving. The stored value may already have changed.';

export function modeSentence(value) {
  return MODE_SENTENCE[value] || '';
}

// A utility model is assigned when models.utility.model is a non-empty string.
export function utilityAssigned(doc) {
  const model = doc?.models?.utility?.model;
  return typeof model === 'string' && model.trim() !== '';
}

// The mode leaf is only the strip's saved value when the projected document
// carries skills.improvement. An absent key means no strip — never a guess.
export function savedImprovement(doc) {
  const value = doc?.skills?.improvement;
  if (value === 'off' || value === 'observe' || value === 'suggest') return value;
  return '';
}

export function modeSaveNote(elapsedMs) {
  if (elapsedMs < 200) return '';
  if (elapsedMs < 10000) return MODE_SAVING;
  return MODE_STILL_SAVING;
}

export const DELETE_ACTION = 'Delete';
export const DELETE_KEEP = 'Keep';
export const DELETE_BUSY = 'Deleting…';
export const DELETE_STILL = 'Still deleting. The file may already be gone.';
export const DELETE_GONE = 'This skill was already gone.';
export const DELETE_UNKNOWN = 'The result is not known: the server did not answer, so the skill may or may not be gone. Reload the list to see.';

export function deleteConfirmTitle(name) {
  return `Delete ${name}?`;
}

export function deleteConfirmBody(name) {
  return `This deletes ${name}'s file and the record of who may change it. Other skills are untouched; the changes the loop made to it stay listed. It cannot be undone from this page.`;
}

export function deletedNotice(name) {
  return `Deleted ${name}.`;
}

export function deleteWaitNote(elapsedMs) {
  if (elapsedMs < 10000) return '';
  return DELETE_STILL;
}

// A delete with no answer keeps the row and says the result is unknown.
// A 404 is already-gone: the row leaves. Any other refusal keeps the row and
// the server's own sentence.
export function deleteFailure(err) {
  if (skillMoveUnknown(err)) return { kind: 'unknown', message: DELETE_UNKNOWN };
  if (err instanceof ApiError && err.status === 404) return { kind: 'gone', message: DELETE_GONE };
  return { kind: 'refused', message: errorText(err) || 'The delete did not go through.' };
}

// The catalog budget line. Every number is the server's: used is what the rows
// on this page count, remaining what is left. A page whose server sends no
// budget renders no line — the client never invents catalog policy.
export const CATALOG_NO_BUDGET = 'No catalog budget is set, so the loop cannot learn a skill. skills.catalog_max_bytes is read at start.';
export const CATALOG_FULL = 'The catalog is full: no bytes are left for the loop to learn with. Patch or delete a learned skill to free room.';

export function catalogBudgetLine(budget) {
  if (!budget || typeof budget.limit !== 'number' || typeof budget.used !== 'number' || typeof budget.remaining !== 'number') return '';
  if (budget.limit <= 0) return CATALOG_NO_BUDGET;
  if (budget.remaining <= 0) return CATALOG_FULL;
  return `Catalog: ${budget.used} of ${budget.limit} bytes used, ${budget.remaining} left for the loop to learn with.`;
}

// Decided history under the catalog. Read-only; reading writes nothing.
// The changes the loop applied. Each sentence is the page's one version of it.
export const CHANGES_HEADING = 'Changes the loop made';
export const CHANGES_SUB = 'The loop applies what it learns at once. Revert a change that is wrong; it will not make that change again for 30 days.';
export const CHANGES_EMPTY = 'Nothing learned yet. A change shows here when one of your turns shows a method worth keeping.';
export const CHANGES_READING = 'Reading changes.';
export const CHANGES_FAILED = 'Could not read the changes.';
export const CHANGE_READ_FAILED = 'Could not read this change.';
export const CHANGE_UNREADABLE = 'The file this change wrote could not be rendered.';
export const CHANGE_REVERTED = 'Reverted';
export const CHANGE_AFTER = 'After this change';
export const CHANGE_BEFORE = 'Before this change';
export const REVERT_ACTION = 'Revert';
export const REVERT_KEEP = 'Keep';
export const REVERT_REASON = 'Why, for the loop (optional)';
export const REVERT_REASON_HINT = 'The loop reads this before it learns this skill again.';
export const REVERT_UNKNOWN = 'The result is not known: the server did not answer, so the change may or may not have been reverted. Reload the list to see.';

// changeTitle names what one change did to which skill.
export function changeTitle(row) {
  const skill = row?.skill || '';
  return row?.op === 'patch' ? `Updated ${skill}` : `Learned ${skill}`;
}

// The revert sheet says what the revert does to the file before it does it.
export function revertTitle(row) {
  return `Revert ${changeTitle(row).charAt(0).toLowerCase()}${changeTitle(row).slice(1)}?`;
}

export function revertBody(row) {
  const skill = row?.skill || 'this skill';
  return row?.op === 'patch'
    ? `${skill} goes back to the version from before this change.`
    : `${skill} leaves the library. Its file moves to the archive.`;
}

export function revertedNotice(row) {
  return row?.op === 'patch' ? `${row.skill} is back to its earlier version.` : `${row?.skill || 'The skill'} was removed.`;
}

// A revert that got no answer has an unknown outcome, like a level move. A
// 409 keeps the server's own reason — the skill changed since, or the change
// was already reverted — and a 404 says the change is gone.
export function revertFailure(err) {
  if (skillMoveUnknown(err)) return REVERT_UNKNOWN;
  if (err instanceof ApiError && err.status === 404) return 'This change no longer exists.';
  return errorText(err) || 'The revert did not go through.';
}

// A level move that got no answer — the connection dropped, or the server
// took too long — has an unknown outcome: the server may have written the
// change before the answer was lost. It is not a failure, and the sentence
// says so; reloading the list is how the owner sees what the server holds.
export const MOVE_UNKNOWN = 'The result is not known: the server did not answer, so the change may or may not have been saved. Reload the list to see the current level of this skill.';

export function skillMoveUnknown(err) {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 0) return true;
  // A gateway's 502 or 504 may have passed the move on before it failed, so the
  // server may have written. Our own problem document is a definite answer.
  return (err.status === 502 || err.status === 504) && !err.problem;
}

// Both 404s from a level move — the skill left the catalog, or it has no
// ownership row — are one sentence. Any other failure keeps the server's
// own words, so a 409 still says the file changed.
export function skillMoveFailure(err) {
  if (skillMoveUnknown(err)) return MOVE_UNKNOWN;
  if (err instanceof ApiError && err.status === 404) return SKILL_GONE;
  return errorText(err) || 'The move did not go through.';
}

// The review pass's last outcome on the Skills page. Every word is the
// server's contract: lastResult is the server's word, lastReason its own
// sentence for a refusal or a pass that could not run, roomId the review
// thread to open, lastChangeId the change it applied — the same id the
// Changes list carries. A scope that never ran a pass has an empty
// lastResult; the page says so rather than guessing at one.
export const REVIEW_HEADING = 'Skill review';
export const REVIEW_SUB = 'The loop reviews your finished turns in its own thread and learns a skill when the work shows a method worth keeping. It runs on a cadence, not every turn.';
export const REVIEW_NEVER = 'No review pass has run yet.';
export const REVIEW_RUNNING = 'A review pass is running now.';
export const REVIEW_SINCE = 'tool calls since its last review';
export const REVIEW_OPEN_THREAD = 'Open review thread';
export const REVIEW_VIEW_CHANGE = 'View change';

const REVIEW_RESULT = {
  applied: 'Applied a skill change',
  none: 'No change — the work did not teach a skill',
  rejected: 'Refused a change',
  unavailable: 'The pass could not run',
};

// reviewResultText is the server's result word as a sentence. A word the
// page does not know renders as sent — the contract is the server's, and a
// newer server may add a state before this client learns it.
export function reviewResultText(result) {
  return REVIEW_RESULT[result] || (typeof result === 'string' ? result : '');
}

// reviewLine is one scope's status sentence: the result, the server's reason
// when it sent one, and the pass's age. inFlight appends the running note.
export function reviewLine(row) {
  const parts = [];
  const result = reviewResultText(row?.lastResult);
  if (result) parts.push(result);
  else parts.push(REVIEW_NEVER);
  const reason = typeof row?.lastReason === 'string' ? row.lastReason.trim() : '';
  if (reason) parts.push(reason);
  if (row?.inFlight === true) parts.push(REVIEW_RUNNING);
  return parts.join(' — ');
}

// The empty choice is the owner's roots. Each project's primary folder is
// one workspace root; two projects on the same folder share one choice.
export function workspaceChoices(projects) {
  const opts = [{ value: '', text: 'Built-in, learned, and global' }];
  const byPath = new Map();
  for (const project of projects || []) {
    const path = project?.folders?.[0];
    if (!path) continue;
    const existing = byPath.get(path);
    if (existing) existing.text = `${existing.text}, ${project.name}`;
    else {
      const opt = { value: path, text: project.name || path };
      byPath.set(path, opt);
      opts.push(opt);
    }
  }
  return opts;
}
