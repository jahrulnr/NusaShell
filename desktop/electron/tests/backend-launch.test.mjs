import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import test from 'node:test';

import { launchCoreBackend } from '../src/backend-launch.cjs';
import { defaultCoreURL } from '../src/runtime.cjs';

const CORE_URL = new URL('http://127.0.0.1:23194/');

function fakeChild() {
  const child = new EventEmitter();
  child.exitCode = null;
  child.signalCode = null;
  child.killed = false;
  child.kill = () => { child.killed = true; return true; };
  return child;
}

// deps assembles a fully injected launch: every runtime helper is a
// spy, so the tests see the decision tree — not the plumbing. There is
// no bridge anymore: the shell runs one bridge per Electron run and
// registers it with whichever Core answers.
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
    buildEnv: (env) => {
      d.childEnv = { ...env };
      return d.childEnv;
    },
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

test('NUSASHELL_ELECTRON_URL attaches to the configured Core: no probe or spawn', async () => {
  const d = deps({
    env: { NUSASHELL_ELECTRON_URL: 'http://127.0.0.1:10994/', NUSASHELL_ELECTRON_BACKEND: '/fake/nusashell' },
  });
  const result = await launchCoreBackend(d);
  assert.equal(result.url.toString(), 'http://127.0.0.1:10994/');
  assert.deepEqual(Object.keys(result).sort(), ['child', 'url']);
  assert.equal(result.child, null);
  assert.deepEqual(d.calls, ['waitPage']);
});

test('a healthy Core at the default URL is used as-is: no spawn', async () => {
  const d = deps({ probe: async () => { d.calls.push('probe'); } });
  const result = await launchCoreBackend(d);
  assert.equal(result.url, CORE_URL);
  assert.deepEqual(Object.keys(result).sort(), ['child', 'url']);
  assert.equal(result.child, null);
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

test('spawn path returns exactly { url, child } and env carries no native bridge vars', async () => {
  const d = deps();
  const result = await launchCoreBackend(d);
  assert.equal(result.url, CORE_URL);
  assert.equal(result.child, d.child);
  assert.deepEqual(Object.keys(result).sort(), ['child', 'url']);

  assert.deepEqual(d.calls, [
    'probe', 'spawn', 'hooks.spawned', 'waitCore', 'hooks.onReady',
  ]);
  assert.deepEqual(d.spawn.args, ['serve', '--port', '23194']);
  assert.equal(d.spawn.file, '/fake/nusashell');

  // The spawned child's environment is exactly what buildEnv returned —
  // the launcher adds nothing, and the caller's env is untouched.
  assert.equal(d.spawn.options.env, d.childEnv);
  assert.deepEqual(
    Object.keys(d.spawn.options.env).filter((key) => key.startsWith('NUSASHELL_NATIVE')),
    [],
    'spawned child env carries no native browser bridge vars',
  );
  assert.equal(d.spawn.options.env.PATH, '/usr/bin');
  assert.notEqual(d.spawn.options.env, d.env);
});

test('EADDRINUSE attach fallback returns the other Core with no child', async () => {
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
  assert.deepEqual(Object.keys(result).sort(), ['child', 'url']);
  assert.equal(result.child, null);
  assert.equal(d.child.killed, false);
  assert.ok(!d.calls.includes('hooks.onReady'));
});

test('a child that never becomes healthy kills the child and throws', async () => {
  const failure = new Error('core did not become healthy');
  const d = deps({
    waitCore: async () => { d.calls.push('waitCore'); throw failure; },
  });
  await assert.rejects(launchCoreBackend(d), (error) => error === failure);
  assert.equal(d.child.killed, true);
  assert.ok(!d.calls.includes('hooks.onReady'));
});

test('a missing backend binary fails with core_not_installed', async () => {
  const d = deps({ resolvePath: () => '' });
  await assert.rejects(launchCoreBackend(d), (error) => error.code === 'core_not_installed');
  assert.deepEqual(d.calls, ['probe']);
});
