// The turn socket's silence detection: the server's JSON heartbeat is the
// only liveness a browser can see — protocol pings never reach script —
// and a socket that stops answering closes as the abnormal 1006 it is,
// reconnecting exactly once even when its own close event lands late.
import './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { TurnSocket } from '../lib/socket.js';

// A socket the test drives by hand: open, message, and closeEvent are
// the wire. close() itself never fires onclose — the test decides when
// the socket's own close lands, which is what proves a stale one cannot
// schedule a second reconnect.
class ControlledSocket {
  static OPEN = 1;
  static instances = [];
  constructor(url) {
    this.url = url;
    this.readyState = 0;
    this.sent = [];
    ControlledSocket.instances.push(this);
  }
  send(data) { this.sent.push(JSON.parse(data)); }
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.(); }
  message(frame) { this.onmessage?.({ data: typeof frame === 'string' ? frame : JSON.stringify(frame) }); }
  closeEvent(code) { this.readyState = 3; this.onclose?.({ code }); }
}
globalThis.WebSocket = ControlledSocket;

const enableClock = (t) => t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_000_000 });

beforeEach(() => {
  ControlledSocket.instances.length = 0;
});

test('the heartbeat counts as receipt and never reaches the controller', (t) => {
  enableClock(t);
  const frames = [];
  new TurnSocket({ onFrame: (f) => frames.push(f), onState: () => {}, onOpen: () => {} });
  const ws = ControlledSocket.instances[0];
  ws.open();
  ws.message({ type: 'turn.delta', turnId: 't1', seq: 1 });
  assert.equal(frames.length, 1);
  assert.equal(frames[0].type, 'turn.delta');

  // Heartbeats keep the link alive but are not controller frames: the
  // silence checks they trigger re-arm for the remaining window.
  for (let i = 0; i < 4; i++) {
    t.mock.timers.tick(25_000);
    ws.message({ type: 'ping' });
  }
  assert.equal(frames.length, 1, 'ping never reaches onFrame');
  assert.equal(ControlledSocket.instances.length, 1, 'a heartbeating socket never drops');
});

test('a socket that stops answering closes as 1006 and reconnects once', (t) => {
  enableClock(t);
  t.mock.method(Math, 'random', () => 0);
  const states = [];
  new TurnSocket({ onFrame: () => {}, onState: (s, info) => states.push({ s, code: info?.code }), onOpen: () => {} });
  const ws = ControlledSocket.instances[0];
  ws.open();
  t.mock.timers.tick(20_000); // the link proves stable before it goes quiet

  // No heartbeat ever arrives: the silence window closes on the last word.
  t.mock.timers.tick(40_000);
  assert.deepEqual(states.filter((x) => x.s === 'closed'), [{ s: 'closed', code: 1006 }]);
  assert.equal(ws.readyState, 3, 'the silent socket was closed locally');

  // Backoff for a stable link is ~375–625 ms; the retry opens a new socket.
  t.mock.timers.tick(700);
  assert.equal(ControlledSocket.instances.length, 2);

  // The dead socket's own close event lands late and must not reconnect again.
  ws.closeEvent(1006);
  t.mock.timers.tick(20_000);
  assert.equal(ControlledSocket.instances.length, 2, 'the stale close scheduled nothing');
});

test('checkSilence drops only a socket already past the window', (t) => {
  enableClock(t);
  t.mock.method(Math, 'random', () => 0);
  const states = [];
  const socket = new TurnSocket({ onFrame: () => {}, onState: (s, info) => states.push({ s, code: info?.code }), onOpen: () => {} });
  const ws = ControlledSocket.instances[0];
  ws.open();
  t.mock.timers.tick(30_000);
  ws.message({ type: 'ping' });

  // Fresh enough: nothing happens.
  socket.checkSilence();
  assert.equal(ControlledSocket.instances.length, 1);
  assert.ok(!states.some((x) => x.s === 'closed'));

  // A background tab's timers can lag behind the window: age the receipt
  // stamp directly, the way a throttled silence check finds it on wake.
  socket.lastReceivedAt = Date.now() - 61_000;
  socket.checkSilence();
  assert.deepEqual(states.at(-1), { s: 'closed', code: 1006 });
  t.mock.timers.tick(700);
  assert.equal(ControlledSocket.instances.length, 2);
});

test('a native close keeps its code and still reconnects', (t) => {
  enableClock(t);
  t.mock.method(Math, 'random', () => 0);
  const states = [];
  new TurnSocket({ onFrame: () => {}, onState: (s, info) => states.push({ s, code: info?.code }), onOpen: () => {} });
  const ws = ControlledSocket.instances[0];
  ws.open();
  ws.closeEvent(1012);
  assert.deepEqual(states.at(-1), { s: 'closed', code: 1012 });
  t.mock.timers.tick(700);
  assert.equal(ControlledSocket.instances.length, 2);
});
