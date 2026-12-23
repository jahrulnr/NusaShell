// The Files pane's kept folder can point at a directory that is gone —
// renamed, deleted, or on a drive that is not mounted. These two helpers
// walk it up to the nearest folder the listing still answers, so the pane
// shows the closest surviving parent with a note instead of an error.

// parentOf strips a path's last segment. Both separators count — the
// server's paths are slash-separated, but a kept path is only text.
// '' means there is nowhere left to go.
export function parentOf(path) {
  let s = String(path || '');
  while (s.length > 1 && (s.endsWith('/') || s.endsWith('\\'))) s = s.slice(0, -1);
  const i = Math.max(s.lastIndexOf('/'), s.lastIndexOf('\\'));
  return i <= 0 ? '' : s.slice(0, i);
}

// nearestListable asks `list` (the api.list function) for path — one row is
// enough to know the folder still lists — and, while it rejects, tries each
// parent in turn. It answers { path, note }: the folder to show, and
// whether that is not the one asked for. When nothing lists at all it
// answers { path: '', note: true } and the caller falls back.
export async function nearestListable(path, list) {
  let p = path;
  for (;;) {
    try {
      await list(p, { limit: 1 });
      return { path: p, note: p !== path };
    } catch {
      p = parentOf(p);
      if (!p) return { path: '', note: true };
    }
  }
}
