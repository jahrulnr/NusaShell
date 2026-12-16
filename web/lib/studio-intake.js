// What a studio room accepts when files arrive — dropped on the composer,
// picked in the Files pane, or pasted — so the composer's drop, the pane's
// Attach button, and the upload settle in lib/chat.js refuse the same file
// the same way. Chat rooms keep their own routing: OS files attach, every
// named selection becomes a prompt reference.

// studioKind names a room's direct-generation medium. A fresh room carries
// the composer's mode; an existing one carries the server's immutable kind.
export function studioKind(r) {
  if (!r) return '';
  if (r.id) return r.info?.runtime === 'studio' ? r.info?.studio || '' : '';
  return r.studio || '';
}

// The file kinds each studio medium takes as references. An image studio
// takes images; a video studio takes a first frame, a last frame, and
// audio; a music studio takes one reference image; a speech studio takes
// text only — no files at all.
export const STUDIO_ACCEPTS = { image: ['image'], video: ['image', 'audio'], speech: [], music: ['image'] };

// mediaKindOf names what a dropped thing is: a MIME type ("image/png")
// reads its top level — application/pdf is the one special case — and a
// file name or path reads its extension. Anything else is 'file'.
const MIME = /^([a-z][a-z0-9!#$&^_.+-]*)\/([a-z0-9!#$&^_.+-]*)$/i;
const MIME_KIND = { image: 'image', audio: 'audio', video: 'video', text: 'text' };
const EXT_KIND = {
  png: 'image', jpg: 'image', jpeg: 'image', gif: 'image', webp: 'image',
  mp3: 'audio', wav: 'audio', m4a: 'audio', ogg: 'audio', flac: 'audio',
  mp4: 'video', mov: 'video', webm: 'video',
  pdf: 'pdf', txt: 'text', md: 'text',
};
export function mediaKindOf(s) {
  const v = String(s ?? '').trim();
  const mime = MIME.exec(v);
  if (mime) {
    const top = mime[1].toLowerCase();
    if (MIME_KIND[top]) return MIME_KIND[top];
    if (top === 'application') return mime[2].toLowerCase() === 'pdf' ? 'pdf' : 'file';
    // A path with a slash ("tmp/a.png") is not a media type: the extension
    // below still gets its say.
  }
  const name = v.replace(/[?#].*$/, '').split(/[\\/]/).pop() || '';
  const ext = /\.([a-z0-9]+)$/i.exec(name)?.[1]?.toLowerCase();
  return EXT_KIND[ext] || 'file';
}

const refuse = (message) => ({ action: 'refuse', message });

// intakeFor decides what one dragged item becomes in room's draft.
// item.kind is 'files' for an OS file drag (mediaType is the file's MIME),
// 'file' for a Files-pane row (name/path only), or a named selection kind —
// 'conversation', 'project', 'ticket', 'folder'. state.inputs is the bound
// model's input modalities; state.held is the image files the draft
// already carries.
export function intakeFor(room, item, state = {}) {
  const kind = item?.kind || '';
  if (!studioKind(room)) return { action: kind === 'files' ? 'attach' : 'reference' };
  const medium = studioKind(room);
  if (kind === 'folder') return refuse('Drop a file, not a folder.');
  if (kind !== 'files' && kind !== 'file') return { action: 'reference' };
  const k = mediaKindOf(item.mediaType || item.name || item.path);
  if (medium === 'speech') return refuse('A speech studio takes text only.');
  if (medium === 'image') {
    if (!(state.inputs || []).includes('image')) return refuse('This image model makes images from text only.');
    if (!STUDIO_ACCEPTS.image.includes(k)) return refuse('An image studio takes image files as references.');
    return { action: 'attach' };
  }
  if (medium === 'video') {
    if (!STUDIO_ACCEPTS.video.includes(k)) return refuse('A video studio takes image frames and audio only.');
    if (k === 'image' && (state.held || 0) >= 2) return refuse('A video takes a first frame and a last frame, at most two images.');
    return { action: 'attach' };
  }
  if (medium === 'music') {
    if (!(state.inputs || []).includes('image')) return refuse('This music model makes music from text only.');
    if (!STUDIO_ACCEPTS.music.includes(k)) return refuse('A music studio takes an image file as a reference.');
    if ((state.held || 0) >= 1) return refuse('A music studio takes one reference image.');
    return { action: 'attach' };
  }
  return { action: 'reference' };
}
