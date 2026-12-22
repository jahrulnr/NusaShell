// Selections in the composer: "@" names threads and projects, "/" names
// agent commands, files, folders, skills and MCP servers, "#" names board
// tickets. Positions in the editor are UTF-16 offsets; the wire uses byte
// offsets into the sent text, converted only at that boundary.
import { rootOf } from './place.js';

// referenceTrigger finds the "@word", "/word" or "#12" the caret sits in.
// "#" opens only once a digit follows it — "# Heading" is prose, not a
// ticket mention.
export function referenceTrigger(text, caret) {
  const before = text.slice(0, caret);
  const match = /(?:^|\s)([@/#])([^\s@]*)$/.exec(before);
  if (!match) return null;
  if (match[1] === '#' && !/^\d/.test(match[2])) return null;
  const suffix = /^[^\s@]*/.exec(text.slice(caret))[0];
  return { start: caret - match[2].length - 1, end: caret + suffix.length, prefix: match[1], query: match[2] };
}

// reconcileReferences moves selections past an edit and drops the ones it
// touched. start/end is the selection the edit replaced, when known.
export function reconcileReferences(oldText, newText, refs, start, end, inputType = '') {
  if (oldText === newText || !refs.length) return refs;
  if (start == null || end == null) { start = 0; end = oldText.length; }
  if (start === end && newText.length < oldText.length && inputType.startsWith('delete')) {
    const removed = oldText.length - newText.length;
    if (inputType.toLowerCase().includes('backward')) start = Math.max(0, start - removed);
    else end = Math.min(oldText.length, end + removed);
  }
  let inserted = newText.length - (oldText.length - (end - start));
  if (inserted < 0 || oldText.slice(0, start) !== newText.slice(0, start) || oldText.slice(end) !== newText.slice(start + inserted)) {
    // The edit was not where the selection said: diff the texts instead.
    start = 0;
    while (start < oldText.length && start < newText.length && oldText[start] === newText[start]) start++;
    end = oldText.length;
    let newEnd = newText.length;
    while (end > start && newEnd > start && oldText[end - 1] === newText[newEnd - 1]) { end--; newEnd--; }
    inserted = newEnd - start;
  }
  const delta = inserted - (end - start);
  return refs.flatMap((ref) => {
    if (ref.end <= start) return [ref];
    if (ref.start >= end) return [{ ...ref, start: ref.start + delta, end: ref.end + delta }];
    return [];
  }).filter((ref) => newText.slice(ref.start, ref.end) === ref.label);
}

// liveReferences keeps the selections that still match the text — the
// draft may have been rewritten outside the editor.
export const liveReferences = (text, refs) => (refs || []).filter((r) => text.slice(r.start, r.end) === r.label);

// referencesForSend converts selections to byte offsets into the trimmed
// text the server receives.
export function referencesForSend(text, refs) {
  const trimmed = text.trim();
  const leading = text.length - text.trimStart().length;
  const enc = new TextEncoder();
  return liveReferences(text, refs)
    .filter((r) => r.start >= leading && r.end <= leading + trimmed.length)
    .map((r) => ({ kind: r.kind, id: r.id, label: r.label, start: enc.encode(text.slice(leading, r.start)).length, end: enc.encode(text.slice(leading, r.end)).length, ...referenceURL(r) }))
    .sort((a, b) => a.start - b.start);
}

// referencesFromStored converts a message's byte offsets back to UTF-16.
export function referencesFromStored(text, refs) {
  const bytes = new TextEncoder().encode(text);
  const dec = new TextDecoder('utf-8', { fatal: true });
  return (Array.isArray(refs) ? refs : []).flatMap((r) => {
    try {
      const start = dec.decode(bytes.slice(0, r.start)).length;
      const end = dec.decode(bytes.slice(0, r.end)).length;
      return text.slice(start, end) === r.label ? [{ ...r, start, end }] : [];
    } catch { return []; }
  });
}

// referencesToDraft turns sent selections (byte offsets) back into editor
// selections after the text returns to the draft at offset `at`.
export function referencesToDraft(text, refs, at = 0) {
  return referencesFromStored(text, refs).map((r) => ({ ...r, start: r.start + at, end: r.end + at }));
}

// referenceURL is the URL a browser_tab selection carries onto the wire —
// the last one the client saw. Candidates name it `url` (a drag or the tab
// action) or `detail` (a "/" menu row); every other kind has none, and the
// server resolves the tab's live URL itself at send.
export const referenceURL = (c) => {
  if (c?.kind !== 'browser_tab') return {};
  const url = c.url || c.detail || '';
  return url ? { url } : {};
};

// referenceLabel is the text a picked candidate puts in the message.
// File and folder selections expand to their workspace-relative path: a
// basename alone reads like an absolute path (/voice) to the model and
// hides where the file really is. Other kinds keep their trigger name.
export function referenceLabel(candidate, prefix) {
  const c = candidate || {};
  // A browser tab is named by its title alone, no sigil — the same text the
  // strip shows. Drag and tab-action candidates carry `label`; "/" rows `name`.
  if (c.kind === 'browser_tab') return c.label || c.name || '';
  if ((c.kind === 'file' || c.kind === 'folder') && c.detail) {
    return c.detail.startsWith('/') ? c.detail : './' + c.detail;
  }
  // A ticket is named by its board ref (#12), the way the board and its
  // tools name it; the ref already carries its own sigil. The server row
  // carries it as detail and the title as name; the drag shape swaps them —
  // take whichever field is the bare ref.
  if (c.kind === 'ticket') {
    const ref = [c.name, c.detail].find((v) => /^#\d+$/.test(v || ''));
    return ref || c.name || '';
  }
  // A memory or automation is named kind:name — no "/" sigil, which would
  // read as a native command on the draft's first line.
  if (c.kind === 'memory' || c.kind === 'automation') return c.kind + ':' + (c.name || '');
  return prefix + (c.name || '');
}

// insertReference is what a dropped selection becomes in the draft: the label a
// picked row writes (referenceLabel), at `at`, with the spaces its neighbours
// need, and the selections the draft then carries — the new one plus the older
// ones moved past the edit (reconcileReferences).
export function insertReference(text, at, candidate, refs = []) {
  const from = Math.min(Math.max(0, at), text.length);
  const prefix = candidate.kind === 'conversation' || candidate.kind === 'project' ? '@' : '/';
  const label = referenceLabel(candidate, prefix);
  const lead = from > 0 && !/\s/.test(text[from - 1]) ? ' ' : '';
  const tail = from < text.length && !/^\s/.test(text.slice(from)) ? ' ' : '';
  const next = text.slice(0, from) + lead + label + tail + text.slice(from);
  const start = from + lead.length;
  const kept = reconcileReferences(text, next, refs, from, from);
  const ref = { kind: candidate.kind, id: candidate.id, label, start, end: start + label.length, ...referenceURL(candidate) };
  return { text: next, refs: [...kept, ref].sort((a, b) => a.start - b.start) };
}

// KIND_LABEL names a selection kind in menus and ref tooltips.
export const KIND_LABEL = { file: 'file', folder: 'folder', skill: 'skill', mcp: 'MCP server', command: 'command', conversation: 'thread', project: 'project', ticket: 'ticket', browser_tab: 'Browser tab', memory: 'memory', automation: 'automation' };

// fileCandidate is what dragging a Files or Git row carries: the selection a
// "/" pick would write — the path relative to the folder it sits in, which
// referenceLabel makes ./path. Outside every folder the place works in, the
// path it has is the only name the row has.
export function fileCandidate(roots, kind, f) {
  const root = rootOf(roots?.list || [], f.path);
  return { kind, id: f.path, name: f.name, detail: root ? f.path.slice(root.length).replace(/^[\\/]/, '') : f.path };
}

// attachmentCandidate is the file reference a transcript or studio media
// item carries. Only a stored file: URI names a workspace path — a pending
// upload's preview does not, so it gets no affordance. detail resolves
// against the room's own workspace root; a path outside it keeps the
// absolute path as its label (fileCandidate's rule).
export function attachmentCandidate(room, a) {
  const uri = a?.uri || '';
  if (!uri.startsWith('file://')) return null;
  const path = uri.slice('file://'.length);
  const ws = room?.sel?.workspace ?? room?.info?.workspace ?? '';
  return fileCandidate({ list: ws ? [ws] : [] }, 'file', { name: a.name || path.split('/').pop() || 'file', path });
}

// slug makes a project name one token a trigger can own.
export const slug = (s) => String(s || '').trim().toLowerCase().replace(/\s+/g, '-');
