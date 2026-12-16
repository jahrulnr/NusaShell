// Recent folders for the working-directory and studio output pickers share
// one client-side list (ticket #268, decision: localStorage). It is a plain
// JSON array of path strings under its own key, most recent first,
// deduplicated, capped at ten; a stored value that is not an array of
// strings reads as empty. Writes happen only when the owner picks a folder —
// browsing never records.

const KEY = 'nusashell.recentFolders';
const MAX = 10;

const clean = (value) =>
  (Array.isArray(value) && value.every((p) => typeof p === 'string' && p) ? [...new Set(value)] : []).slice(0, MAX);

const write = (paths) => {
  try { localStorage.setItem(KEY, JSON.stringify(paths.slice(0, MAX))); } catch { /* storage may be unavailable */ }
};

// readRecentFolders answers the stored paths most-recent-first. Absent or
// malformed storage reads [].
export function readRecentFolders() {
  try {
    const raw = localStorage.getItem(KEY);
    return raw == null ? [] : clean(JSON.parse(raw));
  } catch { return []; }
}

// recordRecentFolder moves path to the front, drops any later duplicate,
// caps at MAX, and persists. Empty or non-string paths are a no-op.
export function recordRecentFolder(path) {
  if (typeof path !== 'string' || !path) return readRecentFolders();
  const next = [path, ...readRecentFolders().filter((p) => p !== path)].slice(0, MAX);
  write(next);
  return next;
}

// removeRecentFolder drops path wherever it sits and persists.
export function removeRecentFolder(path) {
  const next = readRecentFolders().filter((p) => p !== path);
  write(next);
  return next;
}
