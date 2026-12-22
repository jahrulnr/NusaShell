// placeParams names where the owner is composing, for the server search
// and for uploads: the open thread, the project being started, or the
// room's workspace.
import { state } from './store.js';

export function placeParams(r) {
  if (r.id) return { conversationId: r.id };
  if (state.newProjectId) return { projectId: state.newProjectId };
  return r.sel.workspace ? { workspace: r.sel.workspace } : {};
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
