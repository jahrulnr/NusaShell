// recovery.js owns how a room catches up with the server: after its address
// opens, after the socket drops, after the window wakes, and when a list
// row, a lost journal, or a quiet fallback check says the live turn on
// screen may be over. Every trigger ends in one flow, recover. The reads
// themselves are the controller's (chat.js) and come in as ports; what a
// frame means is turn.js's.
import { emit } from './store.js';
import { newTurn } from './turn.js';

const WAKE_MS = 250;
// CONFIRM_MS is the fallback beat for a live turn whose end was never
// confirmed: the terminal frame and the activity notice can both be lost,
// and only the room record can say the turn is over. It runs for the room
// on screen only, and only while a live copy waits on that answer.
const CONFIRM_MS = 15_000;

const running = (r) => !!(r.live && !r.live.terminal);

// needsLiveConfirmation reports whether the room holds a live turn whose
// end this tab has not confirmed: the stream is open, no send is waiting
// on its opened frame, and no terminal is being landed. Only such a live
// copy may be retired by an authoritative idle record — anything else
// belongs to a flow that owns it.
export const needsLiveConfirmation = (r) => !!(r?.id && running(r) && !r.pendingOpen && !r.settling);

// liveMark names the live turn a read is about to ask about: the turn, its
// last frame, and the room's activity version. An answer counts only while
// sameMark still holds, so a read that crossed a newer frame, another turn,
// or an activity notice can never retire what moved.
export const liveMark = (r) => {
  const live = needsLiveConfirmation(r) ? r.live : null;
  return { live, seq: live?.lastSeq, activity: r.activityVersion };
};
export const sameMark = (mark, r) => r.live === mark.live && r.activityVersion === mark.activity && mark.live?.lastSeq === mark.seq;

// recordTurn is the turn a room record or list row says is running: { id,
// kind } with an empty id when the turn cannot be watched, or null when the
// room is idle.
export const recordTurn = (x) => (x.activeTurnId || x.turnActive ? { id: x.activeTurnId || '', kind: x.activeTurnKind } : null);

// createRecovery wires the flow to its ports:
//   rooms()            every room this tab holds
//   onScreen()         the room the route shows, or null
//   open(r)            the full read an opened room gets
//   readRecord(r)      a forced read of the room record
//   follow(r, after)   ask the server for the live turn's frames after a seq
//   turnStarted(r)     a turn this tab did not open is now live here
//   refresh(r)         the reads a stale idle room owes
//   readQueue(r)       the read a room with waiting messages owes
//   awake()            what a woken window does besides its room
//   pollQueue()        re-arm the controller's queue poll
export function createRecovery(ports) {
  let wakeTimer = null;
  // nativeWake lets the desktop shell's show/restore wake through even
  // while document.hidden still reads true — a tray-hidden window fires
  // no DOM event the page could hear.
  let nativeWake = false;
  let beat = null; // { id, timer }

  // confirm asks the room record whether the live turn is over. A read
  // already in flight answers for itself.
  function confirm(r) {
    if (needsLiveConfirmation(r) && !r.infoFlight) void ports.readRecord(r);
  }

  // attach shows a turn this tab did not open — another browser, a chat
  // channel, or a thread relaying a prompt into this room — and asks for its
  // frames from the start. Its prompt is not in hand, only in the room's
  // history; adopted marks that.
  function attach(r, turn) {
    if (r.live?.turnId !== turn.id) {
      r.live = newTurn({ turnId: turn.id, conversationId: r.id, kind: turn.kind || 'send' });
      r.live.adopted = true;
      ports.turnStarted(r);
    }
    ports.follow(r, -1);
    sync();
    emit();
  }

  // recover is the one flow. fact.turn is what the trigger knows about the
  // room's turn, in recordTurn's shape; a trigger that knows nothing leaves
  // it out. fact.read is what the trigger owes a room with no turn at all.
  // A room off screen only has its live turn confirmed: the rest waits until
  // it is opened.
  function recover(r, { turn, read } = {}) {
    if (running(r)) {
      if (!turn) confirm(r);
      return;
    }
    if (r !== ports.onScreen()) return;
    // A finished turn stays on screen until history shows it. The read that
    // lands it may have failed; while it still runs, it answers for itself.
    if (r.live) { if (!r.settling) ports.open(r); return; }
    if (turn?.id) attach(r, turn);
    else read?.(r);
  }

  // listed takes the rows a thread-list read brought. A room without a row
  // is not proof of anything, so its live turn is left alone.
  function listed(rows) {
    const read = (r) => { if (r.histStale || r.infoStale) ports.refresh(r); };
    for (const r of ports.rooms()) {
      const row = rows.get(r.id);
      if (row) recover(r, { turn: recordTurn(row), read });
    }
    const shown = ports.onScreen();
    if (shown && !rows.has(shown.id) && !running(shown)) recover(shown, { read });
  }

  // reconnected runs after the socket came back. Frames broadcast while it
  // was down are gone, so a running turn continues from its own last frame
  // and every other room is marked stale; it refetches on its next real
  // need. Only the room on screen is worth a read now, and only when it was
  // never loaded (a deep link straight into a thread).
  function reconnected() {
    for (const r of ports.rooms()) {
      if (running(r)) ports.follow(r, r.live.lastSeq);
      else if (r.id) Object.assign(r, { infoStale: true, histStale: true, ctxStale: true, catalogAt: 0 });
    }
    const shown = ports.onScreen();
    if (shown && !running(shown)) {
      recover(shown, { read: (r) => { if (r.infoStatus !== 'ready' && r.hist.status !== 'ready') ports.open(r); } });
    }
  }

  // sync arms or disarms the fallback beat for whatever the route now opens.
  // Cheap to call on every live change, room read, and navigation; the tick
  // re-asks its own question and retires itself the moment the live turn
  // confirms, the route moves on, or the tab hides.
  function sync() {
    const r = document.hidden ? null : ports.onScreen();
    const id = needsLiveConfirmation(r) ? r.id : null;
    if (beat?.id === id) return;
    if (beat) { clearInterval(beat.timer); beat = null; }
    if (!id) return;
    beat = {
      id,
      timer: setInterval(() => {
        sync();
        if (beat?.id === id) confirm(ports.onScreen());
      }, CONFIRM_MS),
    };
  }

  // wake is the freshness beat a returning tab takes — visible again,
  // focused, or back online — coalesced into one delayed pass.
  function wake(force) {
    if (force === true) nativeWake = true;
    if (wakeTimer || (document.hidden && !nativeWake)) return;
    wakeTimer = setTimeout(() => {
      wakeTimer = null;
      const visible = nativeWake || !document.hidden;
      nativeWake = false;
      if (visible) {
        ports.awake();
        const r = ports.onScreen();
        if (r) recover(r, { read: ports.readQueue });
      }
      ports.pollQueue();
      sync();
    }, WAKE_MS);
  }

  return { attach, confirm, listed, reconnected, sync, wake };
}
