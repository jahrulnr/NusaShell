import assert from 'node:assert/strict';
import { once } from 'node:events';
import { mkdtemp, mkdir, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  bridgeKeyPath,
  readBridgeKey,
  registerBridge,
  releaseBridge,
  startBridgeRegistration,
} from '../src/desktop-bridge.cjs';

const KEY = 'a'.repeat(64);
const BRIDGE_TOKEN = 'b'.repeat(64);
const ENDPOINT = 'http://127.0.0.1:4100/mcp';

function delay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(condition, { timeoutMs = 3000 } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (!condition()) {
    if (Date.now() > deadline) throw new Error('waitFor timed out');
    await delay(5);
  }
}

// writeCredential plants the credential where bridgeKeyPath looks for
// it under XDG_DATA_HOME and returns the file path.
async function writeCredential(t, xdg, value = KEY) {
  const file = path.join(xdg, 'nusashell', 'desktop-bridge.key');
  await mkdir(path.dirname(file), { recursive: true });
  await writeFile(file, value);
  return file;
}

// captureLog is a console-shaped logger recording every call.
function captureLog() {
  const lines = [];
  return {
    lines,
    error: (message) => lines.push({ level: 'error', message }),
    info: (message) => lines.push({ level: 'info', message }),
  };
}

// fixtureCore is a loopback HTTP server that records requests and
// answers with a caller-controlled status (or destroys the socket for
// a transport failure).
async function fixtureCore(t, respond) {
  const requests = [];
  const server = createServer((req, res) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => {
      requests.push({
        method: req.method,
        url: req.url,
        headers: req.headers,
        body: Buffer.concat(chunks).toString('utf8'),
      });
      respond(req, res);
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => {
    server.closeAllConnections();
    server.close();
  });
  return {
    requests,
    server,
    coreURL: new URL(`http://127.0.0.1:${server.address().port}/`),
  };
}

const ok = (_req, res) => res.writeHead(204).end();

test('bridgeKeyPath resolves the Core data directory per platform', () => {
  const linux = { homedir: () => '/home/test' };
  // XDG_DATA_HOME wins on every platform.
  assert.equal(
    bridgeKeyPath({ env: { XDG_DATA_HOME: '/xdg/data' }, platform: 'linux', ...linux }),
    path.posix.join(path.posix.resolve('/xdg/data'), 'nusashell', 'desktop-bridge.key'),
  );
  assert.equal(
    bridgeKeyPath({
      env: { XDG_DATA_HOME: 'D:\\xdg' }, platform: 'win32',
      homedir: () => 'C:\\Users\\test',
    }),
    'D:\\xdg\\nusashell\\desktop-bridge.key',
  );
  // Non-Windows without XDG: $HOME/.local/share, else os.homedir().
  assert.equal(
    bridgeKeyPath({ env: { HOME: '/home/env' }, platform: 'linux', ...linux }),
    '/home/env/.local/share/nusashell/desktop-bridge.key',
  );
  assert.equal(
    bridgeKeyPath({ env: {}, platform: 'darwin', ...linux }),
    '/home/test/.local/share/nusashell/desktop-bridge.key',
  );
  // Windows without XDG: %LOCALAPPDATA%, else ~/AppData/Local.
  assert.equal(
    bridgeKeyPath({
      env: { LOCALAPPDATA: 'C:\\Users\\test\\AppData\\Local' }, platform: 'win32',
      homedir: () => 'C:\\Users\\test',
    }),
    'C:\\Users\\test\\AppData\\Local\\nusashell\\desktop-bridge.key',
  );
  assert.equal(
    bridgeKeyPath({ env: {}, platform: 'win32', homedir: () => 'C:\\Users\\test' }),
    'C:\\Users\\test\\AppData\\Local\\nusashell\\desktop-bridge.key',
  );
});

test('readBridgeKey returns the credential or null', async (t) => {
  const dir = await mkdtemp(path.join(tmpdir(), 'nusashell-bridge-key-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = path.join(dir, 'desktop-bridge.key');

  await writeFile(file, KEY);
  assert.equal(readBridgeKey(file), KEY);
  await writeFile(file, `${KEY}\n`);
  assert.equal(readBridgeKey(file), KEY);

  for (const [name, body] of [
    ['short', 'abc123'],
    ['uppercase', 'A'.repeat(64)],
    ['extra text', `${KEY} trailing`],
    ['empty', ''],
    ['two newlines', `${KEY}\n\n`],
  ]) {
    await writeFile(file, body);
    assert.equal(readBridgeKey(file), null, name);
  }
  assert.equal(readBridgeKey(path.join(dir, 'missing.key')), null);
});

test('registerBridge PUTs the exact contract to /api/desktop/browser-bridge', async (t) => {
  const { requests, coreURL } = await fixtureCore(t, ok);
  const result = await registerBridge({
    coreURL, key: KEY, endpoint: ENDPOINT, token: BRIDGE_TOKEN, timeoutMs: 2000,
  });
  assert.equal(result.status, 204);
  assert.equal(requests.length, 1);
  const [req] = requests;
  assert.equal(req.method, 'PUT');
  assert.equal(req.url, '/api/desktop/browser-bridge');
  assert.equal(req.headers.authorization, `Bearer ${KEY}`);
  assert.equal(req.headers['content-type'], 'application/json');
  assert.equal(req.headers.accept, 'application/json');
  assert.deepEqual(JSON.parse(req.body), { endpoint: ENDPOINT, token: BRIDGE_TOKEN });
});

test('releaseBridge DELETEs the exact contract body', async (t) => {
  const { requests, coreURL } = await fixtureCore(t, ok);
  const result = await releaseBridge({
    coreURL, key: KEY, token: BRIDGE_TOKEN, timeoutMs: 2000,
  });
  assert.equal(result.status, 204);
  assert.equal(requests.length, 1);
  const [req] = requests;
  assert.equal(req.method, 'DELETE');
  assert.equal(req.url, '/api/desktop/browser-bridge');
  assert.equal(req.headers.authorization, `Bearer ${KEY}`);
  assert.deepEqual(JSON.parse(req.body), { token: BRIDGE_TOKEN });
});

test('the heartbeat logs state changes only, never the secrets', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));
  await writeCredential(t, xdg);
  const heartbeatEnv = { XDG_DATA_HOME: xdg };

  let status = 204;
  const { coreURL } = await fixtureCore(t, (_req, res) => res.writeHead(status).end());
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 20, env: heartbeatEnv, platform: 'linux',
    homedir: () => '/home/test',
  });
  t.after(() => registration.stop());

  await waitFor(() => log.lines.length === 1);
  assert.deepEqual(log.lines[0], {
    level: 'info',
    message: '[nusashell-desktop] desktop browser bridge registered with the running NusaShell Core.',
  });
  // Repeated 204s are the same state — nothing more is logged.
  await delay(90);
  assert.equal(log.lines.length, 1);

  status = 404;
  await waitFor(() => log.lines.length === 2);
  assert.equal(log.lines[1].level, 'error');
  assert.match(log.lines[1].message, /does not support the desktop browser bridge/);

  status = 401;
  await waitFor(() => log.lines.length === 3);
  assert.match(log.lines[2].message, /rejected the desktop browser credential/);

  status = 503;
  await waitFor(() => log.lines.length === 4);
  assert.match(log.lines[3].message, /did not accept the desktop browser bridge \(HTTP 503\)/);

  // Every logged line stays free of the credential and the bridge token.
  for (const { message } of log.lines) {
    assert.ok(!message.includes(KEY), `log leaked the key: ${message}`);
    assert.ok(!message.includes(BRIDGE_TOKEN), `log leaked the token: ${message}`);
  }
});

test('an unreachable Core logs unreachable', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));

  await writeCredential(t, xdg);

  const log = captureLog();
  const registration = startBridgeRegistration({
    // Port 1 refuses connections on every platform.
    coreURL: new URL('http://127.0.0.1:1/'),
    endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 20, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });
  t.after(() => registration.stop());

  await waitFor(() => log.lines.length === 1);
  assert.equal(log.lines[0].level, 'error');
  assert.match(log.lines[0].message, /is not reachable for the desktop browser bridge/);
});

test('a missing credential logs no-credential and never calls register', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));
  // No key file under <xdg>/nusashell at all.

  let calls = 0;
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL: new URL('http://127.0.0.1:1/'),
    endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 15, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
    register: async () => { calls += 1; return { status: 204 }; },
  });
  t.after(() => registration.stop());

  await waitFor(() => log.lines.length === 1);
  assert.match(log.lines[0].message, /credential not found at the Core data directory/);
  await delay(60);
  assert.equal(calls, 0);
  assert.equal(log.lines.length, 1);
});

test('stop releases a registered lease and skips release otherwise', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));

  await writeCredential(t, xdg);

  // Registered path: the fixture sees the DELETE on stop().
  const registered = await fixtureCore(t, (_req, res) => res.writeHead(204).end());
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL: registered.coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 50, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });
  await waitFor(() => log.lines.length === 1);
  await registration.stop();
  const deletes = registered.requests.filter((req) => req.method === 'DELETE');
  assert.equal(deletes.length, 1);
  assert.equal(deletes[0].url, '/api/desktop/browser-bridge');
  assert.deepEqual(JSON.parse(deletes[0].body), { token: BRIDGE_TOKEN });
  assert.equal(deletes[0].headers.authorization, `Bearer ${KEY}`);
  // No further ticks after stop.
  const putsAfterStop = registered.requests.filter((req) => req.method === 'PUT').length;
  await delay(120);
  assert.equal(
    registered.requests.filter((req) => req.method === 'PUT').length,
    putsAfterStop,
  );

  // Not-registered path: 404 state means no lease to release.
  let unsupported = await fixtureCore(t, (_req, res) => res.writeHead(404).end());
  const log2 = captureLog();
  const registration2 = startBridgeRegistration({
    coreURL: unsupported.coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log: log2, intervalMs: 50, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });
  await waitFor(() => log2.lines.length === 1);
  await registration2.stop();
  assert.equal(unsupported.requests.filter((req) => req.method === 'DELETE').length, 0);
});

test('a slow register tick blocks the next interval fire', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));

  await writeCredential(t, xdg);

  let calls = 0;
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL: new URL('http://127.0.0.1:1/'),
    endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 20, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
    register: async () => {
      calls += 1;
      await gate;
      return { status: 204 };
    },
  });
  t.after(() => registration.stop());

  // The first tick is in flight; interval fires at 20/40/60ms must be
  // skipped while it waits on the gate.
  await delay(100);
  assert.equal(calls, 1);
  release();
  await waitFor(() => log.lines.length === 1);
  await registration.stop();
});

// Regression: pooled keep-alive sockets carried the previous request's
// armed inactivity timeout into the next tick, so every other register
// failed spuriously. The fixture keeps connections alive exactly like
// the real Core; with agent:false each call gets a fresh connection.
test('the heartbeat never flaps unreachable on keep-alive fixtures', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));
  await writeCredential(t, xdg);

  const { requests, coreURL } = await fixtureCore(t, (_req, res) => {
    res.setHeader('Connection', 'keep-alive');
    res.writeHead(204).end();
  });
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 100, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });
  t.after(() => registration.stop());

  await delay(1250);
  await registration.stop();
  const puts = requests.filter((req) => req.method === 'PUT').length;
  assert.ok(puts >= 8, `expected >=8 register calls, saw ${puts}`);
  const unreachable = log.lines.filter((l) => /not reachable/.test(l.message));
  assert.equal(unreachable.length, 0,
    `heartbeat flapped unreachable ${unreachable.length} times`);
});

// Regression: stop() must release the lease whenever a registration
// ever succeeded — the last tick's state may be a transient failure
// while the Core still holds the lease.
test('stop releases after a registered lease even when the last state failed', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));
  await writeCredential(t, xdg);

  // PUTs can be switched to transport failures while DELETEs still
  // answer, so the release on stop() is observable.
  let failPuts = false;
  const { requests, coreURL } = await fixtureCore(t, (req, res) => {
    if (req.method === 'PUT' && failPuts) {
      req.socket.destroy();
      return;
    }
    res.writeHead(204).end();
  });
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 30, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });

  await waitFor(() => log.lines.length === 1);
  assert.match(log.lines[0].message, /registered with the running NusaShell Core/);

  failPuts = true;
  await waitFor(() => log.lines.length === 2);
  assert.match(log.lines[1].message, /not reachable/);

  await registration.stop();
  const deletes = requests.filter((req) => req.method === 'DELETE');
  assert.equal(deletes.length, 1, 'expected exactly one release DELETE');
  assert.deepEqual(JSON.parse(deletes[0].body), { token: BRIDGE_TOKEN });
  assert.equal(deletes[0].headers.authorization, `Bearer ${KEY}`);
});

// stop() with no successful registration ever makes no DELETE — the
// same guarantee the 404 case already covered, now via a transport
// failure state.
test('stop makes no DELETE when registration never succeeded', async (t) => {
  const xdg = await mkdtemp(path.join(tmpdir(), 'nusashell-xdg-'));
  t.after(() => rm(xdg, { recursive: true, force: true }));
  await writeCredential(t, xdg);

  const { requests, coreURL } = await fixtureCore(t, (req, res) => {
    if (req.method === 'PUT') {
      req.socket.destroy();
      return;
    }
    res.writeHead(204).end();
  });
  const log = captureLog();
  const registration = startBridgeRegistration({
    coreURL, endpoint: ENDPOINT, token: BRIDGE_TOKEN,
    log, intervalMs: 30, env: { XDG_DATA_HOME: xdg }, platform: 'linux',
    homedir: () => '/home/test',
  });

  await waitFor(() => log.lines.length === 1);
  assert.match(log.lines[0].message, /not reachable/);
  await registration.stop();
  assert.equal(requests.filter((req) => req.method === 'DELETE').length, 0);
});
