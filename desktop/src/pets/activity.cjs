'use strict';

// What the pet acts out, from the Core's conversation.activity frames: it
// thinks while any thread works, and reacts when one finishes or fails.

// A finished or failed turn stays up long enough to read and to click.
const NOTICE_MS = 6000;
// Work that starts right behind it waits this long, so the reaction shows.
const NOTICE_MIN_MS = 1000;
const PHRASE_MS = 5000;
const PHRASES = ['Thinking it through…', 'Finding the next step…', 'Connecting the dots…', 'Taking a closer look…'];
// Turns no person is waiting on do not move the pet.
const QUIET_ORIGINS = new Set(['automation', 'event']);

const IDLE = Object.freeze({ animation: 'idle', title: '', detail: '', conversationId: '' });

class PetActivity {
  constructor(onChange) {
    this.onChange = onChange;
    this.live = new Map(); // turnId → conversationId
    this.notice = null;
    this.noticeTimer = null;
    this.phraseTimer = null;
    this.phrase = 0;
    this.current = IDLE;
  }

  receive(frame) {
    if (frame?.type !== 'conversation.activity' || !frame.turnId) return;
    const state = frame.payload?.state;
    if (state === 'opened') {
      if (QUIET_ORIGINS.has(frame.payload.origin)) return;
      this.live.set(frame.turnId, frame.conversationId);
      if (this.notice) this.endNoticeIn(NOTICE_MIN_MS - (Date.now() - this.notice.since));
    } else if (this.live.delete(frame.turnId)) {
      // Only a turn this pet saw open: the stream does not replay.
      const failed = state === 'failed';
      this.notice = {
        since: Date.now(),
        view: {
          animation: failed ? 'error' : 'done',
          title: failed ? 'Needs attention' : 'Done',
          detail: failed ? 'Check the task for details.' : 'All set. Take a look!',
          conversationId: frame.conversationId,
        },
      };
      this.endNoticeIn(NOTICE_MS);
    }
    this.render();
  }

  // reset forgets every live turn. A lost socket may have missed their
  // ends, and a pet that thinks forever is worse than an idle one.
  reset() {
    clearTimeout(this.noticeTimer);
    this.live.clear();
    this.notice = null;
    this.render();
  }

  endNoticeIn(ms) {
    clearTimeout(this.noticeTimer);
    this.noticeTimer = setTimeout(() => { this.notice = null; this.render(); }, Math.max(0, ms));
  }

  render() {
    const thinking = !this.notice && this.live.size > 0;
    if (thinking && !this.phraseTimer) {
      this.phrase = 0;
      this.phraseTimer = setInterval(() => { this.phrase += 1; this.render(); }, PHRASE_MS);
    } else if (!thinking && this.phraseTimer) {
      clearInterval(this.phraseTimer);
      this.phraseTimer = null;
    }
    const next = this.notice?.view ?? (thinking ? {
      animation: 'thinking',
      title: 'Thinking…',
      detail: PHRASES[this.phrase % PHRASES.length],
      conversationId: [...this.live.values()].at(-1),
    } : IDLE);
    const same = Object.keys(IDLE).every((key) => next[key] === this.current[key]);
    this.current = next;
    if (!same) this.onChange(next);
  }
}

const RETRY_MS = 3000;

// followActivity keeps one socket on the Core and reopens it when it
// drops. headers() is read per attempt: a sign-in changes the cookie.
function followActivity({ url, headers, onFrame, onDrop, WebSocketImpl = WebSocket }) {
  const endpoint = new URL('/api/ws', url);
  endpoint.protocol = endpoint.protocol === 'https:' ? 'wss:' : 'ws:';
  let socket = null;
  let timer = null;
  let stopped = false;
  const open = async () => {
    const extra = await Promise.resolve().then(headers).catch(() => ({}));
    if (stopped) return;
    socket = new WebSocketImpl(endpoint, { headers: { Origin: endpoint.origin.replace(/^ws/, 'http'), ...extra } });
    socket.addEventListener('message', (event) => {
      if (stopped) return;
      let frame;
      try { frame = JSON.parse(event.data); } catch { return; }
      onFrame(frame);
    });
    // A refused handshake reports error and then close; close retries.
    socket.addEventListener('error', () => {});
    socket.addEventListener('close', () => {
      if (stopped) return;
      onDrop();
      timer = setTimeout(open, RETRY_MS);
    });
  };
  void open();
  return () => {
    stopped = true;
    clearTimeout(timer);
    socket?.close();
  };
}

module.exports = { NOTICE_MIN_MS, NOTICE_MS, PHRASES, PetActivity, followActivity };
