// The one multiplexed turn socket. Reconnects with capped, jittered
// backoff; a disconnect never cancels a turn server-side, so the
// controller re-watches live turns from their last seq on every (re)open.

let seq = 0;
export const newRequestId = () => `r${Date.now().toString(36)}${(++seq).toString(36)}`;

// A link that stayed up this long proved the server reachable — the next
// drop starts the backoff over. A short-lived one (killed for a full
// queue, a proxy flap) counts against the retry pace instead.
const STABLE_MS = 10_000;
const BASE_MS = 500;
const MAX_MS = 15_000;
// SILENCE_MS is how long an open socket may hear nothing — not even the
// server's heartbeat frame — before the client calls it dead. The server
// pulses every 25 s, so a healthy link refreshes this well inside the
// window; protocol pings alone cannot prove it, because a browser never
// shows control frames to script.
const SILENCE_MS = 60_000;

// wasStable reports whether a connection that just closed had proven
// stable — it must have actually opened first (openedAt 0 means it died
// before onopen, which counts against the streak, never for it).
export const wasStable = (openedAt, stableMs = STABLE_MS) => openedAt > 0 && Date.now() - openedAt >= stableMs;

// backoffDelay answers how long to wait before retry #fails. openFor is
// how long the lost connection had been open: a stable link resets the
// streak. The jitter keeps a fleet of reconnecting tabs from marching in
// step.
export function backoffDelay(fails, openFor) {
  const streak = openFor >= STABLE_MS ? 0 : fails;
  const base = Math.min(BASE_MS * 2 ** streak, MAX_MS);
  return base * (0.75 + Math.random() * 0.5);
}

export class TurnSocket {
  constructor({ onFrame, onState, onOpen }) {
    this.onFrame = onFrame;
    this.onState = onState;
    this.onOpen = onOpen;
    this.ws = null;
    this.fails = 0;
    this.openedAt = 0;
    this.lastReceivedAt = 0;
    this.stableTimer = null;
    this.silenceTimer = null;
    this.connect();
  }

  get open() { return this.ws?.readyState === WebSocket.OPEN; }

  connect() {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(`${proto}//${location.host}/api/ws`);
    this.ws = ws;
    // A fresh socket proves nothing yet: openedAt stays 0 until onopen,
    // lastReceivedAt until the first word arrives.
    this.openedAt = 0;
    this.lastReceivedAt = 0;
    this.onState('connecting');
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.openedAt = Date.now();
      this.lastReceivedAt = this.openedAt;
      this.onState('open');
      this.onOpen();
      // The streak clears only after the link proves stable — a socket
      // that dies in seconds keeps pacing its retries instead of
      // restarting the backoff at every open.
      this.stableTimer = setTimeout(() => { this.fails = 0; }, STABLE_MS);
      this.armSilence();
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      let frame;
      try { frame = JSON.parse(ev.data); } catch { return; }
      this.lastReceivedAt = Date.now();
      // The heartbeat is liveness, not a frame for the controller.
      if (frame?.type === 'ping') return;
      this.onFrame(frame);
    };
    ws.onclose = (ev) => {
      if (this.ws !== ws) return;
      this.lost(ev?.code);
    };
  }

  // lost is the one disconnect path — a native close and a silent-socket
  // drop both land here, with the code the state report carries.
  lost(code) {
    this.ws = null;
    clearTimeout(this.stableTimer);
    clearTimeout(this.silenceTimer);
    const openFor = this.openedAt ? Date.now() - this.openedAt : 0;
    const delay = backoffDelay(this.fails, openFor);
    this.fails++;
    // The close code is the only word the server gets to say about why it
    // went away: a normal closure or a service restart is the server leaving
    // (with every queue in its memory), while 1006 is a blip nobody
    // explained. The controller reads it on the next open.
    this.onState('closed', { code });
    setTimeout(() => this.connect(), delay);
  }

  // armSilence schedules the next silence check. The check re-arms for
  // only the remaining window while the link is still talking, so a
  // healthy socket costs one pending timer, never one per frame.
  armSilence() {
    clearTimeout(this.silenceTimer);
    this.silenceTimer = setTimeout(() => this.silenceCheck(), SILENCE_MS);
  }

  silenceCheck() {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    const remaining = SILENCE_MS - (Date.now() - this.lastReceivedAt);
    if (remaining > 0) {
      this.silenceTimer = setTimeout(() => this.silenceCheck(), remaining);
      return;
    }
    this.abandon(ws);
  }

  // checkSilence asks the same question on demand — a wake, a focus, a
  // return to the tab: is the open socket still hearing anything?
  checkSilence() {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    if (Date.now() - this.lastReceivedAt < SILENCE_MS) return;
    this.abandon(ws);
  }

  // abandon retires a socket that stopped answering without closing:
  // reported as the abnormal 1006 it is, with this.ws cleared before the
  // old socket's own close event can land, so it cannot schedule a
  // second reconnect.
  abandon(ws) {
    this.ws = null;
    ws.close();
    this.lost(1006);
  }

  // send returns false when the socket can't carry the command right now;
  // callers keep the user's text instead of guessing delivery.
  send(cmd) {
    if (!this.open) return false;
    this.ws.send(JSON.stringify(cmd));
    return true;
  }
}
