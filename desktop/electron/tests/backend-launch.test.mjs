import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import test from 'node:test';

import { launchCoreBackend } from '../src/backend-launch.cjs';
import { defaultCoreURL } from '../src/runtime.cjs';

const CORE_URL = new URL('http://127.0.0.1:23194/');
const BRIDGE_URL = 'http://127.0.0.1:41234/mcp';
const TOKEN = 'f'.repeat(64);

function fakeChild() {
  const child = new EventEmitter();
  child.exitCode = null;
  child.signalCode = null;
  child.killed = false;
  child.kill = () => { child.killed = true; return true; };
  return child;
}

// deps assembles a fully injected launch: every runtime helper and
// Electron-facing factory is a spy, so the tests see the decision tree —
// not the plumbing.
function deps(overrides = {}) {
  const d = {
    calls: [],
    env: { NUSASHELL_ELECTRON_BACKEND: '/fake/nusashell', PATH: '/usr/bin' },
    isPackaged: false,
    repositoryRoot: '/repo',
    platform: 'linux',
    probe: async () => { d.calls.push('probe'); throw new Error('no core listening'); },
    waitPage: async () => { d.calls.push('waitPage'); },
    waitCore: async () => { d.calls.push('waitCore'); },
    normalizeURL: (value) => new URL(value),
    coreURL: () => CORE_URL,
    resolvePath: () => '/fake/nusashell',
    buildEnv: (env) => ({ ...env }),
    createNativeBrowser: () => {
      d.calls.push('browser');
      return { stopped: false, stop() { this.stopped = true; d.calls.push('browser.stop'); } };
    },
    startBridge: async (browser, token) => {
      d.calls.push(`bridge:${token}`);
      return { url: BRIDGE_URL, close: () => d.calls.push('bridge.close') };
    },
    newToken: () => TOKEN,
    spawnImpl: (file, args, options) => {
      d.calls.push('spawn');
      d.spawn = { file, args, options };
      d.child = fakeChild();
      return d.child;
    },
    hooks: {
      spawned: () => d.calls.push('hooks.spawned'),
      onReady: () => d.calls.push('hooks.onReady'),
    },
    ...overrides,
  };
  return d;
}

test('NUSASHELL_ELECTRON_URL attaches to the configured Core: no probe, bridge, or spawn', async () => {
  const d = deps({
    env: { NUSASHELL_ELECTRON_URL: 'http://127.0.0.1:10994/', NUSASHELL_ELECTRON_BACKEND: '/fake/nusashell' },
  });
  const result = await launchCoreBackend(d);
  assert.equal(result.url.toString(), 'http://127.0.0.1:10994/');
  assert.equal(result.child, null);
  assert.equal(result.desktop, null);
  assert.deepEqual(d.calls, ['waitPage']);
});

test('a healthy Core at the default URL is used as-is: no bridge and no spawn', async () => {
  const d = deps({ probe: async () => { d.calls.push('probe'); } });
  const result = await launchCoreBackend(d);
  assert.equal(result.url, CORE_URL);
  assert.equal(result.child, null);
  assert.equal(result.desktop, null);
  assert.deepEqual(d.calls, ['probe']);
});

test('a malformed NUSASHELL_ELECTRON_CORE_PORT fails startup before anything runs', async () => {
  const d = deps({
    env: { NUSASHELL_ELECTRON_BACKEND: '/fake/nusashell', NUSASHELL_ELECTRON_CORE_PORT: '99999' },
    coreURL: defaultCoreURL,
  });
  await assert.rejects(launchCoreBackend(d), /NUSASHELL_ELECTRON_CORE_PORT/);
  assert.deepEqual(d.calls, []);
});

test('spawn path provisions bridge before spawn and returns desktop state', async () => {
  const d = deps();
  const result = await launchCoreBackend(d);
  assert.equal(result.url, CORE_URL);
  assert.equal(result.child, d.child);
  assert.equal(result.desktop.token, TOKEN);
  assert.equal(result.desktop.endpoint, BRIDGE_URL);

  // Order: the bridge (with its token) must exist before the child spawns.
  assert.deepEqual(d.calls, [
    'probe', 'browser', `bridge:${TOKEN}`, 'spawn', 'hooks.spawned', 'waitCore', 'hooks.onReady',
  ]);
  assert.deepEqual(d.spawn.args, ['serve', '--port', '23194']);
  assert.equal(d.spawn.file, '/fake/nusashell');

  // The secret reaches only the spawned child's environment — never argv,
  // never the caller's env object, never process.env by construction.
  assert.equal(d.spawn.options.env.NUSASHELL_NATIVE_BROWSER_ENDPOINT, BRIDGE_URL);
  assert.equal(d.spawn.options.env.NUSASHELL_NATIVE_BROWSER_TOKEN, TOKEN);
  assert.equal(d.spawn.options.env.PATH, '/usr/bin');
  assert.notEqual(d.spawn.options.env, d.env);
  assert.equal(d.env.NUSASHELL_NATIVE_BROWSER_TOKEN, undefined);
  assert.equal(d.env.NUSASHELL_NATIVE_BROWSER_ENDPOINT, undefined);
  for (const arg of d.spawn.args) assert.ok(!arg.includes(TOKEN));

  result.desktop.close();
  assert.deepEqual(d.calls.slice(-2), ['bridge.close', 'browser.stop']);
});

test('the default token generator emits a 64-char lowercase hex secret', async () => {
  const d = deps({ newToken: undefined });
  const result = await launchCoreBackend(d);
  assert.match(result.desktop.token, /^[0-9a-f]{64}$/);
  assert.equal(d.spawn.options.env.NUSASHELL_NATIVE_BROWSER_TOKEN, result.desktop.token);
});

test('EADDRINUSE attach fallback releases the bridge and returns no desktop state', async () => {
  let coreCalls = 0;
  const d = deps({
    waitCore: async () => {
      d.calls.push('waitCore');
      coreCalls += 1;
      if (coreCalls === 1) throw new Error('spawned child lost the bind race');
    },
  });
  const result = await launchCoreBackend(d);
  assert.equal(result.url, CORE_URL);
  assert.equal(result.child, null);
  assert.equal(result.desktop, null);
  assert.equal(d.child.killed, false);
  assert.ok(d.calls.includes('bridge.close'));
  assert.ok(d.calls.includes('browser.stop'));
  assert.ok(!d.calls.includes('hooks.onReady'));
});

test('a child that never becomes healthy releases the bridge, kills the child, and throws', async () => {
  const failure = new Error('core did not become healthy');
  const d = deps({
    waitCore: async () => { d.calls.push('waitCore'); throw failure; },
  });
  await assert.rejects(launchCoreBackend(d), (error) => error === failure);
  assert.equal(d.child.killed, true);
  assert.ok(d.calls.includes('bridge.close'));
  assert.ok(d.calls.includes('browser.stop'));
  assert.ok(!d.calls.includes('hooks.onReady'));
});

test('a bridge that fails to start stops the browser and never spawns', async () => {
  const failure = new Error('bridge port unavailable');
  const d = deps({ startBridge: async () => { d.calls.push('bridge'); throw failure; } });
  await assert.rejects(launchCoreBackend(d), (error) => error === failure);
  assert.ok(d.calls.includes('browser.stop'));
  assert.ok(!d.calls.includes('spawn'));
});

test('a missing backend binary fails with core_not_installed before any bridge work', async () => {
  const d = deps({ resolvePath: () => '' });
  await assert.rejects(launchCoreBackend(d), (error) => error.code === 'core_not_installed');
  assert.deepEqual(d.calls, ['probe']);
});
