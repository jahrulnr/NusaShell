// What a studio room accepts when files arrive — dropped on the composer,
// picked in the Files pane, or pasted — so the composer's drop, the pane's
// Attach button, and the upload settle in lib/chat.js refuse the same file
// the same way. Chat rooms keep their own routing: OS files attach, every
// named selection becomes a prompt reference.
import { toast } from './store.js';

// studioKind names a room's direct-generation medium. A fresh room carries
// the composer's mode; an existing one carries the server's immutable kind.
export function studioKind(r) {
  if (!r) return '';
  if (r.id) return r.info?.runtime === 'studio' ? r.info?.studio || '' : '';
  return r.studio || '';
}

// The file kinds each studio medium can structurally use as references.
// Whether the selected model takes them is separate evidence: the catalog's
// input modalities plus the endpoint-scoped Studio capability report.
const STUDIO_FILE_KINDS = { image: ['image'], video: ['image', 'audio'], speech: [], music: ['image'] };
const REFERENCE_KEYS = {
  image: ['image'],
  video: ['firstFrame', 'lastFrame', 'audio'],
  speech: [],
  music: ['image'],
};
const REFERENCE_MODALITY = { image: 'image', firstFrame: 'image', lastFrame: 'image', audio: 'audio' };
const REFERENCE_NAMES = { image: 'Image reference', firstFrame: 'First frame', lastFrame: 'Last frame', audio: 'Audio', frames: 'Frame images' };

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


// studioMediumRefusal is the structural half of intake: whether this medium
// can occupy any reference role in the studio kind at all. Upload type
// correction uses only this half — capability evidence that arrives after a
// file was staged explains at the strip/send gate instead of deleting user
// work.
export function studioMediumRefusal(kind, k) {
  if (kind === 'speech') return 'A speech studio takes text only.';
  if ((STUDIO_FILE_KINDS[kind] || []).includes(k)) return '';
  if (kind === 'image') return 'An image studio takes image files as references.';
  if (kind === 'video') return 'A video studio takes image frames and audio only.';
  if (kind === 'music') return 'A music studio takes an image file as a reference.';
  return '';
}

// Errored files never reach the wire — the send gate hard-refuses while one
// is present — so they hold no positional role: a failed first image must
// not relabel the image after it as the last frame while it awaits removal.
const referenceFiles = (files) => (files || []).filter((f) => !f.pickId && f.status !== 'error');

// studioReferenceCounts counts the ordered files under the wire's existing
// role rules. Video has no per-file role field: the first image is the first
// frame and the second the last frame. frames keeps the total so a third
// image can be refused even when endpoint evidence is unknown.
export function studioReferenceCounts(kind, files) {
  const counts = { image: 0, firstFrame: 0, lastFrame: 0, audio: 0, frames: 0 };
  for (const f of referenceFiles(files)) {
    const k = mediaKindOf(f.mediaType || f.name || f.path);
    if ((kind === 'image' || kind === 'music') && k === 'image') counts.image++;
    if (kind !== 'video') continue;
    if (k === 'image') {
      counts.frames++;
      if (counts.frames === 1) counts.firstFrame = 1;
      else if (counts.frames === 2) counts.lastFrame = 1;
    } else if (k === 'audio') counts.audio++;
  }
  return counts;
}

// structuralReferenceMax is the bound NusaShell's request shape itself
// imposes, independent of endpoint evidence: one image for music and one
// image per video frame role. Zero means the wire has no bound of its own.
function structuralReferenceMax(kind, key) {
  if (key === 'firstFrame' || key === 'lastFrame') return 1;
  if (kind === 'music' && key === 'image') return 1;
  return 0;
}

// referenceEvidence composes the two server-owned evidence sources. A
// non-empty catalog input list that omits the modality is a positive refusal;
// an empty list is unknown and fails open. Endpoint evidence then decides the
// fine-grained role/count. Malformed supported evidence is unknown, never a
// positive claim.
export function referenceEvidence(key, evidence = {}) {
  const inputs = evidence.inputs || [];
  const modality = REFERENCE_MODALITY[key];
  if (modality && inputs.length > 0 && !inputs.includes(modality)) return { status: 'unsupported', maxCount: 0 };
  const entry = evidence.references?.[key];
  if (entry?.status === 'unsupported') return { status: 'unsupported', maxCount: 0 };
  if (entry?.status !== 'supported') return { status: 'unknown', maxCount: 0 };
  if (!Number.isInteger(entry.maxCount) || entry.maxCount < 0) return { status: 'unknown', maxCount: 0 };
  return { status: 'supported', maxCount: entry.maxCount };
}

// referenceLimit is the count a supported reference effectively allows: the
// endpoint's positive bound narrowed by NusaShell's own request shape. Zero
// means no known bound.
export function referenceLimit(kind, key, evidence = {}) {
  const structural = structuralReferenceMax(kind, key);
  const ev = referenceEvidence(key, evidence);
  if (ev.status !== 'supported') return structural;
  const reported = ev.maxCount || 0;
  if (structural && reported) return Math.min(structural, reported);
  return structural || reported;
}

// nextReferenceKey names the role one more file of medium k would occupy,
// using the ordered files already in the draft. Null means the medium has no
// reference role in this studio kind.
export function nextReferenceKey(kind, k, files) {
  const counts = studioReferenceCounts(kind, files);
  if ((kind === 'image' || kind === 'music') && k === 'image') return 'image';
  if (kind !== 'video') return null;
  if (k === 'image') return counts.frames === 0 ? 'firstFrame' : 'lastFrame';
  if (k === 'audio') return 'audio';
  return null;
}

// classifyStudioReferences is the shared two-class read of the ordered files
// a studio send or regeneration would carry. Unknown evidence warns but may
// send; explicit refusal, a positive count excess, or a structural excess is
// blocked. Files that cannot occupy a role never enter the counts — intake
// refuses them before they reach a normal draft.
export function classifyStudioReferences(kind, files, evidence = {}) {
  const counts = studioReferenceCounts(kind, files);
  const classes = { unverified: [], blocked: [] };
  for (const key of REFERENCE_KEYS[kind] || []) {
    const count = counts[key] || 0;
    if (!count) continue;
    const structural = structuralReferenceMax(kind, key);
    if (structural && count > structural) {
      classes.blocked.push({ key, reason: 'over', count, maxCount: structural, structural: true });
      continue;
    }
    const ev = referenceEvidence(key, evidence);
    if (ev.status === 'unsupported') {
      classes.blocked.push({ key, reason: 'unsupported', count });
    } else if (ev.status !== 'supported') {
      classes.unverified.push(key);
    } else {
      const maxCount = referenceLimit(kind, key, evidence);
      if (maxCount && count > maxCount) classes.blocked.push({ key, reason: 'over', count, maxCount });
    }
  }
  if (kind === 'video' && counts.frames > 2) {
    classes.blocked.push({ key: 'frames', reason: 'over', count: counts.frames, maxCount: 2, structural: true });
  }
  return classes;
}

const referenceName = (key) => REFERENCE_NAMES[key] || key;
const referenceCountName = (key, count) => {
  if (key === 'image') return count === 1 ? 'Image reference' : 'Image references';
  if (key === 'audio') return count === 1 ? 'Audio reference' : 'Audio references';
  return referenceName(key);
};

// studioReferenceNoticeLines keeps the reference copy byte-identical in the
// strip and the send refusal. Unsupported and over-maximum state are separate
// lines because their remedies are not quite the same; unverified state warns
// without blocking.
export function studioReferenceNoticeLines(classes) {
  const lines = [];
  const unsupported = (classes?.blocked || []).filter((x) => x.reason === 'unsupported').map((x) => x.key);
  if (unsupported.length) {
    lines.push({ type: 'blocked', text: `Not supported by this model: ${unsupported.map(referenceName).join(', ')}. Remove them before sending.` });
  }
  // Structural excess is NusaShell's own request shape, never the model's
  // limit: the copy names the wire rule instead of blaming the endpoint.
  const structural = (classes?.blocked || []).filter((x) => x.reason === 'over' && x.structural);
  for (const x of structural) {
    lines.push({ type: 'blocked', text: x.key === 'frames'
      ? `A video carries at most two frame images; ${x.count} are attached. Remove the extra references before sending.`
      : `A music generation carries at most one image reference; ${x.count} are attached. Remove the extra references before sending.` });
  }
  const over = (classes?.blocked || []).filter((x) => x.reason === 'over' && !x.structural);
  if (over.length) {
    const parts = over.map((x) => `${referenceCountName(x.key, x.count)} (${x.count} attached; at most ${x.maxCount})`).join(', ');
    lines.push({ type: 'blocked', text: `Too many for this model: ${parts}. Remove the extra references before sending.` });
  }
  if ((classes?.unverified || []).length) {
    lines.push({ type: 'unverified', text: `Unverified for this model: ${classes.unverified.map(referenceName).join(', ')}. The provider decides whether to accept them.` });
  }
  return lines;
}

// studioReferenceAvailable reports whether any structurally possible
// reference kind is not explicitly refused. Unknown stays available: the
// generic attachment path must not remove existing Studio behavior on
// providers that publish no fine-grained evidence.
export function studioReferenceAvailable(kind, evidence = {}) {
  return (REFERENCE_KEYS[kind] || []).some((key) => referenceEvidence(key, evidence).status !== 'unsupported');
}

const refuse = (message) => ({ action: 'refuse', message });

const unsupportedMessage = (kind, key) => {
  if (key === 'firstFrame') return 'This video model does not take a first frame.';
  if (key === 'lastFrame') return 'This video model does not take a last frame.';
  if (key === 'audio') return 'This video model does not take audio references.';
  return `This ${kind} model does not take reference images.`;
};

const maximumMessage = (key, maxCount) => {
  const noun = key === 'audio' ? `audio reference${maxCount === 1 ? '' : 's'}` : `reference image${maxCount === 1 ? '' : 's'}`;
  return `This model accepts at most ${maxCount} ${noun}.`;
};

// intakeFor decides what one dragged item becomes in room's draft.
// item.kind is 'files' for an OS file drag (mediaType is the file's MIME),
// 'file' for a Files-pane row (name/path only), or a named selection kind —
// 'conversation', 'project', 'ticket', 'folder'. state.files is the ordered
// draft list before this item joins it; state.inputs and state.references are
// the catalog modality list and endpoint report the decision reads.
export function intakeFor(room, item, state = {}) {
  const kind = item?.kind || '';
  if (!studioKind(room)) return { action: kind === 'files' ? 'attach' : 'reference' };
  const medium = studioKind(room);
  if (kind === 'folder') return refuse('Drop a file, not a folder.');
  if (kind !== 'files' && kind !== 'file') return { action: 'reference' };
  const k = mediaKindOf(item.mediaType || item.name || item.path);
  const structural = studioMediumRefusal(medium, k);
  if (structural) return refuse(structural);
  const files = referenceFiles(state.files);
  const counts = studioReferenceCounts(medium, files);
  if (medium === 'video' && k === 'image' && counts.frames >= 2) {
    return refuse('A video takes a first frame and a last frame, at most two images.');
  }
  if (medium === 'music' && k === 'image' && counts.image >= 1) {
    return refuse('A music studio takes one reference image.');
  }
  const key = nextReferenceKey(medium, k, files);
  if (!key) return { action: 'reference' };
  const evidence = { inputs: state.inputs || [], references: state.references };
  if (referenceEvidence(key, evidence).status === 'unsupported') return refuse(unsupportedMessage(medium, key));
  const maxCount = referenceLimit(medium, key, evidence);
  const held = counts[key] || 0;
  if (maxCount && held + 1 > maxCount) return refuse(maximumMessage(key, maxCount));
  return { action: 'attach' };
}

// intakeFileBatch runs one OS-file batch — a multi-file drop, paste, or
// picker selection — through intake one file at a time. stateOf is read
// per file because each accepted file changes the counts the next verdict
// sees; attach receives each accepted file in order. A batch that refuses
// twelve files for the same reason says so once, not twelve times, and the
// distinct refusal reasons are the return.
export function intakeFileBatch(room, files, stateOf, attach) {
  const refused = new Set();
  for (const file of files) {
    const verdict = intakeFor(room, { kind: 'files', mediaType: file.type, name: file.name }, stateOf());
    if (verdict.action === 'attach') attach(file);
    else if (verdict.action === 'refuse') refused.add(verdict.message);
  }
  for (const message of refused) toast(message, 'info');
  return [...refused];
}
