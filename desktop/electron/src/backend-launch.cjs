'use strict';

// Backend launch: decides which Core this Electron uses — a configured
// URL, an already-running install, or a child it spawns — and, only on
// the spawn path, provisions the private native-browser bridge and the
// per-spawn desktop admission secret before the child exists. The secret
// travels only in the child's environment; the bridge token and the dev
// MCP token are distinct and neither is ever logged.

const { spawn } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const path = require('node:path');

const {
  buildBackendEnvironment,
  defaultCoreURL,
  normalizeLoopbackURL,
  probeCoreURL,
  resolveBackendPath,
  waitForCoreURL,
  waitForURL,
} = require('./runtime.cjs');
const { startBrowserMCP } = require('./browser-mcp.cjs');

// native-browser.cjs requires the Electron runtime, so it loads lazily:
// tests exercise the launch decision tree under plain node, and the
// default factory only resolves when a spawn actually needs a browser.
let NativeBrowserClass = null;
function nativeBrowserClass() {
  if (!NativeBrowserClass) NativeBrowserClass = require('./native-browser.cjs').NativeBrowser;
  return NativeBrowserClass;
}

const STARTUP_TIMEOUT_MS = 30000;
const ATTACH_RETRY_TIMEOUT_MS = 3000;

// launchCoreBackend resolves the Core URL and child process for this run.
// Every collaborator is injectable so the decision tree is testable
// without Electron:
//
//   env            the environment to read (NUSASHELL_ELECTRON_URL,
//                  NUSASHELL_ELECTRON_BACKEND, NUSASHELL_ELECTRON_CORE_PORT)
//                  and to seed the child's environment from
//   isPackaged     packaged-app mode (cwd + env shaping + backend lookup)
//   repositoryRoot dev-checkout root used as the child's cwd
//   spawnImpl      child_process.spawn
//   createNativeBrowser  () => NativeBrowser — one private instance per
//                  spawned Core; the dev MCP keeps its own
//   startBridge    (browser, token) => { url, close() } — defaults to the
//                  loopback MCP server in browser-mcp.cjs
//   newToken       () => 64-lowercase-hex secret
//   probe/waitCore/waitPage/normalizeURL/coreURL/resolvePath/buildEnv
//                  the runtime.cjs helpers, replaceable in tests
//   hooks.spawned(child)   called right after spawn — the host attaches
//                  logging and lifecycle handlers
//   hooks.onReady()        called once the spawned Core answers healthy
//   platform       process.platform stand-in for the .cmd spawn branch
//
// Returns { url, child, desktop }:
//   url     the Core URL the window loads (a URL object)
//   child   the spawned process, or null when an existing Core is used —
//           including the EADDRINUSE attach race, where the spawned child
//           lost the bind and the result is the other Core instead
//   desktop null unless this run spawned the Core: { token, endpoint,
//           browser, close() } — token is the WS admission secret,
//           endpoint the bridge's /mcp URL, close() releases both the
//           bridge server and the NativeBrowser.
async function launchCoreBackend({
  env = process.env,
  isPackaged = false,
  repositoryRoot = '',
  spawnImpl = spawn,
  createNativeBrowser = () => {
    const Browser = nativeBrowserClass();
    return new Browser();
  },
  startBridge = startBrowserMCP,
  newToken = () => randomBytes(32).toString('hex'),
  probe = probeCoreURL,
  waitCore = waitForCoreURL,
  waitPage = waitForURL,
  normalizeURL = normalizeLoopbackURL,
  coreURL = defaultCoreURL,
  resolvePath = resolveBackendPath,
  buildEnv = buildBackendEnvironment,
  hooks = {},
  platform = process.platform,
  timeoutMs = STARTUP_TIMEOUT_MS,
  attachRetryMs = ATTACH_RETRY_TIMEOUT_MS,
} = {}) {
  const configured = env.NUSASHELL_ELECTRON_URL;
  if (configured) {
    const url = normalizeURL(configured);
    await waitPage(url, { timeoutMs });
    return { url, child: null, desktop: null };
  }

  const url = coreURL(env);
  try {
    await probe(url);
    return { url, child: null, desktop: null };
  } catch {
    // The installed core (or its service) is not running. Electron may own
    // a fallback core, but only when the core binary exists — otherwise the
    // install dialog tells the owner how to get it.
  }
  const backendPath = resolvePath({
    explicitPath: env.NUSASHELL_ELECTRON_BACKEND,
    packaged: isPackaged,
    repositoryRoot,
  });
  if (!backendPath) {
    const error = new Error(
      'NusaShell Go core was not found. Install the NusaShell core release first.',
    );
    error.code = 'core_not_installed';
    throw error;
  }

  // The spawn path owns a private bridge: token, NativeBrowser, and MCP
  // server all exist before the child does, so the child's first act can
  // already answer its health probe with the bridge reachable.
  const browser = createNativeBrowser();
  const token = newToken();
  let bridge;
  try {
    bridge = await startBridge(browser, token);
  } catch (error) {
    try { browser.stop(); } catch { /* a half-built browser still stops */ }
    throw error;
  }
  const releaseDesktop = () => {
    try { bridge.close(); } catch { /* already closed */ }
    try { browser.stop(); } catch { /* already stopped */ }
  };

  const childEnv = buildEnv(env, { packaged: isPackaged });
  childEnv.NUSASHELL_NATIVE_BROWSER_ENDPOINT = bridge.url;
  childEnv.NUSASHELL_NATIVE_BROWSER_TOKEN = token;

  const spawnOptions = {
    cwd: isPackaged ? path.dirname(backendPath) : repositoryRoot,
    env: childEnv,
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  };
  // Windows user-local installs expose a .cmd launcher beside the versioned
  // binary. Node needs a shell to execute that launcher; direct .exe paths do
  // not use this branch.
  if (platform === 'win32' && /\.(?:cmd|bat)$/i.test(backendPath)) {
    spawnOptions.shell = true;
  }

  const child = spawnImpl(backendPath, ['serve', '--port', String(url.port)], spawnOptions);
  hooks.spawned?.(child);

  let launchError = null;
  child.once('error', (error) => { launchError = error; });
  const isStopped = () => {
    if (launchError) throw launchError;
    return child.exitCode !== null || child.signalCode !== null;
  };

  try {
    await waitCore(url, { timeoutMs, isStopped });
  } catch (error) {
    // An installed service may have won the bind race while it was starting.
    // Prefer attaching to a valid core rather than treating EADDRINUSE as a
    // fatal startup error — but the private bridge and its token belong to
    // the child we spawned, not to the Core we attach to.
    try {
      await waitCore(url, { timeoutMs: attachRetryMs });
      releaseDesktop();
      return { url, child: null, desktop: null };
    } catch {
      releaseDesktop();
      try { child.kill(); } catch (killError) {
        if (killError.code !== 'ESRCH') {
          console.error('[nusashell] failed to stop backend:', killError);
        }
      }
      throw error;
    }
  }
  hooks.onReady?.();
  return {
    url,
    child,
    desktop: {
      token,
      endpoint: bridge.url,
      browser,
      close: releaseDesktop,
    },
  };
}

module.exports = { ATTACH_RETRY_TIMEOUT_MS, STARTUP_TIMEOUT_MS, launchCoreBackend };
