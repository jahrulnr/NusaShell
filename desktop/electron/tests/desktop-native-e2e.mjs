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
// filesystems, so the runtime scratch (storage dir) lives on the
// ext4 home disk while HOME/XDG_DATA_HOME/evidence live under
// /tmp/opusflash. Core and Electron share HOME and XDG_DATA_HOME so
// they share the credential file exactly like a real install. Only the
// exact PIDs this script spawns are signalled; a Core on :10994 is
// only ever read, never touched.
//
// Usage:
//   xvfb-run -a -s '-screen 0 1600x1080x24' \
//     node tests/desktop-native-e2e.mjs [--electron /path/to/electron] [--keep]
//
// The script starts its own Xvfb when DISPLAY is unset. ELECTRON_PATH or
// --electron selects the binary; the default is
// node_modules/electron/dist/electron. Evidence lands in
// /tmp/opusflash/e2e-<timestamp>/ and the ext4 scratch is removed at the
// end unless --keep/NUSASHELL_E2E_KEEP=1.

import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

import { getFreePort } from '../src/runtime.cjs';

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

const stamp = new Date().toISOString().replace(/[:.]/g, '-');
const runRoot = `/tmp/opusflash/e2e-${stamp}`;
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
const coreBin = '/tmp/opusflash/nusashell';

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
  try {
    const detail = await fn();
    record(name, 'PASS', typeof detail === 'string' ? detail : '');
  } catch (error) {
    record(name, 'FAIL', String(error?.message || error).slice(0, 500));
  }
}
function checkEnv(name, missing, fn) {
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
    return { convID, terminalType: terminal.type };
  } finally {
    ws.close();
  }
}

// ---------- fixtures ----------

let fixtureServer;
let fixtureOrigin;
const fixtureLog = [];
const FIXTURE_TITLES = { '/one': 'E2E Fixture One', '/two': 'E2E Fixture Two' };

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
    if (title) {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
        .end(`<!doctype html><html><head><meta charset="utf-8"><title>${title}</title></head><body><h1>${title}</h1></body></html>`);
      return;
    }
    res.writeHead(404).end('not found');
  });
  return new Promise((resolve) => {
    fixtureServer.listen(0, '127.0.0.1', () => {
      fixtureOrigin = `http://127.0.0.1:${fixtureServer.address().port}`;
      resolve(fixtureOrigin);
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
function startProvider() {
  providerServer = http.createServer((req, res) => {
    if (req.method !== 'POST') { res.writeHead(405).end(); return; }
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      fs.appendFileSync(path.join(evidenceDir, 'provider-requests.log'),
        `${new Date().toISOString()} POST ${req.url}\n`);
      const body = JSON.stringify({
        id: 'chatcmpl-e2e', object: 'chat.completion', created: 0, model: 'm1',
        choices: [{ index: 0, message: { role: 'assistant', content: 'e2e ok' }, finish_reason: 'stop' }],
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

// ---------- bridge MCP (the call the Core itself makes) ----------

async function bridgeMcp(endpoint, token, name, args) {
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

function bridgeEndpointFromLog(logName) {
  const m = electronLogText(logName).match(/native browser bridge: (http:\/\/127\.0\.0\.1:\d+\/mcp)/);
  return m?.[1] || null;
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
async function cdpEvaluate(wsURL, expression, timeoutMs = 10000) {
  const ws = await wsConnect(wsURL, { timeoutMs });
  try {
    const id = 1;
    const reply = await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('Runtime.evaluate timeout')), timeoutMs);
      ws.on('message', (msg) => {
        if (msg && msg.id === id) { clearTimeout(timer); resolve(msg); }
      });
      ws.send({ id, method: 'Runtime.evaluate', params: { expression, returnByValue: true } });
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
    document.querySelectorAll('[data-native-browser-slot]').forEach((el) => el.remove());
    const slot = document.createElement('div');
    slot.setAttribute('data-native-browser-slot', '');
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
let shotTabId = '';
// The Browser panel slot rect the C7b/C8b checks inject into the shell
// window — inside the 1440x960 main window, clear of window chrome.
const SLOT_RECT = { x: 120, y: 90, width: 800, height: 500 };
let healthBefore = null;
let healthAfter = null;

try {
  console.log('== fixtures ==');
  await startFixture();
  await startProvider();
  cleanup.push(() => fixtureServer?.close(), () => providerServer?.close());
  console.log(`fixture:  ${fixtureOrigin}`);
  console.log(`provider: ${providerOrigin}`);

  console.log('== owner Core health (read-only) ==');
  healthBefore = await httpJSON('http://127.0.0.1:10994/api/health', { signal: AbortSignal.timeout(3000) })
    .then((r) => ({ status: r.status, body: r.body }))
    .catch((e) => ({ error: String(e?.message || e) }));
  evidence('health-10994-before.json', healthBefore);
  console.log(`  10994 health: ${JSON.stringify(healthBefore).slice(0, 200)}`);

  console.log('== build core ==');
  fs.mkdirSync(path.dirname(coreBin), { recursive: true });
  const build = spawnSync('go', ['build', '-o', coreBin, './cmd/nusashell'], {
    cwd: repoRoot, encoding: 'utf8', timeout: 300000,
  });
  assert.equal(build.status, 0, `go build failed:\n${build.stdout}\n${build.stderr}`);
  console.log(`core:     ${coreBin}`);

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
      { roomId: convA, tabId: shotTabId });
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

  healthAfter = await httpJSON('http://127.0.0.1:10994/api/health', { signal: AbortSignal.timeout(3000) })
    .then((r) => ({ status: r.status, body: r.body }))
    .catch((e) => ({ error: String(e?.message || e) }));
  evidence('health-10994-after.json', healthAfter);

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
