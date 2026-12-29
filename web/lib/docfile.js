// docfile.js is the document page's client for the listener's /_ns API:
// meta, the file bytes, the editable text pair, the dirty mark, and the
// change stream. Failures surface as ApiError carrying the server's
// problem code, so fileErrorText and the editor's 409 check read them
// unchanged.
import { ApiError } from './api.js';

async function call(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (!res.ok) {
    let code = '';
    let detail = '';
    const raw = await res.text();
    try {
      const d = JSON.parse(raw);
      code = d?.code || '';
      detail = d?.detail || d?.title || '';
    } catch { detail = raw.slice(0, 300); }
    throw new ApiError(res.status, code, detail || `HTTP ${res.status}`, true);
  }
  if (res.status === 204) return null;
  const ct = res.headers.get('content-type') || '';
  return ct.includes('json') ? res.json() : res;
}

export const docMeta = () => call('GET', '/_ns/meta');
export const docText = () => call('GET', '/_ns/text');
// docPutText saves over the file under revision, or beside it as a copy
// when copy is true — the answer carries the new revision and, for a
// copy, the new path.
export const docPutText = (text, revision, copy = false) =>
  call('PUT', '/_ns/text', { text, revision, copy });
export const docDirty = (dirty) => call('POST', '/_ns/dirty', { dirty });

// docFileURL is the byte stream's address; the version query busts the
// no-store cache so a change event visibly reloads media and PDFs.
export const docFileURL = (version = '') => `/_ns/file${version ? `?v=${encodeURIComponent(version)}` : ''}`;

// docFail reads an error response into an ApiError — problem JSON when
// the listener sent one, the plain-text body (the ended message) else.
async function docFail(res) {
  const raw = await res.text();
  let code = '';
  let detail = '';
  try {
    const d = JSON.parse(raw);
    code = d?.code || '';
    detail = d?.detail || d?.title || '';
  } catch { detail = raw.slice(0, 300); }
  return new ApiError(res.status, code, detail || `HTTP ${res.status}`, true);
}

// docFileText reads at most cap bytes of the file through a Range
// request and answers the text plus what the window covered — the same
// shape the preview's capped read produces.
export async function docFileText(cap) {
  const res = await fetch('/_ns/file', { headers: { Range: `bytes=0-${cap - 1}` } });
  if (!res.ok && res.status !== 206) throw await docFail(res);
  const buf = await res.arrayBuffer();
  const range = res.headers.get('content-range') || '';
  const total = Number(range.split('/')[1] || res.headers.get('content-length') || buf.byteLength);
  const body = buf.byteLength > cap ? buf.slice(0, cap) : buf;
  const truncated = buf.byteLength > cap || total > body.byteLength;
  let text;
  try {
    text = new TextDecoder('utf-8', { fatal: !truncated }).decode(body);
  } catch {
    throw new ApiError(0, 'not_text', 'This file is not text.', true);
  }
  if (/\u0000/.test(text.slice(0, 4096))) {
    throw new ApiError(0, 'not_text', 'This file is not text.', true);
  }
  return { text, shown: body.byteLength, total, truncated };
}

// docFileAll reads the whole byte stream as text — the table's 32 MB
// path, where a Range window would defeat the point.
export async function docFileAll() {
  const res = await fetch('/_ns/file');
  if (!res.ok) throw await docFail(res);
  return res.text();
}

// watchDoc streams the file's change events: onChange gets each new
// version string (the first event is the version already held — the
// caller compares), onGone fires once when the file disappears. The
// returned function closes the stream.
export function watchDoc(onChange, onGone) {
  const es = new EventSource('/_ns/events');
  es.addEventListener('change', (e) => {
    try { onChange(JSON.parse(e.data)?.version || ''); } catch { /* malformed frame */ }
  });
  es.addEventListener('gone', () => onGone?.());
  return () => es.close();
}
