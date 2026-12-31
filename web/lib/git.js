// Source control of a place's folders: which of them git serves, kept per
// place so the side pane's tab row and its Git pane read one answer, and the
// pure splits the pane renders. The server decides availability — a place
// whose folders are not repositories simply has no rows here.
import { useEffect, useRef } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from './api.js';
import { state, useStore, emit } from './store.js';
import { useLiveRead } from './freshness.js';

export function useGitInstallOffer() {
  return useLiveRead(['git-install'], api.gitInstallOffer);
}

export function hasMissingGit(roots) {
  return (roots || []).some((r) => r?.reason === 'git_missing');
}

// gitPlaceKey names the place's entry in the store: a thread, or a draft's
// project or folder.
export function gitPlaceKey(place) {
  return JSON.stringify(place || {});
}

// gitReposTTL is how long a place's detection answer is reused. The tab row
// and the pane both read it, so one answer serves them; opening the thread
// again after this window re-reads it, which is how a folder that just became
// a repository gets its tab.
const gitReposTTL = 60_000;

// pending holds the places a detection request is in flight for, so the tab
// row and the pane mounting together share one request.
const pending = new Set();

// loadGitRepos reads the place's folders and their repositories. A place the
// owner has left keeps its last answer. A failed read keeps the folders of the
// last answer and records the error: the pane shows it and offers a retry, and
// the tab row keeps the tab the server last offered.
export async function loadGitRepos(place) {
  const key = gitPlaceKey(place);
  if (pending.has(key)) return;
  pending.add(key);
  // An answer already read stays on screen while a new one is fetched: the
  // tab must not blink out between two reads of the same place.
  if (!state.gitRepos[key]) {
    state.gitRepos[key] = { status: 'loading', roots: [], truncated: false, error: null, at: Date.now() };
    emit();
  }
  try {
    const res = await api.gitRepos(place);
    state.gitRepos[key] = { status: 'ready', roots: res?.roots || [], truncated: !!res?.truncated, error: null, at: Date.now() };
  } catch (e) {
    const kept = state.gitRepos[key]?.roots || [];
    state.gitRepos[key] = { status: 'error', roots: kept, truncated: false, error: errorText(e), at: Date.now() };
  } finally {
    pending.delete(key);
  }
  emit();
}

// useGitRepos answers the place's repository detection, loading it on first
// use — and again when the kept answer is older than gitReposTTL — and
// reloading it when the place changes. reload is the retry the pane offers.
// enabled = false (a place on an SSH machine, which /api/git refuses)
// reads as never-loaded without firing the request.
export function useGitRepos(place, enabled = true) {
  useStore();
  const key = gitPlaceKey(place);
  const seen = useRef('');
  const got = state.gitRepos[key];
  const stale = !got || Date.now() - (got.at || 0) > gitReposTTL;
  useEffect(() => {
    if (!enabled || (seen.current === key && !stale)) return;
    seen.current = key;
    if (stale) loadGitRepos(place);
  }, [key, stale, enabled]);
  if (!enabled) return { status: 'idle', roots: [], truncated: false, error: null, reload: () => {} };
  return {
    status: got?.status || 'idle',
    roots: got?.roots || [],
    truncated: !!got?.truncated,
    error: got?.error || null,
    reload: () => loadGitRepos(place),
  };
}

// repoChoices are the folders git serves, in the place's own order — the
// primary folder first, so the first choice is the ticket's default.
export function repoChoices(roots) {
  return (roots || []).filter((r) => r && r.available);
}

// splitChanges separates one status reading into the pane's two lists: the
// index's changes (staged) and the working tree's (unstaged, untracked, and
// conflicted paths). A path git reports twice — a staged delete beside an
// untracked copy — appears in both lists.
export function splitChanges(changes) {
  const list = changes || [];
  return {
    staged: list.filter((c) => c.index),
    changes: list.filter((c) => c.conflict || c.untracked || c.worktree),
  };
}

// changeBadge is the letter a row shows: the conflict mark, the untracked
// mark, or the status letter of the side the list reads.
export function changeBadge(change, staged) {
  if (!change) return '';
  if (change.conflict) return 'U';
  if (change.untracked) return '??';
  return (staged ? change.index : change.worktree) || '';
}

// changeTone is the letter's color: a conflict or a delete reads bad, an add
// or an untracked path reads ok, everything else warns.
export function changeTone(change, staged) {
  if (!change) return 'text-faint';
  const letter = changeBadge(change, staged);
  if (letter === 'U' || letter === 'D') return 'text-bad';
  if (letter === 'A' || letter === '??') return 'text-ok';
  return letter ? 'text-warn' : 'text-faint';
}

// changeDeleted reports whether the row's name reads as deleted: the letter
// of the side the list reads is D. A conflict is never "deleted" — it is
// unresolved, not gone.
export function changeDeleted(change, staged) {
  if (!change || change.conflict || change.untracked) return false;
  return (staged ? change.index : change.worktree) === 'D';
}

// commitBlock is why Commit cannot run, in the order the owner can act on
// it: a conflict first, then an empty index, then an empty box. '' means the
// gate is open — the button's own disabled state still covers a running op.
export function commitBlock(status, groups, message) {
  if (!status) return '';
  if ((status.changes || []).some((c) => c.conflict)) return 'Resolve the conflicts first';
  if (!groups?.staged?.length) return 'Stage changes to commit';
  if (!String(message || '').trim()) return 'Write a commit message';
  return '';
}

// changeName splits a path for a narrow row: the folder mutes and truncates
// last, so the file name keeps its end and a long path still says which file
// it is. dir carries no trailing slash.
export function changeName(path) {
  const raw = String(path || '');
  const slash = raw.lastIndexOf('/');
  if (slash < 0) return { dir: '', name: raw };
  return { dir: raw.slice(0, slash).replace(/\/+$/, ''), name: raw.slice(slash + 1) };
}
