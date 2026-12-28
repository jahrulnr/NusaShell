// Labels for the Skills page, and the one sentence a level move gets when
// the skill is gone. A non-empty changedCause is the row's label, on every
// source. The words are the field. An empty cause is not a label. A
// builtin, global, or workspace skill is then Locked: the loop never writes
// those files. A source the page does not know is shown as the server sent
// it, and it cannot be moved.
import { ApiError, api, errorText } from './api.js';

export const SKILL_GONE = 'This skill changed since this page loaded. Reload the list to see its current state.';

// A list row's short word for changedCause; the detail shows the sentence.
export const SKILL_ROW_CHANGED = 'File changed';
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
  plugin: 'Plugin',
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
  suggest: 'Learn — the loop writes and improves skills on its own from your turns in the web UI. Changes the loop made lists them, and can revert each one.',
};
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

// The learned-library reset: one danger action for the whole nusashell
// root. The summary is the server's own count — discoverable learned
// directories, stored proposal rows, and whether anything remains to
// remove — never the client's effective list, which hides shadowed skills
// and history-only libraries.
export const RESET_ACTION = 'Reset skills';
export const RESET_KEEP = 'Keep';
export const RESET_BUSY = 'Resetting…';
export const RESET_STILL = 'Still resetting. The library may already be empty.';
export const RESET_UNKNOWN = 'The result is not known: the server did not answer, so the reset may or may not have run. Reload the list and changes to see.';
export const RESET_EMPTY = 'The learned library is already empty.';
export const RESET_TITLE = 'Reset the learned library?';
export const RESET_RELOAD = 'Reload list and changes';

const countWord = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// resetSummaryReady is the one rule for "the page may offer the reset":
// the server sent a summary of the shape the contract names. Anything
// else — an older server, a failed read — leaves the action disabled.
export function resetSummaryReady(summary) {
  return !!summary
    && typeof summary.learnedSkills === 'number'
    && typeof summary.proposals === 'number'
    && typeof summary.available === 'boolean';
}

// resetStripNote is the one muted line beside the action: what a reset
// would remove while the summary says there is something, or that the
// library is already empty.
export function resetStripNote(summary) {
  if (!resetSummaryReady(summary)) return '';
  if (summary.available !== true) return RESET_EMPTY;
  const skills = countWord(summary.learnedSkills, 'learned skill', 'learned skills');
  const proposals = countWord(summary.proposals, 'stored proposal', 'stored proposals');
  return `${skills} and ${proposals} would be removed.`;
}

// resetConfirmBody names the actual counts and what survives: the
// permanence is the point of the dialog, and the preserved roots are the
// reassurance.
export function resetConfirmBody(summary) {
  const skills = countWord(summary?.learnedSkills ?? 0, 'learned skill', 'learned skills');
  const proposals = countWord(summary?.proposals ?? 0, 'stored proposal', 'stored proposals');
  return `This permanently removes the ${skills} in the learned library — its archive included — and the ${proposals}, pending and decided alike. Skills from your own folders, built-ins, plugins, and workspaces are untouched, and a name one of them holds simply becomes visible again. This cannot be undone.`;
}

// resetNotice is the success toast, counted from the server's answer —
// never from what the page showed.
export function resetNotice(result) {
  const skills = countWord(result?.removedSkills ?? 0, 'skill', 'skills');
  const proposals = countWord(result?.removedProposals ?? 0, 'proposal', 'proposals');
  return `Reset the learned library: ${skills} and ${proposals} removed.`;
}

export function resetWaitNote(elapsedMs) {
  if (elapsedMs < 10000) return '';
  return RESET_STILL;
}

// A reset with no answer — or any 5xx, including our own problem document:
// the repository can report a committed wipe whose file cleanup is still
// pending — has an unknown outcome. The wipe may have run, and a retry is
// safe, but the page must not pretend to know. Any other refusal keeps the
// server's own sentence in the dialog.
export function resetUnknown(err) {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 0) return true;
  return err.status >= 500;
}

export function resetFailure(err) {
  if (resetUnknown(err)) {
    const detail = err.problem ? errorText(err) : '';
    return { kind: 'unknown', message: detail ? `${RESET_UNKNOWN} ${detail}` : RESET_UNKNOWN };
  }
  return { kind: 'refused', message: errorText(err) || 'The reset did not go through.' };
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
  if (row?.op === 'patch') return `Updated ${skill}`;
  if (row?.op === 'merge') return `Merged ${skill}`;
  if (row?.op === 'delete') return `Deleted ${skill}`;
  return `Learned ${skill}`;
}

// The revert sheet says what the revert does to the file before it does it.
export function revertTitle(row) {
  return `Revert ${changeTitle(row).charAt(0).toLowerCase()}${changeTitle(row).slice(1)}?`;
}

export function revertBody(row) {
  const skill = row?.skill || 'this skill';
  if (row?.op === 'patch') return `${skill} goes back to the version from before this change.`;
  if (row?.op === 'merge') return `${skill} goes back to its earlier version, and the skills it absorbed come back.`;
  if (row?.op === 'delete') return `${skill} comes back to the library.`;
  return `${skill} leaves the library. Its file moves to the archive.`;
}

export function revertedNotice(row) {
  if (row?.op === 'patch') return `${row.skill} is back to its earlier version.`;
  if (row?.op === 'merge') return `${row.skill} is back to its earlier version; the skills it absorbed are restored.`;
  if (row?.op === 'delete') return `${row?.skill || 'The skill'} is back in the library.`;
  return `${row?.skill || 'The skill'} was removed.`;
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

// The Skill builder section: the owner starts one build at a time from the
// review tab — a topic, an optional brief, and an optional reference
// project. The words are the contract's: topic is one line of at most 200
// characters, brief at most 8000, and the answer is 202 {conversationId}
// while the room runs the build in the background.
export const BUILD_HEADING = 'Skill builder';
export const BUILD_SUB = 'A builder researches one class of task, writes and runs its scripts in a sandbox, validates the skill, and submits it like any learned skill. One build runs at a time; the review pass can start one too.';
export const BUILD_TOPIC_LABEL = 'What should the skill cover?';
export const BUILD_TOPIC_PLACEHOLDER = 'e.g. Convert Markdown tables to CSV';
export const BUILD_BRIEF_LABEL = 'Brief (optional)';
export const BUILD_BRIEF_PLACEHOLDER = 'What you already know, what to research, what to avoid.';
export const BUILD_PROJECT_LABEL = 'Reference project (optional)';
export const BUILD_PROJECT_HINT = 'The sandbox can read this project’s folders. The builder never writes to them.';
export const BUILD_PROJECT_NONE = 'No project';
export const BUILD_START = 'Start build';
export const BUILD_STARTING = 'Starting…';
export const BUILD_STARTED = 'Build started.';
export const BUILD_OPEN_THREAD = 'Open build thread';
export const BUILD_LIST = 'Builds';
export const BUILD_LIST_FAILED = 'Could not load skill builds';
// A build row at rest says what it came to, and a refused one can be
// submitted again — the same recorded call, no model call.
export const BUILD_SUBMIT_AGAIN = 'Submit again';
export const BUILD_SUBMITTING = 'Submitting…';
export const BUILD_NO_SKILL = 'No skill submitted';
export const BUILD_STILL_REFUSED = 'Still not installed. The reason is on the build.';
export const buildInstalledNotice = (skill) => `Skill installed: ${skill}`;

// The section's kept draft: an unsent topic, brief, and project pick plus
// the last started build's room id survive leaving the page, so a revisit
// lands where the owner left it. One section keeps one value.
let skillBuildDraft = { topic: '', brief: '', project: '', started: '' };

export function skillBuildDraftState() { return skillBuildDraft; }

export function keepSkillBuildDraft(patch) {
  skillBuildDraft = { ...skillBuildDraft, ...patch };
}

export function resetSkillBuildDraft() {
  skillBuildDraft = { topic: '', brief: '', project: '', started: '' };
}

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

// ---- browsing: groups, the file tree, and the preview ----

// The display groups the server computes (row.group): learned, owner,
// builtin, plugin. The list order is the server's; this table is only the
// page's words for a group key — chips and group headers.
export const SKILL_GROUPS = [
  ['learned', 'Learned'],
  ['owner', 'Owner'],
  ['builtin', 'Built in'],
  ['plugin', 'Plugin'],
];

export function skillGroupLabel(key) {
  const hit = SKILL_GROUPS.find(([k]) => k === key);
  return hit ? hit[1] : sourceLabel(key);
}

// buildSkillTree turns the server's flat path-sorted rows into the nested
// list the pane draws. A row lands under its nearest listed ancestor dir —
// the tree never invents a folder the server did not send, so a truncated
// listing still renders what it has. Order is the server's.
export function buildSkillTree(rows) {
  const byPath = new Map();
  for (const row of rows || []) {
    if (!row || typeof row.path !== 'string' || row.path === '') continue;
    const isDir = row.kind === 'dir';
    byPath.set(row.path, {
      path: row.path,
      name: row.path.split('/').pop(),
      kind: isDir ? 'dir' : 'file',
      size: typeof row.size === 'number' ? row.size : 0,
      preview: typeof row.preview === 'string' ? row.preview : '',
      children: isDir ? [] : undefined,
    });
  }
  const roots = [];
  for (const node of byPath.values()) {
    let parent = null;
    let rest = node.path;
    while (true) {
      const i = rest.lastIndexOf('/');
      if (i <= 0) break;
      rest = rest.slice(0, i);
      const cand = byPath.get(rest);
      if (cand?.kind === 'dir') { parent = cand; break; }
    }
    (parent ? parent.children : roots).push(node);
  }
  return roots;
}

// findSkillNode locates one path in a built tree, dirs included.
export function findSkillNode(nodes, path) {
  for (const n of nodes || []) {
    if (n.path === path) return n;
    const hit = findSkillNode(n.children, path);
    if (hit) return hit;
  }
  return null;
}

// frontmatterRows is the info block's data: the server's ordered {key,value}
// pairs minus anything malformed. The client lays them out; it never parses
// YAML — the server already did.
export function frontmatterRows(detail) {
  const fm = detail?.frontmatter;
  if (!Array.isArray(fm)) return [];
  return fm.filter((r) => r && typeof r.key === 'string' && r.key !== '');
}

// previewKind is what the pane does with a tree node, from the server's
// preview class: binary and oversize are metadata rows and are never
// fetched; markdown renders; other text shows plain. A directory or an
// absent node has nothing to preview.
export function previewKind(node) {
  if (!node || node.kind === 'dir') return 'none';
  if (node.preview === 'binary' || node.preview === 'oversize') return node.preview;
  if (node.preview === 'markdown') return 'markdown';
  return 'text';
}

// defaultSkillFile is the file a freshly read detail opens on: SKILL.md at
// the root, else the first file the tree lists (a plugin command row's one
// file). '' when the tree lists no file.
export function defaultSkillFile(detail) {
  const files = [];
  const walk = (nodes) => {
    for (const n of nodes || []) {
      if (n.kind === 'dir') walk(n.children);
      else files.push(n);
    }
  };
  walk(buildSkillTree(detail?.tree));
  return files.find((n) => n.path === 'SKILL.md')?.path || files[0]?.path || '';
}

// skillBodyText is the formatted view's source: the expanded body minus its
// leading frontmatter fence, which the info block already shows. A body
// with no fence comes back whole; the raw toggle always shows `body`.
export function skillBodyText(body) {
  const text = typeof body === 'string' ? body : '';
  if (!text.startsWith('---')) return text;
  const lines = text.split('\n');
  if (lines[0].trim() !== '---') return text;
  for (let i = 1; i < lines.length; i++) {
    const t = lines[i].trim();
    if (t === '---' || t === '...') return lines.slice(i + 1).join('\n').replace(/^\n+/, '');
  }
  return text;
}

// The preview pane's words. Every string the owner reads lives here.
export const SKILLS_SEARCH = 'Search skills';
export const SKILLS_SEARCH_PLACEHOLDER = 'Name, description, or path';
export const SKILLS_NO_MATCH = 'No skills match';
export const SKILLS_CLEAR_FILTER = 'Clear filters';
export const SKILL_SELECT_HINT = 'Select a skill to see its files and preview.';
export const SKILL_FILES = 'Files';
export const SKILL_TREE_EMPTY = 'No files were listed.';
export const SKILL_COMMAND = 'Command';
export const SKILL_TREE_TRUNCATED = 'The file list was cut at the server limit.';
export const SKILL_NOT_PREVIEWABLE_BINARY = 'Binary file — not previewable';
export const SKILL_NOT_PREVIEWABLE_OVERSIZE = 'Too large to preview';
export const SKILL_FILE_FAILED = 'Could not read this file.';
export const SKILL_DETAIL_FAILED = 'Could not read this skill.';
export const SKILL_DETAIL_GONE = 'This skill is no longer in the list.';
export const SKILL_RAW = 'Raw source';
export const SKILL_FORMATTED = 'Formatted';
export const SKILL_FILE_TRUNCATED = 'The file was cut at the read limit.';
export const SKILL_GROUPS_LABEL = 'Skill groups';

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
