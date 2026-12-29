// Real Electron + Core end-to-end for ticket #296: an INDEPENDENT Core
// (started by this harness, never by Electron) plus the real Electron
// shell attaching to it. The shell runs one native browser bridge per
// run and keeps a lease on the Core through PUT/DELETE
// /api/desktop/browser-bridge; every room's browser calls — chromedp
// rooms included — ride the native bridge while the lease lives, and
// fall back to chromedp only after the lease is released or expires.
//
// Checks C1-C14: Core health and pid stability, attach-without-spawn,
// the registration heartbeat, the credential file, the bridge route's
// auth and handshake failures, native navigation/status for two rooms,
// a native PNG screenshot, shared room state, Core restart
// re-registration, graceful-quit release, crash TTL expiry, and secret
// hygiene.
//
// Isolation: the Core's storage lease refuses tmpfs and non-certified
// filesystems, so the runtime scratch (storage dir) lives on the ext4 home
// disk while HOME/XDG_DATA_HOME/evidence live under the isolated run root.
// Core and Electron share HOME and XDG_DATA_HOME so they share the
// credential file exactly like a real install. Only the exact PIDs this
// script spawns are signalled; no owner server is contacted.
//
// Usage:
//   xvfb-run -a -s '-screen 0 1600x1080x24' \
//     node tests/desktop-native-e2e.mjs [--electron /path/to/electron] [--core /path/to/nusashell] [--keep] [--only <prefix>]
//
// The script starts its own Xvfb when DISPLAY is unset. ELECTRON_PATH or
// --electron selects the binary; the default is
// node_modules/electron/dist/electron. --core names a prebuilt Core
// binary and skips the go build — the default builds ./cmd/nusashell
// into the run root. Evidence lands in
// /tmp/opusflash/e2e-<timestamp>/ and the ext4 scratch is removed at the
// end unless --keep/NUSASHELL_E2E_KEEP=1.

import assert from 'node:assert/strict';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

import { getFreePort } from '../src/runtime.cjs';

const electronRoot = path.resolve(import.meta.dirname, '..');
const repoRoot = path.resolve(electronRoot, '..');

// ---------- args ----------

const args = process.argv.slice(2);
const flag = (name) => args.includes(name);
const opt = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};
const keep = flag('--keep') || process.env.NUSASHELL_E2E_KEEP === '1';
const onlyPrefix = opt('--only') || '';
const setupChecks = new Set([
  'C1 Core answers /api/health ok on the scratch port',
  'C2 Electron attached: exactly one nusashell serve, pid unchanged',
  'C3 registration heartbeat logged exactly once within 10s',
  'C4 credential file exists, mode 0600, 64-hex',
  'rooms A and B minted through turn.send',
]);
const shouldRunCheck = (name) => !onlyPrefix || setupChecks.has(name) || name.startsWith(onlyPrefix);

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

const stamp = new Date().toISOString().replace(/[:.]/g, '-');
const e2eRoot = process.env.NUSASHELL_E2E_ROOT || '/tmp/opusflash';
const runRoot = path.join(e2eRoot, `e2e-${stamp}`);
const evidenceDir = path.join(runRoot, 'evidence');
fs.mkdirSync(evidenceDir, { recursive: true });

const home = path.join(runRoot, 'home');
const xdg = path.join(runRoot, 'xdg');
const configPath = path.join(runRoot, 'config.json');
const userData = path.join(runRoot, 'userdata');
for (const dir of [home, xdg, userData]) fs.mkdirSync(dir, { recursive: true });

// The storage lease certifies ext4/xfs/btrfs/f2fs only — tmpfs (/tmp)
// and the repo's ntfs mount are both refused, so the storage scratch
// goes on the ext4 home filesystem.
const realHome = process.env.HOME || '/tmp';
const diskRoot = path.join(realHome, '.local', 'share', `nusashell-296-e2e-${Date.now().toString(36)}-${randomUUID().slice(0, 6)}`);
const storageDir = path.join(diskRoot, 'storage');
const wsDir = path.join(diskRoot, 'ws');
fs.mkdirSync(storageDir, { recursive: true });
fs.mkdirSync(wsDir, { recursive: true });

const keyFile = path.join(xdg, 'nusashell', 'desktop-bridge.key');
// --core names a prebuilt Core; otherwise the run builds one into
// e2eRoot. Either way coreBin is what startCore spawns.
const coreBin = opt('--core') ? path.resolve(opt('--core')) : path.join(e2eRoot, 'nusashell');

console.log(`evidence: ${evidenceDir}`);
console.log(`scratch:  ${diskRoot} (storage; ext4)`);
console.log(`runtime:  ${runRoot} (HOME/XDG/evidence)`);

// ---------- results ----------

const results = [];
function record(name, status, detail = '') {
  results.push({ name, status, detail });
  console.log(`${status === 'PASS' ? '  ok  ' : status === 'FAIL' ? 'FAIL  ' : 'ENV   '} ${name}${detail ? ` — ${detail}` : ''}`);
}
async function check(name, fn) {
  if (!shouldRunCheck(name)) return;
  try {
    const detail = await fn();
    record(name, 'PASS', typeof detail === 'string' ? detail : '');
  } catch (error) {
    record(name, 'FAIL', String(error?.message || error).slice(0, 500));
  }
}
function checkEnv(name, missing, fn) {
  if (!shouldRunCheck(name)) return Promise.resolve();
  if (missing) {
    record(name, 'FAILED-ENVIRONMENT', missing);
    return Promise.resolve();
  }
  return check(name, fn);
}
function evidence(name, data) {
  const file = path.join(evidenceDir, name);
  fs.writeFileSync(file, typeof data === 'string' ? data : JSON.stringify(data, null, 2));
  return file;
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
  return { status: res.status, body, headers: res.headers, text };
};

// ---------- minimal WebSocket client (no dependencies) ----------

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
  let buf = Buffer.alloc(0);
  let fragments = [];
  let closed = false;

  const emit = (kind, value) => {
    for (const fn of listeners[kind]) fn(value);
  };
  const deliver = (opcode, payload) => {
    if (opcode === 0x1 || opcode === 0x0) {
      fragments.push(payload);
      if (!payload.fin) return;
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
    send: (obj) => socket.write(encodeFrame(0x1, JSON.stringify(obj))),
    close: () => { try { socket.write(encodeFrame(0x8, Buffer.alloc(0))); } catch {} socket.end(); },
    on: (kind, fn) => listeners[kind].push(fn),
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

// mintRoom creates a real room through the Core's own route — a
// turn.send with conversationId null over /api/ws — and returns its id.
const mintedRooms = [];
async function mintRoom(coreURL, corePort, providerId, modelId, wsDir) {
  const ws = await wsConnect(`ws://127.0.0.1:${corePort}/api/ws`, {
    headers: { Origin: coreURL },
  });
  try {
    const pending = ws.waitTerminal(60000);
    ws.send({
      type: 'turn.send',
      requestId: `e2e-${randomUUID().slice(0, 8)}`,
      conversationId: null,
      payload: { providerId, modelId, content: 'e2e room mint', workspace: wsDir },
    });
    const { terminal, frames } = await pending;
    const convID = terminal.conversationId ||
      frames.find((f) => f.conversationId)?.conversationId;
    assert.ok(convID, `no conversationId minted: ${JSON.stringify(terminal).slice(0, 300)}`);
    mintedRooms.push(convID);
    return { convID, terminalType: terminal.type };
  } finally {
    ws.close();
  }
}

// ---------- fixtures ----------

let fixtureServer;
let fixtureOrigin;
let authBOrigin;
const authServers = [];
const authHits = [];
const fixtureLog = [];
const p392Posts = [];
let p392AuthOrigin = '';
const FIXTURE_TITLES = { '/one': 'E2E Fixture One', '/two': 'E2E Fixture Two' };

// P366 HTTP-auth page: 401 + WWW-Authenticate until the right Basic
// credentials arrive, then the signed-in page. The credential is a
// fixture constant, not a secret.
function authPage(req, res) {
  const want = 'Basic ' + Buffer.from('e2e:e2e-pass').toString('base64');
  if (req.headers.authorization === want) {
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>E2E Auth OK</title></head><body><h1>E2E Auth OK</h1></body></html>`);
  } else {
    res.writeHead(401, { 'WWW-Authenticate': 'Basic realm="e2e"', 'Content-Type': 'text/html; charset=utf-8' }).end('auth required');
  }
}

// startAuthServer answers the P366 sign-in page on its own origin.
// Chromium reuses HTTP auth credentials across paths and realms on one
// origin, so every check that must see a prompt gets a fresh port.
function startAuthServer() {
  const srv = http.createServer((req, res) => {
    authHits.push({ ts: Date.now(), path: req.url?.split('?')[0] || '', auth: !!req.headers.authorization });
    authPage(req, res);
  });
  authServers.push(srv);
  return new Promise((resolve) => {
    srv.listen(0, '127.0.0.1', () => {
      resolve(`http://127.0.0.1:${srv.address().port}`);
    });
  });
}

function startFixture() {
  fixtureServer = http.createServer((req, res) => {
    const pathname = req.url?.split('?')[0];
    const title = FIXTURE_TITLES[pathname];
    fixtureLog.push({
      ts: Date.now(), method: req.method, path: pathname,
      ua: req.headers['user-agent'] || '',
    });
    fs.appendFileSync(path.join(evidenceDir, 'fixture-requests.log'),
      `${new Date().toISOString()} ${req.method} ${req.url} ua=${req.headers['user-agent'] || '-'}\n`);
    if (pathname?.startsWith('/p392-')) {
      const pages = {
        '/p392-target': ['P392 Target', '<h1 id="p392-target">P392 target page</h1>'],
        '/p392-close': ['P392 Closing popup', '<script>window.opener.document.title="P392 opener restored";window.close();</script>'],
        '/p392-one': ['P392 First popup', '<h1>P392 first popup</h1>'],
        '/p392-two': ['P392 Second popup', '<h1>P392 second popup</h1>'],
        '/p392-ctrl-target': ['P392 Ctrl target', '<h1>P392 Ctrl target</h1>'],
        '/p392-mobile-popup': ['P392 Mobile popup', '<h1 id="width"></h1><script>document.querySelector("#width").textContent=innerWidth;</script>'],
        '/p392-alert': ['P392 Alert pending', '<script>alert("p392 popup alert");document.title="P392 Alert passed";</script><h1>Alert dismissed</h1>'],
        '/p392-limit-target': ['P392 Limit target', '<h1>P392 limit target</h1>'],
      };
      const [pageTitle, content] = pages[pathname] || [];
      if (pathname === '/p392-form') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 POST form</title></head><body><form method="post" action="/p392-post" target="_blank"><input name="field" value="p392-form-value"><button id="p392-submit">Submit</button></form></body></html>`);
        return;
      }
      if (pathname === '/p392-post' && req.method === 'POST') {
        const chunks = [];
        req.on('data', (c) => chunks.push(c));
        req.on('end', () => {
          const body = Buffer.concat(chunks).toString('utf8');
          p392Posts.push({ ts: Date.now(), body, ua: req.headers['user-agent'] || '' });
          res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 POST answer</title></head><body><h1 id="answer">${body}</h1></body></html>`);
        });
        return;
      }
      if (pathname === '/p392-blank-link' || pathname === '/p392-agent-link' || pathname === '/p392-limit') {
        const label = pathname === '/p392-limit' ? 'Limit popup link' : 'Open target';
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Link opener</title><style>body{margin:0;height:100vh;display:flex;align-items:center;justify-content:center}</style></head><body><a id="p392-link" href="/p392-target" target="_blank">${label}</a></body></html>`);
        return;
      }
      if (pathname === '/p392-window') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Opener</title></head><body><button id="p392-open" onclick="window.open('/p392-close')">Open then close</button></body></html>`);
        return;
      }
      if (pathname === '/p392-double') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Double</title></head><body><button id="p392-open" onclick="window.open('/p392-one');window.open('/p392-two')">Open twice</button></body></html>`);
        return;
      }
      if (pathname === '/p392-ctrl') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Ctrl opener</title></head><body><a id="p392-link" href="/p392-ctrl-target">Ctrl this link</a></body></html>`);
        return;
      }
      if (pathname === '/p392-auto') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Auto popup</title><script>window.addEventListener('load',()=>window.open('/p392-target'));</script></head><body><button id="p392-input">Input without popup</button></body></html>`);
        return;
      }
      if (pathname === '/p392-auth-link') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Auth link</title></head><body><a id="p392-link" href="${p392AuthOrigin}/auth" target="_blank">Open sign in</a></body></html>`);
        return;
      }
      if (pathname === '/p392-mobile') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Mobile opener</title></head><body><button id="p392-open" onclick="window.open('/p392-mobile-popup')">Open mobile popup</button></body></html>`);
        return;
      }
      if (pathname === '/p392-alert-opener') {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><title>P392 Alert opener</title></head><body><button id="p392-open" onclick="window.open('/p392-alert')">Open alert popup</button></body></html>`);
        return;
      }
      if (pageTitle) {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${pageTitle}</title></head><body>${content}</body></html>`);
        return;
      }
    }
    // Header-rule probe: /hdr sets >1600 chars of cookies and fetches
    // /hdr-echo with a 3000-char header; /hdr-echo reports exactly what
    // the request carried so the check can prove nothing was cut.
    if (pathname === '/hdr-echo') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        cookie: req.headers.cookie || '',
        big: (req.headers['x-big'] || '').length,
        rule: req.headers['x-e2e-rule'] || '',
      }));
      return;
    }
    if (pathname === '/hdr') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>E2E Header Rules</title></head><body><h1>E2E Header Rules</h1><script>
document.cookie = 'hc1=' + 'a'.repeat(900) + ';path=/';
document.cookie = 'hc2=' + 'b'.repeat(800) + ';path=/';
const docCookie = document.cookie;
fetch('/hdr-echo', { headers: { 'X-Big': 'c'.repeat(3000) } })
  .then((r) => r.json().then((seen) => ({ seen, resp: r.headers.get('x-e2e-resp'), docCookie })))
  .then((v) => { window.__hdr = v; })
  .catch((e) => { window.__hdr = { error: String(e) }; });
</script></body></html>`);
      return;
    }
    if (title) {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
        .end(`<!doctype html><html><head><meta charset="utf-8"><title>${title}</title></head><body><h1>${title}</h1></body></html>`);
      return;
    }
    // P1 control pages: /ctl links to /ctl-b; both carry the same probe
    // elements — a marker button, a form, a reveal button for the
    // wait-for-text check. /slow holds its response so a stop lands
    // mid-load.
    if (pathname === '/ctl' || pathname === '/ctl-b') {
      const other = pathname === '/ctl' ? '/ctl-b' : '/ctl';
      const title = pathname === '/ctl' ? 'E2E Control' : 'E2E Control B';
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>${title}</title></head><body>
<h1>${title}</h1>
<a id="navlink" href="${other}">Go ${other === '/ctl' ? 'back' : 'on'}</a>
<a id="slowlink" href="/slow">Slow</a>
<button id="mark" type="button">Mark</button><span id="marker">0</span>
<form id="f"><input id="in" name="q" type="text"><button id="go" type="submit">Go</button></form>
<p id="submitted"></p>
<button id="reveal" type="button">Reveal</button><p id="waitext" hidden>wait-marker-ready</p>
<script>
let marks = 0;
document.getElementById('mark').addEventListener('click', () => {
  marks += 1;
  document.getElementById('marker').textContent = String(marks);
});
document.getElementById('f').addEventListener('submit', (e) => {
  e.preventDefault();
  document.getElementById('submitted').textContent = 'submitted:' + document.getElementById('in').value;
});
document.getElementById('reveal').addEventListener('click', () => {
  setTimeout(() => { document.getElementById('waitext').hidden = false; }, 600);
});
</script></body></html>`);
      return;
    }
    // P1 scale probe: pointer coordinates and wheel distance are recorded
    // by the page itself so device fitting cannot hide a missed target.
    if (pathname === '/scaled') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>E2E Scaled Input</title><style>body{margin:0;height:3200px}#scaled-target{position:absolute;left:85px;top:65px;width:80px;height:50px}</style></head><body>
<button id="scaled-target" type="button">Scale target</button>
<i style="position:fixed;right:0;bottom:0;width:60px;height:60px;background:#f0f"></i>
<script>
window.lastScaledClick = null; window.lastScaledMove = null;
const target = document.getElementById('scaled-target');
target.addEventListener('click', (e) => { window.lastScaledClick = { x: e.clientX, y: e.clientY }; });
target.addEventListener('mousemove', (e) => { window.lastScaledMove = { x: e.clientX, y: e.clientY }; });
</script></body></html>`);
      return;
    }
    // P4a login page: a real form whose submit handler stays on the
    // page — the login tap reports on submit without a navigation, and
    // autofill fills the inputs in place. name="username" +
    // autocomplete="username" match both the tap's and the fill
    // locator's username selectors.
    if (pathname === '/login') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>E2E Login</title></head><body>
<h1>E2E Login</h1>
<form id="lf">
<input id="lu" name="username" type="text" autocomplete="username">
<input id="lp" name="password" type="password" autocomplete="current-password">
<button id="lgo" type="submit">Sign in</button>
</form>
<p id="lmsg"></p>
<script>
document.getElementById('lf').addEventListener('submit', (e) => {
  e.preventDefault();
  document.getElementById('lmsg').textContent = 'login-ok';
});
</script></body></html>`);
      return;
    }
    // P327 annotate page: 3200px tall so a scroll to 1500 leaves #target
    // mid-viewport; #clicks counts the clicks the page actually sees —
    // the picker must keep it at 0.
    if (pathname === '/tall') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(`<!doctype html><html><head><meta charset="utf-8"><title>E2E Tall</title><style>body{margin:0}</style></head><body>
<div style="height:3200px;position:relative">
<span id="clicks">0</span>
<button id="target" type="button" style="position:absolute;left:100px;top:1700px;width:200px;height:40px">Target</button>
</div>
<script>
let clicks = 0;
document.getElementById('target').addEventListener('click', () => {
  clicks += 1;
  document.getElementById('clicks').textContent = String(clicks);
});
</script></body></html>`);
      return;
    }
    if (pathname === '/auth') {
      authPage(req, res);
      return;
    }
    if (pathname === '/slow') {
      // Commit the navigation, then stall the body: the page is loading
      // (did-start-loading fired, did-stop-loading has not) while the
      // renderer already has a document — the case stop exists for.
      try {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
        res.write(`<!doctype html><html><head><meta charset="utf-8"><title>Slow Page</title></head><body><h1>Slow Page</h1><p>body pending</p>`);
        setTimeout(() => {
          if (res.destroyed || req.socket.destroyed) return;
          try { res.end('</body></html>'); } catch { /* client stopped the load */ }
        }, 5000);
      } catch { /* client stopped the load */ }
      return;
    }
    res.writeHead(404).end('not found');
  });
  return new Promise((resolve) => {
    fixtureServer.listen(0, '127.0.0.1', () => {
      fixtureOrigin = `http://127.0.0.1:${fixtureServer.address().port}`;
      // A second origin for the same auth page: the credential P366a
      // answered does not carry over, so the panel-open check prompts.
      startAuthServer().then((origin2) => {
        authBOrigin = origin2;
        resolve(fixtureOrigin);
      });
    });
  });
}

// The newest fixture hit for a path at-or-after `since` (ms epoch).
function fixtureHit(pathname, since = 0) {
  const hits = fixtureLog.filter((e) => e.path === pathname && e.ts >= since);
  return hits.length ? hits[hits.length - 1] : null;
}
function fixtureHits(pathname, since = 0) {
  return fixtureLog.filter((e) => e.path === pathname && e.ts >= since);
}

// Browser identification from the fixture User-Agent. The native
// browser's UA carries "Electron/"; chromedp's headless Chrome sends
// the regular Chrome UA — Chrome 132+ dropped the "HeadlessChrome"
// token, so chromedp is a Chrome UA without "Electron/".
const isNativeUA = (ua) => ua.includes('Electron/');
const isChromedpUA = (ua) => ua.includes('Chrome/') && !ua.includes('Electron/');

let providerServer;
let providerOrigin;
// providerRequests records every completion request body with its
// arrival time — the P366 agent-path checks find the browser_navigate
// tool call and its result in the traffic this way.
const providerRequests = [];
function startProvider() {
  providerServer = http.createServer((req, res) => {
    if (req.method !== 'POST') { res.writeHead(405).end(); return; }
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const raw = Buffer.concat(chunks).toString('utf8');
      fs.appendFileSync(path.join(evidenceDir, 'provider-requests.log'),
        `${new Date().toISOString()} POST ${req.url}\n`);
      providerRequests.push({ ts: Date.now(), body: raw });
      // E2E-NAV, E2E-CLICK, E2E-INIT and E2E-SNAPSHOT exercise the
      // corresponding agent tools through a real Core turn; after the
      // tool result comes back, the mock closes with "e2e ok".
      let toolName = '';
      let toolArgs = {};
      try {
        const messages = JSON.parse(raw).messages || [];
        let lastUser = -1;
        for (let i = messages.length - 1; i >= 0; i--) {
          if (messages[i]?.role === 'user') { lastUser = i; break; }
        }
        const toolResultAfterUser = messages.slice(lastUser + 1).some((m) => m?.role === 'tool');
        if (lastUser >= 0 && !toolResultAfterUser) {
          const user = messages[lastUser];
          const text = typeof user?.content === 'string' ? user.content : JSON.stringify(user?.content || '');
          const nav = text.match(/E2E-NAV\s+(\S+)/);
          const click = text.match(/E2E-CLICK\s+([\d.]+)\s+([\d.]+)/);
          if (nav) { toolName = 'browser_navigate'; toolArgs = { url: nav[1] }; }
          else if (click) { toolName = 'browser_click'; toolArgs = { x: Number(click[1]), y: Number(click[2]), button: 'left' }; }
          else if (/E2E-INIT/.test(text)) {
            toolName = 'browser_add_init_script';
            toolArgs = { source: 'window.__p392Init = "ready";', id: 'p392-popup-init', runImmediately: true };
          } else if (/E2E-SNAPSHOT/.test(text)) { toolName = 'browser_snapshot'; }
        }
      } catch { /* an unparseable body still gets the canned reply */ }
      const message = toolName
        ? { role: 'assistant', tool_calls: [{
            id: `call_${randomUUID().slice(0, 8)}`, type: 'function',
            function: { name: toolName, arguments: JSON.stringify(toolArgs) },
          }] }
        : { role: 'assistant', content: 'e2e ok' };
      const body = JSON.stringify({
        id: 'chatcmpl-e2e', object: 'chat.completion', created: 0, model: 'm1',
        choices: [{ index: 0, message, finish_reason: toolName ? 'tool_calls' : 'stop' }],
        usage: { prompt_tokens: 5, completion_tokens: 2, total_tokens: 7 },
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

// ---------- process helpers ----------

function findServePIDs(port) {
  const pids = [];
  for (const dir of fs.readdirSync('/proc')) {
    if (!/^\d+$/.test(dir)) continue;
    try {
      const raw = fs.readFileSync(`/proc/${dir}/cmdline`, 'utf8');
      const parts = raw.split('\0').filter(Boolean);
      const pi = parts.indexOf('--port');
      if (parts[0]?.endsWith('nusashell') && parts.includes('serve') && pi >= 0 && parts[pi + 1] === String(port)) {
        pids.push(Number(dir));
      }
    } catch { /* process gone */ }
  }
  return pids;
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

// ---------- Core lifecycle ----------

function writeConfig(file, port, storage) {
  fs.writeFileSync(file, JSON.stringify({
    server: { port, bind: '127.0.0.1', auth: 'off' },
    storage: { dir: storage },
  }, null, 2), { mode: 0o600 });
}

function run(bin, argv, env, cwd) {
  const res = spawnSync(bin, argv, { env, cwd, encoding: 'utf8', timeout: 60000 });
  if (res.status !== 0) {
    throw new Error(`${bin} ${argv.join(' ')} failed (${res.status}):\n${res.stdout}\n${res.stderr}`);
  }
  return res.stdout;
}

function coreEnv() {
  const env = {
    ...process.env,
    HOME: home,
    XDG_DATA_HOME: xdg,
    CONFIG_PATH: configPath,
    NUSASHELL_WEB_DIR: path.join(repoRoot, 'web'),
  };
  for (const name of [
    'NUSASHELL_ELECTRON_URL', 'NUSASHELL_ELECTRON_BACKEND', 'NUSASHELL_ELECTRON_CORE_PORT',
    'NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN', 'NUSASHELL_ELECTRON_USER_DATA',
    'NUSASHELL_NATIVE_BROWSER_ENDPOINT', 'NUSASHELL_NATIVE_BROWSER_TOKEN',
  ]) delete env[name];
  return env;
}

function seedProvider() {
  run(coreBin, ['provider', 'add', 'gw-e2e',
    '--style', 'completion', '--endpoint', providerOrigin,
    '--model', 'm1', '--name', 'e2e', '--no-stream', '--key', 'e2e-key'],
  { ...process.env, HOME: home, XDG_DATA_HOME: xdg, CONFIG_PATH: configPath }, runRoot);
}

async function startCore(port, logName) {
  const logFd = fs.openSync(path.join(evidenceDir, logName), 'a');
  const child = spawn(coreBin, ['serve', '--port', String(port)], {
    env: coreEnv(), stdio: ['ignore', logFd, logFd],
  });
  child.once('exit', () => { try { fs.closeSync(logFd); } catch {} });
  return child;
}

async function waitCoreHealth(coreURL, timeoutMs = 45000) {
  await waitFor('core health', async () => {
    const r = await httpJSON(`${coreURL}/api/health`).catch(() => null);
    return r?.status === 200 && r.body?.status === 'ok';
  }, timeoutMs);
}

// ---------- Electron lifecycle ----------

// The dev override makes this run's bridge token known to the harness so
// C8 can call the same native_browser_screenshot the Core would call.
const bridgeTokenOverride = randomBytes(32).toString('hex');

function electronEnv(corePort) {
  const env = {
    ...process.env,
    HOME: home,
    XDG_DATA_HOME: xdg,
    CONFIG_PATH: configPath,
    DISPLAY: display,
    NUSASHELL_WEB_DIR: path.join(repoRoot, 'web'),
    NUSASHELL_ELECTRON_CORE_PORT: String(corePort),
    NUSASHELL_ELECTRON_USER_DATA: userData,
    NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN: bridgeTokenOverride,
  };
  delete env.NUSASHELL_ELECTRON_URL;
  delete env.NUSASHELL_ELECTRON_BACKEND;
  return env;
}

async function startElectron(corePort, logName) {
  const logFd = fs.openSync(path.join(evidenceDir, logName), 'w');
  // --remote-debugging-port=0 gives the harness a DevTools endpoint so
  // C11 can ask Chromium to shut down (Browser.close) — the graceful
  // quit path — because bare Xvfb has no window manager to deliver a
  // real window-close request.
  const child = spawn(ELECTRON, ['--no-sandbox', '--remote-debugging-port=0', electronRoot], {
    env: electronEnv(corePort), stdio: ['ignore', logFd, logFd],
  });
  child.once('exit', () => { try { fs.closeSync(logFd); } catch {} });
  return child;
}

function electronLogText(logName) {
  try { return fs.readFileSync(path.join(evidenceDir, logName), 'utf8'); } catch { return ''; }
}
function registeredCount(logName) {
  return (electronLogText(logName).match(/desktop browser bridge registered with the running NusaShell Core/g) || []).length;
}
function unreachableCount(logName) {
  return (electronLogText(logName).match(/is not reachable for the desktop browser bridge/g) || []).length;
}

// ---------- Core browser routes ----------

let coreURL = '';
let corePort = 0;
const coreOrigin = () => `http://127.0.0.1:${corePort}`;

function apiHeaders(extra = {}) {
  return { 'Content-Type': 'application/json', Origin: coreOrigin(), ...extra };
}
// The bridge route is the one unsafe path whose Origin rule is waived
// for a missing Origin — Electron's main process sends none, so the
// harness proves the same wire shape here.
function bridgeHeaders(extra = {}) {
  return { 'Content-Type': 'application/json', ...extra };
}

async function browserOpen(convID, url) {
  return httpJSON(`${coreOrigin()}/api/conversations/${convID}/browser`, {
    method: 'POST', headers: apiHeaders(), body: JSON.stringify({ url }),
  });
}
async function browserStatus(convID) {
  return httpJSON(`${coreOrigin()}/api/conversations/${convID}/browser`, { headers: apiHeaders() });
}
async function waitTitle(convID, title, timeoutMs = 15000) {
  return waitFor(`title ${title}`, async () => {
    const r = await browserStatus(convID).catch(() => null);
    return r?.status === 200 && r.body?.open === true && r.body?.page?.title === title
      ? r.body.page : false;
  }, timeoutMs, 250);
}

// navigate posts a browser open/navigate and returns the raw response —
// callers decide whether a non-200 is meaningful (dead-bridge 503s are
// expected while a killed bridge's lease is still live).
async function navigate(convID, url) {
  const r = await browserOpen(convID, url);
  evidence(`nav-${convID}-${Date.now()}.json`, { url, status: r.status, body: r.body });
  return r;
}

// navigateBounded is navigate with a hard client-side bound: the parked
// sign-in case must answer fast, and a hung call reports status 0 with
// the abort text instead of waiting out the bridge's own timeout.
async function navigateBounded(convID, url, ms = 20000) {
  const t0 = Date.now();
  try {
    const r = await httpJSON(`${coreOrigin()}/api/conversations/${convID}/browser`, {
      method: 'POST', headers: apiHeaders(),
      body: JSON.stringify({ url }), signal: AbortSignal.timeout(ms),
    });
    evidence(`nav-bounded-${convID}-${Date.now()}.json`, { url, ms: Date.now() - t0, status: r.status, body: r.body });
    return { ...r, ms: Date.now() - t0 };
  } catch (error) {
    const r = { status: 0, body: { clientAbort: String(error?.message || error) }, ms: Date.now() - t0 };
    evidence(`nav-bounded-${convID}-${Date.now()}.json`, { url, ms: r.ms, status: 0, body: r.body });
    return r;
  }
}

// ---------- bridge MCP (the call the Core itself makes) ----------

// bridgeMcpResult is bridgeMcp without the isError assertion — the
// hidden-tab check expects a tool error, not a success.
async function bridgeMcpResult(endpoint, token, name, args) {
  const res = await fetch(endpoint, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
    },
    body: JSON.stringify({
      jsonrpc: '2.0', id: `e2e-${randomUUID().slice(0, 8)}`,
      method: 'tools/call', params: { name, arguments: args },
    }),
    signal: AbortSignal.timeout(25000),
  });
  const reply = await res.json();
  assert.equal(res.status, 200, `bridge MCP ${name}: HTTP ${res.status}`);
  assert.equal(reply.error, undefined, `bridge MCP ${name}: ${JSON.stringify(reply.error)}`);
  return reply.result;
}

async function bridgeMcp(endpoint, token, name, args) {
  const result = await bridgeMcpResult(endpoint, token, name, args);
  assert.notEqual(result?.isError, true,
    `bridge MCP ${name}: ${result?.content?.[0]?.text || 'tool error'}`);
  return result;
}

function bridgeEndpointFromLog(logName) {
  const m = electronLogText(logName).match(/native browser bridge: (http:\/\/127\.0\.0\.1:\d+\/mcp)/);
  return m?.[1] || null;
}

// ---------- P1 native browser ops ----------
//
// The Core's agent-facing browser tools (browser_click, browser_type,
// browser_press_key, browser_wait_for) are MCP-only and need a thread
// token no route hands out; provider rooms get no MCP servers at all.
// What those tools resolve to on the native path is exactly these
// bridge primitives — snapshot refs become a point Core clicks through
// native_browser_mouse, type is insert_text + key_event, wait_for is a
// poll of the page. The scenarios below drive the same bridge calls
// Core makes, through the same bridgeMcp route the file already uses.

const p1Endpoint = () => bridgeEndpointFromLog('electron1.log');

async function p1TabId(convID) {
  const r = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list', { roomId: convID });
  const tabs = r.structuredContent?.tabs || [];
  assert.ok(tabs.length > 0, `room ${convID} has no native tab`);
  return tabs[0].tabId;
}

async function p1Eval(convID, expression, tabId) {
  tabId = tabId || await p1TabId(convID);
  const r = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_evaluate',
    { roomId: convID, tabId, expression, awaitPromise: false, live: false });
  return r.structuredContent?.value;
}

// p1ActiveTabId resolves the tab the REST status marks active — the one
// browserOpen navigated — so clicks and evals land on the recorded page
// even when the room keeps a second tab open.
async function p1ActiveTabId(convID) {
  const r = await browserTabsList(convID);
  const tabs = r.body?.data || [];
  const act = tabs.find((t) => t.active) || tabs[0];
  assert.ok(act?.id, `room ${convID} has no native tab`);
  return act.id;
}

// p1Click is the ref click's native resolution: find the element's
// viewport centre and dispatch the same press/release the port's Click
// sends to the bridge.
async function p1Click(convID, selector, tabId) {
  tabId = tabId || await p1TabId(convID);
  const pt = await p1Eval(convID, `(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return null;
    el.scrollIntoView({ block: 'center' });
    const r = el.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`, tabId);
  assert.ok(pt && Number.isFinite(pt.x) && Number.isFinite(pt.y), `no point for ${selector}`);
  const base = { roomId: convID, tabId, x: pt.x, y: pt.y, button: 'left', clickCount: 1 };
  await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'move' });
  await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'press' });
  await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'release' });
  return pt;
}

async function p1Move(convID, selector, tabId) {
  tabId = tabId || await p1TabId(convID);
  const pt = await p1Eval(convID, `(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`, tabId);
  assert.ok(pt && Number.isFinite(pt.x) && Number.isFinite(pt.y), `no point for ${selector}`);
  await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', {
    roomId: convID, tabId, type: 'move', x: pt.x, y: pt.y, button: 'left', clickCount: 1,
  });
  return pt;
}

async function p1Wheel(convID, deltaY, tabId) {
  tabId = tabId || await p1TabId(convID);
  await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_wheel', {
    roomId: convID, tabId, x: 200, y: 300, deltaX: 0, deltaY,
  });
  return tabId;
}

async function p1ShotSize(convID) {
  const tabId = await p1TabId(convID);
  const r = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_screenshot',
    { roomId: convID, tabId, format: 'png' });
  const img = (r.content || []).find((c) => c.type === 'image');
  assert.ok(img?.data, 'screenshot returned no image content');
  const png = Buffer.from(img.data, 'base64');
  const size = verifyPNGBuffer(png);
  // The color near the bottom-right corner, clear of a scroll bar: a picture
  // drawn too small or cut off has the right size but not the page's corner.
  const corner = execFileSync('magick', ['png:-', '-format', `%[hex:p{${size.width - 40},${size.height - 40}}]`, 'info:'], { input: png, encoding: 'utf8' });
  return { ...size, corner: corner.slice(0, 6) };
}

const browserHistoryStep = (convID, delta) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/history`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify({ delta }) });
const browserReload = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/reload`,
  { method: 'POST', headers: apiHeaders() });
const browserStop = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/stop`,
  { method: 'POST', headers: apiHeaders() });
const browserAuth = (convID, body) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/auth`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify(body) });
const browserDevice = (convID, preset) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/device`,
  { method: 'PUT', headers: apiHeaders(), body: JSON.stringify({ preset }) });

// P1c3-B2 routes: the still-pending 501 surfaces, the live-view upgrade,
// the tab strip, and the thread view document the pane state lives in.
const browserEvalRoute = (convID, expression) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/eval`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify({ expression }) });
const browserConsole = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/console`, { headers: apiHeaders() });
// P3a1: the annotate routes take the pick the in-page listener recorded;
// mode arms/disarms it. clear has no body.
const browserAnnotateAt = (convID, x, y, marker) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/annotate`,
  { method: 'POST', headers: apiHeaders(),
    body: JSON.stringify({ kind: 'element', x, y, marker }) });
const browserAnnotateClear = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/annotate/clear`,
  { method: 'POST', headers: apiHeaders() });
const browserAnnotateMode = (convID, armed) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/annotate/mode`,
  { method: 'PUT', headers: apiHeaders(), body: JSON.stringify(armed ? { armed, theme: 'dark' } : { armed }) });
// P327: the region annotate takes the drag's rectangle, the same body
// the chromedp live-view drag posts.
const browserAnnotateRegion = (convID, x, y, width, height, marker) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/annotate`,
  { method: 'POST', headers: apiHeaders(),
    body: JSON.stringify({ kind: 'region', x, y, width, height, marker }) });
// P417: the page mark takes no coordinates — the descriptor comes from
// PageInfo, not a point.
const browserAnnotatePage = (convID, marker) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/annotate`,
  { method: 'POST', headers: apiHeaders(),
    body: JSON.stringify({ kind: 'page', marker }) });
const browserProfile = (convID, profile) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/profile`,
  { method: 'PUT', headers: apiHeaders(), body: JSON.stringify({ profile }) });
// P4c: the profile lifecycle routes — list, restart, delete, and the
// import pair that stays 501 while the lease is live.
const browserProfiles = () => httpJSON(
  `${coreOrigin()}/api/browser/profiles`, { headers: apiHeaders() });
const browserProfileSave = (name, settings) => httpJSON(
  `${coreOrigin()}/api/browser/profiles/${encodeURIComponent(name)}`,
  { method: 'PUT', headers: apiHeaders(), body: JSON.stringify(settings) });
const browserProfileRestart = (name) => httpJSON(
  `${coreOrigin()}/api/browser/profiles/${encodeURIComponent(name)}/restart`,
  { method: 'POST', headers: apiHeaders() });
const browserProfileDelete = (name) => httpJSON(
  `${coreOrigin()}/api/browser/profiles/${encodeURIComponent(name)}`,
  { method: 'DELETE', headers: apiHeaders() });
const browserImportSources = () => httpJSON(
  `${coreOrigin()}/api/browser/import-sources`, { headers: apiHeaders() });
const browserImport = (body) => httpJSON(
  `${coreOrigin()}/api/browser/imports`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify(body) });
const browserLogins = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/logins`, { headers: apiHeaders() });
const browserLoginsAll = () => httpJSON(
  `${coreOrigin()}/api/browser/logins`, { headers: apiHeaders() });
const loginOfferDecide = (convID, body) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/login-offer`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify(body) });
const loginAutofill = (convID, loginId) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/logins/${loginId}/autofill`,
  { method: 'POST', headers: apiHeaders() });
const loginDelete = (loginId) => httpJSON(
  `${coreOrigin()}/api/browser/logins/${loginId}`, { method: 'DELETE', headers: apiHeaders() });
const browserViewWS = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/ws`, { headers: apiHeaders() });
const browserTabsList = (convID) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/tabs`, { headers: apiHeaders() });
const browserNewTab = (convID, url) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/tabs`,
  { method: 'POST', headers: apiHeaders(), body: JSON.stringify({ url }) });
const browserSelectTab = (convID, tab) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/browser/tabs/${tab}/active`,
  { method: 'PUT', headers: apiHeaders() });
const threadViewPut = (convID, document) => httpJSON(
  `${coreOrigin()}/api/conversations/${convID}/view`,
  { method: 'PUT', headers: apiHeaders(), body: JSON.stringify({ document }) });

// ---------- P1c3-B2 pane captures ----------
//
// The six PNGs are window captures of the Desktop shell — never page
// screenshots — taken the way native-browser-smoke.mjs takes its
// evidence: xdotool finds the BrowserWindow by pid, magick imports it.
// The Browser pane is opened the real way: the thread's kept view
// document carries pane:"browser", the shell window routes to the
// room, and the web client's own Browser panel renders the slot the
// shell places the native view into.

const CAPTURE_DIR = process.env.NUSASHELL_E2E_CAPTURE_DIR || '/tmp/native-parity/captures';

function shellWindowId(pid) {
  const out = execFileSync('xdotool', ['search', '--onlyvisible', '--pid', String(pid)],
    { encoding: 'utf8' }).trim();
  const ids = out.split('\n').filter(Boolean);
  assert.ok(ids.length, `no visible window for pid ${pid}`);
  return ids[ids.length - 1];
}

function captureWindow(winId, file) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  execFileSync('magick', ['import', '-window', String(winId), file]);
  assert.ok(fs.statSync(file).size > 1000, `capture ${file} too small`);
}

// openBrowserPane routes the shell window to the room and keeps the
// Browser pane open through the thread view document — the same state
// the owner produces by clicking the pane tab. The kept document is a
// hint, not a guarantee: when the pane is not already open for this
// room the helper clicks the real controls — the side pane's Browser
// tab, else the header's right-panel toggle — until the BrowserPanel
// slot element exists, then waits for the slot, the active tab, the
// New tab control, and the placed native view to agree before
// returning the shell page target.
async function openBrowserPane(cdpWS, convID) {
  const put = await threadViewPut(convID, { pane: 'browser' });
  assert.equal(put.status, 200, `view PUT -> ${put.status}: ${JSON.stringify(put.body).slice(0, 200)}`);
  const pages = await cdpPageTargets(cdpWS);
  const mainPage = pages.find((t) => t.url.startsWith(coreURL));
  assert.ok(mainPage, 'shell page target missing');
  const mainWS = mainPage.webSocketDebuggerUrl;
  // Only the harness-injected C7b slot is removed here: left in the DOM
  // its fixed rect overlaps the real slot's probe points at pane sizes,
  // covered stays true, and every native view hides — the P1c5 blank
  // captures. A real BrowserPanel slot belongs to the product and is
  // never touched.
  await cdpEvaluate(mainWS,
    'document.querySelectorAll("[data-native-browser-slot][data-e2e-injected]").forEach((el) => el.remove()); true');
  await cdpEvaluate(mainWS,
    `location.href = ${JSON.stringify(`${coreOrigin()}/#/c/${convID}`)}`);
  const paneDiag = `(() => {
    const s = document.querySelector('[data-native-browser-slot]');
    const r = s ? s.getBoundingClientRect() : null;
    return { slot: !!s, injected: s ? s.hasAttribute('data-e2e-injected') : null,
      conv: s?.getAttribute('data-conversation-id') ?? null, tab: s?.getAttribute('data-tab-id') ?? null,
      rect: r ? [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)] : null,
      route: location.hash,
      profile: document.querySelector('select[aria-label="Browser profile"]')?._value ?? null,
      text: document.body.innerText.slice(0, 140) };
  })()`;
  const paneState = async () => cdpEvaluate(mainWS, paneDiag).catch((e) => ({ err: String(e) }));

  // Navigation alone does not always open the pane — a kept view can
  // park pane:"browser" instead. Each poll performs the one click the
  // current chrome allows: this room's slot already there ends the
  // step, an open side pane gets its Browser tab selected, and a closed
  // pane gets the header's right-panel toggle.
  await waitFor('browser pane slot in the shell window', async () => {
    const acted = await cdpEvaluate(mainWS, `(() => {
      const slot = document.querySelector('[data-native-browser-slot]');
      if (slot && slot.getAttribute('data-conversation-id') === ${JSON.stringify(convID)}) return 'slot';
      const sidepane = document.getElementById('thread-sidepane');
      if (sidepane) {
        const tab = [...sidepane.querySelectorAll('[role=tab]')]
          .find((el) => el.getAttribute('aria-label') === 'Browser');
        if (tab && tab.getAttribute('aria-selected') !== 'true') { tab.click(); return 'browser-tab'; }
        return 'sidepane';
      }
      const toggle = document.querySelector('button[aria-label="Toggle right panel"]');
      if (toggle && toggle.getAttribute('aria-pressed') !== 'true') { toggle.click(); return 'toggle'; }
      return 'wait';
    })()`).catch(() => null);
    return acted === 'slot' ? true : null;
  }, 15000, 250)
    .catch(async (e) => { throw new Error(`${e.message} — pane=${JSON.stringify(await paneState())}`); });

  // Any fixture-origin page being visible is not enough: the sample
  // must name this room on the active tab at a real size with New tab
  // enabled, and a CDP page target for the active URL must be visible
  // at a real size — the same shape p392WaitPanelSettled waits for,
  // doubled: two good samples 100 ms apart within 1 px of rect drift.
  let lastGood = null;
  await waitFor(`browser pane settled for room ${convID}`, async () => {
    const status = await browserStatus(convID).catch(() => null);
    const active = (status?.body?.tabs || []).find((t) => t.active);
    const urls = new Set([active?.url, status?.body?.page?.url].filter(Boolean));
    if (status?.status !== 200 || !active?.id || !urls.size) { lastGood = null; return null; }
    const ui = await cdpEvaluate(mainWS, `(() => {
      const h = location.hash.replace(/^#\\/?/, '');
      const [a, b] = h.split('/');
      let route = false;
      try { route = a === 'c' && !!b && decodeURIComponent(b) === ${JSON.stringify(convID)}; } catch { /* keep false */ }
      const s = document.querySelector('[data-native-browser-slot]');
      const r = s ? s.getBoundingClientRect() : null;
      const nt = document.querySelector('button[aria-label="New tab"]');
      return { route,
        conv: s?.getAttribute('data-conversation-id') ?? null,
        tab: s?.getAttribute('data-tab-id') ?? null,
        rect: r ? [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)] : null,
        newTab: !!nt && !nt.disabled };
    })()`).catch(() => null);
    if (!ui?.route || ui.conv !== convID || ui.tab !== active.id || !ui.newTab ||
        !ui.rect || ui.rect[2] <= 100 || ui.rect[3] <= 100) { lastGood = null; return null; }
    const targets = await cdpPageTargets(cdpWS).catch(() => []);
    let view = null;
    for (const t of targets) {
      if (!urls.has(t.url)) continue;
      const st = await cdpViewState(t.webSocketDebuggerUrl).catch(() => null);
      if (st?.state === 'visible' && st.w > 100 && st.h > 100) { view = { url: t.url, w: st.w, h: st.h }; break; }
    }
    if (!view) { lastGood = null; return null; }
    const now = Date.now();
    const repeat = lastGood && now - lastGood.at >= 100 &&
      lastGood.rect.every((v, i) => Math.abs(v - ui.rect[i]) <= 1);
    lastGood = { at: now, rect: ui.rect, view };
    return repeat ? { status, active, ui, view } : null;
  }, 15000, 120)
    .catch(async (e) => { throw new Error(`${e.message} — pane=${JSON.stringify(await paneState())}`); });
  return mainPage;
}

async function p1NativeState(convID) {
  const tabs = (await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list',
    { roomId: convID })).structuredContent?.tabs || [];
  const status = await browserStatus(convID);
  return { count: tabs.length, url: status.body?.page?.url || null, tabs };
}

// cdpBrowserWS finds the DevTools browser websocket URL the launch flag
// printed, and cdpBrowserClose asks Chromium to shut down — the same
// graceful path a real app.quit() takes (before-quit -> quitDesktop).
function cdpBrowserWS(logName) {
  const m = electronLogText(logName).match(/DevTools listening on (ws:\/\/127\.0\.0\.1:\d+\/devtools\/browser\/\S+)/);
  return m?.[1] || null;
}

async function cdpBrowserClose(wsURL, timeoutMs = 5000) {
  const ws = await wsConnect(wsURL, { timeoutMs });
  try {
    ws.send({ id: 1, method: 'Browser.close' });
    await delay(300);
  } finally {
    ws.close();
  }
}

// cdpEvaluate runs Runtime.evaluate on one DevTools page target — the
// same call the shell's slot probe uses — and returns the value.
async function cdpEvaluate(wsURL, expression, timeoutMs = 10000, awaitPromise = false) {
  const ws = await wsConnect(wsURL, { timeoutMs });
  try {
    const id = 1;
    const reply = await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('Runtime.evaluate timeout')), timeoutMs);
      ws.on('message', (msg) => {
        if (msg && msg.id === id) { clearTimeout(timer); resolve(msg); }
      });
      ws.send({ id, method: 'Runtime.evaluate', params: { expression, returnByValue: true, awaitPromise } });
    });
    if (reply.error) throw new Error(`Runtime.evaluate: ${reply.error.message}`);
    if (reply.result?.exceptionDetails) {
      throw new Error(`evaluate failed: ${reply.result.exceptionDetails.text}`);
    }
    return reply.result?.result?.value;
  } finally {
    ws.close();
  }
}

// cdpPageTargets lists the DevTools page targets of the Electron run
// whose browser websocket cdpBrowserWS found.
async function cdpPageTargets(browserWSURL) {
  const url = new URL(browserWSURL);
  url.protocol = 'http:';
  url.pathname = '/json/list';
  url.search = '';
  url.hash = '';
  const res = await fetch(url);
  assert.equal(res.status, 200, `DevTools target list -> HTTP ${res.status}`);
  return (await res.json()).filter((t) => t.type === 'page');
}

const cdpViewState = (wsURL) => cdpEvaluate(wsURL,
  '({ state: document.visibilityState, w: innerWidth, h: innerHeight })');

const fixturePage = (pages, pathname) => pages.find((t) => {
  try { return new URL(t.url).pathname === pathname; } catch { return false; }
});

// The Browser panel slot the web client renders for the active native
// tab; the shell only reads its two data attributes. Tests inject the
// same element over CDP — the harness owns no preload either.
async function injectNativeSlot(mainWSURL, conversationId, tabId, rect) {
  return cdpEvaluate(mainWSURL, `(() => {
    document.querySelectorAll('[data-native-browser-slot][data-e2e-injected]').forEach((el) => el.remove());
    const slot = document.createElement('div');
    slot.setAttribute('data-native-browser-slot', '');
    slot.setAttribute('data-e2e-injected', '1');
    slot.setAttribute('data-conversation-id', ${JSON.stringify(conversationId)});
    slot.setAttribute('data-tab-id', ${JSON.stringify(tabId)});
    slot.style.cssText = 'position:fixed;left:${rect.x}px;top:${rect.y}px;width:${rect.width}px;height:${rect.height}px;z-index:2147483647;';
    document.body.appendChild(slot);
    return true;
  })()`);
}

async function setNativeSlotCover(mainWSURL, rect, covered) {
  return cdpEvaluate(mainWSURL, covered ? `(() => {
    document.querySelectorAll('[data-e2e-cover]').forEach((el) => el.remove());
    const cover = document.createElement('div');
    cover.setAttribute('data-e2e-cover', '');
    cover.style.cssText = 'position:fixed;left:${rect.x}px;top:${rect.y}px;width:${rect.width}px;height:${rect.height}px;z-index:2147483647;';
    document.body.appendChild(cover);
    return true;
  })()` : 'document.querySelectorAll("[data-e2e-cover]").forEach((el) => el.remove()); true');
}

// ---------- PNG verification ----------

function verifyPNGBuffer(buf) {
  assert.ok(buf.length > 24, 'PNG too small');
  assert.equal(buf.subarray(0, 8).toString('hex'), '89504e470d0a1a0a', 'bad PNG signature');
  assert.equal(buf.subarray(12, 16).toString('ascii'), 'IHDR', 'first chunk is not IHDR');
  const width = buf.readUInt32BE(16);
  const height = buf.readUInt32BE(20);
  assert.ok(width > 0 && height > 0, 'bad PNG dimensions');
  return { width, height, bytes: buf.length };
}

// ---------- environment probe (C14) ----------

function findBrowser() {
  for (const name of ['google-chrome', 'chromium', 'chromium-browser', 'chrome', 'google-chrome-stable']) {
    const r = spawnSync('sh', ['-c', `command -v ${name}`], { encoding: 'utf8' });
    const found = r.stdout.trim();
    if (r.status === 0 && found) return found;
  }
  for (const candidate of ['/usr/bin/google-chrome', '/opt/google/chrome/chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser']) {
    if (fs.existsSync(candidate)) return candidate;
  }
  return null;
}
const chromePath = findBrowser();
const chromeMissing = chromePath ? '' : 'no Chrome/Chromium binary found (checked PATH and /usr/bin, /opt/google/chrome)';
if (chromePath) console.log(`chrome:   ${chromePath} (chromedp checks will run)`);
else console.log(`chrome:   MISSING — ${chromeMissing}`);

// ---------- main ----------

const cleanup = [];
let failed = false;
let coreChild = null;
let electron1 = null;
let electron2 = null;
let convA = '';
let convB = '';
let convWork = '';
let shotTabId = '';
// The Browser panel slot rect the C7b/C8b checks inject into the shell
// window — inside the 1440x960 main window, clear of window chrome.
const SLOT_RECT = { x: 120, y: 90, width: 800, height: 500 };

try {
  console.log('== fixtures ==');
  await startFixture();
  await startProvider();
  cleanup.push(() => fixtureServer?.close(), () => providerServer?.close(),
    () => Promise.all(authServers.map((srv) => {
      srv.closeAllConnections();
      return new Promise((done) => srv.close(done));
    })));
  console.log(`fixture:  ${fixtureOrigin}`);
  console.log(`provider: ${providerOrigin}`);

  if (opt('--core')) {
    assert.ok(fs.existsSync(coreBin), `--core ${coreBin} does not exist`);
    console.log(`core:     ${coreBin} (--core, no build)`);
  } else {
    console.log('== build core ==');
    fs.mkdirSync(path.dirname(coreBin), { recursive: true });
    const build = spawnSync('go', ['build', '-o', coreBin, './cmd/nusashell'], {
      cwd: repoRoot, encoding: 'utf8', timeout: 300000,
    });
    assert.equal(build.status, 0, `go build failed:\n${build.stdout}\n${build.stderr}`);
    console.log(`core:     ${coreBin}`);
  }

  corePort = await getFreePort();
  coreURL = coreOrigin();
  writeConfig(configPath, corePort, storageDir);
  seedProvider();
  console.log(`core port: ${corePort}`);

  console.log('== C1: harness-started Core ==');
  await check('C1 Core answers /api/health ok on the scratch port', async () => {
    coreChild = await startCore(corePort, 'core1.log');
    cleanup.push(() => stopProc(coreChild, 'core1'));
    await waitCoreHealth(coreURL);
    evidence('core1-start.json', { pid: coreChild.pid, port: corePort });
    return `pid ${coreChild.pid}`;
  });
  if (!coreChild) throw new Error('C1 failed — no Core to continue with');

  console.log('== C2/C3: Electron attaches, bridge registers ==');
  const displayName = await ensureDisplay();
  // execFileSync children (xdotool, magick) inherit process.env, not the
  // per-spawn env — a self-started Xvfb must reach them through here.
  process.env.DISPLAY = displayName;
  console.log(`display:  ${displayName}`);
  cleanup.push(() => { if (xvfb) xvfb.kill('SIGTERM'); });

  electron1 = await startElectron(corePort, 'electron1.log');
  cleanup.push(() => stopProc(electron1, 'electron1'));
  const electron1Start = Date.now();

  await check('C2 Electron attached: exactly one nusashell serve, pid unchanged', async () => {
    const pids = await waitFor('serve process', async () => {
      const found = findServePIDs(corePort);
      return found.length ? found : null;
    }, 15000, 200);
    assert.deepEqual(pids, [coreChild.pid],
      `expected only the harness Core pid ${coreChild.pid}, found ${JSON.stringify(pids)} — Electron spawned a Core?`);
    return `pid ${pids[0]}`;
  });

  await check('C3 registration heartbeat logged exactly once within 10s', async () => {
    await waitFor('registered line', async () => registeredCount('electron1.log') >= 1, 10000, 200);
    assert.equal(registeredCount('electron1.log'), 1,
      `expected exactly 1 registered line, found ${registeredCount('electron1.log')}`);
    return `${Date.now() - electron1Start}ms after spawn`;
  });

  await check('C4 credential file exists, mode 0600, 64-hex', async () => {
    const st = fs.statSync(keyFile);
    assert.equal(st.mode & 0o777, 0o600, `mode ${(st.mode & 0o777).toString(8)}`);
    const content = fs.readFileSync(keyFile, 'utf8');
    assert.match(content, /^[0-9a-f]{64}\n?$/, 'content is not 64 lowercase hex');
    return keyFile;
  });

  console.log('== C5: bridge route auth and handshake ==');
  const bridgeKey = fs.readFileSync(keyFile, 'utf8').replace(/\n$/, '');
  const closedPort = await getFreePort(); // never listened on
  await check('C5a PUT without Authorization -> 401 unauthenticated', async () => {
    const r = await httpJSON(`${coreURL}/api/desktop/browser-bridge`, {
      method: 'PUT', headers: bridgeHeaders(),
      body: JSON.stringify({ endpoint: `http://127.0.0.1:${closedPort}/mcp`, token: randomBytes(32).toString('hex') }),
    });
    evidence('c5-no-auth.json', { status: r.status, body: r.body });
    assert.equal(r.status, 401, `status ${r.status}`);
    assert.equal(r.body?.code, 'unauthenticated', `code ${r.body?.code}`);
    assert.equal(r.body?.detail, 'desktop browser bridge credential is not accepted');
    return `401 ${r.body?.code}`;
  });
  await check('C5b PUT with real key + dead endpoint -> 503 unavailable, fixed detail', async () => {
    const r = await httpJSON(`${coreURL}/api/desktop/browser-bridge`, {
      method: 'PUT',
      headers: bridgeHeaders({ Authorization: `Bearer ${bridgeKey}` }),
      body: JSON.stringify({ endpoint: `http://127.0.0.1:${closedPort}/mcp`, token: randomBytes(32).toString('hex') }),
    });
    evidence('c5-dead-endpoint.json', { status: r.status, body: r.body });
    assert.equal(r.status, 503, `status ${r.status} (expected 503 unavailable per settled rules)`);
    assert.equal(r.body?.code, 'unavailable', `code ${r.body?.code}`);
    assert.equal(r.body?.detail, 'desktop browser bridge did not answer the MCP handshake');
    assert.ok(!JSON.stringify(r.body).includes('refused') && !JSON.stringify(r.body).includes('connect'),
      'response leaked transport error text');
    return `503 ${r.body?.code}: ${r.body?.detail}`;
  });

  console.log('== rooms ==');
  await check('rooms A and B minted through turn.send', async () => {
    const a = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const b = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    convA = a.convID;
    convB = b.convID;
    evidence('rooms.json', { A: { convID: convA, terminal: a.terminalType }, B: { convID: convB, terminal: b.terminalType } });
    assert.notEqual(convA, convB, 'rooms collided');
    return `A=${convA} (${a.terminalType}) B=${convB} (${b.terminalType})`;
  });

  console.log('== C6/C7: native navigation per room ==');
  await check('C6 room A navigates to /one natively (UA Electron/)', async () => {
    const nav = await navigate(convA, `${fixtureOrigin}/one`);
    assert.equal(nav.status, 200, `POST /browser -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const page = await waitTitle(convA, FIXTURE_TITLES['/one']);
    evidence(`status-A-one.json`, page);
    const hit = await waitFor('fixture /one hit', async () => fixtureHit('/one') || null, 10000, 100);
    assert.ok(isNativeUA(hit.ua), `UA ${hit.ua}`);
    assert.ok(!isChromedpUA(hit.ua), `UA ${hit.ua}`);
    return `title="${page.title}" ua=${hit.ua.slice(0, 80)}`;
  });
  await check('C7 room B navigates to /two natively (web-style room still native)', async () => {
    const nav = await browserOpen(convB, `${fixtureOrigin}/two`);
    assert.equal(nav.status, 200, `POST /browser -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const page = await waitTitle(convB, FIXTURE_TITLES['/two']);
    evidence(`status-B-two.json`, page);
    const hit = await waitFor('fixture /two hit', async () => fixtureHit('/two') || null, 10000, 100);
    assert.ok(isNativeUA(hit.ua), `UA ${hit.ua}`);
    assert.ok(!isChromedpUA(hit.ua), `UA ${hit.ua}`);
    return `title="${page.title}" ua=${hit.ua.slice(0, 80)}`;
  });

  console.log('== C7b: Browser panel slot placement ==');
  await check('C7b injected slot shows room A tab view, hides room B', async () => {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const endpoint = bridgeEndpointFromLog('electron1.log');
    assert.ok(endpoint, 'no bridge endpoint in electron1.log');
    const tabs = (await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_list', { roomId: convA }))
      .structuredContent?.tabs || [];
    assert.equal(tabs.length, 1, `expected one room A tab, got ${JSON.stringify(tabs).slice(0, 300)}`);

    const pages = await waitFor('native tab targets', async () => {
      const list = await cdpPageTargets(cdpWS);
      const tabPages = list.filter((t) => t.url.startsWith(fixtureOrigin));
      return tabPages.length === 2 ? list : null;
    }, 10000, 250);
    const mainPage = pages.find((t) => t.url.startsWith(coreURL));
    const pageA = fixturePage(pages.filter((t) => t.url.startsWith(fixtureOrigin)), '/one');
    const pageB = fixturePage(pages.filter((t) => t.url.startsWith(fixtureOrigin)), '/two');
    assert.ok(mainPage && pageA && pageB, 'shell or room tab targets missing');

    await injectNativeSlot(mainPage.webSocketDebuggerUrl, convA, tabs[0].tabId, SLOT_RECT);
    await waitFor('room A view shown at the slot', async () => {
      const a = await cdpViewState(pageA.webSocketDebuggerUrl).catch(() => null);
      const b = await cdpViewState(pageB.webSocketDebuggerUrl).catch(() => null);
      return a?.state === 'visible' && a.w === SLOT_RECT.width && a.h === SLOT_RECT.height &&
        b?.state === 'hidden' ? a : null;
    }, 10000, 200);
    evidence('c7b-slot.json', { rect: SLOT_RECT, tabId: tabs[0].tabId });
    return `room A view ${SLOT_RECT.width}x${SLOT_RECT.height} visible, room B hidden`;
  });

  console.log('== C8: native screenshot ==');
  await check('C8 room A screenshot is a real PNG', async () => {
    const endpoint = bridgeEndpointFromLog('electron1.log');
    assert.ok(endpoint, 'no bridge endpoint in electron1.log');
    const list = await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_list', { roomId: convA });
    const tabs = list.structuredContent?.tabs || [];
    assert.ok(tabs.length >= 1, `no native tabs for room A: ${JSON.stringify(list).slice(0, 300)}`);
    shotTabId = tabs[tabs.length - 1].tabId;
    const shot = await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_screenshot',
      { roomId: convA, tabId: shotTabId, format: 'png' });
    const image = (shot.content || []).find((c) => c.type === 'image');
    assert.ok(image?.data, 'screenshot result has no image content');
    assert.equal(image.mimeType, 'image/png');
    const png = Buffer.from(image.data, 'base64');
    const info = verifyPNGBuffer(png);
    fs.writeFileSync(path.join(evidenceDir, 'c8-screenshot.png'), png);
    return `${info.width}x${info.height} (${info.bytes} bytes) — via native_browser_screenshot on the Electron bridge`;
  });

  console.log('== C8b: covered slot hides the view ==');
  await check('C8b covering the slot hides views; uncovering reshown', async () => {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const pages = await cdpPageTargets(cdpWS);
    const mainPage = pages.find((t) => t.url.startsWith(coreURL));
    const tabPages = pages.filter((t) => t.url.startsWith(fixtureOrigin));
    const pageA = fixturePage(tabPages, '/one');
    const pageB = fixturePage(tabPages, '/two');
    assert.ok(mainPage && pageA && pageB, 'shell or room tab targets missing');

    await setNativeSlotCover(mainPage.webSocketDebuggerUrl, SLOT_RECT, true);
    await waitFor('covered slot hides every view', async () => {
      const states = [];
      for (const t of [pageA, pageB]) {
        states.push(await cdpViewState(t.webSocketDebuggerUrl).catch(() => null));
      }
      return states.every((s) => s?.state === 'hidden') ? true : null;
    }, 10000, 200);

    await setNativeSlotCover(mainPage.webSocketDebuggerUrl, SLOT_RECT, false);
    await waitFor('uncovered slot reshown room A view', async () => {
      const a = await cdpViewState(pageA.webSocketDebuggerUrl).catch(() => null);
      const b = await cdpViewState(pageB.webSocketDebuggerUrl).catch(() => null);
      return a?.state === 'visible' && b?.state === 'hidden' ? a : null;
    }, 10000, 200);
    return 'covered slot hid both views; uncovered reshown room A only';
  });

  console.log('== C9: shared room state stays native ==');
  await check('C9 room A re-navigates to /two; status agrees, still native', async () => {
    const nav = await navigate(convA, `${fixtureOrigin}/two`);
    assert.equal(nav.status, 200, `POST /browser -> ${nav.status}`);
    const page1 = await waitTitle(convA, FIXTURE_TITLES['/two']);
    const page2 = await waitTitle(convA, FIXTURE_TITLES['/two']);
    evidence('status-A-two-again.json', page2);
    assert.equal(page2.url, page1.url);
    const hits = fixtureHits('/two');
    assert.ok(hits.length >= 2, `expected >=2 /two hits, got ${hits.length}`);
    assert.ok(hits.every((h) => isNativeUA(h.ua)),
      `non-native UA on /two: ${JSON.stringify(hits.map((h) => h.ua))}`);
    return `title="${page2.title}" url=${page2.url} hits=${hits.length}`;
  });

  console.log('== C10: Core restart re-registration ==');
  await check('C10 Core restart: lease re-registers, navigation native again', async () => {
    // Remember room A's native tab id so we can tell a fresh open from a
    // reused tab after the Core forgets its in-memory room state.
    const endpoint = bridgeEndpointFromLog('electron1.log');
    const before = endpoint
      ? await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_list', { roomId: convA })
          .then((r) => (r.structuredContent?.tabs || []).map((t) => t.tabId))
      : [];

    await stopProc(coreChild, 'core1');
    // The heartbeat ticks every 5 s and logs only on state change: a
    // restart faster than one interval re-registers silently (state
    // stays 'registered', nothing is printed). Hold the Core down until
    // a tick has observed the gap so the re-registration appears as
    // unreachable -> registered. Best-effort: a dead heartbeat still
    // fails on the second-registered wait below.
    const downBefore = unreachableCount('electron1.log');
    await waitFor('unreachable line', async () => unreachableCount('electron1.log') > downBefore,
      8000, 250).catch(() => {});
    coreChild = await startCore(corePort, 'core2.log');
    cleanup.push(() => stopProc(coreChild, 'core2'));
    await waitCoreHealth(coreURL);
    await waitFor('second registered line', async () => registeredCount('electron1.log') >= 2, 10000, 250);

    const restartNavTs = Date.now();
    const nav = await navigate(convA, `${fixtureOrigin}/one`);
    assert.equal(nav.status, 200, `POST /browser after restart -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const hit = await waitFor('post-restart /one hit', async () => {
      const h = fixtureHit('/one', restartNavTs);
      return h && isNativeUA(h.ua) ? h : null;
    }, 10000, 150);
    const page = await waitTitle(convA, FIXTURE_TITLES['/one']);
    const status = await browserStatus(convA);
    evidence('status-A-after-restart.json', status.body);

    let tabNote = 'tab state unknown';
    if (endpoint) {
      const after = await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_list', { roomId: convA })
        .then((r) => (r.structuredContent?.tabs || []).map((t) => t.tabId))
        .catch(() => []);
      const fresh = after.filter((id) => !before.includes(id));
      tabNote = fresh.length ? `fresh open (new tabId ${fresh[0].slice(0, 8)}…)` : 'same tab reused';
    }
    return `title="${page.title}" (${tabNote}) ua=${hit.ua.slice(0, 60)}`;
  });

  console.log('== P1: native browser operations ==');

  await check('P1-S1 history back/forward through the REST route', async () => {
    // convA sits on /one after C10; walk it /ctl -> /ctl-b, then step.
    let nav = await navigate(convA, `${fixtureOrigin}/ctl`);
    assert.equal(nav.status, 200, `nav /ctl -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control');
    nav = await navigate(convA, `${fixtureOrigin}/ctl-b`);
    assert.equal(nav.status, 200, `nav /ctl-b -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control B');

    const back = await browserHistoryStep(convA, -1);
    assert.equal(back.status, 200, `history -1 -> ${back.status}: ${JSON.stringify(back.body).slice(0, 200)}`);
    const backPage = await waitFor('status back on /ctl', async () => {
      const s = await browserStatus(convA);
      return s.body?.page?.url?.endsWith('/ctl') ? s.body.page : null;
    }, 5000, 150);
    assert.ok(backPage.url.endsWith('/ctl'), `back url ${backPage.url}`);

    const fwd = await browserHistoryStep(convA, 1);
    assert.equal(fwd.status, 200, `history +1 -> ${fwd.status}`);
    const fwdPage = await waitFor('status forward on /ctl-b', async () => {
      const s = await browserStatus(convA);
      return s.body?.page?.url?.endsWith('/ctl-b') ? s.body.page : null;
    }, 5000, 150);
    assert.ok(fwdPage.url.endsWith('/ctl-b'), `forward url ${fwdPage.url}`);
    return `back=${backPage.url} forward=${fwdPage.url}`;
  });

  await check('P1-S2 reload drops the page context marker', async () => {
    assert.equal(await p1Eval(convA, 'window.__reloadMarker = 42'), 42);
    const r = await browserReload(convA);
    assert.equal(r.status, 200, `reload -> ${r.status}: ${JSON.stringify(r.body).slice(0, 200)}`);
    await waitFor('__reloadMarker gone', async () => (await p1Eval(convA, 'window.__reloadMarker')) === undefined, 8000, 200);
    const url = await p1Eval(convA, 'location.pathname');
    assert.equal(url, '/ctl-b', `reloaded page is ${url}`);
    // The marker dies at navigation commit; wait for the load itself so
    // the next scenario does not hit a busy tab.
    await waitTitle(convA, 'E2E Control B');
    return 'marker cleared, still /ctl-b';
  });

  await check('P1-S3 stop ends an in-page slow load (page.loading true -> false)', async () => {
    // convA sits on /ctl-b after S2. An in-page navigation holds no
    // bridge operation, so state/stop stay live while /slow loads —
    // a Core-initiated navigate would hold tab.busy for the whole load
    // and answer tab_busy to both (reported as a bridge finding).
    const since = fixtureHits('/slow').length;
    // A DOM click() starts the navigation without holding a bridge op —
    // a mouse press/release races the load start and can page_timeout.
    await p1Eval(convA, `document.getElementById('slowlink').click()`);
    const loading = await waitFor('page.loading true during /slow', async () => {
      const s = await browserStatus(convA).catch(() => null);
      return s?.body?.page?.loading === true ? s.body.page : null;
    }, 8000, 100);
    assert.ok(loading.loading, 'status never reported loading');
    const stop = await browserStop(convA);
    assert.equal(stop.status, 200, `stop -> ${stop.status}: ${JSON.stringify(stop.body).slice(0, 200)}`);
    const cleared = await waitFor('page.loading false after stop', async () => {
      const s = await browserStatus(convA).catch(() => null);
      return s?.body?.page?.loading === false ? s.body.page : null;
    }, 3000, 100);
    assert.ok(cleared, 'page.loading still true 3s after stop');
    const hit = await waitFor('/slow fixture hit', async () => {
      const hits = fixtureHits('/slow').slice(since);
      return hits.find((h) => isNativeUA(h.ua)) || null;
    }, 5000, 100);
    assert.ok(hit, 'no native-UA /slow request after the click');
    // The navigation committed before the stop, so the tab stays on
    // /slow — stop aborted the pending body, it does not revert a commit.
    const s = await browserStatus(convA);
    assert.ok(s.body.page.url.endsWith('/slow'), `tab url after stop ${s.body.page.url}`);
    assert.equal(s.body.page.loading, false, 'page still loading after stop');
    // Back to a settled fixture page for the scenarios that follow.
    const back = await navigate(convA, `${fixtureOrigin}/ctl-b`);
    assert.equal(back.status, 200, `nav back -> ${back.status}`);
    await waitTitle(convA, 'E2E Control B');
    return `loading observed, stop -> loading false on committed ${s.body.page.url}`;
  });

  await check('P1-S4 device preset mobile -> desktop changes status and PNG width', async () => {
    const mob = await browserDevice(convA, 'mobile');
    assert.equal(mob.status, 200, `device mobile -> ${mob.status}: ${JSON.stringify(mob.body).slice(0, 200)}`);
    const mobStatus = await waitFor('device.preset mobile', async () => {
      const s = await browserStatus(convA);
      return s.body?.device?.preset === 'mobile' ? s.body : null;
    }, 5000, 150);
    assert.equal(mobStatus.device.preset, 'mobile');
    const mobShot = await p1ShotSize(convA);

    const desk = await browserDevice(convA, 'desktop');
    assert.equal(desk.status, 200, `device desktop -> ${desk.status}`);
    const deskStatus = await waitFor('device.preset desktop', async () => {
      const s = await browserStatus(convA);
      return s.body?.device?.preset === 'desktop' ? s.body : null;
    }, 5000, 150);
    assert.equal(deskStatus.device.preset, 'desktop');
    const deskShot = await p1ShotSize(convA);

    assert.notEqual(mobShot.width, deskShot.width,
      `PNG width did not change with preset: mobile ${mobShot.width} vs desktop ${deskShot.width}`);
    return `mobile ${mobShot.width}x${mobShot.height} -> desktop ${deskShot.width}x${deskShot.height}`;
  });

  await check('P1-S5 in-tab link click reaches status within 2s', async () => {
    const nav = await navigate(convA, `${fixtureOrigin}/ctl`);
    assert.equal(nav.status, 200, `nav /ctl -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control');
    const since = fixtureHits('/ctl-b').length;
    const t0 = Date.now();
    await p1Click(convA, '#navlink');
    const page = await waitFor('title E2E Control B', async () => {
      const s = await browserStatus(convA);
      return s.body?.page?.title === 'E2E Control B' ? { page: s.body.page, ms: Date.now() - t0 } : null;
    }, 4000, 100);
    assert.ok(page.ms <= 2000, `status took ${page.ms}ms to reflect the in-tab navigation`);
    const hit = await waitFor('/ctl-b fixture hit', async () => {
      const hits = fixtureHits('/ctl-b').slice(since);
      return hits.find((h) => isNativeUA(h.ua)) || null;
    }, 5000, 100);
    assert.ok(hit, 'no native-UA /ctl-b request after the click');
    return `status title flipped in ${page.ms}ms; fixture saw ${hit.ua.slice(0, 50)}`;
  });

  await check('P1-S6 bridge click changes the fixture marker', async () => {
    // S5 left convA on /ctl-b, which carries the same #mark probe.
    await p1Click(convA, '#mark');
    const marker = await waitFor('marker text 1', async () => {
      const v = await p1Eval(convA, `document.getElementById('marker').textContent`);
      return v === '1' ? v : null;
    }, 5000, 100);
    assert.equal(marker, '1');
    return 'marker=1 after mouse press/release through the bridge';
  });

  await check('P1-S6b scaled mouse click, hover, wheel, and full-viewport screenshot', async () => {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const pages = await cdpPageTargets(cdpWS);
    const mainPage = pages.find((t) => t.url.startsWith(coreURL));
    assert.ok(mainPage, 'shell page target missing');
    const winId = shellWindowId(electron1.pid);
    const setWindow = (width, height) => execFileSync('xdotool', ['windowsize', '--sync', winId, String(width), String(height)]);
    const scaleMetrics = async () => {
      const slot = await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
        const el = document.querySelector('[data-native-browser-slot]');
        if (!el) return null;
        const r = el.getBoundingClientRect();
        return { width: r.width, height: r.height };
      })()`);
      const device = await p1Eval(convA, '({ width: window.innerWidth, height: window.innerHeight })');
      assert.ok(device?.width > 0 && device?.height > 0, `no page device metrics: ${JSON.stringify(device)}`);
      assert.ok(slot?.width > 0 && slot?.height > 0, `native browser slot is missing: ${JSON.stringify(slot)}`);
      return { width: Math.min(1, slot.width / device.width, slot.height / device.height), slot, device };
    };
    const setNativeDevice = async (width, height) => {
      const tabId = await p1TabId(convA);
      return bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_device', {
        roomId: convA, tabId, width, height, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: false, zoom: 100,
      });
    };
    const wheelScroll = async () => {
      await p1Eval(convA, 'window.scrollTo(0, 0); window.scrollY');
      await p1Wheel(convA, 300);
      return waitFor('scaled page scroll', async () => {
        const y = await p1Eval(convA, 'window.scrollY');
        return y > 0 ? y : null;
      }, 3000, 100);
    };
    const inputAtScale = async (label, scale) => {
      const point = await p1Click(convA, '#scaled-target');
      const click = await p1Eval(convA, 'window.lastScaledClick');
      assert.deepEqual(click, point, `${label} click landed at ${JSON.stringify(click)}, input was ${JSON.stringify(point)}`);
      await p1Eval(convA, 'window.lastScaledMove = null');
      const hoverPoint = await p1Move(convA, '#scaled-target');
      const hover = await p1Eval(convA, 'window.lastScaledMove');
      assert.deepEqual(hover, hoverPoint, `${label} hover landed at ${JSON.stringify(hover)}, input was ${JSON.stringify(hoverPoint)}`);
      return { scale, clickInput: point, click, hoverInput: hoverPoint, hover };
    };

    try {
      setWindow(1040, 760);
      const nav = await navigate(convA, `${fixtureOrigin}/scaled`);
      assert.equal(nav.status, 200, `scaled fixture nav -> ${nav.status}`);
      await waitTitle(convA, 'E2E Scaled Input');
      await setNativeDevice(160, 200);
      const atOne = await waitFor('scale 1 placement', async () => {
        const x = await scaleMetrics();
        return x.device.width === 160 && x.device.height === 200 && x.width >= 0.999 ? x : null;
      }, 5000, 100);
      const scaleOneInput = await inputAtScale('scale 1', atOne.width);
      const wheelAtOne = await wheelScroll();

      await setNativeDevice(800, 1000);
      const belowOne = await waitFor('placement below scale 1', async () => {
        const x = await scaleMetrics();
        return x.device.width === 800 && x.device.height === 1000 && x.width > 0 && x.width < 0.999 ? x : null;
      }, 5000, 100);
      const scaledInput = await inputAtScale('scaled', belowOne.width);
      const wheelScaled = await wheelScroll();
      const shot = await p1ShotSize(convA);
      const result = {
        scaleOne: atOne.width, scaleOneSlot: atOne.slot, scaleOneDevice: atOne.device,
        scaleBelowOne: belowOne.width, scaleBelowOneSlot: belowOne.slot, scaleBelowOneDevice: belowOne.device,
        scaleOneInput, scaledInput, wheelDeltaY: 300, wheelAtOne, wheelScaled,
        screenshot: { width: shot.width, height: shot.height, corner: shot.corner },
      };
      evidence('p1-scaled-input.json', result);
      assert.deepEqual([shot.width, shot.height, shot.corner], [belowOne.device.width, belowOne.device.height, 'FF00FF'],
        `the screenshot of a page scaled to fit is not the whole page: ${JSON.stringify(shot)}`);
      assert.equal(wheelScaled, wheelAtOne,
        `wheel scroll changed under scale: scale 1 ${wheelAtOne}px vs scale ${belowOne.width} ${wheelScaled}px`);
      return `scale 1 click/hover ${JSON.stringify(scaleOneInput.click)}; scale ${belowOne.width.toFixed(3)} click/hover ${JSON.stringify(scaledInput.click)}; wheel 300 -> ${wheelAtOne}px / ${wheelScaled}px; screenshot ${shot.width}x${shot.height}, whole page`;
    } finally {
      setWindow(1040, 760);
      await setNativeDevice(1280, 800).catch(() => {});
      await browserDevice(convA, 'desktop').catch(() => {});
      await navigate(convA, `${fixtureOrigin}/ctl-b`).catch(() => {});
      await waitTitle(convA, 'E2E Control B').catch(() => {});
    }
  });

  await check('P1-S6c a page that fails to load keeps its tab, reports why, and reloads', async () => {
    // A port nothing listens on, until the reload below gives it a server.
    const probe = http.createServer().listen(0, '127.0.0.1');
    await once(probe, 'listening');
    const { port } = probe.address();
    await new Promise((done) => probe.close(done));
    const url = `http://127.0.0.1:${port}/late`;
    const post = (what, body) => httpJSON(`${coreOrigin()}/api/conversations/${convA}/browser/${what}`, {
      method: 'POST', headers: apiHeaders(), body: JSON.stringify(body),
    });
    const page = async () => (await browserStatus(convA)).body.page;
    const before = await page();
    let late = null;
    let tabId = '';
    try {
      const opened = await browserNewTab(convA, url);
      assert.ok([200, 201].includes(opened.status), `new tab on a dead port -> ${opened.status} ${JSON.stringify(opened.body)}`);
      const failed = await waitFor('the load error', async () => { const p = await page(); return p?.error && !p.loading ? p : null; });
      const tabs = (await browserTabsList(convA)).body.data;
      const mine = tabs.find((t) => t.active);
      tabId = mine.id;
      assert.deepEqual(failed.error, { url, code: 'ERR_CONNECTION_REFUSED' });
      assert.equal(mine.url, url, 'the tab does not list the address that failed');
      assert.deepEqual([!!failed.canGoBack, !!failed.canGoForward], [false, false]);

      assert.equal(mine.icon, undefined, 'a page that failed to load shows an icon');

      const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');
      late = http.createServer((req, res) => (req.url === '/favicon.ico'
        ? res.writeHead(200, { 'Content-Type': 'image/png' }).end(png)
        : res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html><title>Late ${req.url}</title>`))).listen(port, '127.0.0.1');
      await once(late, 'listening');
      assert.ok((await post('reload', {})).status < 300, 'reload was refused');
      const back = await waitTitle(convA, 'Late /late');
      assert.equal(back.error, undefined);
      assert.equal(back.url, url);
      const icon = await waitFor('the site icon', async () => (await browserTabsList(convA)).body.data.find((t) => t.id === tabId)?.icon);
      const served = await fetch(`${coreOrigin()}/api/conversations/${convA}/browser/tabs/${tabId}/icon/${icon}`, { headers: apiHeaders() });
      assert.equal(served.headers.get('content-type'), 'image/png');
      assert.deepEqual(Buffer.from(await served.arrayBuffer()), png);

      assert.equal((await navigate(convA, `http://127.0.0.1:${port}/next`)).status, 200);
      const next = await waitTitle(convA, 'Late /next');
      assert.deepEqual([!!next.canGoBack, !!next.canGoForward], [true, false]);
      assert.ok((await post('history', { delta: -1 })).status < 300, 'back was refused');
      const first = await waitTitle(convA, 'Late /late');
      assert.deepEqual([!!first.canGoBack, !!first.canGoForward], [false, true]);
      evidence('p1-load-error.json', { failed, tabs, back, next, first });
      return `${failed.error.code} on ${url}, tab kept, reload recovered it with its site icon, history flags follow`;
    } finally {
      if (late) { late.closeAllConnections(); late.close(); }
      if (tabId) {
        await httpJSON(`${coreOrigin()}/api/conversations/${convA}/browser/tabs/${tabId}`,
          { method: 'DELETE', headers: apiHeaders() }).catch(() => {});
      }
      const now = await page().catch(() => null);
      if (now?.url !== before.url) await navigate(convA, before.url).catch(() => {});
    }
  });

  await check('P1-S6d zoom and find in page on the native tab', async () => {
    const send = (method, what, body) => httpJSON(`${coreOrigin()}/api/conversations/${convA}/browser/${what}`, {
      method, headers: apiHeaders(), body: JSON.stringify(body),
    });
    const viewport = () => p1Eval(convA, '({ width: innerWidth, height: innerHeight })');
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const shellPage = (await cdpPageTargets(cdpWS)).find((t) => t.url.startsWith(coreURL));
    assert.ok(shellPage, 'shell page target missing');
    const shellSlot = () => cdpEvaluate(shellPage.webSocketDebuggerUrl, `(() => {
      const el = document.querySelector('[data-native-browser-slot]');
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height) };
    })()`).catch(() => null);
    try {
      await browserDevice(convA, 'responsive');
      await navigate(convA, `${fixtureOrigin}/scaled`);
      await waitTitle(convA, 'E2E Scaled Input');
      // 'full' is the viewport the live slot rectangle produces — the
      // first >100px read can catch the view mid-resize after the
      // previous check's fixed desktop metrics. Sample until the page
      // viewport matches the slot within 1px in both dimensions, twice
      // in a row at least 100ms apart.
      const samples = [];
      let lastGood = null;
      const full = await waitFor('the panel-size viewport', async () => {
        const v = await viewport().catch(() => null);
        const slot = await shellSlot();
        samples.push({ at: Date.now(), viewport: v, slot });
        if (samples.length > 8) samples.shift();
        if (!v || !slot) { lastGood = null; return null; }
        if (Math.abs(v.width - slot.width) > 1 || Math.abs(v.height - slot.height) > 1) { lastGood = null; return null; }
        const now = Date.now();
        const stable = lastGood && now - lastGood.at >= 100 &&
          Math.abs(lastGood.v.width - v.width) <= 1 && Math.abs(lastGood.v.height - v.height) <= 1;
        lastGood = { at: now, v };
        return stable ? v : null;
      }, 15000, 120).catch(async (e) => {
        evidence('p1-s6d-viewport-timeout.json', { samples, error: e.message });
        const last = samples[samples.length - 1];
        throw new Error(`${e.message}; last viewport=${JSON.stringify(last?.viewport)} slot=${JSON.stringify(last?.slot)}`);
      });
      let zoomed, point;
      for (const percent of [50, 150, 200]) {
        const status = await send('PUT', 'zoom', { percent });
        assert.equal(status.status, 200, JSON.stringify(status.body));
        assert.equal(status.body.device.zoom, percent);
        zoomed = await waitFor(`the layout at ${percent}%`, async () => {
          const v = await viewport(), scale = percent / 100;
          return Math.abs(v.width - full.width / scale) <= 1 && Math.abs(v.height - full.height / scale) <= 1 ? v : null;
        });
        await p1Eval(convA, 'window.lastScaledClick = null');
        point = await p1Click(convA, '#scaled-target');
        assert.deepEqual(await p1Eval(convA, 'window.lastScaledClick'), point, `a click missed its point at ${percent}%`);
      }
      const shot = await p1ShotSize(convA);
      const find = await send('POST', 'find', { query: 'scale target', step: 0 });
      assert.deepEqual([find.status, find.body], [200, { matches: 1, active: 1 }]);
      assert.equal(await p1Eval(convA, `CSS.highlights.get('nusa-find-active').size`), 1);
      assert.deepEqual((await send('POST', 'find', { query: '' })).body, { matches: 0, active: 0 });
      assert.equal(await p1Eval(convA, 'CSS.highlights.size'), 0);
      assert.equal((await send('PUT', 'zoom', { percent: 100 })).body.device.zoom, undefined);
      let lastVp = null;
      await waitFor('the full layout', async () => {
        const v = await viewport().catch(() => null);
        lastVp = v;
        return v && v.width === full.width && v.height === full.height ? v : null;
      }, 30000, 150)
        .catch((e) => { throw new Error(`${e.message}; full=${JSON.stringify(full)} last=${JSON.stringify(lastVp)}`); });
      evidence('p1-find-zoom.json', { full, zoomed, point, shot, find: find.body });
      return `layout ${full.width}x${full.height} -> ${zoomed.width}x${zoomed.height} at 200% and back; clicks landed at 50, 150, and 200%; find 1 of 1`;
    } finally {
      await send('PUT', 'zoom', { percent: 100 }).catch(() => {});
      await browserDevice(convA, 'desktop').catch(() => {});
      await navigate(convA, `${fixtureOrigin}/ctl-b`).catch(() => {});
      await waitTitle(convA, 'E2E Control B').catch(() => {});
    }
  });

  await check('P1-S7 insert_text + Enter key reaches the fixture form', async () => {
    await p1Eval(convA, `document.getElementById('in').focus()`);
    const tabId = await p1TabId(convA);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'abc' });
    // kb.Encode's Enter sequence: keyDown, char, keyUp — the char event
    // carries text '\r', which is what submits the form.
    for (const type of ['keyDown', 'char', 'keyUp']) {
      await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_key_event',
        { roomId: convA, tabId, type, key: 'Enter', code: 'Enter', text: '\r', windowsVirtualKeyCode: 13, modifiers: 0 });
    }
    const got = await waitFor('form submitted abc', async () => {
      const v = await p1Eval(convA, `({
        value: document.getElementById('in').value,
        submitted: document.getElementById('submitted').textContent })`);
      return v?.submitted === 'submitted:abc' ? v : null;
    }, 5000, 100);
    assert.equal(got.value, 'abc', `input value ${JSON.stringify(got.value)}`);
    return `value="${got.value}" submitted="${got.submitted}"`;
  });

  await check('P1-S8 wait-for-text equivalent observes the reveal', async () => {
    await p1Click(convA, '#reveal');
    const shown = await waitFor('wait-marker-ready visible', async () => {
      const v = await p1Eval(convA, `!document.getElementById('waitext').hidden && document.getElementById('waitext').textContent`);
      return v === 'wait-marker-ready' ? v : null;
    }, 10000, 150);
    assert.equal(shown, 'wait-marker-ready');
    return 'text appeared ~600ms after the click, observed by polling';
  });

  await check('P1-S9 room B is untouched by room A operations', async () => {
    const nav = await navigate(convB, `${fixtureOrigin}/two`);
    assert.equal(nav.status, 200, `nav B /two -> ${nav.status}`);
    await waitTitle(convB, FIXTURE_TITLES['/two']);
    const bStatus = await browserStatus(convB);
    assert.equal(bStatus.body?.open, true, 'room B browser not open');
    assert.ok(bStatus.body.page.url.endsWith('/two'), `room B url ${bStatus.body.page.url}`);
    assert.equal(bStatus.body.page.title, FIXTURE_TITLES['/two']);
    const bTabs = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list', { roomId: convB });
    assert.equal((bTabs.structuredContent?.tabs || []).length, 1, 'room B tab count changed');
    // A's history/device/input work above never wrote to B: its page is
    // still the plain fixture and its single tab is the one we opened.
    return `B stays on ${bStatus.body.page.url} title="${bStatus.body.page.title}" tabs=1`;
  });

  await check('P-HIDDEN input ops refuse tab_hidden on an unshown tab', async () => {
    // Room B's tab is never the pane's shown tab, so its view stays
    // hidden — dispatched input there is dropped or stalls. The bridge
    // refuses it as tab_hidden; evaluate, a non-input op, still answers.
    const tabId = await p1TabId(convB);
    const hidden = { roomId: convB, tabId, type: 'press', x: 10, y: 10, button: 'left', clickCount: 1 };
    const t0 = Date.now();
    const r = await bridgeMcpResult(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', hidden);
    const ms = Date.now() - t0;
    assert.equal(r.isError, true, `hidden-tab mouse not refused: ${JSON.stringify(r).slice(0, 200)}`);
    assert.match(r.content?.[0]?.text || '', /^tab_hidden: The native tab is not shown in the Browser panel/);
    assert.ok(ms < 2000, `tab_hidden took ${ms}ms — the guard must answer before any CDP call`);
    const wheel = await bridgeMcpResult(p1Endpoint(), bridgeTokenOverride, 'native_browser_wheel',
      { roomId: convB, tabId, x: 10, y: 10, deltaX: 0, deltaY: 100 });
    assert.equal(wheel.isError, true);
    assert.match(wheel.content?.[0]?.text || '', /^tab_hidden: /);
    const ev = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_evaluate',
      { roomId: convB, tabId, expression: '6 * 7', awaitPromise: false, live: false });
    assert.equal(ev.structuredContent?.value, 42, 'evaluate must still work on a hidden tab');
    return `mouse+wheel -> tab_hidden in ${ms}ms; evaluate -> 42`;
  });

  console.log('== P1c3-B2: live status during navigation, 501 surfaces, pane captures ==');

  await check('P1-N1 status stays live while an address-bar navigate is pending', async () => {
    // convA sits on /ctl-b with one settled tab. The owner's address-bar
    // path is POST /browser {url} — a Core-initiated navigate that holds
    // tab.busy for the whole load. Since P1a-R the live reads (state,
    // stop) skip every gate, so status must answer inside its 2 s bound
    // with page.loading true, and stop must end the load.
    let nav = await navigate(convA, `${fixtureOrigin}/ctl`);
    assert.equal(nav.status, 200, `nav /ctl -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control');

    const navP = navigate(convA, `${fixtureOrigin}/slow`);
    let loadingStatus = null;
    let loadingMs = null;
    await waitFor('page.loading true during pending navigate', async () => {
      const t0 = Date.now();
      const s = await browserStatus(convA).catch(() => null);
      const ms = Date.now() - t0;
      if (s?.status === 200 && s.body?.open === true && s.body?.page?.loading === true) {
        loadingStatus = s.body;
        loadingMs = ms;
        return true;
      }
      return null;
    }, 10000, 150);
    assert.ok(loadingMs !== null && loadingMs < 2000,
      `status during pending navigate took ${loadingMs}ms (bound 2000)`);
    assert.ok(loadingStatus.page.url.length > 0, 'status page.url empty during load');

    const stop = await browserStop(convA);
    assert.equal(stop.status, 200, `stop -> ${stop.status}: ${JSON.stringify(stop.body).slice(0, 200)}`);
    await waitFor('page.loading false after stop', async () => {
      const s = await browserStatus(convA);
      return s.body?.page?.loading === false ? s.body.page : null;
    }, 3000, 150);

    // The pending navigate itself may not succeed: stop aborts the load
    // and the bridge's navigate rejects navigation_failed, which Core
    // renders as the fixed 502 problem.
    const navDone = await navP;
    if (navDone.status !== 200) {
      assert.equal(navDone.status, 502, `navigate after stop -> ${navDone.status}: ${JSON.stringify(navDone.body).slice(0, 200)}`);
      assert.ok(JSON.stringify(navDone.body).includes('could not load the page'),
        `navigate problem text: ${JSON.stringify(navDone.body).slice(0, 200)}`);
    }
    // The failed navigation leaves the settled page where it was.
    const after = await browserStatus(convA);
    assert.equal(after.body?.open, true, 'browser closed after stopped navigate');
    return `status loading:true in ${loadingMs}ms during pending nav; stop 200; navigate -> ${navDone.status}`;
  });

  const assert501 = async (name, call) => {
    const before = await p1NativeState(convA);
    const r = await call();
    assert.equal(r.status, 501, `${name} -> ${r.status}: ${JSON.stringify(r.body).slice(0, 200)}`);
    assert.equal(r.body?.code || r.body?.type, 'not_implemented',
      `${name} problem code: ${JSON.stringify(r.body).slice(0, 200)}`);
    const after = await p1NativeState(convA);
    assert.equal(after.count, before.count, `${name} changed tab count ${before.count}->${after.count}`);
    assert.equal(after.url, before.url, `${name} changed page.url ${before.url}->${after.url}`);
    return `${name} 501, tabs=${after.count} url=${after.url}`;
  };

  await check('P1-X1 ws answers 501 not_implemented', async () => {
    // Baseline: room A on /ctl-b, one tab, settled. P2a moved evaluate,
    // console, and init scripts to the served list (P2a-E1 covers them);
    // P3a1 moved annotate, preview, clear, and the mode route (P3a1-E);
    // P4a moved logins, vault fill, and the login-offer routes to the
    // served list (P4a-L covers them); P4c moved profile switch,
    // restart, delete, and the profile list to the served list
    // (P4C-E covers them) — only the live view stays 501.
    const results = [];
    // The live view refuses before the upgrade: a plain GET with the
    // API Origin reaches Watch, which answers the classified 501.
    results.push(await assert501('ws', () => browserViewWS(convA)));
    return results.join('; ');
  });

  await check('P2a-E1 eval value, 422 on throw, console entry; init scripts unit+smoke covered', async () => {
    // REST eval (RunScript) answers the page's JSON value on native —
    // the same shape the chromedp path returns.
    const ok = await browserEvalRoute(convA, '6 * 7');
    assert.equal(ok.status, 200, `eval -> ${ok.status}: ${JSON.stringify(ok.body).slice(0, 200)}`);
    assert.equal(ok.body?.value, 42, `eval value: ${JSON.stringify(ok.body).slice(0, 200)}`);
    // A thrown exception is the chromedp path's 422 javascript error.
    const boom = await browserEvalRoute(convA, '(() => { throw new Error("p2a boom"); })()');
    assert.equal(boom.status, 422, `throwing eval -> ${boom.status}: ${JSON.stringify(boom.body).slice(0, 200)}`);
    assert.match(JSON.stringify(boom.body), /javascript error/, `throw body: ${JSON.stringify(boom.body).slice(0, 200)}`);
    // The console tap installed at tab open catches console.log; the
    // REST console read returns the entry.
    await p1Eval(convA, 'console.log("p2a-marker-1")');
    const con = await browserConsole(convA);
    assert.equal(con.status, 200, `console -> ${con.status}: ${JSON.stringify(con.body).slice(0, 200)}`);
    const texts = (con.body?.data || []).map((m) => m.text).join('\n');
    assert.ok(texts.includes('p2a-marker-1'), `console missing marker: ${texts.slice(0, 300)}`);
    // Init scripts have no REST route (agent-tool only, grant-gated);
    // their native path is covered by the Go unit tests and the
    // Electron smoke's add/remove/replay scenario.
    return `eval 200 value=42, throw 422, console marker read; init scripts covered by unit+smoke`;
  });

  await check('P2b1-NET drain shows the fixture fetch; log/wait/ws agent-tool only', async () => {
    // browser_network_log / browser_wait_for_response / browser_route_ws
    // are agent-tool (MCP) calls with no REST route, so the e2e drives
    // the bridge primitive Core's NetDrain calls — the same wire Core's
    // nativeNetEntries uses — and the Go unit tests cover the fold,
    // filter, cursor, and shim replay on top of it.
    const tabId = await p1TabId(convA);
    const drain = (after, limit = 500) => bridgeMcp(p1Endpoint(), bridgeTokenOverride,
      'native_browser_net_drain', { roomId: convA, tabId, after, limit })
      .then((r) => r.structuredContent || {});
    // Baseline cursor: the tab already logged its navigations.
    const base = await drain(0);
    assert.ok(Number.isInteger(base.last), `drain last: ${JSON.stringify(base).slice(0, 200)}`);
    // A real fetch on the live tab; awaitPromise so the response landed
    // before the drain reads the ring.
    const fetched = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_evaluate',
      { roomId: convA, tabId, expression: 'fetch("/ctl-b").then(r => r.status)', awaitPromise: true, live: false });
    assert.equal(fetched.structuredContent?.value, 200, `fetch status: ${JSON.stringify(fetched.structuredContent)}`);
    const page = await drain(base.last);
    const req = (page.events || []).find((e) => e.kind === 'request' && /\/ctl-b$/.test(e.url || ''));
    const resp = (page.events || []).find((e) => e.kind === 'response' && /\/ctl-b$/.test(e.url || ''));
    assert.ok(req, `no request event for /ctl-b: ${JSON.stringify(page.events).slice(0, 400)}`);
    assert.ok(resp, `no response event for /ctl-b: ${JSON.stringify(page.events).slice(0, 400)}`);
    assert.equal(resp.status, 200, `response status: ${JSON.stringify(resp)}`);
    assert.ok(resp.headers && typeof resp.headers === 'object', `response headers: ${JSON.stringify(resp)}`);
    // Cursor drain: nothing new after last.
    const again = await drain(page.last);
    assert.equal((again.events || []).length, 0, `cursor drain not empty: ${JSON.stringify(again).slice(0, 300)}`);
    return `drain ${page.events.length} events, /ctl-b request+response 200 with headers, cursor empty; ` +
      'network_log/wait_for_response/route_ws covered by Go unit tests (no REST route)';
  });

  await check('P3a1-E annotate mode: arm, pick, annotate 201, clear, disarm', async () => {
    // P1-N1 left convA on /slow — put it back on /ctl-b, which carries
    // the #mark probe whose counter witnesses the picker's
    // capture-phase swallow (a fresh page, so the count starts at 0).
    const nav = await navigate(convA, `${fixtureOrigin}/ctl-b`);
    assert.equal(nav.status, 200, `nav /ctl-b -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control B');
    const markPt = await p1Eval(convA, `(() => {
      const el = document.getElementById('mark');
      el.scrollIntoView({ block: 'center' });
      const r = el.getBoundingClientRect();
      return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
    })()`);
    assert.ok(markPt && Number.isFinite(markPt.x), `no #mark point: ${JSON.stringify(markPt)}`);
    const marksBefore = await p1Eval(convA, `document.getElementById('marker').textContent`);

    // Arm through the mode route; the answered status carries the mode.
    const arm = await browserAnnotateMode(convA, true);
    assert.equal(arm.status, 200, `arm -> ${arm.status}: ${JSON.stringify(arm.body).slice(0, 200)}`);
    assert.equal(arm.body?.annotation?.armed, true,
      `arm annotation: ${JSON.stringify(arm.body?.annotation)}`);

    // A real click at the button's centre — the same bridge mouse
    // press/release Core's click dispatches. The picker records it.
    const tabId = await p1TabId(convA);
    const base = { roomId: convA, tabId, x: markPt.x, y: markPt.y, button: 'left', clickCount: 1 };
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'move' });
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'press' });
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse', { ...base, type: 'release' });

    // The status read reports the pick {x, y, seq: 1}.
    const picked = await waitFor('annotation.pick', async () => {
      const s = await browserStatus(convA);
      const p = s.body?.annotation?.pick;
      return p && p.seq === 1 ? p : null;
    }, 10000, 150);
    assert.ok(Math.abs(picked.x - markPt.x) <= 1 && Math.abs(picked.y - markPt.y) <= 1,
      `pick ${JSON.stringify(picked)} vs click ${JSON.stringify(markPt)}`);

    // The page never saw the click: #mark's own counter did not move —
    // the capture-phase listener swallowed it before the element's
    // bubble-phase handler.
    const marksAfter = await p1Eval(convA, `document.getElementById('marker').textContent`);
    assert.equal(marksAfter, marksBefore,
      `picker leaked the click: marker ${marksBefore} -> ${marksAfter}`);

    // POST annotate with the pick's coordinates → 201 pick + descriptor.
    const ann = await browserAnnotateAt(convA, picked.x, picked.y, 7);
    assert.equal(ann.status, 201, `annotate -> ${ann.status}: ${JSON.stringify(ann.body).slice(0, 300)}`);
    assert.equal(ann.body?.descriptor?.tagName, 'button',
      `descriptor: ${JSON.stringify(ann.body?.descriptor).slice(0, 300)}`);
    assert.ok(ann.body?.pickId && ann.body?.upload && ann.body?.marker === 7,
      `pick fields: ${JSON.stringify(ann.body).slice(0, 200)}`);

    // Clear the badge → 204; disarm → annotation.armed false.
    const clear = await browserAnnotateClear(convA);
    assert.equal(clear.status, 204, `clear -> ${clear.status}: ${JSON.stringify(clear.body).slice(0, 200)}`);
    const off = await browserAnnotateMode(convA, false);
    assert.equal(off.status, 200, `disarm -> ${off.status}: ${JSON.stringify(off.body).slice(0, 200)}`);
    assert.equal(off.body?.annotation?.armed, false,
      `disarm annotation: ${JSON.stringify(off.body?.annotation)}`);
    return `mode arm → pick seq1 (${picked.x},${picked.y}) → annotate 201 button → clear 204 → disarm; ` +
      `page #mark counter ${marksBefore}→${marksAfter} (untriggered)`;
  });

  await check('P3a2-CAPTURE armed Annotate state PNG at 1040x760', async () => {
    const dir = path.join(CAPTURE_DIR, `p3a2-${stamp}`);
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);

    // P3a1-E leaves the room disarmed on /ctl-b. Re-arm through the mode
    // route, then wait for the pane's own 1 s status poll to render the
    // Annotate toggle pressed — the capture must show the armed state,
    // not just the REST answer.
    const arm = await browserAnnotateMode(convA, true);
    assert.equal(arm.status, 200, `arm -> ${arm.status}: ${JSON.stringify(arm.body).slice(0, 200)}`);
    assert.equal(arm.body?.annotation?.armed, true,
      `arm annotation: ${JSON.stringify(arm.body?.annotation)}`);
    const mainPage = await openBrowserPane(cdpWS, convA);
    await waitFor('pane Annotate toggle shows armed', async () =>
      cdpEvaluate(mainPage.webSocketDebuggerUrl,
        `[...document.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Annotate' && b.getAttribute('aria-pressed') === 'true')`
      ).catch(() => false), 15000, 300);

    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    await delay(600);
    captureWindow(winId, path.join(dir, 'cap-annotate-armed-1040x760.png'));

    // Leave the room disarmed so P1-CAPTURES and the chromedp fallback
    // checks see the same state they did before this scenario.
    const off = await browserAnnotateMode(convA, false);
    assert.equal(off.status, 200, `disarm -> ${off.status}: ${JSON.stringify(off.body).slice(0, 200)}`);
    assert.equal(off.body?.annotation?.armed, false,
      `disarm annotation: ${JSON.stringify(off.body?.annotation)}`);
    return `armed Annotate PNG -> ${dir}/cap-annotate-armed-1040x760.png`;
  });

  // ---------- P327: native annotate hover / click / region ----------
  //
  // /tall is 3200px tall with #target centred near document y=1720; the
  // scenarios scroll to 1500 so the pick happens mid-page — the #327
  // bug was a pick that scrolled the page to the top. #clicks counts
  // clicks the page itself sees; the picker must keep it at 0.
  let p327ElemPick = null;
  let p327RegionPick = null;
  const p327TargetPoint = () => p1Eval(convA, `(() => {
    const r = document.getElementById('target').getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2),
      l: r.left, t: r.top, w: r.width, h: r.height };
  })()`);
  const p327Mouse = async (type, x, y) => {
    const tabId = await p1TabId(convA);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_mouse',
      { roomId: convA, tabId, x, y, button: 'left', clickCount: 1, type });
  };
  const p327Overlay = () => p1Eval(convA, `(() => {
    const host = document.getElementById('__nusaAnnotateOverlay');
    if (!host) return null;
    const box = host.children[0], chip = host.children[1];
    return { boxShown: !!box && box.style.display !== 'none',
      l: box ? parseFloat(box.style.left) : null, t: box ? parseFloat(box.style.top) : null,
      w: box ? parseFloat(box.style.width) : null, h: box ? parseFloat(box.style.height) : null,
      chip: chip ? chip.textContent : '', chipShown: !!chip && chip.style.display !== 'none' };
  })()`);
  // The pane left open by P3a2 auto-posts annotate for every new pick
  // seq — the designed flow — and its comment dialog then blocks the
  // next mark. Each pick scenario waits for that dialog and discards it,
  // so the REST annotate POSTs in P1 and the next pick stay unblocked.
  const p327PanePage = async () => {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const pages = await cdpPageTargets(cdpWS);
    const main = pages.find((t) => t.url.startsWith(coreOrigin()));
    assert.ok(main, 'shell page target missing');
    return main;
  };
  const p327DiscardPaneMark = async () => {
    const cardCancel = `document.querySelector('#__nusaAnnotateCard')?.shadowRoot?.querySelector('.nac-cancel')`;
    await waitFor('the native page annotation card', async () =>
      p1Eval(convA, `!!(${cardCancel})`), 15000, 300);
    await p1Eval(convA, `(${cardCancel})?.click(); true`);
    await waitFor('the native annotation card dismissed', async () =>
      !(await p1Eval(convA, `!!document.querySelector('#__nusaAnnotateCard')`)), 10000, 200);
    await waitFor('the native pick cleared', async () =>
      !(await browserStatus(convA)).body?.annotation?.pick, 10000, 200);
  };

  await check('P327-H1 hover outlines #target and the chip names it', async () => {
    const nav = await navigate(convA, `${fixtureOrigin}/tall`);
    assert.equal(nav.status, 200, `nav /tall -> ${nav.status}`);
    await waitTitle(convA, 'E2E Tall');
    const scrolled = await p1Eval(convA, 'window.scrollTo(0, 1500); window.scrollY');
    assert.equal(scrolled, 1500, `scrollTo -> ${scrolled}`);
    const arm = await browserAnnotateMode(convA, true);
    assert.equal(arm.status, 200, `arm -> ${arm.status}: ${JSON.stringify(arm.body).slice(0, 200)}`);
    assert.equal(arm.body?.annotation?.armed, true, `arm annotation: ${JSON.stringify(arm.body?.annotation)}`);

    const pt = await p327TargetPoint();
    assert.ok(pt && Number.isFinite(pt.x), `no #target point: ${JSON.stringify(pt)}`);
    await p327Mouse('move', pt.x, pt.y);
    const ov = await waitFor('the hover overlay box', async () => {
      const o = await p327Overlay().catch(() => null);
      return o && o.boxShown ? o : null;
    }, 10000, 150);
    assert.ok(ov, 'the overlay box never showed');
    for (const [got, want, side] of [[ov.l, pt.l, 'left'], [ov.t, pt.t, 'top'],
      [ov.l + ov.w, pt.l + pt.w, 'right'], [ov.t + ov.h, pt.t + pt.h, 'bottom']]) {
      assert.ok(Math.abs(got - want) <= 2, `overlay ${side} ${got} vs rect ${want}`);
    }
    assert.ok(ov.chipShown && ov.chip.startsWith('<button'),
      `chip ${JSON.stringify(ov.chip)} does not start with <button`);
    return `hover box matches #target rect within 2px (${ov.l},${ov.t} ${ov.w}x${ov.h}); chip ${JSON.stringify(ov.chip.slice(0, 40))}`;
  });

  await check('P327-C1 click pick: element pick, no scroll, page saw nothing', async () => {
    const scrollBefore = await p1Eval(convA, 'window.scrollY');
    const clicksBefore = await p1Eval(convA, `document.getElementById('clicks').textContent`);
    const pt = await p327TargetPoint();
    assert.ok(pt, 'no #target point');
    await p327Mouse('move', pt.x, pt.y);
    await p327Mouse('press', pt.x, pt.y);
    await p327Mouse('release', pt.x, pt.y);
    const picked = await waitFor('element pick', async () => {
      const s = await browserStatus(convA);
      const p = s.body?.annotation?.pick;
      return p && p.seq === 1 && p.kind === 'element' ? p : null;
    }, 10000, 150);
    p327ElemPick = picked;
    await p327DiscardPaneMark();
    assert.ok(Math.abs(picked.x - pt.x) <= 2 && Math.abs(picked.y - pt.y) <= 2,
      `pick ${JSON.stringify(picked)} vs centre ${JSON.stringify(pt)}`);
    const scrollAfter = await p1Eval(convA, 'window.scrollY');
    assert.equal(scrollAfter, scrollBefore, `scrollY moved ${scrollBefore} -> ${scrollAfter}`);
    const clicksAfter = await p1Eval(convA, `document.getElementById('clicks').textContent`);
    assert.equal(clicksAfter, clicksBefore, `page saw the click: ${clicksBefore} -> ${clicksAfter}`);
    const active = await p1Eval(convA, 'document.activeElement === document.body');
    assert.equal(active, true, 'the pick moved focus off body');
    return `pick seq1 element (${picked.x},${picked.y}) at scrollY ${scrollBefore}; clicks ${clicksBefore}; activeElement body`;
  });

  await check('P327-R1 drag pick: region pick, no scroll, page saw nothing', async () => {
    const scrollBefore = await p1Eval(convA, 'window.scrollY');
    const clicksBefore = await p1Eval(convA, `document.getElementById('clicks').textContent`);
    const pt = await p327TargetPoint();
    assert.ok(pt, 'no #target point');
    const x0 = pt.x - 100, y0 = pt.y - 60, x1 = pt.x + 100, y1 = pt.y + 60;
    await p327Mouse('move', x0, y0);
    await p327Mouse('press', x0, y0);
    await p327Mouse('move', x1, y1);
    await p327Mouse('release', x1, y1);
    const picked = await waitFor('region pick', async () => {
      const s = await browserStatus(convA);
      const p = s.body?.annotation?.pick;
      return p && p.seq === 2 && p.kind === 'region' ? p : null;
    }, 10000, 150);
    p327RegionPick = picked;
    await p327DiscardPaneMark();
    assert.ok(Math.abs(picked.width - 200) <= 2 && Math.abs(picked.height - 120) <= 2,
      `region ${JSON.stringify(picked)} vs 200x120`);
    assert.ok(Math.abs(picked.x - x0) <= 2 && Math.abs(picked.y - y0) <= 2,
      `region corner ${picked.x},${picked.y} vs ${x0},${y0}`);
    const scrollAfter = await p1Eval(convA, 'window.scrollY');
    assert.equal(scrollAfter, scrollBefore, `scrollY moved ${scrollBefore} -> ${scrollAfter}`);
    const clicksAfter = await p1Eval(convA, `document.getElementById('clicks').textContent`);
    assert.equal(clicksAfter, clicksBefore, `page saw the drag: ${clicksBefore} -> ${clicksAfter}`);
    return `pick seq2 region ${picked.width}x${picked.height} at ${picked.x},${picked.y}; scrollY ${scrollBefore}; clicks ${clicksBefore}`;
  });

  await check('P327-P1 annotate POSTs: element 201 + region 201, then disarm', async () => {
    assert.ok(p327ElemPick && p327RegionPick, 'earlier picks missing');
    const el = await browserAnnotateAt(convA, p327ElemPick.x, p327ElemPick.y, 11);
    assert.equal(el.status, 201, `element annotate -> ${el.status}: ${JSON.stringify(el.body).slice(0, 300)}`);
    assert.equal(el.body?.descriptor?.tagName, 'button',
      `element descriptor: ${JSON.stringify(el.body?.descriptor).slice(0, 200)}`);
    const rg = await browserAnnotateRegion(convA, p327RegionPick.x, p327RegionPick.y,
      p327RegionPick.width, p327RegionPick.height, 12);
    assert.equal(rg.status, 201, `region annotate -> ${rg.status}: ${JSON.stringify(rg.body).slice(0, 300)}`);
    assert.equal(rg.body?.descriptor?.kind, 'region',
      `region descriptor: ${JSON.stringify(rg.body?.descriptor).slice(0, 200)}`);
    const off = await browserAnnotateMode(convA, false);
    assert.equal(off.status, 200, `disarm -> ${off.status}: ${JSON.stringify(off.body).slice(0, 200)}`);
    assert.equal(off.body?.annotation?.armed, false,
      `disarm annotation: ${JSON.stringify(off.body?.annotation)}`);
    return `element annotate 201 (${el.body?.descriptor?.tagName}) + region annotate 201 (${rg.body?.descriptor?.kind}) → disarm`;
  });

  // ---------- P417: the mark screenshot must not contain the picker chrome ----------
  //
  // For each mark kind the same REST POST runs twice on /tall at
  // scrollY 1500: once with the picker disarmed (baseline — no card, no
  // outline) and once with a real pick's card open and answered in
  // place ("half a sent", screenshot unticked). The pane left open
  // posts its own annotate for every pick, so the armed POST retries
  // its 409s; the saved PNGs must be pixel-identical — the card and the
  // pick outline are chrome, not page. Afterwards the card keeps its
  // text, its unticked box, its focus, and its opacity.
  await check('P417-S1 annotation screenshot: no comment card, no outline, card survives', async () => {
    const dir = path.join(CAPTURE_DIR, `p417-${stamp}`);
    fs.mkdirSync(dir, { recursive: true });
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');

    // Self-contained: --only P417 skips the P327 scenarios, so the page,
    // the scroll, and the pane are set up here.
    const nav = await navigate(convA, `${fixtureOrigin}/tall`);
    assert.equal(nav.status, 200, `nav /tall -> ${nav.status}`);
    await waitTitle(convA, 'E2E Tall');
    const scrolled = await p1Eval(convA, 'window.scrollTo(0, 1500); window.scrollY');
    assert.equal(scrolled, 1500, `scrollTo -> ${scrolled}`);
    const panePage = await openBrowserPane(cdpWS, convA);
    const winId = shellWindowId(electron1.pid);

    const pt = await p327TargetPoint();
    assert.ok(pt && Number.isFinite(pt.x), `no #target point: ${JSON.stringify(pt)}`);
    // One body per kind, shared by the baseline and the armed POST — the
    // badge number and rect must match or the pixels cannot.
    const rx = pt.x - 100, ry = pt.y - 60;
    const marks = [
      { kind: 'element', marker: 21,
        body: { kind: 'element', x: pt.x, y: pt.y },
        pick: async () => {
          await p327Mouse('move', pt.x, pt.y);
          await p327Mouse('press', pt.x, pt.y);
          await p327Mouse('release', pt.x, pt.y);
        },
        finish: 'cancel' },
      { kind: 'region', marker: 22,
        body: { kind: 'region', x: rx, y: ry, width: 200, height: 120 },
        pick: async () => {
          await p327Mouse('move', rx, ry);
          await p327Mouse('press', rx, ry);
          await p327Mouse('move', pt.x + 100, pt.y + 60);
          await p327Mouse('release', pt.x + 100, pt.y + 60);
        },
        finish: 'add' },
      { kind: 'page', marker: 23,
        body: { kind: 'page' },
        pick: async () => {
          await p327Mouse('move', pt.x, pt.y);
          await p327Mouse('press', pt.x, pt.y);
          await p327Mouse('release', pt.x, pt.y);
        },
        finish: 'cancel' },
    ];

    // The pane's own annotate for the pick holds the mark guard; retry
    // the 409 for at most ten seconds.
    const postMark = async (body, marker) => {
      const deadline = Date.now() + 10000;
      for (;;) {
        const r = await httpJSON(`${coreOrigin()}/api/conversations/${convA}/browser/annotate`,
          { method: 'POST', headers: apiHeaders(), body: JSON.stringify({ ...body, marker }) });
        if (r.status !== 409 || Date.now() >= deadline) return r;
        await delay(250);
      }
    };
    const uploadPNG = (uploadId) => {
      const upDir = path.join(storageDir, 'uploads', uploadId);
      const file = fs.readdirSync(upDir).find((f) => f.endsWith('.png'));
      assert.ok(file, `no png under ${upDir}`);
      return path.join(upDir, file);
    };
    const pixelDiff = (a, b, out) => {
      const res = spawnSync('compare', ['-metric', 'AE', a, b, out], { encoding: 'utf8' });
      assert.equal(res.error, undefined, `compare failed: ${res.error}`);
      const n = parseInt((res.stderr || '').trim().split(/\s+/).pop(), 10);
      assert.ok(Number.isFinite(n), `compare gave no AE count: ${JSON.stringify(res.stderr)}`);
      return n;
    };
    const cardState = () => p1Eval(convA, `(() => {
      const h = document.getElementById('__nusaAnnotateCard');
      const st = { missing: false, text: null, shotChecked: null, activeIsTA: false,
        cardOpacity: null, overlayOpacity: null, veil: 'gone' };
      if (!h || !h.shadowRoot) { st.missing = true; return st; }
      const r = h.shadowRoot;
      const ta = r.querySelector('.nac-ta');
      const shot = r.querySelector('.nac-shot input');
      const op = (id) => { const e = document.getElementById(id); return e ? getComputedStyle(e).opacity : null; };
      st.text = ta ? ta.value : null;
      st.shotChecked = shot ? shot.checked : null;
      st.activeIsTA = !!(ta && r.activeElement === ta);
      st.cardOpacity = op('__nusaAnnotateCard');
      st.overlayOpacity = op('__nusaAnnotateOverlay');
      st.veil = window.__nusaAnnotateVeil === undefined ? 'gone' : 'present';
      return st;
    })()`);
    const finishCard = async (which) => {
      const sel = which === 'add' ? '.nac-add' : '.nac-cancel';
      await p1Eval(convA, `(() => {
        const h = document.getElementById('__nusaAnnotateCard');
        const b = h && h.shadowRoot && h.shadowRoot.querySelector('${sel}');
        if (b) b.click();
        return !!b;
      })()`);
      await waitFor('the comment card dismissed', async () =>
        !(await p1Eval(convA, `!!document.querySelector('#__nusaAnnotateCard')`)), 10000, 200);
      // The pane clears the pick on its next status poll after the
      // card's answer; a clear that lands mid-mark is a server no-op,
      // so give the poll and the REST round-trip room.
      await waitFor('the native pick cleared', async () =>
        !(await browserStatus(convA)).body?.annotation?.pick, 20000, 300);
    };

    // Phase 1 — baselines, picker disarmed. Phase 2 arms once and takes
    // the three picks back to back: the page picker's seq climbs 1, 2, 3
    // inside one install, and the open pane's dedup (nativePickSeq,
    // handledResult) only accepts a pick whose seq grew — a disarm and
    // re-arm between picks restarts it at 1, which the pane then mistakes
    // for the pick it already answered.
    const off = await browserAnnotateMode(convA, false);
    assert.equal(off.status, 200, `disarm -> ${off.status}`);
    // The pane's pick dedup (triedPick/nativePickSeq) only resets when its
    // 1s status poll observes armed:false; prove that observation landed
    // before re-arming, or a picker seq restart reads as an old pick.
    // The epoch redesign itself is #442.
    await waitFor('the pane observed annotate disarm', async () => cdpEvaluate(panePage.webSocketDebuggerUrl, `(() => {
      const b = document.querySelector('button[aria-label="Annotate"]');
      return !!b && b.getAttribute('aria-pressed') === 'false';
    })()`), 10000, 200);
    await cdpEvaluate(panePage.webSocketDebuggerUrl,
      'new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))', 5000, true);
    const baselines = {};
    for (const m of marks) {
      const base = await postMark(m.body, m.marker);
      assert.equal(base.status, 201, `${m.kind} baseline annotate -> ${base.status}: ${JSON.stringify(base.body).slice(0, 300)}`);
      const baseOut = path.join(dir, `p417-${m.kind}-baseline.png`);
      fs.copyFileSync(uploadPNG(base.body.upload), baseOut);
      baselines[m.kind] = baseOut;
    }

    const arm = await browserAnnotateMode(convA, true);
    assert.equal(arm.status, 200, `arm -> ${arm.status}: ${JSON.stringify(arm.body).slice(0, 200)}`);
    assert.equal(arm.body?.annotation?.armed, true, `arm annotation: ${JSON.stringify(arm.body?.annotation)}`);

    const uploadCount = () => fs.readdirSync(path.join(storageDir, 'uploads')).length;
    const results = [];
    for (const [i, m] of marks.entries()) {
      const seq = i + 1;
      const uploadsBefore = uploadCount();
      await m.pick();
      await waitFor(`${m.kind} pick seq ${seq}`, async () => {
        const p = (await browserStatus(convA)).body?.annotation?.pick;
        return p && p.seq === seq ? p : null;
      }, 10000, 150);
      await waitFor('the comment card', async () =>
        p1Eval(convA, `!!document.querySelector('#__nusaAnnotateCard')?.shadowRoot?.querySelector('.nac-ta')`),
        10000, 200);
      const typed = await p1Eval(convA, `(() => {
        const h = document.getElementById('__nusaAnnotateCard');
        if (!h || !h.shadowRoot) return false;
        const r = h.shadowRoot;
        const ta = r.querySelector('.nac-ta');
        const shot = r.querySelector('.nac-shot input');
        if (!ta || !shot) return false;
        ta.value = 'half a sent';
        ta.dispatchEvent(new Event('input', { bubbles: true }));
        shot.checked = false;
        shot.dispatchEvent(new Event('change', { bubbles: true }));
        return true;
      })()`);
      assert.equal(typed, true, 'could not fill the comment card');

      // Park the pointer off the picked element: the real press leaves
      // :hover on it, and a hover style is page pixels, not chrome —
      // the baseline has no pointer at all.
      await p327Mouse('move', 8, 8);
      await delay(300);

      // The open pane posts its own annotate for the pick on its 1s
      // status poll and does not retry a 409. Wait for its upload — one
      // more entry under uploads/ — so the mark guard is provably free
      // before ours runs; the 409 retry below stays as the margin.
      await waitFor(`the pane's ${m.kind} mark stored`, async () =>
        uploadCount() > uploadsBefore, 20000, 250);
      const armed = await postMark(m.body, m.marker);
      assert.equal(armed.status, 201, `${m.kind} armed annotate -> ${armed.status}: ${JSON.stringify(armed.body).slice(0, 300)}`);
      const armedPNG = uploadPNG(armed.body.upload);
      const armedOut = path.join(dir, `p417-${m.kind}-armed.png`);
      fs.copyFileSync(armedPNG, armedOut);

      const ae = pixelDiff(baselines[m.kind], armedOut, path.join(dir, `p417-${m.kind}-diff.png`));
      assert.equal(ae, 0,
        `${m.kind}: armed PNG differs from baseline by ${ae} px — the card or outline leaked into the capture`);

      const st = await cardState();
      assert.deepEqual(st, { missing: false, text: 'half a sent', shotChecked: false,
        activeIsTA: true, cardOpacity: '1', overlayOpacity: '1', veil: 'gone' },
        `${m.kind}: card state after capture = ${JSON.stringify(st)}`);
      captureWindow(winId, path.join(dir, `p417-${m.kind}-card-open.png`));

      await finishCard(m.finish);
      if (m.finish === 'add') {
        await waitFor('the composer shows the comment', async () =>
          cdpEvaluate(panePage.webSocketDebuggerUrl,
            `document.body.innerText.includes('half a sent')`).catch(() => false),
          10000, 300);
      }
      results.push(`${m.kind} AE=0, card kept text/focus/opacity`);
    }

    const finalOff = await browserAnnotateMode(convA, false);
    assert.equal(finalOff.status, 200, `final disarm -> ${finalOff.status}`);
    return `${results.join('; ')} -> ${dir}`;
  });

  await check('P327-CAPTURE hover overlay PNGs at 1040x760 and 480x360', async () => {
    const dir = path.join(CAPTURE_DIR, `p327-${stamp}`);
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);

    // Re-arm and put the pane on /tall so the in-page overlay is what
    // the window capture shows.
    const arm = await browserAnnotateMode(convA, true);
    assert.equal(arm.status, 200, `arm -> ${arm.status}: ${JSON.stringify(arm.body).slice(0, 200)}`);
    assert.equal(arm.body?.annotation?.armed, true,
      `arm annotation: ${JSON.stringify(arm.body?.annotation)}`);
    await openBrowserPane(cdpWS, convA);
    const pt = await p327TargetPoint();
    assert.ok(pt, 'no #target point');
    await p327Mouse('move', pt.x, pt.y);

    // Wait on the page target itself — the overlay is a DOM element,
    // so CDP sees it the moment the pointermove handler drew it.
    const pages = await cdpPageTargets(cdpWS);
    const tallPage = pages.find((t) => t.url.startsWith(`${fixtureOrigin}/tall`));
    assert.ok(tallPage, 'no /tall page target for the overlay wait');
    await waitFor('the hover overlay drawn in the page', async () =>
      cdpEvaluate(tallPage.webSocketDebuggerUrl,
        `(() => { const h = document.getElementById('__nusaAnnotateOverlay'); const b = h && h.children[0]; return !!(b && b.style.display !== 'none'); })()`
      ).catch(() => false), 10000, 200);

    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    await delay(600);
    captureWindow(winId, path.join(dir, 'cap-hover-1040x760.png'));
    execFileSync('xdotool', ['windowsize', '--sync', winId, '480', '360']);
    await delay(600);
    captureWindow(winId, path.join(dir, 'cap-hover-480x360.png'));

    // Leave the room the way the earlier scenarios found it: disarmed,
    // back on /ctl-b for the pane captures that follow.
    const off = await browserAnnotateMode(convA, false);
    assert.equal(off.status, 200, `disarm -> ${off.status}: ${JSON.stringify(off.body).slice(0, 200)}`);
    assert.equal(off.body?.annotation?.armed, false,
      `disarm annotation: ${JSON.stringify(off.body?.annotation)}`);
    const nav = await navigate(convA, `${fixtureOrigin}/ctl-b`);
    assert.equal(nav.status, 200, `nav /ctl-b -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control B');
    return `hover overlay PNGs -> ${dir}/cap-hover-1040x760.png + cap-hover-480x360.png`;
  });

  await check('P1-CAPTURES six Browser pane PNGs at 1040x760 and 480x360', async () => {
    const runId = `p1c5-${stamp}`;
    const dir = path.join(CAPTURE_DIR, runId);
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);

    // Room A state for the captures: two tabs, the active one carrying
    // /ctl -> /ctl-b history so Back is enabled in the pane.
    let nav = await navigate(convA, `${fixtureOrigin}/ctl`);
    assert.equal(nav.status, 200, `nav /ctl -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control');
    nav = await navigate(convA, `${fixtureOrigin}/ctl-b`);
    assert.equal(nav.status, 200, `nav /ctl-b -> ${nav.status}`);
    await waitTitle(convA, 'E2E Control B');
    // P1c4: REST NewTab answers the page with no image under a live
    // lease — the pane shows the tab, so no screenshot is taken (before
    // the fix this 502'd on the unplaced view's failed capture).
    const second = await browserNewTab(convA, `${fixtureOrigin}/one`);
    assert.equal(second.status, 201, `new tab -> ${second.status}: ${JSON.stringify(second.body).slice(0, 200)}`);
    assert.ok(second.body?.data?.page?.url?.endsWith('/one'),
      `new tab page.url: ${JSON.stringify(second.body?.data?.page).slice(0, 200)}`);
    assert.equal(second.body?.data?.image, undefined,
      `new tab response carries an image: ${JSON.stringify(second.body?.data).slice(0, 200)}`);
    await waitFor('second tab settles', async () => {
      const s = await browserStatus(convA);
      return (s.body?.tabs || []).length === 2 ? s.body.tabs : null;
    }, 10000, 200);
    // NewTab makes the new tab current; select the history-carrying
    // tab back so the pane's Back stays enabled. P1c4 fixed SelectTab
    // the same way — page answer, no image, no unplaced-view capture.
    const tabsNow = (await browserStatus(convA)).body?.tabs || [];
    const inactive = tabsNow.find((t) => !t.active);
    assert.ok(inactive?.id, `no inactive tab to select: ${JSON.stringify(tabsNow)}`);
    const sel = await browserSelectTab(convA, inactive.id);
    assert.equal(sel.status, 200, `select tab -> ${sel.status}: ${JSON.stringify(sel.body).slice(0, 200)}`);
    assert.equal(sel.body?.data?.image, undefined,
      `select response carries an image: ${JSON.stringify(sel.body?.data).slice(0, 200)}`);
    const tabsAfter = (await browserStatus(convA)).body?.tabs || [];
    const activeTab = tabsAfter.find((t) => t.active);
    assert.ok(activeTab?.url?.endsWith('/ctl-b'),
      `active tab is ${JSON.stringify(activeTab)} — expected the /ctl-b tab`);
    await openBrowserPane(cdpWS, convA);

    const shots = [];
    for (const [size, file] of [
      ['1040x760', 'cap-a-back-enabled-1040x760.png'],
      ['480x360', 'cap-a-back-enabled-480x360.png'],
    ]) {
      const [w, h] = size.split('x').map(Number);
      execFileSync('xdotool', ['windowsize', '--sync', winId, String(w), String(h)]);
      await delay(600);
      captureWindow(winId, path.join(dir, file));
      shots.push(`${size}/${file}`);
    }

    // cap-b: device preset mobile. The pane's own device <select> is a
    // native-widget-free custom control driven by pointer events the
    // harness cannot aim without a real pointer; the REST PUT drives the
    // same App.SetDevicePreset the control calls, so the pane renders
    // the mobile state either way — reported as a deviation.
    const dev = await browserDevice(convA, 'mobile');
    assert.equal(dev.status, 200, `device mobile -> ${dev.status}`);
    await waitFor('status reports mobile preset', async () => {
      const s = await browserStatus(convA);
      return s.body?.device?.preset === 'mobile' ? s.body.device : null;
    }, 8000, 200);
    await delay(800);
    for (const [size, file] of [
      ['1040x760', 'cap-b-device-mobile-1040x760.png'],
      ['480x360', 'cap-b-device-mobile-480x360.png'],
    ]) {
      const [w, h] = size.split('x').map(Number);
      execFileSync('xdotool', ['windowsize', '--sync', winId, String(w), String(h)]);
      await delay(600);
      captureWindow(winId, path.join(dir, file));
      shots.push(`${size}/${file}`);
    }
    const devBack = await browserDevice(convA, 'desktop');
    assert.equal(devBack.status, 200, `device desktop -> ${devBack.status}`);

    // cap-c: Stop shown while /slow loads. The pane's toolbar swaps
    // Reload for Stop from the status poll's page.loading; give the UI
    // one poll cycle after the load commits, capture, then stop.
    const slowNav = navigate(convA, `${fixtureOrigin}/slow`);
    await waitFor('slow load committed (page.loading true)', async () => {
      const s = await browserStatus(convA);
      return s.body?.page?.loading === true ? s.body.page : null;
    }, 10000, 150);
    await delay(1800); // one UI status poll so the toolbar shows Stop
    for (const [size, file] of [
      ['1040x760', 'cap-c-loading-1040x760.png'],
      ['480x360', 'cap-c-loading-480x360.png'],
    ]) {
      const [w, h] = size.split('x').map(Number);
      execFileSync('xdotool', ['windowsize', '--sync', winId, String(w), String(h)]);
      await delay(400);
      captureWindow(winId, path.join(dir, file));
      shots.push(`${size}/${file}`);
    }
    const stop = await browserStop(convA);
    assert.equal(stop.status, 200, `cap-c stop -> ${stop.status}`);
    const slowResult = await slowNav;
    if (slowResult.status !== 200) {
      assert.equal(slowResult.status, 502, `cap-c navigate -> ${slowResult.status}`);
    }
    // Leave room A settled on a real page for C11's chromedp fallback.
    nav = await navigate(convA, `${fixtureOrigin}/one`);
    assert.equal(nav.status, 200, `cap cleanup nav -> ${nav.status}`);
    await waitTitle(convA, FIXTURE_TITLES['/one']);
    evidence('p1c3b2-captures.json', { dir, shots, winId });
    return `${shots.length} PNGs in ${dir}`;
  });

  console.log('== P1c5: blank native page in window captures — diagnose ==');
  await check('P1c5-DIAG probe/bounds/bridge-shot vs X11 capture', async () => {
    // Room A: two tabs, /one active on tab 1, pane open, view placed.
    const diagDir = path.join(CAPTURE_DIR, 'p1c5');
    fs.mkdirSync(diagDir, { recursive: true });
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL');
    const pages = await cdpPageTargets(cdpWS);
    const mainPage = pages.find((t) => t.url.startsWith(coreURL));
    assert.ok(mainPage, 'shell page target missing');
    const { PROBE } = await import('../src/native-browser.cjs');

    // (a) five probe ticks, 120 ms apart — what place() sees.
    const probes = [];
    for (let i = 0; i < 5; i++) {
      probes.push(await cdpEvaluate(mainPage.webSocketDebuggerUrl, PROBE).catch((e) => `ERR ${e.message}`));
      await delay(120);
    }

    // (b) the active tab's page target state — Chromium's own view of
    // visibility and size (the same signal C7b used).
    const status = await browserStatus(convA);
    const activeREST = (status.body?.tabs || []).find((t) => t.active);
    const tabPages = pages.filter((t) => t.url.startsWith(fixtureOrigin));
    const viewStates = [];
    for (const t of tabPages) {
      viewStates.push({ url: t.url, ...(await cdpViewState(t.webSocketDebuggerUrl).catch(() => null)) });
    }

    // (c) the bridge's own screenshot of the active tab — capturePage
    // reads the view's backing, independent of X11 compositing. A
    // failure is itself the datum: record it, do not abort.
    const activeBridge = activeREST ? await p1TabId(convA) : null;
    let bridgePNG = null;
    let bridgeErr = null;
    if (activeBridge) {
      try {
        const shot = await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_screenshot',
          { roomId: convA, tabId: activeBridge, format: 'png' });
        const img = (shot.content || []).find((c) => c.type === 'image');
        if (img?.data) {
          bridgePNG = path.join(diagDir, 'bridge.png');
          fs.writeFileSync(bridgePNG, Buffer.from(img.data, 'base64'));
        } else {
          bridgeErr = 'no image content';
        }
      } catch (e) {
        bridgeErr = String(e.message || e).slice(0, 300);
      }
    }

    // Pixel metric: fraction of pixels darker than 80% gray (negated
    // threshold) — page text and UI chrome register; a blank white page
    // does not.
    const ink = (file) => {
      try {
        return Number(execFileSync('magick', [file, '-colorspace', 'Gray', '-threshold', '80%', '-negate',
          '-format', '%[fx:mean]', 'info:'], { encoding: 'utf8' }).trim());
      } catch { return null; }
    };

    // (d) X11 captures of the same moment, three ways.
    const x11 = {};
    try {
      const winId = shellWindowId(electron1.pid);
      const xwin = execFileSync('xwininfo', ['-id', winId], { encoding: 'utf8' });
      const num = (re) => Number((xwin.match(re) || [])[1]);
      const geom = { x: num(/Absolute upper-left X:\s+(\d+)/), y: num(/Absolute upper-left Y:\s+(\d+)/),
        w: num(/Width:\s+(\d+)/), h: num(/Height:\s+(\d+)/) };
      const capWindow = path.join(diagDir, 'x11-window.png');
      captureWindow(winId, capWindow);
      const capRoot = path.join(diagDir, 'x11-root.png');
      execFileSync('magick', ['import', '-window', 'root', capRoot]);
      const capCrop = path.join(diagDir, 'x11-root-crop.png');
      execFileSync('magick', [capRoot, '-crop', `${geom.w}x${geom.h}+${geom.x}+${geom.y}+0`, '+repage', capCrop]);
      x11.window = { path: capWindow, ink: ink(capWindow) };
      x11.rootCrop = { path: capCrop, ink: ink(capCrop) };
      x11.root = { path: capRoot, ink: ink(capRoot) };
      x11.geom = geom;
      x11.winId = winId;
    } catch (e) {
      x11.error = String(e.message || e).slice(0, 300);
    }

    const report = {
      probes, activeREST, viewStates, bridgeErr,
      bridgePNG: bridgePNG ? { path: bridgePNG, ink: ink(bridgePNG) } : null,
      x11,
    };
    fs.writeFileSync(path.join(diagDir, 'diag.json'), JSON.stringify(report, null, 2));
    const b = report.bridgePNG?.ink;
    const w = report.x11.window?.ink;
    const r = report.x11.rootCrop?.ink;
    return `probe=${JSON.stringify(probes[4])} views=${JSON.stringify(viewStates)} ` +
      `bridgeInk=${b} windowInk=${w} rootCropInk=${r} bridgeErr=${bridgeErr} -> ${diagDir}/diag.json`;
  });

  console.log('== P4a: logins and vault on native tabs (room A, native) ==');

  await check('P4a-L1 submit /login -> loginOffer; save true -> vault lists it', async () => {
    let nav = await navigate(convA, `${fixtureOrigin}/login`);
    assert.equal(nav.status, 200, `nav /login -> ${nav.status}`);
    await waitTitle(convA, 'E2E Login');
    const tabId = await p1ActiveTabId(convA);
    // Type both fields through the bridge's insert_text — the same
    // primitive secret type uses; the password never enters an
    // evaluate expression.
    await p1Eval(convA, `document.getElementById('lu').focus()`, tabId);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'e2e-user' });
    await p1Eval(convA, `document.getElementById('lp').focus()`, tabId);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'e2e-pass-1' });
    // kb.Encode's Enter sequence: keyDown, char, keyUp — the char event
    // carries text '\r'. Enter in the password field both submits the
    // form (handler marks the page, no navigation) and trips the tap's
    // keydown report.
    for (const type of ['keyDown', 'char', 'keyUp']) {
      await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_key_event',
        { roomId: convA, tabId, type, key: 'Enter', code: 'Enter', text: '\r', windowsVirtualKeyCode: 13, modifiers: 0 });
    }
    const marked = await waitFor('login-ok marker', async () => {
      const v = await p1Eval(convA, `document.getElementById('lmsg').textContent`, tabId);
      return v === 'login-ok' ? v : null;
    }, 5000, 100);
    assert.equal(marked, 'login-ok');
    // The tap buffered the submit; the capture loop's next drain turns
    // it into the pending offer the status route reports.
    const offer = await waitFor('status.loginOffer', async () => {
      const s = await browserStatus(convA);
      return s.body?.loginOffer || null;
    }, 8000, 200);
    assert.ok(offer.id, `offer shape: ${JSON.stringify(offer)}`);
    assert.equal(offer.username, 'e2e-user', `offer username: ${JSON.stringify(offer)}`);
    assert.ok(String(offer.origin).includes('127.0.0.1'), `offer origin: ${offer.origin}`);
    const dec = await loginOfferDecide(convA, { id: offer.id, save: true });
    assert.equal(dec.status, 200, `login-offer save -> ${dec.status}: ${JSON.stringify(dec.body).slice(0, 300)}`);
    const st = await browserStatus(convA);
    assert.equal(st.body?.loginOffer, undefined, `offer still pending: ${JSON.stringify(st.body?.loginOffer)}`);
    const list = await browserLoginsAll();
    assert.equal(list.status, 200, `logins -> ${list.status}`);
    const saved = (list.body?.data || []).find((l) =>
      l.origin === fixtureOrigin && l.username === 'e2e-user');
    assert.ok(saved?.id, `saved login missing: ${JSON.stringify(list.body).slice(0, 300)}`);
    assert.equal(saved.profile, 'default', `profile ${saved.profile}`);
    // The page-scoped list agrees.
    const page = await browserLogins(convA);
    assert.equal(page.status, 200, `page logins -> ${page.status}`);
    assert.ok((page.body?.data || []).some((l) => l.id === saved.id),
      `page logins missing ${saved.id}: ${JSON.stringify(page.body).slice(0, 300)}`);
    evidence('p4a-l1-save.json', { offer, saved: { id: saved.id, origin: saved.origin, username: saved.username } });
    return `offer ${offer.id} saved -> login ${saved.id} (${saved.origin})`;
  });

  await check('P4a-L2 revisit /login -> autofill fills the saved values', async () => {
    const nav = await navigate(convA, `${fixtureOrigin}/login`);
    assert.equal(nav.status, 200, `nav /login -> ${nav.status}`);
    await waitTitle(convA, 'E2E Login');
    const list = await browserLoginsAll();
    const saved = (list.body?.data || []).find((l) =>
      l.origin === fixtureOrigin && l.username === 'e2e-user');
    assert.ok(saved?.id, `no saved login to autofill: ${JSON.stringify(list.body).slice(0, 300)}`);
    const r = await loginAutofill(convA, saved.id);
    assert.equal(r.status, 200, `autofill -> ${r.status}: ${JSON.stringify(r.body).slice(0, 300)}`);
    const tabId = await p1ActiveTabId(convA);
    const vals = await waitFor('autofilled values', async () => {
      const v = await p1Eval(convA,
        `({u: document.getElementById('lu').value, p: document.getElementById('lp').value})`, tabId);
      return v?.u === 'e2e-user' && v?.p === 'e2e-pass-1' ? v : null;
    }, 8000, 150);
    assert.equal(vals.u, 'e2e-user');
    assert.equal(vals.p, 'e2e-pass-1');
    // Autofill fills only — it never submits, so no new offer appears.
    const st = await browserStatus(convA);
    assert.equal(st.body?.loginOffer, undefined, `autofill raised an offer: ${JSON.stringify(st.body?.loginOffer)}`);
    evidence('p4a-l2-autofill.json', { loginId: saved.id, vals: { u: vals.u, p: '***' } });
    return `autofill ${saved.id}: username+password landed, no offer`;
  });

  await check('P4a-L3 secret type is agent-tool only; insert_text bridge smoke', async () => {
    // browser_type's secret branch (and vault fill) have no REST route —
    // REST exposes eval/click/key/insert_text primitives only; the
    // secret path itself is covered by native_secrets_test.go's
    // sentinel/order assertions. Smoke the one primitive it relies on:
    // insert_text lands in the focused field and nowhere else.
    const tabId = await p1ActiveTabId(convA);
    await p1Eval(convA, `document.getElementById('lp').focus()`, tabId);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'smoke-secret' });
    const got = await waitFor('smoke text in focused field', async () => {
      const v = await p1Eval(convA, `({
        active: document.activeElement && document.activeElement.id,
        lp: document.getElementById('lp').value,
        lu: document.getElementById('lu').value })`, tabId);
      return v?.lp?.endsWith('smoke-secret') ? v : null;
    }, 5000, 100);
    assert.equal(got.active, 'lp', `focus moved: ${JSON.stringify(got)}`);
    assert.equal(got.lu, 'e2e-user', `username field changed: ${JSON.stringify(got)}`);
    return 'insert_text appended only to the focused password field; secret type covered by unit tests';
  });

  await check('P4a-L4 DELETE /api/browser/logins/{id} -> 204; list drops it', async () => {
    const before = await browserLoginsAll();
    const saved = (before.body?.data || []).find((l) =>
      l.origin === fixtureOrigin && l.username === 'e2e-user');
    assert.ok(saved?.id, `no saved login to delete: ${JSON.stringify(before.body).slice(0, 300)}`);
    const del = await loginDelete(saved.id);
    assert.equal(del.status, 204, `delete -> ${del.status}: ${JSON.stringify(del.body).slice(0, 300)}`);
    const after = await browserLoginsAll();
    assert.equal(after.status, 200, `logins -> ${after.status}`);
    assert.ok(!(after.body?.data || []).some((l) => l.id === saved.id),
      `login ${saved.id} still listed: ${JSON.stringify(after.body).slice(0, 300)}`);
    // The page-scoped list agrees.
    const page = await browserLogins(convA);
    assert.ok(!(page.body?.data || []).some((l) => l.id === saved.id),
      `page logins still show ${saved.id}`);
    return `login ${saved.id} deleted; global and page lists clean`;
  });

  await check('P4a-L5 login-offer unknown id -> 404 login offer not found', async () => {
    const r = await loginOfferDecide(convA, { id: 'offer_does_not_exist', save: false });
    assert.equal(r.status, 404, `unknown offer -> ${r.status}: ${JSON.stringify(r.body).slice(0, 300)}`);
    assert.ok(JSON.stringify(r.body).includes('login offer not found'),
      `problem text: ${JSON.stringify(r.body).slice(0, 300)}`);
    return 'unknown offer id -> 404 "login offer not found"';
  });

  await check('P4b-CAPTURE login-offer chip/popover PNG at 1040x760, dismissed via UI', async () => {
    const dir = path.join(CAPTURE_DIR, `p4b-${stamp}`);
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);

    // L1's submit flow leaves a pending offer (the vault is empty again
    // after L4). The pane's 1 s status poll renders the address-bar chip;
    // open its popover for the capture, then dismiss through its own UI.
    let nav = await navigate(convA, `${fixtureOrigin}/login`);
    assert.equal(nav.status, 200, `nav /login -> ${nav.status}`);
    await waitTitle(convA, 'E2E Login');
    const tabId = await p1ActiveTabId(convA);
    await p1Eval(convA, `document.getElementById('lu').focus()`, tabId);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'e2e-user' });
    await p1Eval(convA, `document.getElementById('lp').focus()`, tabId);
    await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_insert_text',
      { roomId: convA, tabId, text: 'e2e-pass-cap' });
    for (const type of ['keyDown', 'char', 'keyUp']) {
      await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_key_event',
        { roomId: convA, tabId, type, key: 'Enter', code: 'Enter', text: '\r', windowsVirtualKeyCode: 13, modifiers: 0 });
    }
    const marked = await waitFor('login-ok marker', async () => {
      const v = await p1Eval(convA, `document.getElementById('lmsg').textContent`, tabId);
      return v === 'login-ok' ? v : null;
    }, 5000, 100);
    assert.equal(marked, 'login-ok');
    const offer = await waitFor('status.loginOffer', async () => {
      const s = await browserStatus(convA);
      return s.body?.loginOffer || null;
    }, 8000, 200);
    assert.ok(offer?.id, `no offer in status: ${JSON.stringify(offer)}`);

    // P1-CAPTURES leaves the window at 480x360, where the pane's chrome
    // leaves the slot under the placed-view minimum — size it for the
    // capture before the pane opens, not after.
    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    const mainPage = await openBrowserPane(cdpWS, convA);
    await waitFor('pane shows the Save login? chip', async () =>
      cdpEvaluate(mainPage.webSocketDebuggerUrl,
        `!!document.querySelector('button[aria-label="Save login?"]')`
      ).catch(() => false), 15000, 300);
    await cdpEvaluate(mainPage.webSocketDebuggerUrl,
      `document.querySelector('button[aria-label="Save login?"]')?.click(); true`);
    await waitFor('Save this login popover', async () =>
      cdpEvaluate(mainPage.webSocketDebuggerUrl,
        `[...document.querySelectorAll('[role="dialog"]')].some((d) => d.getAttribute('aria-label') === 'Save this login?') && [...document.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Save login')`
      ).catch(() => false), 10000, 200);

    await delay(600);
    captureWindow(winId, path.join(dir, 'cap-login-offer-chip-1040x760.png'));

    // Dismiss through the pane's own button — the UI path, not REST —
    // so no offer is left pending for the chromedp fallback checks.
    await cdpEvaluate(mainPage.webSocketDebuggerUrl,
      `[...document.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Not now')?.click(); true`);
    await waitFor('offer dismissed through the UI', async () => {
      const s = await browserStatus(convA);
      return s.body?.loginOffer ? null : true;
    }, 10000, 300);
    return `login-offer banner PNG -> ${dir}/cap-login-offer-1040x760.png; dismissed via Not now`;
  });

  console.log('== P4c: profiles on native tabs ==');

  await check('P4C-P same-profile rooms share a cookie; another profile does not', async () => {
    // convA and convB both hold default-profile tabs on the fixture
    // origin — one partition per profile, shared across rooms. A cookie
    // set through room A's page is visible in room B's. A fresh room
    // switched to "work" before its first open lands in the work
    // partition and sees none of it.
    await p1Eval(convA, `document.cookie = 'p4cp=shared;path=/'`);
    const seen = await p1Eval(convB, `document.cookie`);
    assert.ok(String(seen).includes('p4cp=shared'), `room B cookie: ${seen}`);

    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    convWork = room.convID;
    // "work" must exist as a stored profile — a switch alone only names
    // a partition; delete answers the store's 404 for a name it never
    // wrote, same as chromedp.
    const saved = await browserProfileSave('work', {});
    assert.equal(saved.status, 200, `save work -> ${saved.status}: ${JSON.stringify(saved.body).slice(0, 200)}`);
    const sw = await browserProfile(convWork, 'work');
    assert.equal(sw.status, 200, `switch -> ${sw.status}: ${JSON.stringify(sw.body).slice(0, 200)}`);
    const nav = await navigate(convWork, `${fixtureOrigin}/ctl`);
    assert.equal(nav.status, 200, `nav -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 200)}`);
    await waitTitle(convWork, 'E2E Control');
    const other = await p1Eval(convWork, `document.cookie`);
    assert.ok(!String(other).includes('p4cp'), `work-profile room saw the default cookie: ${other}`);
    return `default partition shared A->B; work partition isolated (${convWork})`;
  });

  await check('P4C-E profile list, switch, restart, delete, import 501 under lease', async () => {
    const results = [];
    // (1) The list is lease-aware: default is running with a tab count
    // covering rooms A and B, and notApplied carries the process-level
    // fields no Electron runtime can honor.
    const list1 = await browserProfiles();
    assert.equal(list1.status, 200, `profiles -> ${list1.status}: ${JSON.stringify(list1.body).slice(0, 200)}`);
    const def1 = (list1.body?.data || []).find((p) => p.name === 'default');
    assert.ok(def1, 'default profile missing from list');
    assert.equal(def1.running, true, `default running=${def1.running}`);
    assert.ok(def1.tabs >= 2, `default tabs=${def1.tabs}, want >= 2 (rooms A+B)`);
    for (const f of ['exec', 'window', 'args']) {
      assert.ok((def1.notApplied || []).includes(f),
        `notApplied missing ${f}: ${JSON.stringify(def1.notApplied)}`);
    }
    results.push(`list default running tabs=${def1.tabs} notApplied=[${def1.notApplied}]`);

    // (2) Switch room A to work: the tab reloads at the same URL in the
    // work partition — the default cookie does not follow.
    const before = await browserStatus(convA);
    const beforeURL = before.body?.page?.url;
    const sw = await browserProfile(convA, 'work');
    assert.equal(sw.status, 200, `switch -> ${sw.status}: ${JSON.stringify(sw.body).slice(0, 200)}`);
    const st2 = await browserStatus(convA);
    assert.equal(st2.body?.profile, 'work', `status profile=${st2.body?.profile}`);
    assert.equal(st2.body?.page?.url, beforeURL,
      `url ${beforeURL} -> ${st2.body?.page?.url}`);
    const cookieAfter = await p1Eval(convA, `document.cookie`);
    assert.ok(!String(cookieAfter).includes('p4cp'), `work tab saw the default cookie: ${cookieAfter}`);
    results.push('switch -> work at same URL, default cookie absent');

    // (3) Restart work: 204; every work tab closes — room A's and the
    // work room's native lists are empty.
    const rs = await browserProfileRestart('work');
    assert.equal(rs.status, 204, `restart -> ${rs.status}: ${JSON.stringify(rs.body).slice(0, 200)}`);
    const aTabs = (await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list',
      { roomId: convA })).structuredContent?.tabs || [];
    assert.equal(aTabs.length, 0, `room A tabs after restart: ${aTabs.length}`);
    const cTabs = (await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list',
      { roomId: convWork })).structuredContent?.tabs || [];
    assert.equal(cTabs.length, 0, `work room tabs after restart: ${cTabs.length}`);
    results.push('restart -> 204, work tabs closed in both rooms');

    // (4) Delete work: 204; the profile is gone from the list.
    const del = await browserProfileDelete('work');
    assert.equal(del.status, 204, `delete -> ${del.status}: ${JSON.stringify(del.body).slice(0, 200)}`);
    const list2 = await browserProfiles();
    const work = (list2.body?.data || []).find((p) => p.name === 'work');
    assert.ok(!work || work.running === false, `work still listed: ${JSON.stringify(work)}`);
    results.push('delete -> 204, work gone');

    // (5) The import pair stays 501 with the exact problem text.
    const impText = 'importing a browser profile is not available while the desktop browser is attached';
    for (const [name, call] of [
      ['import-sources', () => browserImportSources()],
      ['imports', () => browserImport({})],
    ]) {
      const r = await call();
      assert.equal(r.status, 501, `${name} -> ${r.status}: ${JSON.stringify(r.body).slice(0, 200)}`);
      assert.ok(JSON.stringify(r.body).includes(impText),
        `${name} text: ${JSON.stringify(r.body).slice(0, 300)}`);
    }
    results.push('import-sources + imports -> 501 exact text');

    // (6) The list still answers lease-aware counts: only room B holds a
    // default tab now — A's work tab and the work room's closed above.
    const list3 = await browserProfiles();
    const def3 = (list3.body?.data || []).find((p) => p.name === 'default');
    assert.ok(def3?.running === true, `default running=${def3?.running}`);
    assert.equal(def3?.tabs, 1, `default tabs=${def3?.tabs}, want 1 (room B)`);
    results.push(`list default tabs=${def3?.tabs} running=${def3?.running}`);
    return results.join('; ');
  });

  await check('P4C-HDR profile header rules reach a native fetch whole', async () => {
    // A fresh room on a profile whose only rule sets X-E2E-Rule on every
    // request, saved through the same PUT the web UI's profile settings
    // uses. The fixture page carries >1600 chars of cookies and fetches
    // with a 3000-char header; /hdr-echo reports what arrived.
    const saved = await browserProfileSave('hdrule', {
      headers: [{ op: 'set', name: 'X-E2E-Rule', value: '1' }],
    });
    assert.equal(saved.status, 200, `save hdrule -> ${saved.status}: ${JSON.stringify(saved.body).slice(0, 200)}`);
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const sw = await browserProfile(room.convID, 'hdrule');
    assert.equal(sw.status, 200, `switch -> ${sw.status}: ${JSON.stringify(sw.body).slice(0, 200)}`);
    const nav = await navigate(room.convID, `${fixtureOrigin}/hdr`);
    assert.equal(nav.status, 200, `nav -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 200)}`);
    await waitTitle(room.convID, 'E2E Header Rules');

    const hdr = await waitFor('hdr fetch result', async () => {
      const v = await p1Eval(room.convID, 'window.__hdr').catch(() => null);
      return v && !v.error ? v : null;
    }, 15000, 250);
    assert.ok(hdr.docCookie.length > 1600, `document.cookie only ${hdr.docCookie.length} chars`);
    assert.equal(hdr.seen.cookie, hdr.docCookie, 'the fixture saw a different Cookie than document.cookie');
    assert.equal(hdr.seen.big, 3000, `X-Big arrived as ${hdr.seen.big} chars`);
    assert.equal(hdr.seen.rule, '1', `X-E2E-Rule arrived as ${JSON.stringify(hdr.seen.rule)}`);
    assert.equal(hdr.resp, null, `X-E2E-Resp arrived before the response rule: ${hdr.resp}`);

    // The response rule applies on the profile's next tab open: a second
    // tab in the same room reads X-E2E-Resp: yes off its fetch.
    const saved2 = await browserProfileSave('hdrule', {
      headers: [
        { op: 'set', name: 'X-E2E-Rule', value: '1' },
        { op: 'set', name: 'X-E2E-Resp', value: 'yes', response: true },
      ],
    });
    assert.equal(saved2.status, 200, `save hdrule+resp -> ${saved2.status}: ${JSON.stringify(saved2.body).slice(0, 200)}`);
    const firstTab = (await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list',
      { roomId: room.convID })).structuredContent?.tabs?.[0]?.tabId;
    const opened = await browserNewTab(room.convID, `${fixtureOrigin}/hdr`);
    assert.ok([200, 201].includes(opened.status), `new tab -> ${opened.status}: ${JSON.stringify(opened.body).slice(0, 200)}`);
    const tabs2 = (await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_list',
      { roomId: room.convID })).structuredContent?.tabs || [];
    const tab2 = tabs2.find((t) => t.tabId && t.tabId !== firstTab);
    assert.ok(tab2, `no second native tab: ${JSON.stringify(tabs2)}`);
    const hdr2 = await waitFor('second tab hdr fetch', async () => {
      const v = await p1Eval(room.convID, 'window.__hdr', tab2.tabId).catch(() => null);
      return v && !v.error ? v : null;
    }, 15000, 250);
    assert.equal(hdr2.resp, 'yes', `page saw X-E2E-Resp ${JSON.stringify(hdr2.resp)}`);
    assert.equal(hdr2.seen.rule, '1', `second tab X-E2E-Rule ${JSON.stringify(hdr2.seen.rule)}`);
    assert.equal(hdr2.seen.big, 3000, `second tab X-Big ${hdr2.seen.big}`);

    const del = await browserProfileDelete('hdrule');
    assert.equal(del.status, 204, `delete hdrule -> ${del.status}: ${JSON.stringify(del.body).slice(0, 200)}`);
    return `request rule: Cookie ${hdr.docCookie.length} chars + X-Big 3000 + X-E2E-Rule whole on fetch; response rule: X-E2E-Resp=yes on next tab`;
  });

  await check('P4C3-CAPTURE profile picker in Browser options at 1040x760', async () => {
    const dir = path.join(CAPTURE_DIR, `p4c3-${stamp}`);
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);

    // convB still holds the only default-profile tab after P4C-E, so
    // its status names profile "default": the Browser options menu's
    // profile radio group lists and checks it. The DOM read proves the
    // menu opened before the window capture. The pane-open steps mirror
    // openBrowserPane but keep the last DOM read for the failure text.
    // The window must be wide before convB's first load: under 1024px
    // the kept view parks pane:"browser" in paneKept and the pane
    // never opens (P1-CAPTURES leaves 480x360).
    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    const st = await browserStatus(convB);
    assert.equal(st.body?.open, true, `convB status: ${JSON.stringify(st.body).slice(0, 200)}`);
    const mainPage = await openBrowserPane(cdpWS, convB);
    const expectedTabId = (st.body?.tabs || []).find((t) => t.active)?.id;
    assert.ok(expectedTabId, `convB has no active native tab: ${JSON.stringify(st.body?.tabs)}`);
    await waitFor('convB slot and visible Browser options button', async () =>
      cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
        const slot = document.querySelector('[data-native-browser-slot]');
        const button = [...document.querySelectorAll('button')].find((b) => {
          const r = b.getBoundingClientRect(), s = getComputedStyle(b);
          return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'
            && (b.getAttribute('aria-label') === 'Browser options' || b.title === 'Browser options');
        });
        return !!slot && slot.getAttribute('data-tab-id') === ${JSON.stringify(expectedTabId)} && !!button;
      })()`).catch(() => false), 15000, 300);

    const openMenu = await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
      const buttons = [...document.querySelectorAll('button')];
      const visible = (b) => {
        const r = b.getBoundingClientRect();
        const s = getComputedStyle(b);
        return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
      };
      const button = buttons.find((b) => visible(b) && (b.getAttribute('aria-label') === 'Browser options' || b.getAttribute('title') === 'Browser options'));
      button?.click();
      return { found: !!button, buttons: buttons.filter((b) => visible(b) && (b.getAttribute('aria-label') || b.title)).map((b) => ({ label: b.getAttribute('aria-label'), title: b.title })).slice(-20) };
    })()`);
    assert.ok(openMenu.found, `Browser options trigger missing: ${JSON.stringify(openMenu)}`);
    const diagExpr = `(() => {
      const slot = document.querySelector('[data-native-browser-slot]');
      const menu = document.querySelector('[role="menu"]');
      const profileItems = [...document.querySelectorAll('[role="menuitemradio"]')];
      const buttons = [...document.querySelectorAll('button')];
      return {
        slot: !!slot, slotTab: slot ? slot.getAttribute('data-tab-id') : null,
        menu: !!menu,
        menuButton: buttons.some((b) => b.getAttribute('aria-label') === 'Browser options' || b.getAttribute('title') === 'Browser options'),
        profile: profileItems.some((el) => el.textContent.trim() === 'default'),
        options: profileItems.map((el) => el.textContent.trim()),
        paneText: document.body.innerText.slice(0, 160),
      };
    })()`;
    let seen = null;
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      seen = await cdpEvaluate(mainPage.webSocketDebuggerUrl, diagExpr).catch((e) => ({ err: String(e) }));
      if (seen?.slot && seen.menu && seen.profile) break;
      await delay(300);
    }
    assert.ok(seen?.slot && seen.menu && seen.profile,
      `profile picker in Browser options never showed: ${JSON.stringify(seen)}`);

    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    await delay(600);
    captureWindow(winId, path.join(dir, 'cap-profile-picker-1040x760.png'));
    return `profile-picker PNG -> ${dir}/cap-profile-picker-1040x760.png`;
  });

  console.log('== P366: HTTP sign-in on a new tab ==');

  // p366AuthFlow drives one fresh room through the 401 page end to end:
  // the bounded open/navigate must answer fast with the sign-in prompt
  // surfaced, the credential answer loads the page, Back stays
  // unavailable on it, and a second page's Back returns to it — never
  // to about:blank. panelOpen routes the shell's Browser pane to the
  // room first so the new tab's view is placed on screen.
  // p366PaneOpen routes the shell's Browser pane to the room and
  // returns the handles the panel-open checks need: the window id for
  // captures and the shell page target for slot and label reads.
  async function p366PaneOpen(convID) {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const winId = shellWindowId(electron1.pid);
    const put = await threadViewPut(convID, { pane: 'browser' });
    assert.equal(put.status, 200, `view PUT -> ${put.status}: ${JSON.stringify(put.body).slice(0, 200)}`);
    const pages = await cdpPageTargets(cdpWS);
    const mainPage = pages.find((t) => t.url.startsWith(coreURL));
    assert.ok(mainPage, 'shell page target missing');
    await cdpEvaluate(mainPage.webSocketDebuggerUrl,
      `location.href = ${JSON.stringify(`${coreOrigin()}/#/c/${convID}`)}`);
    await delay(800);
    return { winId, mainPage };
  }

  async function p366AuthFlow(convID, { panelOpen = false, tag = '', url, origin, backMarker }) {
    const endpoint = p1Endpoint();
    assert.ok(endpoint, 'no bridge endpoint in electron1.log');
    let mainPage = null;
    let winId = null;
    if (panelOpen) {
      ({ winId, mainPage } = await p366PaneOpen(convID));
    }
    const nav = await navigateBounded(convID, url);
    assert.equal(nav.status, 200, `nav -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    assert.ok(nav.ms < 5000, `nav took ${nav.ms}ms`);
    const prompt = nav.body?.authPrompt;
    assert.ok(prompt?.id, `status carried no authPrompt: ${JSON.stringify(nav.body).slice(0, 300)}`);
    assert.equal(prompt.origin, origin, `prompt origin ${prompt.origin}`);
    const tabId = await p1TabId(convID);
    if (panelOpen) {
      await waitFor('auth tab slot in the pane', async () =>
        cdpEvaluate(mainPage.webSocketDebuggerUrl,
          '!!document.querySelector("[data-native-browser-slot]")').catch(() => false),
        15000, 300);
      // The parked tab still shows its blank document: the strip must
      // name the address it waits on, not "about:blank".
      const label = JSON.stringify(new URL(origin).host);
      await waitFor(`parked tab labeled ${label}`, async () =>
        cdpEvaluate(mainPage.webSocketDebuggerUrl,
          `[...document.querySelectorAll("[role=tab]")].some((b) => b.textContent.trim() === ${label})`).catch(() => false),
        10000, 300);
      fs.mkdirSync('/tmp/ob3/p366/shots', { recursive: true });
      captureWindow(winId, `/tmp/ob3/p366/shots/p366-${tag}-prompt.png`);
    }
    // Answer the prompt with the fixture credentials — the same call
    // browser_vault_fill makes — and the parked load completes.
    await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_auth_answer',
      { roomId: convID, tabId, id: prompt.id, cancel: false, username: 'e2e', password: 'e2e-pass' });
    await waitTitle(convID, 'E2E Auth OK');
    if (panelOpen) {
      await delay(400);
      captureWindow(winId, `/tmp/ob3/p366/shots/p366-${tag}-signedin.png`);
    }
    // The first real page is the tab's only history entry: Back is out.
    const st = await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_state', { roomId: convID, tabId });
    assert.equal(st.structuredContent?.page?.canGoBack, false,
      `canGoBack on the first real page: ${JSON.stringify(st.structuredContent?.page)}`);
    // A second page's Back returns to the first page — about:blank is
    // never an entry.
    const nav2 = await navigate(convID, `${fixtureOrigin}/one`);
    assert.equal(nav2.status, 200, `second nav -> ${nav2.status}`);
    await waitTitle(convID, FIXTURE_TITLES['/one']);
    await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_history', { roomId: convID, tabId, delta: -1 });
    await waitFor('back to the auth page', async () => {
      const s = await browserStatus(convID).catch(() => null);
      return s?.body?.page?.url?.includes(backMarker) ? s.body.page : null;
    }, 10000, 250);
    const back = await bridgeMcp(endpoint, bridgeTokenOverride, 'native_browser_state', { roomId: convID, tabId });
    assert.ok(String(back.structuredContent?.page?.url || '').includes(backMarker),
      `back landed on ${back.structuredContent?.page?.url}, want ${backMarker}`);
    return `nav ${nav.ms}ms, prompt origin ${prompt.origin}, auth OK, back->${back.structuredContent.page.url}`;
  }

  await check('P366a new tab on a 401 answers the sign-in prompt (panel closed)', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    return p366AuthFlow(room.convID, {
      tag: 'closed', url: `${fixtureOrigin}/auth`, origin: fixtureOrigin, backMarker: '/auth',
    });
  });

  await check('P366b new tab on a 401 answers the sign-in prompt (panel open)', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    // authBOrigin is a different protection space: the credential P366a
    // answered does not carry over, so this tab prompts too.
    return p366AuthFlow(room.convID, {
      panelOpen: true, tag: 'open',
      url: `${authBOrigin}/auth-b`, origin: authBOrigin, backMarker: '/auth-b',
    });
  });

  // p366AgentNav drives the agent's own tool path: the fake model
  // answers "E2E-NAV <url>" with one browser_navigate call, then "e2e
  // ok" once the tool result is in the request. The recorded call must
  // name browser_vault_fill, not fail, and take under 5 seconds — the
  // REST checks never screenshot, which is how the stashed-capture
  // hang slipped past them.
  async function p366AgentNav(convID, url, { panelOpen = false } = {}) {
    if (panelOpen) await p366PaneOpen(convID);
    const mark = providerRequests.length;
    const ws = await wsConnect(`ws://127.0.0.1:${corePort}/api/ws`, {
      headers: { Origin: coreURL },
    });
    let terminal;
    try {
      const pending = ws.waitTerminal(120000);
      ws.send({
        type: 'turn.send',
        requestId: `e2e-nav-${randomUUID().slice(0, 8)}`,
        conversationId: convID,
        payload: { providerId: 'gw-e2e', modelId: 'm1', content: `E2E-NAV ${url}`, workspace: wsDir },
      });
      ({ terminal } = await pending);
    } finally {
      ws.close();
    }
    assert.equal(terminal.type, 'turn.completed',
      `turn ended ${terminal.type}: ${JSON.stringify(terminal).slice(0, 300)}`);
    // The tool call's own window: from the request that produced it to
    // the request carrying its result back to the model.
    const navReq = providerRequests.slice(mark).find((r) => r.body.includes('E2E-NAV'));
    const resultReq = providerRequests.slice(mark).find((r) => r.body.includes('"role":"tool"'));
    assert.ok(navReq && resultReq, 'provider never saw the navigate tool round-trip');
    const toolMs = resultReq.ts - navReq.ts;
    assert.ok(toolMs < 5000, `browser_navigate took ${toolMs}ms`);
    const msgs = await httpJSON(`${coreOrigin()}/api/conversations/${convID}/messages?start=0&limit=100`);
    const calls = (msgs.body?.messages || []).flatMap((m) => m.toolCalls || []);
    const navCall = calls.find((tc) => tc.name === 'browser_navigate');
    assert.ok(navCall, `no browser_navigate call recorded: ${JSON.stringify(calls.map((c) => c.name))}`);
    assert.notEqual(navCall.status, 'failed', `browser_navigate failed: ${navCall.output}`);
    assert.match(navCall.output || '', /browser_vault_fill/,
      `result did not name browser_vault_fill: ${(navCall.output || '').slice(0, 300)}`);
    return `browser_navigate ${toolMs}ms, status ${navCall.status}, prompt named browser_vault_fill`;
  }

  await check('P366c agent browser_navigate on a 401 answers the sign-in prompt (panel closed)', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const origin = await startAuthServer();
    return p366AgentNav(room.convID, `${origin}/auth`);
  });

  await check('P366d agent browser_navigate on a 401 answers the sign-in prompt (panel open)', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const origin = await startAuthServer();
    return p366AgentNav(room.convID, `${origin}/auth`, { panelOpen: true });
  });

  console.log('== P381: sign-in prompt cancel/stop/reload ==');

  // P381a: the panel's Cancel is this exact REST call — Core omits the
  // credential keys — and it must answer 200, drop the prompt, and let
  // the server's own 401 page commit.
  await check('P381a sign-in Cancel through the REST auth route shows the 401 page', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const origin = await startAuthServer();
    const nav = await navigateBounded(room.convID, `${origin}/auth`);
    assert.equal(nav.status, 200, `nav -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const prompt = nav.body?.authPrompt;
    assert.ok(prompt?.id, `status carried no authPrompt: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const tabId = await p1TabId(room.convID);
    const ans = await browserAuth(room.convID, { id: prompt.id, cancel: true });
    assert.equal(ans.status, 200, `auth cancel -> ${ans.status}: ${JSON.stringify(ans.body).slice(0, 300)}`);
    assert.equal(ans.body?.authPrompt, undefined,
      `prompt survived the cancel: ${JSON.stringify(ans.body).slice(0, 300)}`);
    const bodyText = await waitFor('the 401 body to commit', async () => {
      const text = await p1Eval(room.convID,
        'document.body ? document.body.innerText : ""', tabId).catch(() => '');
      return /auth required/.test(String(text)) ? text : null;
    }, 10000, 250);
    return `cancel -> 200, prompt gone, 401 body ${JSON.stringify(String(bodyText).slice(0, 60))}`;
  });

  // P381b: Stop must decline the open prompt, and the next Reload must
  // reach the site again — a fresh request and a fresh prompt id, never
  // a silent reload of about:blank.
  await check('P381b Stop declines the prompt and Reload re-asks the site', async () => {
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    // A fresh auth origin: fixtureOrigin already holds cached credentials
    // from P366a's sign-in, which would answer /auth with 200 and no prompt.
    const authOrigin = await startAuthServer();
    const nav = await navigateBounded(room.convID, `${authOrigin}/auth`);
    assert.equal(nav.status, 200, `nav -> ${nav.status}: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const first = nav.body?.authPrompt;
    assert.ok(first?.id, `status carried no authPrompt: ${JSON.stringify(nav.body).slice(0, 300)}`);
    const stop = await browserStop(room.convID);
    assert.equal(stop.status, 200, `stop -> ${stop.status}: ${JSON.stringify(stop.body).slice(0, 300)}`);
    assert.equal(stop.body?.authPrompt, undefined,
      `prompt survived stop: ${JSON.stringify(stop.body).slice(0, 300)}`);
    const since = Date.now();
    const rel = await browserReload(room.convID);
    assert.equal(rel.status, 200, `reload -> ${rel.status}: ${JSON.stringify(rel.body).slice(0, 300)}`);
    const again = await waitFor('a new sign-in prompt', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const p = s?.body?.authPrompt;
      return p?.id && p.id !== first.id ? p : null;
    }, 15000, 250);
    assert.ok(authHits.filter((h) => h.ts >= since && h.path === '/auth').length >= 1,
      'the site saw no new request after reload');
    return `stop cleared the prompt; reload -> new /auth request, new prompt ${again.id}`;
  });

  console.log('== P392: native tab adoption ==');

  async function p392Pane(convID) {
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const mainPage = await openBrowserPane(cdpWS, convID);
    const winId = await waitFor('visible Electron shell window', async () => {
      try { return shellWindowId(electron1.pid); } catch { return null; }
    }, 10000, 100);
    execFileSync('xdotool', ['windowsize', '--sync', winId, '1040', '760']);
    return { winId, mainPage };
  }
  async function p392Tabs(convID) {
    const r = await browserTabsList(convID);
    assert.equal(r.status, 200, `tabs -> ${r.status}: ${JSON.stringify(r.body).slice(0, 240)}`);
    return r.body?.data || [];
  }
  async function p392Active(convID) {
    const tabs = await p392Tabs(convID);
    const active = tabs.find((t) => t.active);
    assert.ok(active?.id, `no active tab in ${convID}: ${JSON.stringify(tabs)}`);
    return { tabs, active };
  }
  async function p392ClearTabs() {
    for (const id of mintedRooms) {
      for (let attempt = 0; attempt < 16; attempt++) {
        const tabs = await p392Tabs(id).catch(() => []);
        if (!tabs.length) break;
        try {
          await bridgeMcp(p1Endpoint(), bridgeTokenOverride, 'native_browser_close', { roomId: id, tabId: tabs[0].id });
        } catch (error) {
          if (!String(error?.message || error).includes('tab_not_found')) throw error;
        }
      }
    }
  }
  // p392ClearToasts dismisses every toast in the shell's aria-live
  // container through its own Dismiss control, then waits for the
  // container to hold no alert or status — a visible toast is unsettled
  // setup state that can sit on top of the New tab button.
  async function p392ClearToasts(mainWS) {
    await waitFor('the shell toast container to clear', async () => {
      await cdpEvaluate(mainWS, `(() => {
        document.querySelectorAll('[aria-live] [role=alert] button[aria-label="Dismiss"], [aria-live] [role=status] button[aria-label="Dismiss"]')
          .forEach((b) => b.click());
        return true;
      })()`);
      return cdpEvaluate(mainWS,
        `!document.querySelector('[aria-live] [role=alert], [aria-live] [role=status]')`);
    }, 10000, 200);
  }
  // p392WaitClickPoint waits until the elementFromPoint at the target's
  // center is the element or inside it, dismissing toasts on every poll
  // so one appearing after the clear cannot race the real click.
  async function p392WaitClickPoint(mainWS, selector) {
    await waitFor(`shell click point inside ${selector}`, async () => {
      await cdpEvaluate(mainWS, `(() => {
        document.querySelectorAll('[aria-live] [role=alert] button[aria-label="Dismiss"], [aria-live] [role=status] button[aria-label="Dismiss"]')
          .forEach((b) => b.click());
        return true;
      })()`);
      return cdpEvaluate(mainWS, `(() => {
        const el = document.querySelector(${JSON.stringify(selector)});
        if (!el) return false;
        const r = el.getBoundingClientRect();
        const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
        return !!hit && (hit === el || el.contains(hit));
      })()`);
    }, 10000, 150);
  }
  async function p392ShellClick(winId, mainPage, selector, { ctrl = false } = {}) {
    const point = await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
      const el = document.querySelector(${JSON.stringify(selector)});
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
    })()`);
    assert.ok(point, `shell element not found: ${selector}`);
    execFileSync('xdotool', ['mousemove', '--sync', '--window', winId, String(point.x), String(point.y)]);
    if (ctrl) execFileSync('xdotool', ['keydown', 'ctrl']);
    execFileSync('xdotool', ['click', '1']);
    if (ctrl) execFileSync('xdotool', ['keyup', 'ctrl']);
  }
  async function p392PageClick(winId, mainPage, page, selector, { ctrl = false } = {}) {
    const pagePoint = await cdpEvaluate(page.webSocketDebuggerUrl, `(() => {
      const el = document.querySelector(${JSON.stringify(selector)});
      if (!el) return null;
      el.scrollIntoView({ block: 'center', inline: 'center' });
      const r = el.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2, w: innerWidth, h: innerHeight };
    })()`);
    assert.ok(pagePoint, `page element not found: ${selector}`);
    const slot = await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
      const r = document.querySelector('[data-native-browser-slot]')?.getBoundingClientRect();
      return r ? { x: r.x, y: r.y, w: r.width, h: r.height } : null;
    })()`);
    assert.ok(slot && slot.w > 100 && slot.h > 100, `native browser slot missing: ${JSON.stringify(slot)}`);
    const x = Math.round(slot.x + pagePoint.x * slot.w / pagePoint.w);
    const y = Math.round(slot.y + pagePoint.y * slot.h / pagePoint.h);
    execFileSync('xdotool', ['mousemove', '--sync', '--window', winId, String(x), String(y)]);
    if (ctrl) execFileSync('xdotool', ['keydown', 'ctrl']);
    execFileSync('xdotool', ['click', '1']);
    if (ctrl) execFileSync('xdotool', ['keyup', 'ctrl']);
  }
  async function p392FixturePage(pathname) {
    const pages = await cdpPageTargets(cdpBrowserWS('electron1.log'));
    return fixturePage(pages, pathname);
  }
  async function p392WaitPanelSettled(mainPage, convID, tabID, title, pathname) {
    const settled = await waitFor(`selected tab ${tabID} titled ${title} with visible native page`, async () => {
      const status = await browserStatus(convID).catch(() => null);
      const tab = status?.body?.tabs?.find((item) => item.id === tabID);
      if (!tab?.active || tab.title !== title) return null;
      const ui = await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
        const el = document.getElementById(${JSON.stringify(`browser-tab-${tabID}`)});
        const slot = document.querySelector('[data-native-browser-slot]');
        return { selected: el?.getAttribute('aria-selected'), label: el?.textContent.trim(), slotTab: slot?.getAttribute('data-tab-id') };
      })()`).catch(() => null);
      if (ui?.selected !== 'true' || !ui.label?.includes(title) || ui.slotTab !== tabID) return null;
      const page = await p392FixturePage(pathname).catch(() => null);
      if (!page) return null;
      const view = await cdpViewState(page.webSocketDebuggerUrl).catch(() => null);
      return view?.state === 'visible' && view.w > 100 && view.h > 100 ? { tab, ui, view } : null;
    }, 5000, 60);
    await cdpEvaluate(mainPage.webSocketDebuggerUrl,
      'new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))', 5000, true);
    return settled;
  }
  async function p392AgentTurn(convID, content, expectedTool) {
    const mark = providerRequests.length;
    const ws = await wsConnect(`ws://127.0.0.1:${corePort}/api/ws`, { headers: { Origin: coreURL } });
    let terminal;
    try {
      const pending = ws.waitTerminal(120000);
      ws.send({
        type: 'turn.send', requestId: `e2e-p392-${randomUUID().slice(0, 8)}`,
        conversationId: convID,
        payload: { providerId: 'gw-e2e', modelId: 'm1', content, workspace: wsDir },
      });
      ({ terminal } = await pending);
    } finally { ws.close(); }
    assert.equal(terminal.type, 'turn.completed', `agent turn ${terminal.type}: ${JSON.stringify(terminal).slice(0, 300)}`);
    const calls = providerRequests.slice(mark).flatMap((r) => {
      try { return JSON.parse(r.body).messages || []; } catch { return []; }
    });
    assert.ok(calls.length >= 2, `provider saw no tool round-trip for ${content}`);
    const msgs = await httpJSON(`${coreOrigin()}/api/conversations/${convID}/messages?start=0&limit=100`);
    const toolCalls = (msgs.body?.messages || []).flatMap((m) => m.toolCalls || []);
    const call = toolCalls.find((c) => c.name === expectedTool);
    assert.ok(call, `no ${expectedTool} call recorded: ${JSON.stringify(toolCalls.map((c) => c.name))}`);
    assert.notEqual(call.status, 'failed', `${expectedTool} failed: ${call.output}`);
    return call;
  }

  await check('P392a plus opens active blank tab, focuses an empty address, then navigates it', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const nav = await browserOpen(room.convID, `${fixtureOrigin}/one`);
    assert.equal(nav.status, 200, `initial page -> ${nav.status}`);
    await waitTitle(room.convID, FIXTURE_TITLES['/one']);
    const { winId, mainPage } = await p392Pane(room.convID);
    const first = (await p392Active(room.convID)).active;
    await p392ClearToasts(mainPage.webSocketDebuggerUrl);
    await p392WaitClickPoint(mainPage.webSocketDebuggerUrl, 'button[aria-label="New tab"]');
    await p392ShellClick(winId, mainPage, 'button[aria-label="New tab"]');
    const blank = await waitFor('active about:blank tab after plus', async () => {
      const { active, tabs } = await p392Active(room.convID);
      const status = await browserStatus(room.convID);
      if (tabs.length === 2 && status.body?.page?.url === 'about:blank' && active.url === 'about:blank') return { active, tabs, status };
      return null;
    }, 5000, 100);
    const uiTabState = async () => cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => ({
      tabs: [...document.querySelectorAll('[role=tab]')].map((el) => ({ id: el.id, selected: el.getAttribute('aria-selected'), label: el.textContent.trim() })),
      address: document.querySelector('#browser-address')?.value ?? null,
      focused: document.activeElement === document.querySelector('#browser-address'),
      alerts: [...document.querySelectorAll('[role=alert]')].map((x) => x.innerText).join(' '),
      text: document.body.innerText.slice(0, 500),
    }))()`);
    const rendered = await waitFor('empty focused address and selected blank tab in Browser panel', async () => {
      const ui = await uiTabState().catch(() => null);
      return ui?.tabs.some((t) => t.id === `browser-tab-${blank.active.id}` && t.selected === 'true')
        && ui.address === '' && ui.focused ? ui : null;
    }, 5000, 100).catch(async (error) => {
      throw new Error(`${error.message}; expected-tab=browser-tab-${blank.active.id}; browser-panel=${JSON.stringify(await uiTabState().catch((e) => ({ error: String(e) })))}`);
    });
    assert.equal(rendered.alerts.trim(), '', `an error toast/alert appeared: ${rendered.alerts}`);
    captureWindow(winId, path.join(evidenceDir, 'p392-plus-blank.png'));
    // New tab leaves the address input focused. Do not click it again: that
    // would hide the regression where typing landed in the previous tab.
    execFileSync('xdotool', ['type', '--clearmodifiers', '--delay', '1', `${fixtureOrigin}/two`]);
    execFileSync('xdotool', ['key', 'Return']);
    await waitTitle(room.convID, FIXTURE_TITLES['/two']);
    const { active, tabs } = await p392Active(room.convID);
    assert.equal(active.id, blank.active.id, 'address entry navigated a different tab');
    const original = tabs.find((tab) => tab.id === first.id);
    assert.ok(original?.url?.endsWith('/one'), `first tab changed from /one: ${JSON.stringify(original)}`);
    assert.equal(original.active, false, 'the original first tab remained active');
    return `active ${active.id} started blank; address bar loaded /two; original ${first.id} stayed on /one`;
  });

  await check('P392b owner _blank click opens an active tab within 2s', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-blank-link`);
    await waitTitle(room.convID, 'P392 Link opener');
    const { winId, mainPage } = await p392Pane(room.convID);
    const page = await waitFor('P392 _blank opener target', () => p392FixturePage('/p392-blank-link'), 10000, 100);
    const before = await p392Tabs(room.convID);
    const clickedAt = Date.now();
    await p392PageClick(winId, mainPage, page, '#p392-link');
    const opened = await waitFor('new active P392 target', async () => {
      const status = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      const active = tabs.find((t) => t.active);
      return tabs.length === before.length + 1 && active?.url?.endsWith('/p392-target') && status?.body?.page?.title === 'P392 Target'
        ? { active, tabs } : null;
    }, 2000, 60);
    const clickToActiveMs = Date.now() - clickedAt;
    assert.ok(clickToActiveMs < 2000, `click-to-active took ${clickToActiveMs}ms`);
    assert.equal(opened.active.title, 'P392 Target');
    await p392WaitPanelSettled(mainPage, room.convID, opened.active.id, 'P392 Target', '/p392-target');
    captureWindow(winId, path.join(evidenceDir, 'p392-blank-link.png'));
    evidence('p392-click-to-active.json', { clickToActiveMs, tabs: opened.tabs });
    return `click-to-active ${clickToActiveMs}ms; active ${opened.active.url}`;
  });

  await check('P392c window.open close restores opener, not later unrelated tab', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-window`);
    await waitTitle(room.convID, 'P392 Opener');
    const { winId, mainPage } = await p392Pane(room.convID);
    const opener = (await p392Active(room.convID)).active;
    await browserNewTab(room.convID, `${fixtureOrigin}/two`);
    const unrelated = (await p392Active(room.convID)).active;
    assert.notEqual(unrelated.id, opener.id);
    await browserSelectTab(room.convID, opener.id);
    const page = await waitFor('window.open opener page', () => p392FixturePage('/p392-window'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-open');
    const restored = await waitFor('opener restored after popup close', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      return s?.body?.page?.title === 'P392 opener restored' && tabs.length === 2 && tabs.find((t) => t.active)?.id === opener.id
        ? { s, tabs } : null;
    }, 3000, 75);
    await p392WaitPanelSettled(mainPage, room.convID, opener.id, 'P392 opener restored', '/p392-window');
    captureWindow(winId, path.join(evidenceDir, 'p392-opener-back.png'));
    return `opener ${opener.id} restored; later unrelated tab ${unrelated.id} remains`;
  });

  await check('P392d agent browser_click adopts tab and agent snapshot sees the page', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-agent-link`);
    await waitTitle(room.convID, 'P392 Link opener');
    await p392Pane(room.convID);
    const before = await p392Tabs(room.convID);
    await p392AgentTurn(room.convID, 'E2E-CLICK 0.5 0.5', 'browser_click');
    const newTab = await waitFor('agent popup active tab', async () => {
      const tabs = await p392Tabs(room.convID).catch(() => []);
      const status = await browserStatus(room.convID).catch(() => null);
      const active = tabs.find((t) => t.active);
      return tabs.length === before.length + 1 && active?.url?.endsWith('/p392-target') && status?.body?.page?.title === 'P392 Target'
        ? active : null;
    }, 5000, 100);
    const snapshot = await p392AgentTurn(room.convID, 'E2E-SNAPSHOT', 'browser_snapshot');
    assert.match(snapshot.output || '', /P392 target page/i, `agent snapshot did not read target: ${(snapshot.output || '').slice(0, 300)}`);
    return `agent click adopted ${newTab.url}; snapshot read P392 target page`;
  });

  await check('P392e popup without a recent click stays blocked', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const priorHits = fixtureLog.length;
    await browserOpen(room.convID, `${fixtureOrigin}/p392-auto`);
    await waitTitle(room.convID, 'P392 Auto popup');
    const before = await p392Tabs(room.convID);
    const requestAt = Date.now();
    await waitFor('auto popup attempt to be processed', async () => fixtureLog.slice(priorHits).some((h) => h.path === '/p392-auto'), 3000, 100);
    await waitFor('load-time popup remains blocked', async () => Date.now() - requestAt > 500 && (await p392Tabs(room.convID)).length === before.length, 3000, 100);
    const { winId, mainPage } = await p392Pane(room.convID);
    const page = await waitFor('auto popup page', () => p392FixturePage('/p392-auto'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-input');
    await delay(5100);
    const evalAt = Date.now();
    const evalResult = await browserEvalRoute(room.convID, 'window.open("/p392-target")');
    assert.equal(evalResult.status, 200, `browser eval -> ${evalResult.status}`);
    const after = await waitFor('post-eval popup remains blocked', async () =>
      Date.now() - evalAt > 300 && (await p392Tabs(room.convID)).length === before.length
        ? await p392Tabs(room.convID) : null, 3000, 100);
    assert.equal(after.length, before.length, 'window.open via eval created a tab after 5 seconds');
    return `load-time and >5s post-input browser/eval window.open attempts left ${after.length} tab`;
  });

  await check('P392f two window.open calls in one click create exactly one tab', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-double`);
    await waitTitle(room.convID, 'P392 Double');
    const { winId, mainPage } = await p392Pane(room.convID);
    const before = await p392Tabs(room.convID);
    const page = await waitFor('double popup opener', () => p392FixturePage('/p392-double'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-open');
    const result = await waitFor('one popup from double open', async () => {
      const tabs = await p392Tabs(room.convID).catch(() => []);
      const active = tabs.find((t) => t.active);
      return tabs.length === before.length + 1 && active?.url?.endsWith('/p392-one') ? { tabs, active } : null;
    }, 3000, 80);
    assert.equal(result.tabs.length, before.length + 1);
    return `exactly one new tab: ${result.active.url}`;
  });

  await check('P392g Ctrl-click normal link opens active tab and keeps opener', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-ctrl`);
    await waitTitle(room.convID, 'P392 Ctrl opener');
    const { winId, mainPage } = await p392Pane(room.convID);
    const openerId = (await p392Active(room.convID)).active.id;
    const before = await p392Tabs(room.convID);
    const page = await waitFor('Ctrl-link page', () => p392FixturePage('/p392-ctrl'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-link', { ctrl: true });
    const opened = await waitFor('Ctrl-click new active tab', async () => {
      const tabs = await p392Tabs(room.convID).catch(() => []);
      const active = tabs.find((t) => t.active);
      return tabs.length === before.length + 1 && active?.url?.endsWith('/p392-ctrl-target') ? { tabs, active } : null;
    }, 3000, 80);
    assert.ok(opened.tabs.some((t) => t.id === openerId && t.url.endsWith('/p392-ctrl')),
      'Ctrl-click changed or closed the opener page');
    return `active ${opened.active.url}; opener ${openerId} stayed on /p392-ctrl`;
  });

  await check('P392h POST form target blank preserves body and answer', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-form`);
    await waitTitle(room.convID, 'P392 POST form');
    const { winId, mainPage } = await p392Pane(room.convID);
    const page = await waitFor('POST form page', () => p392FixturePage('/p392-form'), 10000, 100);
    const prior = p392Posts.length;
    await p392PageClick(winId, mainPage, page, '#p392-submit');
    const post = await waitFor('POST form payload', async () => p392Posts.slice(prior).find((p) => p.body.includes('field=p392-form-value')), 3000, 60);
    const result = await waitFor('POST popup answer', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      return s?.body?.page?.title === 'P392 POST answer' && tabs.length === 2 && tabs.some((t) => t.active) ? s.body.page : null;
    }, 3000, 80);
    assert.match(post.body, /field=p392-form-value/);
    assert.equal(result.title, 'P392 POST answer');
    return `POST body ${post.body}; active popup shows the answer`;
  });

  await check('P392i popup inherits mobile viewport, UA, and agent init script', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-mobile`);
    await waitTitle(room.convID, 'P392 Mobile opener');
    const { winId, mainPage } = await p392Pane(room.convID);
    const device = await browserDevice(room.convID, 'mobile');
    assert.equal(device.status, 200, `mobile preset -> ${device.status}`);
    const initCall = await p392AgentTurn(room.convID, 'E2E-INIT', 'browser_add_init_script');
    assert.notEqual(initCall.status, 'failed', `init script failed: ${initCall.output}`);
    const firstRequest = fixtureLog.length;
    await p1Click(room.convID, '#p392-open');
    const popup = await waitFor('mobile popup status', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      return s?.body?.page?.title === 'P392 Mobile popup' && tabs.length === 2 ? s : null;
    }, 3000, 80);
    const hit = await waitFor('mobile UA on popup first request', async () =>
      fixtureLog.slice(firstRequest).find((h) => h.path === '/p392-mobile-popup') || null, 3000, 60);
    assert.match(hit.ua, /iPhone|Android/i, `popup request did not carry mobile UA: ${hit.ua}`);
    const popupTab = (await p392Active(room.convID)).active;
    const initValue = await waitFor('popup init script value', async () =>
      (await p1Eval(room.convID, 'window.__p392Init', popupTab.id).catch(() => null)) === 'ready' ? 'ready' : null,
    2000, 100);
    assert.equal(popup.body.page.width, 390,
      `popup viewport width ${popup.body.page.width}, wanted mobile preset 390; first request UA=${hit.ua}; init=${initValue}; page=${JSON.stringify(popup.body.page)} tabs=${JSON.stringify(popup.body.tabs)}`);
    return `page width ${popup.body.page.width}; first request UA ${hit.ua}; init script ran`;
  });

  await check('P392j alert in popup is dismissed and the tab remains navigable', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    await browserOpen(room.convID, `${fixtureOrigin}/p392-alert-opener`);
    await waitTitle(room.convID, 'P392 Alert opener');
    const { winId, mainPage } = await p392Pane(room.convID);
    const before = await p392Tabs(room.convID);
    const page = await waitFor('alert popup opener', () => p392FixturePage('/p392-alert-opener'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-open');
    const alerted = await waitFor('alert script title after dismissal', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      return s?.body?.page?.title === 'P392 Alert passed' && tabs.length === before.length + 1 ? s : null;
    }, 3000, 80);
    const activeId = (await p392Active(room.convID)).active.id;
    const nav = await browserOpen(room.convID, `${fixtureOrigin}/two`);
    assert.equal(nav.status, 200, `navigate after alert -> ${nav.status}`);
    await waitTitle(room.convID, FIXTURE_TITLES['/two']);
    assert.equal((await p392Active(room.convID)).active.id, activeId, 'navigate after alert changed tabs');
    return `alert dismissed; popup tab navigated to /two`;
  });

  await check('P392k _blank 401 opens active sign-in prompt and answers over REST', async () => {
    await p392ClearTabs();
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    p392AuthOrigin = await startAuthServer();
    await browserOpen(room.convID, `${fixtureOrigin}/p392-auth-link`);
    await waitTitle(room.convID, 'P392 Auth link');
    const { winId, mainPage } = await p392Pane(room.convID);
    const page = await waitFor('auth _blank link page', () => p392FixturePage('/p392-auth-link'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-link');
    const prompt = await waitFor('active popup auth prompt', async () => {
      const s = await browserStatus(room.convID).catch(() => null);
      const tabs = await p392Tabs(room.convID).catch(() => []);
      return s?.body?.authPrompt?.id && tabs.length === 2 && tabs.some((t) => t.active) ? s.body.authPrompt : null;
    }, 3000, 80);
    const tabId = (await p392Active(room.convID)).active.id;
    const answer = await browserAuth(room.convID, { id: prompt.id, cancel: false, username: 'e2e', password: 'e2e-pass' });
    assert.equal(answer.status, 200, `auth answer -> ${answer.status}`);
    await waitTitle(room.convID, 'E2E Auth OK');
    return `active popup prompt ${prompt.id} answered over REST; auth page loaded`;
  });

  await check('P392l tab limit click shows exact toast and creates no tab', async () => {
    await p392ClearTabs();
    const rooms = [];
    for (let i = 0; i < 12; i++) rooms.push((await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir)).convID);
    for (let i = 0; i < rooms.length; i++) {
      const r = await browserOpen(rooms[i], `${fixtureOrigin}/${i === 0 ? 'p392-limit' : 'two'}`);
      assert.equal(r.status, 200, `tab ${i + 1} open -> ${r.status}: ${JSON.stringify(r.body).slice(0, 200)}`);
    }
    const allTabs = async () => (await Promise.all(rooms.map((id) => p392Tabs(id)))).flat();
    const before = await waitFor('12 desktop tabs', async () => {
      const tabs = await allTabs();
      return tabs.length === 12 ? tabs : null;
    }, 10000, 100);
    const { winId, mainPage } = await p392Pane(rooms[0]);
    const page = await waitFor('tab-limit link page', () => p392FixturePage('/p392-limit'), 10000, 100);
    await p392PageClick(winId, mainPage, page, '#p392-link');
    const toast = await waitFor('tab limit error toast', async () => {
      const text = await cdpEvaluate(mainPage.webSocketDebuggerUrl, 'document.body.innerText').catch(() => '');
      return text.includes('the desktop browser has too many tabs open; close one and try again') ? text : null;
    }, 3000, 75);
    const after = await allTabs();
    assert.equal(after.length, before.length, `tab count changed ${before.length} -> ${after.length}`);
    captureWindow(winId, path.join(evidenceDir, 'p392-limit.png'));
    evidence('p392-limit.json', { before: before.length, after: after.length, toast });
    await p392ClearTabs();
    return `12 tabs before/after; exact tab-limit toast visible`;
  });

  console.log('== C11: graceful quit releases the lease ==');
  await checkEnv('C11 graceful quit -> chromedp serves the room', chromeMissing, async () => {
    // Bare Xvfb has no window manager, so xdotool windowclose destroys
    // the X window out from under Chromium — the BrowserWindow dangles
    // and window-all-closed never fires (verified: the process stays
    // alive heartbeating with zero X windows). The equivalent graceful
    // close is CDP Browser.close, which runs the same before-quit ->
    // quitDesktop path a real app quit takes.
    const cdpWS = cdpBrowserWS('electron1.log');
    assert.ok(cdpWS, 'no DevTools websocket URL in electron1.log');
    const exited = once(electron1, 'exit');
    const t0 = Date.now();
    await cdpBrowserClose(cdpWS);
    const [code] = await Promise.race([
      exited,
      delay(5000).then(() => ['timeout']),
    ]);
    const exitMs = Date.now() - t0;
    assert.notEqual(code, 'timeout', `Electron did not exit within 5s of Browser.close`);
    assert.equal(code, 0, `Electron exit code ${code}`);
    electron1 = null;

    // The lease DELETE ran during quit; the very next navigation must be
    // chromedp. Record when the fixture first sees a chromedp UA.
    const nav = navigate(convA, `${fixtureOrigin}/one?after-quit=1`);
    const deadline = Date.now() + 10000;
    let hit = null;
    while (Date.now() < deadline && !hit) {
      hit = fixtureHits('/one').filter((h) => h.ts >= t0 && isChromedpUA(h.ua)).pop() || null;
      if (!hit) await delay(150);
    }
    await nav;
    assert.ok(hit, 'no chromedp fixture hit after Electron quit');
    evidence('c11-quit.json', { exitCode: code, exitMs, headlessAt: hit.ts - t0, ua: hit.ua });
    return `exit ${code} in ${exitMs}ms; chromedp hit ${hit.ts - t0}ms after exit`;
  });

  console.log('== C12: crash path — lease TTL expiry ==');
  await checkEnv('C12 SIGKILL -> chromedp after lease TTL', chromeMissing, async () => {
    electron2 = await startElectron(corePort, 'electron2.log');
    cleanup.push(() => { try { electron2?.kill('SIGKILL'); } catch {} });
    await waitFor('second-run registered line', async () => registeredCount('electron2.log') >= 1, 10000, 200);

    // While Electron is alive the room must still be native — no silent
    // switch before the crash.
    const preKillTs = Date.now();
    const alive = await navigate(convA, `${fixtureOrigin}/two?pre-kill=1`);
    assert.equal(alive.status, 200, `pre-kill nav -> ${alive.status}`);
    const aliveHit = await waitFor('pre-kill /two hit', async () =>
      fixtureHits('/two').filter((h) => h.ts >= preKillTs && isNativeUA(h.ua)).pop() || null, 10000, 150);
    assert.ok(aliveHit, 'pre-kill navigation was not native');

    const killTs = Date.now();
    const killed = once(electron2, 'exit');
    electron2.kill('SIGKILL');
    await Promise.race([killed, delay(5000)]);
    electron2 = null;

    // Poll navigations: dead-bridge 503s are expected until the 15s
    // lease TTL lapses; chromedp must serve once it does.
    const seen = [];
    const deadline = killTs + 25000;
    let headless = null;
    let poll = 0;
    while (Date.now() < deadline && !headless) {
      poll += 1;
      const r = await navigate(convA, `${fixtureOrigin}/one?after-kill=${poll}`);
      seen.push({ t: Date.now() - killTs, status: r.status });
      headless = fixtureHits('/one')
        .filter((h) => h.ts >= killTs && isChromedpUA(h.ua))
        .pop() || null;
      if (!headless) await delay(1200);
    }
    evidence('c12-poll.json', seen);
    assert.ok(headless, `no chromedp within 25s of SIGKILL; statuses ${JSON.stringify(seen)}`);
    return `chromedp at +${headless.ts - killTs}ms (TTL 15s); statuses ${seen.map((s) => s.status).join(',')}`;
  });

  console.log('== P1c3-B2: 409 with no browser (chromedp path, post-lease) ==');

  await check('P1-D1..D4 history/reload/stop/device answer 409, no session created', async () => {
    // The 409 lives on the chromedp path only: under a live lease the
    // same calls are native and answer the native no-tab 404 (P1c1).
    // C12 just proved chromedp serves again, so a fresh room with no
    // browser session must refuse all four controls without opening
    // one — and status must still report open:false afterwards.
    const room = await mintRoom(coreURL, corePort, 'gw-e2e', 'm1', wsDir);
    const convC = room.convID;
    const detail = 'the thread has no browser open';
    const calls = [
      ['history', () => browserHistoryStep(convC, -1)],
      ['reload', () => browserReload(convC)],
      ['stop', () => browserStop(convC)],
      ['device', () => browserDevice(convC, 'mobile')],
    ];
    const seen = [];
    for (const [name, call] of calls) {
      const r = await call();
      assert.equal(r.status, 409, `${name} -> ${r.status}: ${JSON.stringify(r.body).slice(0, 200)}`);
      assert.ok(JSON.stringify(r.body).includes(detail),
        `${name} problem text: ${JSON.stringify(r.body).slice(0, 200)}`);
      seen.push(`${name}=409`);
    }
    // No session was created: status still reports the room closed, and
    // the tab list route has nothing to show. (The bridge is gone post-
    // quit, so "native tab list empty" is proven by the lease being
    // dead — chromedp answered C12 — plus open:false here.)
    const st = await browserStatus(convC);
    assert.equal(st.body?.open, false, `room C status open=${st.body?.open}`);
    const tabs = await browserTabsList(convC);
    const tabList = Array.isArray(tabs.body?.data) ? tabs.body.data : null;
    assert.ok(tabs.status === 200 && tabList !== null && tabList.length === 0,
      `room C tabs: ${tabs.status} ${JSON.stringify(tabs.body).slice(0, 200)}`);
    evidence('p1d-room-c.json', { convC, seen, status: st.body, tabsStatus: tabs.status });
    return `room C: ${seen.join(', ')}; status open=false, tabs ${tabs.status}`;
  });

  console.log('== C13: secret hygiene ==');
  await check('C13 key and bridge token absent from every log and evidence file', async () => {
    const needles = [bridgeKey, bridgeTokenOverride].filter(Boolean);
    const leaks = [];
    for (const f of fs.readdirSync(evidenceDir)) {
      const p = path.join(evidenceDir, f);
      try {
        if (!fs.statSync(p).isFile()) continue;
        const buf = fs.readFileSync(p);
        for (const n of needles) {
          if (buf.includes(Buffer.from(n, 'utf8'))) { leaks.push(`${f} contains ${n === bridgeKey ? 'bridge key' : 'bridge token'}`); break; }
        }
      } catch { /* unreadable */ }
    }
    assert.equal(leaks.length, 0, leaks.join('; '));
    return `${needles.length} secrets swept over ${fs.readdirSync(evidenceDir).length} files`;
  });
} catch (error) {
  failed = true;
  console.error(`e2e aborted: ${error?.stack || error}`);
} finally {
  for (const fn of cleanup.reverse()) {
    try { await fn(); } catch {}
  }
  // Sweep any Core left behind by a crashed run — exact PIDs only.
  for (const pid of findServePIDs(corePort || -1)) {
    try { process.kill(pid, 'SIGTERM'); } catch {}
  }
  if (xvfb) { try { xvfb.kill('SIGTERM'); } catch {} }

  evidence('fixture-log.json', fixtureLog);
  evidence('summary.json', { results, evidenceDir, diskRoot });

  const failedChecks = results.filter((r) => r.status === 'FAIL');
  const envChecks = results.filter((r) => r.status === 'FAILED-ENVIRONMENT');
  console.log('\n== summary ==');
  for (const r of results) {
    console.log(`${r.status.padEnd(19)} ${r.name}${r.detail ? ` — ${r.detail}` : ''}`);
  }
  console.log(`== ${results.length - failedChecks.length - envChecks.length}/${results.length} checks passed, ${envChecks.length} environment-skipped ==`);
  if (failedChecks.length) {
    failed = true;
    for (const f of failedChecks) console.log(`  FAIL ${f.name}: ${f.detail}`);
  }
  if (keep) {
    console.log(`evidence kept at ${evidenceDir}`);
    console.log(`scratch kept at ${diskRoot}`);
  } else {
    fs.rmSync(diskRoot, { recursive: true, force: true });
    if (failedChecks.length || envChecks.length) {
      console.log(`evidence kept at ${evidenceDir} (failures present)`);
    } else {
      fs.rmSync(runRoot, { recursive: true, force: true });
      console.log('run root removed (pass --keep to retain evidence)');
    }
  }
}

process.exit(failed ? 1 : 0);
