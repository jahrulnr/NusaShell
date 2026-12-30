// Labels for the Skills page, and the sentences its writes get when the
// skill is gone or the answer never came. A source the page does not know
// is shown as the server sent it.
import { ApiError, api, errorText } from './api.js';

// route_not_mounted means this server never mounted the skills routes.
// The detail is display text. A 404 not_found is a missing skill on a
// route that is there, even when the detail still says "no such route".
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

// Delete is only offered on a learned (nusashell) row. Builtin, global, and
// workspace rows render no delete at all — not a disabled one.
export function skillDeletable(row) {
  return row?.source === 'nusashell';
}

export const DELETE_ACTION = 'Delete';
export const DELETE_KEEP = 'Keep';
export const DELETE_BUSY = 'Deleting…';
export const DELETE_STILL = 'Still deleting. The folder may already be gone.';
export const DELETE_GONE = 'This skill was already gone.';
export const DELETE_UNKNOWN = 'The result is not known: the server did not answer, so the skill may or may not be gone. Reload the list to see.';

export function deleteConfirmTitle(name) {
  return `Delete ${name}?`;
}

export function deleteConfirmBody(name) {
  return `This deletes ${name}'s folder with everything in it. Other skills are untouched. This cannot be undone.`;
}

export function deleteWaitNote(elapsedMs) {
  if (elapsedMs < 10000) return '';
  return DELETE_STILL;
}

// A write that got no answer — the connection dropped, or a gateway's
// 502/504 that may have passed it on — has an unknown outcome: the server
// may have written before the answer was lost. It is not a failure, and the
// sentence says so; reloading the list is how the owner sees what the
// server holds. Our own problem document is a definite answer.
export function unansweredWrite(err) {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 0) return true;
  return (err.status === 502 || err.status === 504) && !err.problem;
}

// A delete with no answer keeps the row and says the result is unknown.
// A 404 is already-gone: the row leaves. Any other refusal keeps the row and
// the server's own sentence.
export function deleteFailure(err) {
  if (unansweredWrite(err)) return { kind: 'unknown', message: DELETE_UNKNOWN };
  if (err instanceof ApiError && err.status === 404) return { kind: 'gone', message: DELETE_GONE };
  return { kind: 'refused', message: errorText(err) || 'The delete did not go through.' };
}

// The learned-library reset: one danger action for the learned root. The
// card's learned { dir, count } is the server's own count off the page
// answer — never the client's effective rows.
export const RESET_ACTION = 'Reset skills';
export const RESET_KEEP = 'Keep';
export const RESET_BUSY = 'Resetting…';
export const RESET_STILL = 'Still resetting. The skills may already be gone.';
export const RESET_UNKNOWN = 'The result is not known: the server did not answer, so the reset may or may not have run. Reload the list to see.';
export const RESET_TITLE = 'Reset learned skills?';
export const RESET_RELOAD = 'Reload list';

const countWord = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// learnedCountLine is the card's one count sentence: nothing learned yet,
// one skill, or the number.
export function learnedCountLine(learned) {
  const n = learned?.count ?? 0;
  if (n === 0) return 'Nothing learned yet.';
  return countWord(n, 'learned skill', 'learned skills');
}

// resetConfirmBody names the actual count and folder, and what survives:
// the permanence is the point of the dialog, and the preserved roots are
// the reassurance.
export function resetConfirmBody(learned) {
  const skills = countWord(learned?.count ?? 0, 'learned skill', 'learned skills');
  return `This permanently deletes ${skills} in ${learned?.dir || 'the learned folder'}. Your own skills, built-ins, plugins, and workspace skills are untouched. This cannot be undone.`;
}

// resetNotice is the success toast, counted from the server's answer —
// never from what the page showed.
export function resetNotice(result) {
  return `Removed ${countWord(result?.removedSkills ?? 0, 'learned skill', 'learned skills')}.`;
}

export function resetWaitNote(elapsedMs) {
  if (elapsedMs < 10000) return '';
  return RESET_STILL;
}

// A reset with no answer — or any 5xx, including our own problem document —
// has an unknown outcome. The wipe may have run, and a retry is safe, but
// the page must not pretend to know. Any other refusal keeps the server's
// own sentence in the dialog.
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
