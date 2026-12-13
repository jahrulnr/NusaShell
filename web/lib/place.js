// placeParams names where the owner is composing, for the server search
// and for uploads: the open thread, the project being started, or the
// room's workspace.
import { state } from './store.js';

export function placeParams(r) {
  if (r.id) return { conversationId: r.id };
  if (state.newProjectId) return { projectId: state.newProjectId };
  return r.sel.workspace ? { workspace: r.sel.workspace } : {};
}
