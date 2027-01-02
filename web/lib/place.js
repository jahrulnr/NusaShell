// placeParams names where the owner is composing, for the server search
// and for uploads: the open thread, the project being started, or the
// room's workspace.
import { state } from './store.js';
import { selection } from './chat.js';

export function placeParams(r) {
  if (r.id) return { conversationId: r.id };
  // A draft's place is the resolved selection's, not the raw pick's: a
  // staged machine a here-only room cannot use (project, agent, agent
  // fusion, studio) is not part of where its references and roots read.
  const sel = selection(r);
  const inside = sel.environment === 'docker' && sel.environmentTargetId
    ? { environment: 'docker', environmentTargetId: sel.environmentTargetId } : {};
  if (state.newProjectId) return { projectId: state.newProjectId, ...inside };
  if (inside.environment) return inside;
  const out = sel.workspace ? { workspace: sel.workspace } : {};
  // A draft composing on an SSH machine names its target, so file
  // references and roots read that machine's folders, not this computer's.
  if (sel.environment === 'ssh' && sel.environmentTargetId) out.environmentTargetId = sel.environmentTargetId;
  return out;
}

// paneProjectId names the Board and ticket references for this place. A
// first send already named its project; use it until the room record arrives.
// Undefined means the record is unknown, distinct from a projectless room.
export function paneProjectId(r) {
  if (!r.id) return state.newProjectId || r.info?.projectId || '';
  return r.info ? r.info.projectId || '' : r.openingProjectId;
}

// remotePlace says the place the server will serve right now runs on an
// SSH machine. An existing room's reads (files, git, terminal, roots)
// resolve its stored binding — a pick still staged in sel has not reached
// the server, which keeps answering the old place until the next turn —
// so the room's info decides and sel only stands in before info lands. A
// draft has no binding yet: its resolved pick is the place, and
// placeParams names the target for the reads.
export function remotePlace(r) {
  if (r.info) return (r.info.environment || 'local') === 'ssh';
  return selection(r).environment === 'ssh';
}

// placeContainer is the container the place's files, Git, and terminal are
// in, '' for none — read the way remotePlace reads the machine.
export function placeContainer(r) {
  const at = r.info || selection(r);
  return at.environment === 'docker' ? at.environmentTargetId || '' : '';
}

// rootOf is the thread folder a path sits in, or '' when none of them holds it.
// A folder holds a path below it after either separator, so a Windows folder
// (C:\work) holds C:\work\src the way /work holds /work/src; a root that
// already ends in one (/, C:\) holds everything under it.
export function rootOf(list, path) {
  return list.find((x) => path === x || (/[\\/]$/.test(x) ? path.startsWith(x) : path.startsWith(x + '/') || path.startsWith(x + '\\'))) || '';
}

// drivesAbove says a listing sits at a drive root with other drives beside
// it, so Up opens the drive list instead of stopping (Windows with 2+ drives).
// A Linux listing has one root, /, and stops there.
export function drivesAbove(dir) {
  return !dir?.parent && (dir?.roots || []).length > 1;
}
