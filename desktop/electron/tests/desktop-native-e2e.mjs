// Real Electron + Core end-to-end for ticket #297: the desktop shell
// spawns its own Core with the private native-browser bridge, the
// renderer's /api/ws upgrade carries the per-spawn desktop token, an
// admitted turn binds its room to the native browser, builtin browser
// tools return native results (PNG artifact, visible native window), a
// plain web socket still uses chromedp, a wrong token is refused, rooms
// stay isolated, and a dead bridge yields the fixed 503 — never a
// chromedp fallback.
//
// Everything runs under an isolated scratch tree — never the owner's
// Core: scratch HOME/CONFIG_PATH/storage on a non-tmpfs filesystem, a
// free NUSASHELL_ELECTRON_CORE_PORT, a freshly built nusashell binary,
// and a scripted OpenAI-shaped provider plus HTML fixtures. Only the
// exact PIDs this script spawns are signalled.
//
// Usage:
//   xvfb-run -a -s '-screen 0 1600x1080x24' \
//     node tests/desktop-native-e2e.mjs [--electron /path/to/electron] [--keep]
//
// The script starts its own Xvfb when DISPLAY is unset, so the plain
// invocation works too. ELECTRON_PATH or --electron selects the binary;
// the default is node_modules/electron/dist/electron when present.
// Evidence (logs, WS frames, provider requests, PNG artifacts, X11
// captures) lands in <scratch>/evidence and the scratch root is removed
// on success unless --keep/NUSASHELL_E2E_KEEP=1.

import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

const electronRoot = path.resolve(import.meta.dirname, '..');
const repoRoot = path.resolve(electronRoot, '..', '..');

// ---------- args ----------

const args = process.argv.slice(2);
const flag = (name) => args.includes(name);
const opt = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};
const keep = flag('--keep') || process.env.NUSASHELL_E2E_KEEP === '1';

function resolveElectron() {
  const candidate = opt('--electron') || process.env.ELECTRON_PATH ||
    path.join(electronRoot, 'node_modules', 'electron', 'dist', 'electron');
  if (!fs.existsSync(candidate)) {
    console.error(`Electron binary not found: ${candidate}`);
    console.error('Pass --electron /path/to/electron or set ELECTRON_PATH.');
    process.exit(2);
  }
  return candidate;
}
const ELECTRON = resolveElectron();

// ---------- scratch ----------

const scratch = path.join(os_homedir(), '.local', 'share', `nusashell-297-e2e-${Date.now().toString(36)}-${randomUUID().slice(0, 6)}`);
const evidenceDir = path.join(scratch, 'evidence');
fs.mkdirSync(evidenceDir, { recursive: true });

function os_homedir() {
  return process.env.HOME || process.env.USERPROFILE || '/tmp';
}

// The storage lease refuses tmpfs; the scratch must sit on a real disk.
const fsType = spawnSync('stat', ['-f', '-c', '%T', scratch], { encoding: 'utf8' }).stdout.trim();
assert.notEqual(fsType, 'tmpfs', `scratch filesystem is tmpfs: ${scratch}`);
console.log(`scratch: ${scratch} (${fsType})`);

const results = [];
async function checkAsync(name, fn) {
  try {
    await fn();
    results.push({ name, ok: true });
    console.log(`  ok  ${name}`);
  } catch (error) {
    results.push({ name, ok: false, error: String(error?.message || error) });
    console.log(`FAIL  ${name}: ${error?.message || error}`);
  }
}
function evidence(name, data) {
  const file = path.join(evidenceDir, name);
  fs.writeFileSync(file, typeof data === 'string' ? data : JSON.stringify(data, null, 2));
  return file;
}

function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.once('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });
}

async function waitFor(name, fn, timeoutMs = 30000, intervalMs = 150) {
  const deadline = Date.now() + timeoutMs;
  let last;
  while (Date.now() < deadline) {
    try {
      const v = await fn();
      if (v) return v;
    } catch (error) {
      last = error;
    }
    await delay(intervalMs);
  }
  throw new Error(`timed out waiting for ${name}${last ? ` (${last.message || last})` : ''}`);
}

const httpJSON = async (url, options = {}) => {
  const res = await fetch(url, options);
  const text = await res.text();
  let body = text;
  try { body = JSON.parse(text); } catch { /* keep text */ }
  return { status: res.status, body, headers: res.headers };
};

// ---------- minimal WebSocket client (no dependencies) ----------
// Just enough of RFC 6455 for loopback JSON traffic: masked client
// frames, server frame reassembly, ping/pong, close.

function wsConnect(url, { headers = {}, timeoutMs = 10000 } = {}) {
  const u = new URL(url);
  const key = randomBytes(16).toString('base64');
  return new Promise((resolve, reject) => {
    const req = http.request({
      host: u.hostname,
      port: u.port || 80,
      path: `${u.pathname}${u.search}`,
      method: 'GET',
      headers: {
        Connection: 'Upgrade',
        Upgrade: 'websocket',
        'Sec-WebSocket-Key': key,
        'Sec-WebSocket-Version': '13',
        ...headers,
      },
    });
    const timer = setTimeout(() => {
      req.destroy();
      reject(new Error(`ws connect timeout: ${url}`));
    }, timeoutMs);
    req.on('upgrade', (res, socket) => {
      clearTimeout(timer);
      resolve(makeWS(socket, res));
    });
    req.on('response', (res) => {
      clearTimeout(timer);
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8');
        const error = new Error(`ws upgrade refused: HTTP ${res.statusCode}`);
        error.status = res.statusCode;
        error.body = body;
        reject(error);
      });
      res.on('error', () => {});
    });
    req.on('error', (error) => {
      clearTimeout(timer);
      reject(error);
    });
    req.end();
  });
}

function encodeFrame(opcode, payload) {
  const body = Buffer.isBuffer(payload) ? payload : Buffer.from(payload);
  const mask = randomBytes(4);
  let head;
  if (body.length < 126) {
    head = Buffer.from([0x80 | opcode, 0x80 | body.length]);
  } else if (body.length < 65536) {
    head = Buffer.alloc(4);
    head[0] = 0x80 | opcode;
    head[1] = 0x80 | 126;
    head.writeUInt16BE(body.length, 2);
  } else {
    head = Buffer.alloc(10);
    head[0] = 0x80 | opcode;
    head[1] = 0x80 | 127;
    head.writeBigUInt64BE(BigInt(body.length), 2);
  }
  const masked = Buffer.from(body);
  for (let i = 0; i < masked.length; i++) masked[i] ^= mask[i % 4];
  return Buffer.concat([head, mask, masked]);
}

function makeWS(socket, res) {
  const listeners = { message: [], close: [], error: [] };
  const queue = [];
  let buf = Buffer.alloc(0);
  let fragments = [];
  let closed = false;

  const emit = (kind, value) => {
    for (const fn of listeners[kind]) fn(value);
  };
  const deliver = (opcode, payload) => {
    if (opcode === 0x1 || opcode === 0x0) {
      fragments.push(payload);
      const fin = payload.fin;
      if (!fin) return;
      const text = Buffer.concat(fragments.map((f) => f.data)).toString('utf8');
      fragments = [];
      let parsed;
      try { parsed = JSON.parse(text); } catch { parsed = { raw: text }; }
      emit('message', parsed);
    } else if (opcode === 0x8) {
      closed = true;
      emit('close', payload.data && payload.data.length >= 2 ? payload.data.readUInt16BE(0) : 1000);
      socket.end();
    } else if (opcode === 0x9) {
      socket.write(encodeFrame(0xA, payload.data));
    }
  };

  // Wrap payloads with their FIN bit for the fragment reassembler.
  socket.on('data', (chunk) => {
    buf = Buffer.concat([buf, chunk]);
    for (;;) {
      if (buf.length < 2) return;
      const fin = (buf[0] & 0x80) !== 0;
      const opcode = buf[0] & 0x0f;
      const masked = (buf[1] & 0x80) !== 0;
      let len = buf[1] & 0x7f;
      let off = 2;
      if (len === 126) {
        if (buf.length < 4) return;
        len = buf.readUInt16BE(2);
        off = 4;
      } else if (len === 127) {
        if (buf.length < 10) return;
        len = Number(buf.readBigUInt64BE(2));
        off = 10;
      }
      const maskLen = masked ? 4 : 0;
      if (buf.length < off + maskLen + len) return;
      let payload = buf.subarray(off + maskLen, off + maskLen + len);
      if (masked) {
        const mask = buf.subarray(off, off + 4);
        payload = Buffer.from(payload);
        for (let i = 0; i < payload.length; i++) payload[i] ^= mask[i % 4];
      }
      buf = buf.subarray(off + maskLen + len);
      deliver(opcode === 0 ? 0 : opcode, { data: payload, fin });
    }
  });
  socket.on('error', (error) => emit('error', error));
  socket.on('close', () => {
    if (!closed) emit('close', 1006);
  });

  return {
    socket,
    status: res.statusCode,
    send: (obj) => socket.write(encodeFrame(0x1, JSON.stringify(obj))),
    sendText: (text) => socket.write(encodeFrame(0x1, text)),
    close: () => { try { socket.write(encodeFrame(0x8, Buffer.alloc(0))); } catch {} socket.end(); },
    on: (kind, fn) => listeners[kind].push(fn),
    waitMessage: (pred, timeoutMs = 90000) => new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('waitMessage timeout')), timeoutMs);
      const handler = (msg) => {
        if (!pred(msg)) return;
        clearTimeout(timer);
        listeners.message.splice(listeners.message.indexOf(handler), 1);
        resolve(msg);
      };
      listeners.message.push(handler);
    }),
    waitTerminal: (timeoutMs = 90000) => new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('turn terminal timeout')), timeoutMs);
      const seen = [];
      const handler = (msg) => {
        if (msg && typeof msg === 'object') seen.push(msg);
        if (msg && ['turn.completed', 'turn.failed', 'turn.queued'].includes(msg.type)) {
          clearTimeout(timer);
          listeners.message.splice(listeners.message.indexOf(handler), 1);
          resolve({ terminal: msg, frames: seen });
        }
      };
      listeners.message.push(handler);
    }),
  };
}

// Drive one turn over an open socket and collect every frame until the
// terminal. Returns {terminal, frames} — frames filtered to the turn's
// own turnId so stragglers from a previous turn cannot leak assertions.
async function runTurn(ws, sendFrame) {
  const pending = ws.waitTerminal(120000);
  ws.send(sendFrame);
  const { terminal, frames } = await pending;
  const own = terminal.turnId
    ? frames.filter((f) => f.turnId === terminal.turnId || f.turnId === undefined)
    : frames;
  return { terminal, frames: own };
}

function turnSend(marker, extra = {}) {
  return {
    type: 'turn.send',
    requestId: `e2e-${randomUUID().slice(0, 8)}`,
    conversationId: null,
    payload: {
      providerId: 'gw-e2e',
      modelId: 'm1',
      content: marker,
      workspace: wsWorkspace,
      ...extra,
    },
  };
}

// ---------- fixtures ----------

const providerRequests = [];
let providerServer;
let pageServer;
let pageOrigin;
let providerOrigin;

const MARKERS = {
  nativeA: 'E2E-NATIVE-A',
  nativeB: 'E2E-NATIVE-B',
  chromedp: 'E2E-CHROMEDP',
  bridgeA: 'E2E-BRIDGE-A',
  bridgeB: 'E2E-BRIDGE-B',
  bridgeDead: 'E2E-BRIDGE-DEAD',
};

// The scripted provider: OpenAI chat-completion shape, --no-stream.
// Each marker advances one stage per request. browser_* tools are a
// deferred family: every flow opens with tool_load so the member tools
// ride the next request's tools[], then walks navigate → snapshot →
// screenshot → a final text answer.
const stages = new Map();
function providerScript(marker, stage) {
  const load = () => [{ name: 'tool_load', args: JSON.stringify({ families: ['browser'] }) }];
  const nav = (url) => [{ name: 'browser_navigate', args: JSON.stringify({ url }) }];
  const snap = () => [{ name: 'browser_snapshot', args: '{}' }];
  const shot = () => [{ name: 'browser_take_screenshot', args: '{}' }];
  const done = (text) => ({ content: text });
  const flow = (calls, final) => stage <= calls.length ? { toolCalls: [calls[stage - 1]] } : done(final);
  switch (marker) {
    case MARKERS.nativeA:
      return flow([...load(), ...nav(`${pageOrigin}/room-a`), ...snap(), ...shot()], 'native room A finished');
    case MARKERS.nativeB:
      return flow([...load(), ...nav(`${pageOrigin}/room-b`), ...snap()], 'native room B finished');
    case MARKERS.chromedp:
      return flow([...load(), ...nav(`${pageOrigin}/chromedp-page`), ...snap(), ...shot()], 'chromedp room finished');
    case MARKERS.bridgeA:
      return flow([...load(), ...nav(`${pageOrigin}/bridge-a`)], 'bridge room A finished');
    case MARKERS.bridgeB:
      return flow([...load(), ...nav(`${pageOrigin}/bridge-b`)], 'bridge room B finished');
    case MARKERS.bridgeDead:
      return flow([...load(), ...nav(`${pageOrigin}/dead`)], 'dead bridge room answered');
    default:
      return done('unhandled e2e request.');
  }
}

function startProvider() {
  providerServer = http.createServer((req, res) => {
    if (req.method !== 'POST') { res.writeHead(405).end(); return; }
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const raw = Buffer.concat(chunks).toString('utf8');
      let q;
      try { q = JSON.parse(raw); } catch {
        res.writeHead(400).end(); return;
      }
      const messages = Array.isArray(q.messages) ? q.messages : [];
      const textOf = (c) => typeof c === 'string' ? c
        : Array.isArray(c) ? c.map((p) => p?.text || '').join(' ') : '';
      // The room injects <system-reminder> context records as later user
      // messages, so the marker lives in an earlier user message — scan
      // them all, not just the last.
      const userTexts = messages.filter((m) => m?.role === 'user').map((m) => textOf(m.content));
      const userText = userTexts[userTexts.length - 1] || '';
      const allUserText = userTexts.join('\n');
      const toolTexts = messages.filter((m) => m?.role === 'tool')
        .map((m) => textOf(m.content))
        .join('\n').slice(0, 4000);
      const toolNames = (q.tools || []).map((t) => t?.function?.name || t?.name).filter(Boolean);
      let marker = '__other__';
      for (const m of Object.values(MARKERS)) {
        if (allUserText.includes(m)) { marker = m; break; }
      }
      const key = `${marker}`;
      const stage = (stages.get(key) || 0) + 1;
      stages.set(key, stage);
      providerRequests.push({ marker, stage, toolNames, userText: userText.slice(0, 500), toolTexts });
      const ans = providerScript(marker, stage);
      const msg = { role: 'assistant', content: ans.content || '' };
      let finish = 'stop';
      if (ans.toolCalls) {
        finish = 'tool_calls';
        msg.tool_calls = ans.toolCalls.map((c, i) => ({
          id: `call_${stage}_${i}`,
          type: 'function',
          function: { name: c.name, arguments: c.args },
        }));
      }
      const body = JSON.stringify({
        id: 'chatcmpl-e2e', object: 'chat.completion', created: 0, model: 'm1',
        choices: [{ index: 0, message: msg, finish_reason: finish }],
        usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 },
      });
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(body);
    });
  });
  return new Promise((resolve) => {
    providerServer.listen(0, '127.0.0.1', () => {
      providerOrigin = `http://127.0.0.1:${providerServer.address().port}`;
      resolve(providerOrigin);
    });
  });
}

function startPages() {
  const page = (title, marker) => `<!doctype html><html><head><meta charset="utf-8"><title>${title}</title></head>
<body><main><h1>${title}</h1><p>${marker}</p><a href="/room-a">room a</a></main></body></html>`;
  pageServer = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'text/html; charset=utf-8');
    const routes = {
      '/room-a': page('Room A Fixture', 'PAGE-MARKER-ALPHA-111 room a content'),
      '/room-b': page('Room B Fixture', 'PAGE-MARKER-BETA-222 room b content'),
      '/chromedp-page': page('Chromedp Fixture', 'PAGE-MARKER-GAMMA-333 chromedp content'),
      '/bridge-a': page('Bridge A Fixture', 'PAGE-MARKER-DELTA-444 bridge a'),
      '/bridge-b': page('Bridge B Fixture', 'PAGE-MARKER-EPSILON-555 bridge b'),
      '/dead': page('Dead Fixture', 'PAGE-MARKER-ZETA-666 dead'),
    };
    const html = routes[req.url?.split('?')[0]];
    if (html) { res.writeHead(200).end(html); return; }
    res.writeHead(404).end('not found');
  });
  return new Promise((resolve) => {
    pageServer.listen(0, '127.0.0.1', () => {
      pageOrigin = `http://127.0.0.1:${pageServer.address().port}`;
      resolve(pageOrigin);
    });
  });
}

// ---------- fake native bridge (scratch-Core phase) ----------

const PNG_1PX = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

function startFakeBridge(token) {
  const calls = [];
  const rooms = new Map(); // roomId -> [tabs]
  let tabSeq = 0;
  const tab = (roomId, url) => ({ tabId: `tab-${++tabSeq}`, url, title: `Fake ${new URL(url).pathname}` });
  const server = http.createServer((req, res) => {
    const reply = (code, obj) => res.writeHead(code, { 'Content-Type': 'application/json' }).end(JSON.stringify(obj));
    if (req.headers.origin !== undefined) return res.writeHead(403).end();
    if (req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(401, { 'WWW-Authenticate': 'Bearer' }).end();
      return;
    }
    if (req.url !== '/mcp') return res.writeHead(404).end();
    if (req.method !== 'POST') { res.writeHead(405, { Allow: 'POST' }).end(); return; }
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      let msg;
      try { msg = JSON.parse(Buffer.concat(chunks).toString('utf8')); } catch {
        return reply(400, { jsonrpc: '2.0', id: null, error: { code: -32700, message: 'Parse error' } });
      }
      if (msg.id === undefined) { res.writeHead(202).end(); return; }
      const result = (value) => ({ jsonrpc: '2.0', id: msg.id, result: value });
      const error = (code, message) => ({ jsonrpc: '2.0', id: msg.id, error: { code, message } });
      const structured = (value) => ({
        content: [{ type: 'text', text: JSON.stringify(value) }],
        structuredContent: value,
      });
      switch (msg.method) {
        case 'initialize':
          return reply(200, result({
            protocolVersion: '2025-06-18',
            capabilities: { tools: {} },
            serverInfo: { name: 'nusashell-electron-browser', version: 'e2e' },
          }));
        case 'ping':
          return reply(200, result({}));
        case 'tools/list':
          return reply(200, result({ tools: [] }));
        case 'tools/call': {
          const { name, arguments: a = {} } = msg.params || {};
          calls.push({ name, roomId: a.roomId, tabId: a.tabId, url: a.url });
          const tabs = rooms.get(a.roomId) || [];
          const find = () => tabs.find((t) => t.tabId === a.tabId);
          switch (name) {
            case 'native_browser_open': {
              const t = tab(a.roomId, a.url);
              tabs.push(t);
              rooms.set(a.roomId, tabs);
              return reply(200, result(structured(t)));
            }
            case 'native_browser_list':
              return reply(200, result(structured({ tabs })));
            case 'native_browser_navigate': {
              const t = find();
              if (!t) return reply(200, result({ isError: true, content: [{ type: 'text', text: 'tab_not_found: gone' }] }));
              t.url = a.url;
              t.title = `Fake ${new URL(a.url).pathname}`;
              return reply(200, result(structured(t)));
            }
            case 'native_browser_show': {
              const t = find();
              if (!t) return reply(200, result({ isError: true, content: [{ type: 'text', text: 'tab_not_found: gone' }] }));
              return reply(200, result(structured(t)));
            }
            case 'native_browser_close': {
              const i = tabs.findIndex((t) => t.tabId === a.tabId);
              if (i < 0) return reply(200, result({ isError: true, content: [{ type: 'text', text: 'tab_not_found: gone' }] }));
              tabs.splice(i, 1);
              return reply(200, result(structured({ closed: true })));
            }
            case 'native_browser_snapshot': {
              const t = find();
              if (!t) return reply(200, result({ isError: true, content: [{ type: 'text', text: 'tab_not_found: gone' }] }));
              return reply(200, result(structured({
                tabId: t.tabId, url: t.url, title: t.title,
                text: `fake snapshot of ${t.url}`, truncated: false,
              })));
            }
            case 'native_browser_screenshot':
              return reply(200, result({
                content: [{ type: 'image', mimeType: 'image/png', data: PNG_1PX }],
              }));
            default:
              return reply(200, error(-32602, 'Unknown tool'));
          }
        }
        default:
          return reply(200, error(-32601, 'Method not found'));
      }
    });
  });
  server.on('connection', (socket) => sockets.add(socket));
  const sockets = new Set();
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const { port } = server.address();
      resolve({
        url: `http://127.0.0.1:${port}/mcp`,
        token,
        calls,
        rooms,
        close: () => {
          for (const s of sockets) s.destroy();
          server.close();
        },
      });
    });
  });
}

// ---------- process helpers ----------

function readEnviron(pid) {
  try {
    return fs.readFileSync(`/proc/${pid}/environ`, 'utf8').split('\0').filter(Boolean);
  } catch {
    return [];
  }
}

function findServePID(port) {
  for (const dir of fs.readdirSync('/proc')) {
    if (!/^\d+$/.test(dir)) continue;
    try {
      const raw = fs.readFileSync(`/proc/${dir}/cmdline`, 'utf8');
      const parts = raw.split('\0').filter(Boolean);
      const pi = parts.indexOf('--port');
      if (parts[0]?.endsWith('nusashell') && parts.includes('serve') && pi >= 0 && parts[pi + 1] === String(port)) {
        return Number(dir);
      }
    } catch { /* process gone */ }
  }
  return null;
}

function environValue(pid, name) {
  const prefix = `${name}=`;
  return readEnviron(pid).find((e) => e.startsWith(prefix))?.slice(prefix.length);
}

async function stopProc(child, label) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  child.kill('SIGTERM');
  const exited = once(child, 'exit');
  const timeout = delay(15000).then(() => 'timeout');
  const result = await Promise.race([exited.then(() => 'exited'), timeout]);
  if (result === 'timeout') {
    console.log(`  ! ${label} did not exit on SIGTERM; sending SIGKILL to pid ${child.pid}`);
    child.kill('SIGKILL');
    await Promise.race([once(child, 'exit'), delay(5000)]);
  }
}

// ---------- Xvfb (only when DISPLAY is unset) ----------

let xvfb = null;
let display = process.env.DISPLAY;

async function ensureDisplay() {
  if (display) return display;
  for (let n = 90; n <= 110; n++) {
    const candidate = `:${n}`;
    if (fs.existsSync(`/tmp/.X11-unix/X${n}`)) continue;
    const proc = spawn('Xvfb', [candidate, '-screen', '0', '1600x1080x24'], { stdio: 'ignore' });
    const ready = await waitFor(`Xvfb ${candidate}`, async () => {
      if (proc.exitCode !== null) return false;
      return fs.existsSync(`/tmp/.X11-unix/X${n}`) ? candidate : false;
    }, 5000, 100).catch(() => null);
    if (ready) {
      xvfb = proc;
      display = candidate;
      return display;
    }
    try { proc.kill('SIGKILL'); } catch {}
  }
  throw new Error('could not start Xvfb on displays :90-:110');
}

// ---------- config + provider seed ----------

const homeA = path.join(scratch, 'home-a');
const homeB = path.join(scratch, 'home-b');
const wsWorkspace = path.join(scratch, 'ws');
const dataA = path.join(scratch, 'data-a');
const dataB = path.join(scratch, 'data-b');
const binDir = path.join(scratch, 'bin');
const configA = path.join(scratch, 'config-a.json');
const configB = path.join(scratch, 'config-b.json');
const coreBin = path.join(binDir, 'nusashell');

function writeConfig(file, port, storageDir) {
  fs.writeFileSync(file, JSON.stringify({
    server: { port, bind: '127.0.0.1', auth: 'off' },
    storage: { dir: storageDir },
  }, null, 2), { mode: 0o600 });
}

function run(bin, argv, env, cwd) {
  const res = spawnSync(bin, argv, { env, cwd, encoding: 'utf8', timeout: 60000 });
  if (res.status !== 0) {
    throw new Error(`${bin} ${argv.join(' ')} failed (${res.status}):\n${res.stdout}\n${res.stderr}`);
  }
  return res.stdout;
}

function seedProvider(configPath, home) {
  run(coreBin, ['provider', 'add', 'gw-e2e',
    '--style', 'completion', '--endpoint', providerOrigin,
    '--model', 'm1', '--name', 'e2e', '--no-stream', '--key', 'e2e-key'],
  { ...process.env, CONFIG_PATH: configPath, HOME: home }, home);
}

// ---------- PNG verification ----------

function verifyPNG(file) {
  const buf = fs.readFileSync(file);
  assert.ok(buf.length > 24, 'PNG too small');
  assert.equal(buf.subarray(0, 8).toString('hex'), '89504e470d0a1a0a', 'bad PNG signature');
  assert.equal(buf.subarray(12, 16).toString('ascii'), 'IHDR', 'first chunk is not IHDR');
  const width = buf.readUInt32BE(16);
  const height = buf.readUInt32BE(20);
  assert.ok(width > 0 && height > 0, 'bad PNG dimensions');
  return { width, height, bytes: buf.length };
}

// ---------- CDP (minimal) ----------

async function cdpConnect(wsUrl) {
  const ws = await wsConnect(wsUrl, { timeoutMs: 10000 });
  let seq = 0;
  const pending = new Map();
  const eventHandlers = [];
  ws.on('message', (msg) => {
    if (msg.id !== undefined && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) reject(new Error(`CDP ${msg.error.message}`));
      else resolve(msg.result);
      return;
    }
    for (const fn of eventHandlers) fn(msg);
  });
  return {
    ws,
    send: (method, params = {}) => new Promise((resolve, reject) => {
      const id = ++seq;
      pending.set(id, { resolve, reject });
      ws.send({ id, method, params });
    }),
    onEvent: (fn) => eventHandlers.push(fn),
  };
}

// ---------- main ----------

const cleanup = [];
let failed = false;
let corePort = 0;
let portB = 0;
let spawnToken = null;

try {
  console.log('== fixtures ==');
  await startProvider();
  await startPages();
  cleanup.push(() => providerServer?.close(), () => pageServer?.close());
  console.log(`provider: ${providerOrigin}`);
  console.log(`pages:    ${pageOrigin}`);

  console.log('== build core ==');
  fs.mkdirSync(binDir, { recursive: true });
  fs.mkdirSync(wsWorkspace, { recursive: true });
  fs.mkdirSync(homeA, { recursive: true });
  fs.mkdirSync(homeB, { recursive: true });
  const build = spawnSync('go', ['build', '-o', coreBin, './cmd/nusashell'], {
    cwd: repoRoot, encoding: 'utf8', timeout: 300000,
  });
  assert.equal(build.status, 0, `go build failed:\n${build.stdout}\n${build.stderr}`);
  console.log(`core:     ${coreBin}`);

  corePort = await freePort();
  const cdpPort = await freePort();
  const coreURL = `http://127.0.0.1:${corePort}`;
  writeConfig(configA, corePort, dataA);
  seedProvider(configA, homeA);

  console.log('== phase B: Electron-spawned Core ==');
  const displayName = await ensureDisplay();
  console.log(`display:  ${displayName}`);
  const electronLog = fs.openSync(path.join(evidenceDir, 'electron.log'), 'w');
  cleanup.push(() => fs.closeSync(electronLog));
  const electronEnv = {
    ...process.env,
    HOME: homeA,
    CONFIG_PATH: configA,
    DISPLAY: displayName,
    NUSASHELL_WEB_DIR: path.join(repoRoot, 'web'),
    NUSASHELL_ELECTRON_BACKEND: coreBin,
    NUSASHELL_ELECTRON_CORE_PORT: String(corePort),
    NUSASHELL_ELECTRON_USER_DATA: path.join(scratch, 'userdata'),
  };
  delete electronEnv.NUSASHELL_ELECTRON_URL;
  delete electronEnv.NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN;
  const electron = spawn(ELECTRON, [
    '--no-sandbox',
    `--remote-debugging-port=${cdpPort}`,
    electronRoot,
  ], { env: electronEnv, stdio: ['ignore', electronLog, electronLog] });
  cleanup.push(() => stopProc(electron, 'electron'));

  await checkAsync('spawned Core answers /api/health', async () => {
    await waitFor('core health', async () => {
      const r = await httpJSON(`${coreURL}/api/health`).catch(() => null);
      return r?.status === 200 && r.body?.status === 'ok';
    }, 45000);
  });

  let corePID = null;
  let spawnEndpoint = null;
  await checkAsync('spawn env carries bridge endpoint+token only in the Core child', async () => {
    corePID = await waitFor('core process', async () => findServePID(corePort), 15000, 200);
    spawnEndpoint = environValue(corePID, 'NUSASHELL_NATIVE_BROWSER_ENDPOINT');
    spawnToken = environValue(corePID, 'NUSASHELL_NATIVE_BROWSER_TOKEN');
    assert.match(spawnEndpoint || '', /^http:\/\/127\.0\.0\.1:\d+\/mcp$/, 'endpoint shape');
    assert.match(spawnToken || '', /^[0-9a-f]{64}$/, 'token shape');
    // The Electron parent must not carry the secret itself.
    assert.equal(environValue(electron.pid, 'NUSASHELL_NATIVE_BROWSER_TOKEN'), undefined, 'token leaked to Electron env');
    assert.equal(environValue(electron.pid, 'NUSASHELL_NATIVE_BROWSER_ENDPOINT'), undefined, 'endpoint leaked to Electron env');
  });

  // CDP: find the page target and watch Network for the WS handshake.
  let cdp = null;
  let wsHandshakeHeaders = null;
  await checkAsync('renderer /api/ws handshake carries the desktop token', async () => {
    const targets = await waitFor('CDP page target', async () => {
      const v = await httpJSON(`http://127.0.0.1:${cdpPort}/json/version`).catch(() => null);
      if (!v) return null;
      const list = await httpJSON(`http://127.0.0.1:${cdpPort}/json/list`).catch(() => null);
      const pages = (list?.body || []).filter((t) => t.type === 'page' && t.url?.startsWith(coreURL));
      return pages.find((t) => t.url === `${coreURL}/`) || pages[0] || null;
    }, 30000, 250);
    assert.ok(targets.webSocketDebuggerUrl, 'page target has no debugger URL');
    cdp = await cdpConnect(targets.webSocketDebuggerUrl);
    // webRequest injection happens in the network stack; depending on the
    // Chromium version the handshake headers surface on requestWillBeSent,
    // webSocketWillSendHandshakeRequest, or only on the ExtraInfo event —
    // collect every header-bearing event that could carry it and keep the
    // raw capture as evidence.
    const handshakes = [];
    const cdpWsEvents = [];
    const hasTokenHeader = (headers) => headers && typeof headers === 'object' &&
      Object.keys(headers).some((k) => k.toLowerCase() === 'x-nusashell-desktop-token');
    // Evidence must never carry the secret: redact the admission header by
    // name and any header whose value is the spawn token itself. The raw
    // headers still feed `handshakes` for the in-memory equality check.
    const redactHeaders = (headers) => {
      if (!headers || typeof headers !== 'object') return null;
      const out = {};
      for (const [k, v] of Object.entries(headers)) {
        out[k] = (k.toLowerCase() === 'x-nusashell-desktop-token' || v === spawnToken) ? '<redacted>' : v;
      }
      return out;
    };
    cdp.onEvent((msg) => {
      const p = msg.params || {};
      const url = String(p.request?.url || '');
      const isWS = msg.method === 'Network.webSocketWillSendHandshakeRequest' ||
        (msg.method === 'Network.requestWillBeSent' && p.type === 'WebSocket');
      const reqHeaders = p.request?.headers;
      const extraHeaders = p.headers;
      if ((isWS && url.includes('/api/ws')) || hasTokenHeader(reqHeaders) ||
          hasTokenHeader(extraHeaders) || msg.method === 'Network.requestWillBeSentExtraInfo') {
        cdpWsEvents.push({ method: msg.method, url,
          requestHeaders: redactHeaders(reqHeaders), headers: redactHeaders(extraHeaders) });
        if (reqHeaders) handshakes.push(reqHeaders);
        if (extraHeaders) handshakes.push(extraHeaders);
      }
    });
    await cdp.send('Network.enable');
    await cdp.send('Page.enable').catch(() => {});
    await delay(300);

    // One in-page socket drives both native rooms sequentially.
    const script = `(async () => {
      const out = {};
      const send = (ws, frame) => ws.send(JSON.stringify(frame));
      const arm = (ws, frame, label) => new Promise((resolve, reject) => {
        const frames = [];
        const timer = setTimeout(() => reject(new Error('turn timeout ' + label)), 90000);
        ws.onmessage = (ev) => {
          let f; try { f = JSON.parse(ev.data); } catch { return; }
          frames.push({ type: f.type, conversationId: f.conversationId, turnId: f.turnId, payload: f.payload });
          if (['turn.completed', 'turn.failed', 'turn.queued'].includes(f.type)) {
            clearTimeout(timer);
            resolve({ terminal: f, frames });
          }
        };
        ws.onerror = () => { clearTimeout(timer); reject(new Error('ws error ' + label)); };
        ws.onclose = (ev) => { clearTimeout(timer); reject(new Error('ws closed ' + ev.code + ' ' + label)); };
        send(ws, frame);
      });
      const ws = new WebSocket('ws://' + location.host + '/api/ws');
      await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
      out.A = await arm(ws, ${JSON.stringify(turnSend(MARKERS.nativeA))}, 'A');
      out.B = await arm(ws, ${JSON.stringify(turnSend(MARKERS.nativeB))}, 'B');
      ws.close();
      return out;
    })()`;
    const evaluated = await cdp.send('Runtime.evaluate', {
      expression: script, awaitPromise: true, returnByValue: true, timeout: 200000,
    });
    if (evaluated.exceptionDetails) {
      throw new Error(`page evaluate failed: ${JSON.stringify(evaluated.exceptionDetails).slice(0, 800)}`);
    }
    const value = evaluated.result?.value;
    evidence('renderer-turns.json', value);
    evidence('cdp-ws-events.json', cdpWsEvents);
    globalThis.__e2eTurns = value;

    // The token must appear on the /api/ws handshake — exactly once, 64-hex.
    // Never assert.equal on the secret: a failure message would print it.
    wsHandshakeHeaders = handshakes.find((h) => {
      const key = Object.keys(h).find((k) => k.toLowerCase() === 'x-nusashell-desktop-token');
      return key && /^[0-9a-f]{64}$/i.test(h[key]);
    });
    assert.ok(wsHandshakeHeaders, 'no /api/ws handshake carried a 64-hex desktop token header');
    const sent = Object.entries(wsHandshakeHeaders).find(([k]) => k.toLowerCase() === 'x-nusashell-desktop-token')[1];
    assert.ok(sent === spawnToken, 'handshake token differs from the spawned Core token');
  });

  const turns = globalThis.__e2eTurns;
  let convA;
  let convB;
  await checkAsync('both renderer turns minted distinct rooms', async () => {
    convA = turns?.A?.terminal?.conversationId || turns?.A?.frames?.find((f) => f.conversationId)?.conversationId;
    convB = turns?.B?.terminal?.conversationId || turns?.B?.frames?.find((f) => f.conversationId)?.conversationId;
    assert.ok(convA && convB && convA !== convB, `rooms not minted distinctly: A=${convA} B=${convB}`);
  });

  await checkAsync('native room A turn completed with PNG tool results', async () => {
    assert.equal(turns.A.terminal.type, 'turn.completed', JSON.stringify(turns.A.terminal.payload || turns.A.terminal).slice(0, 400));
    const nav = turns.A.frames.find((f) => f.type === 'turn.tool_call' && f.payload?.name === 'browser_navigate');
    const shot = turns.A.frames.find((f) => f.type === 'turn.tool_result' &&
      f.payload?.attachments?.some((a) => a.mediaType === 'image/png'));
    assert.ok(nav, 'no browser_navigate tool_call frame');
    assert.ok(shot, 'no image/png attachment on a tool_result — native screenshot missing');
    const uri = shot.payload.attachments.find((a) => a.mediaType === 'image/png').uri;
    assert.ok(uri?.startsWith('file://'), `attachment uri not a file: ${uri}`);
    const file = uri.slice('file://'.length);
    const info = verifyPNG(file);
    fs.copyFileSync(file, path.join(evidenceDir, 'native-a-screenshot.png'));
    console.log(`    PNG artifact ${info.width}x${info.height} (${info.bytes} bytes) -> evidence/native-a-screenshot.png`);
  });

  await checkAsync('native room B turn completed', async () => {
    assert.equal(turns.B.terminal.type, 'turn.completed', JSON.stringify(turns.B.terminal.payload || turns.B.terminal).slice(0, 400));
  });

  // Room isolation: each room's provider-bound tool results name only its
  // own fixture page — the snapshot text each room received is recorded
  // at the provider boundary. The deferred browser family must also have
  // reached the wire (tool_load activated it).
  await checkAsync('native rooms are isolated (tool results name their own page)', async () => {
    const toolTextsFor = (marker) => providerRequests
      .filter((r) => r.marker === marker)
      .map((r) => r.toolTexts)
      .join('\n');
    for (const marker of [MARKERS.nativeA, MARKERS.nativeB]) {
      const sawBrowserTools = providerRequests.some((r) => r.marker === marker &&
        r.toolNames.includes('browser_navigate'));
      assert.ok(sawBrowserTools, `${marker} never saw browser_navigate on the wire — tool_load failed?`);
    }
    const aText = toolTextsFor(MARKERS.nativeA);
    const bText = toolTextsFor(MARKERS.nativeB);
    assert.ok(aText.includes('ALPHA-111'), `room A snapshot lacks its marker:\n${aText.slice(0, 600)}`);
    assert.ok(!aText.includes('BETA-222'), 'room A saw room B page content');
    assert.ok(bText.includes('BETA-222'), `room B snapshot lacks its marker:\n${bText.slice(0, 600)}`);
    assert.ok(!bText.includes('ALPHA-111'), 'room B saw room A page content');
    for (const [conv, marker] of [[convA, 'ALPHA-111'], [convB, 'BETA-222']]) {
      const exp = await httpJSON(`${coreURL}/api/conversations/${conv}/export`);
      assert.equal(exp.status, 200, `export ${conv}: ${exp.status}`);
      evidence(`export-${conv}.json`, exp.body);
    }
  });

  // X11 capture: the native tabs are real Electron windows. They can open
  // behind the main window, and XGetImage on an occluded window reads
  // blank — raise each match, give the compositor a beat, and retry once.
  await checkAsync('native page visible in an Electron window (X11 capture)', async () => {
    const out = spawnSync('xdotool', ['search', '--onlyvisible', '--name', '^NusaShell Browser'],
      { encoding: 'utf8', env: { ...process.env, DISPLAY: displayName } });
    const ids = (out.stdout || '').trim().split('\n').filter(Boolean);
    assert.ok(ids.length >= 1, 'no visible "NusaShell Browser" window found');
    for (const [i, id] of ids.entries()) {
      const target = path.join(evidenceDir, `native-window-${i}.png`);
      let size = 0;
      for (let attempt = 0; attempt < 4 && size <= 1000; attempt++) {
        if (attempt > 0) await delay(700);
        spawnSync('xdotool', ['windowraise', id], { env: { ...process.env, DISPLAY: displayName } });
        await delay(300);
        const cap = spawnSync('magick', ['import', '-window', id, target],
          { encoding: 'utf8', env: { ...process.env, DISPLAY: displayName } });
        assert.equal(cap.status, 0, `magick import failed: ${cap.stderr}`);
        size = fs.statSync(target).size;
      }
      assert.ok(size > 1000, `capture ${target} suspiciously small (${size} bytes)`);
      console.log(`    captured ${target} (${size} bytes)`);
    }
  });

  // Plain web socket (no desktop header) on the same Core -> chromedp.
  await checkAsync('plain web socket room still uses chromedp', async () => {
    const ws = await wsConnect(`ws://127.0.0.1:${corePort}/api/ws`, {
      headers: { Origin: coreURL },
    });
    cleanup.push(() => ws.close());
    const { terminal, frames } = await runTurn(ws, turnSend(MARKERS.chromedp));
    ws.close();
    evidence('chromedp-turn.json', { terminal, frames });
    assert.equal(terminal.type, 'turn.completed', JSON.stringify(terminal.payload || terminal).slice(0, 400));
    const shot = frames.find((f) => f.type === 'turn.tool_result' && f.payload?.attachments?.length);
    assert.ok(shot, 'chromedp navigate produced no attachment');
    const types = shot.payload.attachments.map((a) => a.mediaType);
    assert.ok(types.every((t) => t !== 'image/png'), `chromedp room produced native PNG: ${types}`);
    assert.ok(types.includes('image/jpeg'), `expected chromedp jpeg attachment, got ${types}`);
  });

  // Wrong token -> 403 forbidden_client before upgrade.
  await checkAsync('wrong desktop token is refused 403 forbidden_client', async () => {
    const bad = '0'.repeat(64);
    let error;
    try {
      await wsConnect(`ws://127.0.0.1:${corePort}/api/ws`, {
        headers: { Origin: coreURL, 'X-NusaShell-Desktop-Token': bad },
      });
    } catch (e) { error = e; }
    assert.ok(error, 'wrong-token upgrade unexpectedly succeeded');
    assert.equal(error.status, 403, `expected 403, got ${error.status}`);
    assert.ok(String(error.body).includes('forbidden_client'), `body lacks forbidden_client: ${error.body?.slice(0, 200)}`);
  });

  // Token secrecy: the spawn token must not appear in the Electron log.
  await checkAsync('desktop token never reaches logs', async () => {
    const log = fs.readFileSync(path.join(evidenceDir, 'electron.log'), 'utf8');
    assert.ok(spawnToken, 'no spawn token captured');
    assert.ok(!log.includes(spawnToken), 'spawn token found in electron.log');
    assert.ok(!log.includes('NUSASHELL_NATIVE_BROWSER_TOKEN'), 'env var name leaked to log');
  });

  console.log('== phase C: scratch Core + test bridge (protocol-level + bridge death) ==');
  const bridgeToken = randomBytes(32).toString('hex');
  const bridge = await startFakeBridge(bridgeToken);
  cleanup.push(() => bridge.close());
  portB = await freePort();
  const coreURLB = `http://127.0.0.1:${portB}`;
  writeConfig(configB, portB, dataB);
  seedProvider(configB, homeB);

  const serveB = spawn(coreBin, ['serve', '--port', String(portB)], {
    env: {
      ...process.env,
      HOME: homeB,
      CONFIG_PATH: configB,
      NUSASHELL_NATIVE_BROWSER_ENDPOINT: bridge.url,
      NUSASHELL_NATIVE_BROWSER_TOKEN: bridgeToken,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  cleanup.push(() => stopProc(serveB, 'scratch serve'));
  const serveBLog = [];
  serveB.stdout.on('data', (c) => serveBLog.push(c));
  serveB.stderr.on('data', (c) => serveBLog.push(c));
  cleanup.push(() => evidence('serve-b.log', Buffer.concat(serveBLog).toString('utf8')));

  await checkAsync('scratch Core with test bridge answers health', async () => {
    await waitFor('scratch core health', async () => {
      const r = await httpJSON(`${coreURLB}/api/health`).catch(() => null);
      return r?.status === 200 && r.body?.status === 'ok';
    }, 30000);
  });

  const convIDs = {};
  const wsB = await wsConnect(`ws://127.0.0.1:${portB}/api/ws`, {
    headers: { Origin: coreURLB, 'X-NusaShell-Desktop-Token': bridgeToken },
  });
  cleanup.push(() => wsB.close());

  for (const [key, marker] of [[MARKERS.bridgeA, 'A'], [MARKERS.bridgeB, 'B']]) {
    await checkAsync(`desktop-admitted ${marker} room binds native via test bridge`, async () => {
      const { terminal, frames } = await runTurn(wsB, turnSend(key));
      convIDs[marker] = terminal.conversationId ||
        frames.find((f) => f.conversationId)?.conversationId;
      evidence(`bridge-${marker}-turn.json`, { terminal, frames });
      assert.equal(terminal.type, 'turn.completed', JSON.stringify(terminal.payload || terminal).slice(0, 400));
      const nav = frames.find((f) => f.type === 'turn.tool_call' && f.payload?.name === 'browser_navigate');
      assert.ok(nav, 'no browser_navigate tool_call');
      const res = frames.find((f) => f.type === 'turn.tool_result' && !f.payload?.failed);
      assert.ok(res, 'navigate tool_result missing or failed');
      assert.ok(convIDs[marker], 'no conversationId on frames');
    });
  }

  await checkAsync('bridge saw each room under its own roomId (isolation)', async () => {
    const opens = bridge.calls.filter((c) => c.name === 'native_browser_open');
    const roomA = opens.find((c) => c.roomId === convIDs.A);
    const roomB = opens.find((c) => c.roomId === convIDs.B);
    assert.ok(roomA && roomB, `bridge open calls lack room ids: ${JSON.stringify(opens)}`);
    assert.notEqual(roomA.roomId, roomB.roomId);
    // No call ever crossed rooms: every call's roomId is one of the two.
    for (const c of bridge.calls) {
      assert.ok([convIDs.A, convIDs.B].includes(c.roomId), `foreign roomId reached bridge: ${c.roomId}`);
    }
    evidence('bridge-calls.json', bridge.calls);
  });

  // Bridge death: every native call must fail with the fixed 503 — the
  // room must never silently fall back to chromedp.
  await checkAsync('bridge death yields fixed 503 unavailable, no chromedp fallback', async () => {
    bridge.close();
    await delay(400);
    const { terminal, frames } = await runTurn(wsB, turnSend(MARKERS.bridgeDead));
    wsB.close();
    evidence('bridge-dead-turn.json', { terminal, frames });
    assert.equal(terminal.type, 'turn.completed', `turn did not complete: ${JSON.stringify(terminal.payload || terminal).slice(0, 400)}`);
    // tool_load legitimately succeeds without the bridge — only the
    // browser_* calls must fail. Correlate callId → tool name first.
    const callNames = new Map(
      frames.filter((f) => f.type === 'turn.tool_call')
        .map((f) => [f.payload?.callId, f.payload?.name]));
    const browserResults = frames.filter((f) => f.type === 'turn.tool_result' &&
      String(callNames.get(f.payload?.callId) || '').startsWith('browser_'));
    assert.ok(browserResults.length > 0, 'no browser_* tool_result frames for dead-bridge turn');
    assert.ok(browserResults.every((f) => f.payload?.failed === true),
      `a browser tool_result succeeded after bridge death — chromedp fallback? ${JSON.stringify(browserResults.map((r) => r.payload))}`);
    // The fixed message reaches the provider as the tool error text.
    await waitFor('dead-bridge tool error in provider log', () =>
      providerRequests.some((r) => r.toolTexts.includes('desktop browser preview is unavailable')), 15000);
  });

  evidence('provider-requests.json', providerRequests);
  evidence('summary.json', { results, scratch });

  const failedChecks = results.filter((r) => !r.ok);
  console.log(`\n== ${results.length - failedChecks.length}/${results.length} checks passed ==`);
  if (failedChecks.length) {
    failed = true;
    for (const f of failedChecks) console.log(`  FAIL ${f.name}: ${f.error}`);
  }
} catch (error) {
  failed = true;
  console.error(`e2e aborted: ${error?.stack || error}`);
} finally {
  for (const fn of cleanup.reverse()) {
    try { await fn(); } catch {}
  }
  // Sweep any Core left behind by a crashed Electron — exact PIDs only.
  for (const port of [corePort, portB]) {
    const pid = findServePID(port);
    if (pid) {
      try { process.kill(pid, 'SIGTERM'); } catch {}
      await delay(1500);
      try { process.kill(pid, 0); process.kill(pid, 'SIGKILL'); } catch {}
    }
  }
  if (xvfb) { try { xvfb.kill('SIGTERM'); } catch {} }
  evidence('provider-requests.json', providerRequests);
  evidence('summary.json', { results, scratch, failed });
  // Token hygiene: once the spawn secret is known, no evidence file —
  // logs, captures, turn dumps, provider requests, the summary itself —
  // may contain it. The sweep runs after every evidence write; the only
  // content the rewritten summary adds afterwards is this check's own
  // name and any offending filenames, never a header value.
  if (spawnToken) {
    const needle = Buffer.from(spawnToken, 'utf8');
    const leaks = [];
    for (const f of fs.readdirSync(evidenceDir)) {
      const p = path.join(evidenceDir, f);
      try {
        if (fs.statSync(p).isFile() && fs.readFileSync(p).includes(needle)) leaks.push(f);
      } catch { /* unreadable file cannot leak through this check */ }
    }
    const ok = leaks.length === 0;
    results.push({ name: 'spawn token absent from all evidence files', ok,
      ...(ok ? {} : { error: `token value found in: ${leaks.join(', ')}` }) });
    console.log(`  ${ok ? 'ok ' : 'FAIL'}  spawn token absent from all evidence files${ok ? '' : `: ${leaks.join(', ')}`}`);
    if (!ok) failed = true;
    evidence('summary.json', { results, scratch, failed });
  }
  if (keep) {
    console.log(`evidence kept at ${evidenceDir}`);
  } else {
    // Keep evidence on failure for debugging; drop on success.
    const anyFail = results.some((r) => !r.ok) || failed;
    if (anyFail) {
      console.log(`evidence kept at ${evidenceDir} (failures present)`);
    } else {
      fs.rmSync(scratch, { recursive: true, force: true });
      console.log('scratch removed (pass --keep to retain evidence)');
    }
  }
}

process.exit(failed ? 1 : 0);
