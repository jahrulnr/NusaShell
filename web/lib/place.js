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
export function rootOf(list, path) {
  return list.find((x) => path === x || path.startsWith(x + '/')) || '';
}
