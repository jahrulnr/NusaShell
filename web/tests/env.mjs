// A just-enough browser for the WebUI's controller modules (lib/*.js):
// location with hashchange, localStorage, animation frames, a scriptable
// fetch, and a WebSocket the test drives by hand. Import this file before
// any module under test — store.js reads localStorage when it loads.

export { sleep } from './sleep.mjs';

const realSetTimeout = globalThis.setTimeout;

// Timers the code under test leaves running (toasts, the hourly update
// check, debounced refreshes) must not keep the test process alive.
for (const name of ['setTimeout', 'setInterval']) {
  const original = globalThis[name];
  globalThis[name] = (...args) => {
    const timer = original(...args);
    timer?.unref?.();
    return timer;
  };
}

const listeners = new Map();
globalThis.window = globalThis;
globalThis.addEventListener = (type, fn) => {
  if (!listeners.has(type)) listeners.set(type, new Set());
  listeners.get(type).add(fn);
};
globalThis.removeEventListener = (type, fn) => listeners.get(type)?.delete(fn);
const fire = (type, extra) => { for (const fn of listeners.get(type) || []) fn({ type, ...extra }); };
// fireEvent drives window/document listeners a test owns — visibilitychange
// for the queue poll, where the harness alone decides when the tab hides.
export const fireEvent = fire;

const loc = { protocol: 'http:', host: 'localhost', pathname: '/', search: '', _hash: '' };
Object.defineProperty(loc, 'hash', {
  get() { return this._hash === '#' ? '' : this._hash; },
  set(value) {
    const next = value.startsWith('#') ? value : '#' + value;
    if (next === this._hash) return;
    this._hash = next;
    queueMicrotask(() => fire('hashchange'));
  },
});
// href is what URL resolution reads — externalURL's default base.
Object.defineProperty(loc, 'href', {
  get() { return this.protocol + '//' + this.host + this.pathname + this.search + this._hash; },
});
globalThis.location = loc;

// history.replaceState rewrites the address without a navigation or a
// hashchange, which is exactly how the router takes over a path URL.
globalThis.history = {
  replaceState(_state, _title, url) {
    const next = new URL(String(url), 'http://localhost');
    loc.pathname = next.pathname;
    loc.search = next.search;
    loc._hash = next.hash;
  },
};

const store = new Map();
globalThis.localStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => { store.set(k, String(v)); },
  removeItem: (k) => { store.delete(k); },
  clear: () => store.clear(),
};
globalThis.requestAnimationFrame = (fn) => realSetTimeout(fn, 0);
// A visible page on a wide screen; views.js listens for it being hidden.
globalThis.document = { visibilityState: 'visible', addEventListener: globalThis.addEventListener };
globalThis.matchMedia = () => ({ matches: true });

// ---------- fetch ----------

let routes = [];
export const calls = [];

// mockApi replaces the fetch routes. Each key is "METHOD /path" (a path
// prefix); a value is a body, [status, body], a Response (sent through
// untouched, for a non-JSON body), or a function (request) → either.
// Anything unrouted is a 404 problem+json.
export function mockApi(table = {}) {
  routes = Object.entries(table).map(([key, value]) => {
    const [method, ...rest] = key.split(' ');
    return { method, path: rest.join(' '), value };
  });
  calls.length = 0;
}

globalThis.fetch = async (url, init = {}) => {
  const method = init.method || 'GET';
  // A multipart body stays the FormData it was, so a test reads its parts;
  // a raw body (file upload, document import) stays the bytes it was.
  const sent = init.body instanceof FormData ? init.body
    : typeof init.body === 'string' ? JSON.parse(init.body)
    : init.body;
  const call = { method, url, body: sent, headers: init.headers || {} };
  calls.push(call);
  const hit = routes.find((r) => r.method === method && url.startsWith(r.path));
  let out = hit ? hit.value : [404, { code: 'not_found', detail: 'not found' }];
  if (typeof out === 'function') out = await out(call); // a route may answer late
  if (out instanceof Response) return out;
  const [status, body] = Array.isArray(out) ? out : [200, out];
  return new Response(body === null || status === 204 ? null : JSON.stringify(body), { status });
};

// ---------- WebSocket ----------

export const sockets = [];

class FakeWebSocket {
  static OPEN = 1;
  constructor(url) {
    this.url = url;
    this.readyState = 0;
    this.sent = [];
    sockets.push(this);
  }
  send(data) { this.sent.push(JSON.parse(data)); }
  close() { clearInterval(this.pingTimer); this.readyState = 3; this.onclose?.(); }
  // open and serve are the test's side of the wire.
  open() {
    this.readyState = 1;
    clearInterval(this.pingTimer);
    this.onopen?.();
    // The real server pulses {"type":"ping"} every 25 s; the fake keeps
    // the same beat so the client's silence detection sees a live link.
    this.pingTimer = setInterval(() => { if (this.readyState === 1) this.serve({ type: 'ping' }); }, 25_000);
  }
  serve(frame) { this.onmessage?.({ data: JSON.stringify(frame) }); }
}
globalThis.WebSocket = FakeWebSocket;
