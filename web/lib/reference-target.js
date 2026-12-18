// referenceInMessage is the one path behind the "Reference in message"
// action and the drag wrapper's R key: the candidate lands where the
// composer takes it — the open room, the home draft, the room the route
// last opened from a global page, or the new-thread draft when none was.
// The composer inserts each queued candidate where a drop would put it,
// once, so the action and the drop write the same chip.
// It never sends a message and never spends a draft.
import { state, emit, toast, currentRoomId } from './store.js';
import { navigate, room, freshRoom, attachWorkspaceFile, studioModel } from './chat.js';
import { placeParams } from './place.js';
import { intakeFor, studioKind, mediaKindOf } from './studio-intake.js';

// closeForComposer clears what would cover the composer on a phone-width
// layout — the side pane and the overlays are full-screen there — before
// the queued reference takes focus. The pane close is the same mutation
// the pane's own close control makes.
function closeForComposer() {
  if (typeof matchMedia !== 'function' || matchMedia('(min-width: 1024px)').matches) return;
  for (const r of Object.values(state.rooms)) if (r.pane != null) r.pane = null;
  if (state.preview) state.preview = null;
  if (state.sidebarOpen) state.sidebarOpen = false;
}

// intakeStateFor is the state a drop's intakeFor call carries, read off the
// target room the same way the composer reads its own.
function intakeStateFor(r) {
  const model = studioKind(r) ? studioModel(r) : null;
  return {
    inputs: model?.inputModalities || [],
    held: (r.files || []).filter((f) => !f.pickId && mediaKindOf(f.mediaType || f.name) === 'image').length,
  };
}

export function referenceInMessage(candidate) {
  const c = candidate || {};
  // A thread with no label has no name to mention, so nothing is queued —
  // the same rule the composer's drop path keeps.
  if (!c.kind || !c.id || (c.kind === 'conversation' && !c.name)) return false;
  const here = currentRoomId();
  let key, r, go = '';
  if (here) {
    key = here;
    r = room(key);
  } else if (state.route.view === 'home') {
    // Home's composer is the visible draft: the fresh room — a studio
    // mode included — or the room a first send just minted while its
    // address is still one task away. The owner is already there, so
    // nothing navigates; only the global pages below fall back to the
    // last opened room.
    r = state.mintingRoom || freshRoom();
    key = r.key;
  } else if (state.lastRoomId) {
    key = state.lastRoomId;
    r = room(key);
    go = '#/c/' + encodeURIComponent(key);
  } else {
    r = freshRoom();
    key = r.key;
    go = '#/';
  }
  // The same verdict a drop gets: a studio room attaches the file kinds its
  // medium takes, refuses the rest, and still takes mentions. A refusal
  // toasts its reason and queues nothing.
  const verdict = intakeFor(r, { kind: c.kind, name: c.name, path: c.id }, intakeStateFor(r));
  if (verdict.action === 'refuse') { toast(verdict.message, 'info'); return false; }
  closeForComposer();
  if (verdict.action === 'attach') {
    attachWorkspaceFile(r, { name: c.name, path: c.id, size: 0 }, placeParams(r));
    if (go) navigate(go);
    return true;
  }
  (state.pendingReferences ||= {})[key] = [...(state.pendingReferences[key] || []), c];
  if (go) navigate(go);
  emit();
  return true;
}
