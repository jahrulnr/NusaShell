import { createServer } from 'node:http';
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

import {
  bootstrapElectronRuntime,
  buildBackendEnvironment,
  corePort,
  defaultCoreURL,
  electronDevArgs,
  installCommand,
  installDocsURL,
  isExternalHTTPURL,
  isSameOriginURL,
  normalizeLoopbackURL,
  probeCoreURL,
  resolveBackendPath,
} from '../src/runtime.cjs';

const repoRoot = resolve(import.meta.dirname, '..', '..');

test('electronDevArgs uses the Linux no-sandbox fallback only for an unconfigured helper', () => {
  const configuredStat = () => ({
    isFile: () => true,
    mode: 0o1004755,
    uid: 0,
  });
  const unconfiguredStat = () => ({
    isFile: () => true,
    mode: 0o1000777,
    uid: 1000,
  });

  assert.deepEqual(electronDevArgs({
    platform: 'linux',
    sandboxPath: '/configured/chrome-sandbox',
    statSync: configuredStat,
  }), []);
  assert.deepEqual(electronDevArgs({
    platform: 'linux',
    sandboxPath: '/unconfigured/chrome-sandbox',
    statSync: unconfiguredStat,
  }), ['--no-sandbox']);
  assert.deepEqual(electronDevArgs({
    platform: 'darwin',
    sandboxPath: '/unconfigured/chrome-sandbox',
    statSync: unconfiguredStat,
  }), []);
});

test('normalizeLoopbackURL accepts local HTTP URLs and rejects remote content', () => {
  assert.equal(normalizeLoopbackURL('http://127.0.0.1:10994').toString(), 'http://127.0.0.1:10994/');
  assert.equal(normalizeLoopbackURL('http://localhost:10994/app').pathname, '/app');
  assert.throws(() => normalizeLoopbackURL('https://example.com'), /loopback URL/);
  assert.throws(() => normalizeLoopbackURL('file:///tmp/index.html'), /http or https/);
  assert.throws(() => normalizeLoopbackURL('http://user:pass@127.0.0.1:10994'), /credentials/);
});

test('navigation policy allows only the backend origin', () => {
  const appURL = 'http://127.0.0.1:10994/';
  assert.equal(isSameOriginURL('http://127.0.0.1:10994/plugins/demo/', appURL), true);
  assert.equal(isSameOriginURL('http://127.0.0.1:10000/', appURL), false);
  assert.equal(isSameOriginURL('https://127.0.0.1:10994/', appURL), false);
  assert.equal(isExternalHTTPURL('https://www.example.com/docs'), true);
  assert.equal(isExternalHTTPURL('javascript:alert(1)'), false);
});

test('backend environment drops a supervisor marker and the packaged disk UI override', () => {
  const packaged = buildBackendEnvironment({
    NUSASHELL_MANAGED: '1',
    NUSASHELL_WEB_DIR: '/checkout/web',
    KEEP_ME: 'yes',
  }, { packaged: true });

  assert.equal(packaged.NUSASHELL_MANAGED, undefined);
  assert.equal(packaged.NUSASHELL_WEB_DIR, undefined);
  assert.equal(packaged.KEEP_ME, 'yes');

  const dev = buildBackendEnvironment({ NUSASHELL_WEB_DIR: '/checkout/web' }, { packaged: false });
  assert.equal(dev.NUSASHELL_WEB_DIR, '/checkout/web');
});

test('default core URL and install commands are platform-specific', () => {
  assert.equal(defaultCoreURL().toString(), 'http://127.0.0.1:10994/');
  assert.match(installCommand('linux'), /install\.sh.*\| bash$/);
  assert.match(installCommand('win32'), /install\.ps1 \| iex$/);
  assert.match(installDocsURL(), /github\.com\/jahrulnr\/NusaShell#install-a-release$/);
});

test('NUSASHELL_ELECTRON_CORE_PORT overrides the default Core port for dev and tests', () => {
  assert.equal(corePort({}), 10994);
  assert.equal(corePort({ NUSASHELL_ELECTRON_CORE_PORT: '' }), 10994);
  assert.equal(corePort({ NUSASHELL_ELECTRON_CORE_PORT: ' 23194 ' }), 23194);
  assert.equal(defaultCoreURL({ NUSASHELL_ELECTRON_CORE_PORT: '23194' }).toString(), 'http://127.0.0.1:23194/');
  for (const bad of ['0', '65536', '-1', 'abc', '12.5', '0x10', '080', '10994x']) {
    assert.throws(() => corePort({ NUSASHELL_ELECTRON_CORE_PORT: bad }), /NUSASHELL_ELECTRON_CORE_PORT/, bad);
  }
});

test('core health probe reads /api/health and accepts the ok status', async () => {
  const server = createServer((req, res) => {
    assert.equal(req.url, '/api/health');
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ status: 'ok' }));
  });
  await new Promise((resolveListen) => server.listen(0, '127.0.0.1', resolveListen));
  try {
    const address = server.address();
    const health = await probeCoreURL(`http://127.0.0.1:${address.port}/`);
    assert.equal(health.status, 'ok');
  } finally {
    await new Promise((resolveClose) => server.close(resolveClose));
  }
});

test('core health probe rejects a port that is not serving a NusaShell core', async () => {
  let body = JSON.stringify({ status: 'starting' });
  let statusCode = 200;
  const server = createServer((_req, res) => {
    res.writeHead(statusCode, { 'Content-Type': 'application/json' });
    res.end(body);
  });
  await new Promise((resolveListen) => server.listen(0, '127.0.0.1', resolveListen));
  try {
    const url = `http://127.0.0.1:${server.address().port}/`;
    await assert.rejects(probeCoreURL(url), /not serving a NusaShell core/);

    body = '<!doctype html><title>other app</title>';
    await assert.rejects(probeCoreURL(url), /invalid JSON/);

    body = JSON.stringify({ status: 'ok' });
    statusCode = 404;
    await assert.rejects(probeCoreURL(url), /health returned HTTP 404/);
  } finally {
    await new Promise((resolveClose) => server.close(resolveClose));
  }
});

test('resolveBackendPath prefers an explicit external binary', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'nusashell-desktop-test-'));
  try {
    const explicit = join(directory, 'custom-backend');
    await writeFile(explicit, 'binary');

    assert.equal(resolveBackendPath({
      explicitPath: explicit,
      packaged: true,
      repositoryRoot: directory,
    }), explicit);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test('resolveBackendPath finds the installed Go core for a packaged Linux shell', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'nusashell-desktop-linux-'));
  try {
    const home = join(directory, 'home');
    const installed = join(home, '.local', 'bin', 'nusashell');
    await mkdir(join(home, '.local', 'bin'), { recursive: true });
    await writeFile(installed, 'go binary');

    assert.equal(resolveBackendPath({
      packaged: true,
      repositoryRoot: directory,
      platform: 'linux',
      environment: { HOME: home, PATH: '' },
    }), installed);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test('resolveBackendPath finds the installed Go core for a packaged Windows shell', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'nusashell-desktop-windows-'));
  try {
    const localAppData = join(directory, 'local-app-data');
    const installed = join(localAppData, 'NusaShell', 'bin', 'nusashell.exe');
    await mkdir(join(localAppData, 'NusaShell', 'bin'), { recursive: true });
    await writeFile(installed, 'go binary');

    assert.equal(resolveBackendPath({
      packaged: true,
      platform: 'win32',
      environment: { LOCALAPPDATA: localAppData, PATH: '' },
      repositoryRoot: directory,
    }), installed);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test('resolveBackendPath prefers the checkout bin/ core in development', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'nusashell-desktop-dev-'));
  try {
    const home = join(directory, 'home');
    const checkoutCore = join(directory, 'bin', 'nusashell');
    const installed = join(home, '.local', 'bin', 'nusashell');
    await mkdir(join(directory, 'bin'), { recursive: true });
    await mkdir(join(home, '.local', 'bin'), { recursive: true });
    await writeFile(checkoutCore, 'checkout binary');
    await writeFile(installed, 'installed binary');

    assert.equal(resolveBackendPath({
      packaged: false,
      repositoryRoot: directory,
      platform: 'linux',
      environment: { HOME: home, PATH: '' },
    }), checkoutCore);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test('bootstrapElectronRuntime materializes a missing runtime after a transient download failure', async () => {
  const calls = [];
  const sleeps = [];
  const result = await bootstrapElectronRuntime({
    cliPath: '/repo/desktop/node_modules/.bin/electron',
    args: ['--no-sandbox', '--version'],
    environment: { CI: 'true' },
    attempts: 3,
    backoffMs: 25,
    spawnSync: (cliPath, args, options) => {
      calls.push({ cliPath, args, options });
      // First call simulates the 504 that killed the renderer smoke test:
      // the CLI reports a failed runtime download with a non-zero exit.
      return calls.length < 3 ? { status: 1 } : { status: 0 };
    },
    sleep: (milliseconds) => sleeps.push(milliseconds),
    log: () => {},
  });

  assert.deepEqual(result, { ok: true, attempts: 3 });
  assert.equal(calls.length, 3);
  assert.deepEqual(sleeps, [25, 50]);
  assert.deepEqual(calls[0].args, ['--no-sandbox', '--version']);
  assert.equal(calls[0].options.stdio, 'inherit');
  assert.equal(calls[0].options.windowsHide, true);
  assert.deepEqual(calls[0].options.env, { CI: 'true' });
});

test('bootstrapElectronRuntime keeps its first result when the runtime is already installed', async () => {
  let spawns = 0;
  const sleeps = [];
  const result = await bootstrapElectronRuntime({
    cliPath: '/repo/desktop/node_modules/.bin/electron',
    spawnSync: () => {
      spawns += 1;
      return { status: 0 };
    },
    sleep: (milliseconds) => sleeps.push(milliseconds),
    log: () => {},
  });

  assert.deepEqual(result, { ok: true, attempts: 1 });
  assert.equal(spawns, 1);
  assert.deepEqual(sleeps, []);
});

test('bootstrapElectronRuntime reports the last failure once the attempts are exhausted', async () => {
  const messages = [];
  const result = await bootstrapElectronRuntime({
    cliPath: '/repo/desktop/node_modules/.bin/electron',
    attempts: 2,
    backoffMs: 25,
    spawnSync: () => ({ status: 1, error: new Error('spawn ETXTBSY') }),
    sleep: () => {},
    log: (message) => messages.push(message),
  });

  assert.equal(result.ok, false);
  assert.equal(result.attempts, 2);
  assert.equal(result.status, 1);
  assert.match(result.error.message, /ETXTBSY/);
  assert.equal(messages.length, 1);
  assert.match(messages[0], /attempt 1\/2/);
});

test('bootstrapElectronRuntime surfaces a signal-terminated bootstrap without an error object', async () => {
  const result = await bootstrapElectronRuntime({
    cliPath: '/repo/desktop/node_modules/.bin/electron',
    attempts: 1,
    spawnSync: () => ({ status: null, signal: 'SIGKILL' }),
    sleep: () => {},
    log: () => {},
  });

  assert.equal(result.ok, false);
  assert.equal(result.error, null);
  assert.equal(result.signal, 'SIGKILL');
});

test('the shell wraps the web UI without an application menu or embedded core', async () => {
  const electronRoot = resolve(import.meta.dirname, '..');
  const mainSource = await readFile(join(electronRoot, 'src', 'main.cjs'), 'utf8');
  const launchSource = await readFile(join(electronRoot, 'src', 'backend-launch.cjs'), 'utf8');
  const packageJSON = JSON.parse(await readFile(join(electronRoot, 'package.json'), 'utf8'));
  const repoVersion = (await readFile(join(repoRoot, 'VERSION'), 'utf8')).trim();

  assert.match(mainSource, /Menu\.setApplicationMenu\(null\)/);
  assert.match(mainSource, /autoHideMenuBar:\s*true/);
  assert.match(launchSource, /spawnImpl\(backendPath, \['serve', '--port', String\(url\.port\)\]/);

  // The app window's preload exposes one frozen nusashellDesktop API over
  // four named channels: the window bar's actions, registered once against
  // the sender's own window, the desktop pet's calls and change notice, and
  // the notice that the window woke up.
  const preloadSource = await readFile(join(electronRoot, 'src', 'preload.cjs'), 'utf8');
  assert.match(mainSource, /preload:\s*path\.join\(__dirname, 'preload\.cjs'\)/);
  assert.match(preloadSource, /const \{ contextBridge, ipcRenderer \} = require\('electron'\)/);
  assert.match(preloadSource, /exposeInMainWorld\('nusashellDesktop', Object\.freeze\(\{/);
  assert.deepEqual([...new Set(preloadSource.match(/'nusashell:[^']+'/g))], [
    "'nusashell:window-control'", "'nusashell:pet'", "'nusashell:pet-changed'",
    "'nusashell:window-wake'",
  ]);
  assert.match(mainSource, /event\.sender !== mainWindow\?\.webContents \|\| !isSameOriginURL\(event\.senderFrame\?\.url/);
  assert.match(preloadSource, /ipcRenderer\.invoke\('nusashell:window-control', action\)/);
  assert.doesNotMatch(preloadSource, /ipcRenderer\.(send|sendSync|postMessage)/);
  assert.equal(mainSource.match(/ipcMain\.handle\('nusashell:window-control'/g)?.length, 1);
  assert.match(mainSource, /BrowserWindow\.fromWebContents\(event\.sender\)/);

  assert.equal(packageJSON.version, repoVersion);
  assert.equal(packageJSON.build.executableName, 'nusashell-desktop');
  assert.match(packageJSON.build.artifactName, /NusaShell-Desktop/);
  assert.equal(packageJSON.build.extraResources?.some((entry) => entry.from === 'runtime') ?? false, false);
  assert.equal(packageJSON.build.directories.output, '../bin/desktop');
});

test('the shell runs one native bridge and registers it with the Core lease', async () => {
  const electronRoot = resolve(import.meta.dirname, '..');
  const mainSource = await readFile(join(electronRoot, 'src', 'main.cjs'), 'utf8');
  const launchSource = await readFile(join(electronRoot, 'src', 'backend-launch.cjs'), 'utf8');

  // One bridge per run: the shell instantiates NativeBrowser once,
  // serves it through startBrowserMCP, logs only its URL, and starts the
  // lease heartbeat against whichever Core the launcher returned.
  assert.equal(mainSource.match(/new NativeBrowser\(/g)?.length, 1);
  assert.match(mainSource, /startBrowserMCP\(nativeBrowser, bridgeToken\)/);
  assert.match(mainSource, /native browser bridge: \$\{bridge\.url\}/);
  assert.match(mainSource, /startBridgeRegistration\(\{\s*coreURL: applicationURL,\s*endpoint: bridge\.url,\s*token: bridgeToken,/);
  assert.match(mainSource, /await bridgeRegistration\?\.stop\(\)/);

  // The WebSocket admission header and the env-based bootstrap are gone
  // from both the shell and the launcher.
  for (const source of [mainSource, launchSource]) {
    assert.doesNotMatch(source, /desktop-admission|desktopRequestHeaders|onBeforeSendHeaders/);
    assert.doesNotMatch(source, /NUSASHELL_NATIVE_BROWSER/);
    assert.doesNotMatch(source, /createNativeBrowser|\bnewToken\b|devBrowserMCP/);
  }
  assert.doesNotMatch(launchSource, /\bdesktop\s*:/);
  assert.doesNotMatch(launchSource, /\bstartBridge\(/);
});
