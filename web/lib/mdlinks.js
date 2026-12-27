// Where a Markdown link or image in a thread points, and what the web UI
// shows for it. Both Markdown profiles (assistant prose in lib/markdown.js,
// owner text in lib/usermark.js) share it, so a path resolves the same way
// whoever wrote it. Nothing here touches the DOM, so tests drive it in Node.
//
// A local file is a path — absolute, ~/, a file: URL, a Windows drive path,
// or relative to the thread's workspace. Anything with another scheme is
// remote and is never fetched on the owner's behalf: an image of it shows
// as a link.

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

// A destination another host serves. A colon alone is not a scheme: a
// relative file with an editor position ("notes.txt:3") and a Windows drive
// path both carry one and still name a local file.
const REMOTE = /^(?:https?|wss?|ftp|mailto|data|blob|javascript|tel|sms):/i;

// localTarget is the local file path a link destination names, or '' when
// it names something else: a remote address, a protocol-relative URL, the
// app's own /api/ and /#/ routes, or a bare #fragment or ?query. Markdown
// destinations are URLs, so a percent-encoded path is decoded back to the
// path as written.
export function localTarget(href) {
  const h = String(href ?? '').trim();
  if (!h || /^[#?]/.test(h) || h.startsWith('//') || /^\/(?:api\/|#)/i.test(h)) return '';
  if (REMOTE.test(h)) return '';
  try { return decodeURI(h); } catch { return h; }
}

const KINDS = {
  image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'svg', 'bmp', 'ico', 'apng'],
  video: ['mp4', 'm4v', 'webm', 'mov', 'ogv', 'mkv'],
  audio: ['mp3', 'wav', 'ogg', 'oga', 'opus', 'm4a', 'aac', 'flac', 'weba'],
  pdf: ['pdf'],
};
const KIND_OF = new Map(Object.entries(KINDS).flatMap(([k, exts]) => exts.map((e) => [e, k])));

// fileLine splits an editor position off a linked path: "a/b.go:12" and
// "a/b.go:12:4" name line 12 of a/b.go; a path with no position is line 0.
export function fileLine(path) {
  const m = /^(.*?):(\d+)(?::\d+)?$/.exec(String(path ?? ''));
  if (!m || !m[1]) return { path: String(path ?? ''), line: 0 };
  return { path: m[1], line: Number(m[2]) };
}

// mediaKind is 'image', 'video', 'audio', or 'pdf' by the path's extension, else ''.
// An editor position ("clip.mp4:12") is not part of the name.
export function mediaKind(path) {
  const name = fileLine(String(path ?? '').replace(/[?#].*$/, '')).path;
  const ext = /\.([a-z0-9]+)$/i.exec(name)?.[1];
  return KIND_OF.get((ext || '').toLowerCase()) || '';
}

export const baseName = (path) => String(path ?? '').replace(/[\\/]+$/, '').split(/[\\/]/).pop() || String(path ?? '');

// externalURL is the canonical absolute http(s) address a link
// destination names when it leaves this app — '' for everything else:
// app routes, files, mailto, downloads, and same-origin pages keep the
// browser's own handling. The comparison is URL.origin against the
// app's, never a string prefix, so a lookalike host is not mistaken for
// the app. base defaults to the page's own address; tests pass one
// explicitly.
export function externalURL(href, base = globalThis.location?.href) {
  let u;
  try { u = new URL(String(href ?? '').trim(), base); } catch { return ''; }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return '';
  if (base) {
    try { if (u.origin === new URL(base).origin) return ''; } catch { /* an unreadable base cannot match */ }
  }
  return u.href;
}

// The external-link mark's glyph: icons.js draws it for Icon name
// "external", and Markdown decorates its links with the same path, so the
// two surfaces cannot drift apart.
export const EXTERNAL_ICON = 'M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6M15 3h6v6M10 14L21 3';

// externalMark is that glyph as inline markup for hosts that build DOM
// rather than vnodes — the path is a constant, so the string is safe.
export const externalMark = () =>
  `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${EXTERNAL_ICON}"/></svg>`;

// renderImage is the image renderer both profiles use. A local picture,
// video, sound, or PDF becomes a placeholder that lib/markdown.js turns into
// the playable embed once the block is sanitized; another local file
// becomes a file link; a remote address becomes a plain link.
// nonce marks the placeholder as this render's own chrome, so a message that
// writes the same attributes by hand is not mistaken for one (lib/mdchrome.js).
export function renderImage({ href, text }, nonce = '') {
  const path = localTarget(href);
  const kind = path ? mediaKind(path) : '';
  if (kind) {
    const ns = nonce ? ` data-ns="${esc(nonce)}"` : '';
    return `<span class="md-media" data-media="${esc(path)}" data-kind="${kind}"${ns} title="${esc(text)}">${esc(text || baseName(path))}</span>`;
  }
  if (path || /^(?:https?:)/i.test(String(href ?? '').trim())) {
    return `<a href="${esc(String(href).trim())}">${esc(text || (path ? baseName(path) : href))}</a>`;
  }
  return `<span class="md-image">[image: ${esc(text)}]</span>`;
}
