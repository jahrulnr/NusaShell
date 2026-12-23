'use strict';

// Backend launch: decides which Core this Electron uses — a configured
// URL, an already-running install, or a child it spawns. The native
// browser bridge is Core-wide now: this shell runs exactly one bridge
// per Electron run and registers it with whichever Core answers through
// the lease endpoint, so the launcher itself carries no bridge state
// and the spawned child's environment stays exactly what buildEnv
// returns.

const { spawn } = require('node:child_process');

const {
  buildBackendEnvironment,
  defaultCoreURL,
  normalizeLoopbackURL,
  probeCoreURL,
  resolveBackendPath,
  waitForCoreURL,
  waitForURL,
} = require('./runtime.cjs');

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
//   probe/waitCore/waitPage/normalizeURL/coreURL/resolvePath/buildEnv
//                  the runtime.cjs helpers, replaceable in tests
//   hooks.spawned(child)   called right after spawn — the host attaches
//                  logging and lifecycle handlers
//   hooks.onReady()        called once the spawned Core answers healthy
//   platform       process.platform stand-in for the .cmd spawn branch
//
// Packaged mode never owns a Core child: the installed Core's own
// service is started through `<core> serve start` and outlives the
// shell, so closing Desktop leaves Core running. The same run also
// fires `<core> serve shortcut` once so the NusaShell launcher entry
// follows whichever backend is installed. Dev mode keeps the spawned
// `serve --port` child and its quit-time stop.
//
// Returns { url, child }:
//   url     the Core URL the window loads (a URL object)
//   child   the spawned process, or null when an existing Core is used —
//           including the EADDRINUSE attach race, where the spawned child
//           lost the bind and the result is the other Core instead
async function launchCoreBackend({
  env = process.env,
  isPackaged = false,
  repositoryRoot = '',
  spawnImpl = spawn,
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
    return { url, child: null };
  }

  const url = coreURL(env);
  // Packaged mode needs the Core path even when a Core is already
  // healthy: `serve shortcut` re-syncs the launcher entry on startup.
  const packagedPath = isPackaged
    ? resolvePath({
        explicitPath: env.NUSASHELL_ELECTRON_BACKEND,
        packaged: true,
        repositoryRoot,
      })
    : '';
  try {
    await probe(url);
    if (packagedPath) runServeCommand(packagedPath, 'shortcut', { spawnImpl, platform });
    return { url, child: null };
  } catch {
    // The installed core (or its service) is not running. Electron may own
    // a fallback core, but only when the core binary exists — otherwise the
    // install dialog tells the owner how to get it.
  }
  const backendPath = packagedPath || resolvePath({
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

  if (isPackaged) {
    // The service belongs to Core's installer, not to this process:
    // start it, wait for the URL, and hand back no child to stop.
    const started = await runServeCommand(backendPath, 'start', {
      spawnImpl, platform, waitForExit: true, timeoutMs,
    });
    if (!started) throw coreNotStartedError();
    runServeCommand(backendPath, 'shortcut', { spawnImpl, platform });
    try {
      await waitCore(url, { timeoutMs });
    } catch {
      throw coreNotStartedError();
    }
    return { url, child: null };
  }

  const childEnv = buildEnv(env, { packaged: isPackaged });

  const spawnOptions = {
    cwd: repositoryRoot,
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
    // fatal startup error.
    try {
      await waitCore(url, { timeoutMs: attachRetryMs });
      return { url, child: null };
    } catch {
      try { child.kill(); } catch (killError) {
        if (killError.code !== 'ESRCH') {
          console.error('[nusashell] failed to stop backend:', killError);
        }
      }
      throw error;
    }
  }
  hooks.onReady?.();
  return { url, child };
}

function coreNotStartedError() {
  const error = new Error(
    'NusaShell Core is installed but its service did not start. Re-run the NusaShell installer to register the service.',
  );
  error.code = 'core_not_started';
  return error;
}

// runServeCommand runs `<core> serve <verb>` against the installed Core.
// `shortcut` is fire-and-forget: errors are logged and otherwise ignored.
// `start` is awaited for its exit code — a non-zero exit or a run that
// outlives timeoutMs resolves false. Both stay hidden with ignored
// stdio; only the .cmd/.bat launcher branch uses a shell, matching the
// spawn rule below.
function runServeCommand(backendPath, verb, {
  spawnImpl,
  platform,
  waitForExit = false,
  timeoutMs = STARTUP_TIMEOUT_MS,
} = {}) {
  const options = { stdio: 'ignore', windowsHide: true };
  if (platform === 'win32' && /\.(?:cmd|bat)$/i.test(backendPath)) {
    options.shell = true;
  }
  let child;
  try {
    child = spawnImpl(backendPath, ['serve', verb], options);
  } catch (error) {
    console.error(`[nusashell-desktop] serve ${verb} failed:`, error);
    return waitForExit ? Promise.resolve(false) : undefined;
  }
  if (!waitForExit) {
    child?.once?.('error', (error) => {
      console.error(`[nusashell-desktop] serve ${verb} failed:`, error);
    });
    child?.once?.('exit', (code) => {
      if (code !== 0) {
        console.error(`[nusashell-desktop] serve ${verb} exited with code ${code}`);
      }
    });
    return undefined;
  }
  return new Promise((resolve) => {
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(ok);
    };
    const timer = setTimeout(() => {
      try { child?.kill?.(); } catch { /* already gone */ }
      finish(false);
    }, timeoutMs);
    child?.once?.('error', (error) => {
      console.error(`[nusashell-desktop] serve ${verb} failed:`, error);
      finish(false);
    });
    child?.once?.('exit', (code) => finish(code === 0));
  });
}

module.exports = { ATTACH_RETRY_TIMEOUT_MS, STARTUP_TIMEOUT_MS, launchCoreBackend };
