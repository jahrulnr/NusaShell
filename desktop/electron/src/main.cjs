'use strict';

const { app, BrowserWindow, Menu, clipboard, dialog, session, shell } = require('electron');
const { randomBytes } = require('node:crypto');
const path = require('node:path');
const { buildContextMenuTemplate } = require('./context-menu.cjs');
const { startBrowserMCP, TOKEN_ENV } = require('./browser-mcp.cjs');
const { NativeBrowser, PROBE } = require('./native-browser.cjs');
const { launchCoreBackend } = require('./backend-launch.cjs');
const { startBridgeRegistration } = require('./desktop-bridge.cjs');

// Only main consumes this development credential; don't pass it to the Core
// child or put it in renderer configuration, preload, or logs.
const browserMCPToken = process.env[TOKEN_ENV];
delete process.env[TOKEN_ENV];

const {
  installCommand,
  installDocsURL,
  isExternalHTTPURL,
  isSameOriginURL,
} = require('./runtime.cjs');

const repositoryRoot = path.resolve(__dirname, '..', '..', '..');

if (process.env.NUSASHELL_ELECTRON_USER_DATA) {
  app.setPath('userData', path.resolve(process.env.NUSASHELL_ELECTRON_USER_DATA));
}

let mainWindow = null;
let backendProcess = null;
let backendReady = false;
let backendStopping = false;
let applicationQuitting = false;
let applicationURL = null;
// One native bridge per Electron run: the loopback MCP server, this run's
// bridge bearer, and the lease heartbeat that registers it with the
// running Core — attached or spawned.
let nativeBrowser = null;
let bridge = null;
let bridgeToken = null;
let bridgeRegistration = null;
// The Browser panel slot probe interval and its in-flight guard.
let placementTimer = null;
let placementBusy = false;

const hasSingleInstanceLock = app.requestSingleInstanceLock();

if (!hasSingleInstanceLock) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (!mainWindow) return;
    if (mainWindow.isMinimized()) mainWindow.restore();
    mainWindow.show();
    mainWindow.focus();
  });

  app.whenReady().then(() => {
    // The web application owns all visible navigation. Do not expose
    // Electron's default File/Edit application menu above it.
    Menu.setApplicationMenu(null);
    return startApplication();
  }).catch((error) => {
    failStartup(error);
  });

  app.on('before-quit', (event) => {
    // The first quit releases the bridge lease and closes the bridge
    // before the backend stops; the re-entrant quit proceeds untouched.
    if (applicationQuitting) return;
    event.preventDefault();
    applicationQuitting = true;
    void (async () => {
      try {
        await quitDesktop();
      } finally {
        app.quit();
      }
    })();
  });

  app.on('window-all-closed', () => {
    app.quit();
  });
}

async function startApplication() {
  while (true) {
    try {
      applicationURL = await startBackendOrUseConfiguredURL();
      break;
    } catch (error) {
      if (error?.code === 'core_not_installed') {
        if (await showCoreInstallDialog(error)) continue;
        app.quit();
        return;
      }
      throw error;
    }
  }
  configureWebContentsPolicy();
  // The one bridge starts once the Core URL is known — attached or
  // spawned, the lease heartbeat reaches it the same way — and before
  // the window exists, so the first registration tick is immediate.
  nativeBrowser = new NativeBrowser();
  bridgeToken = browserMCPToken ?? randomBytes(32).toString('hex');
  try {
    bridge = await startBrowserMCP(nativeBrowser, bridgeToken);
  } catch (error) {
    nativeBrowser.shutdown();
    nativeBrowser = null;
    throw error;
  }
  console.info(`[nusashell-desktop] native browser bridge: ${bridge.url}`);
  bridgeRegistration = startBridgeRegistration({
    coreURL: applicationURL,
    endpoint: bridge.url,
    token: bridgeToken,
    log: console,
  });
  mainWindow = createMainWindow(applicationURL);
}

// quitDesktop releases the Core lease, closes the loopback bridge and
// the native browser, then stops the backend — the teardown the first
// before-quit performs before the app quits again.
async function quitDesktop() {
  try { await bridgeRegistration?.stop(); } catch { /* the lease expires on its own */ }
  try { bridge?.close(); } catch { /* already closed */ }
  if (placementTimer !== null) {
    clearInterval(placementTimer);
    placementTimer = null;
  }
  try { nativeBrowser?.shutdown(); } catch { /* already stopped */ }
  bridge = null;
  nativeBrowser = null;
  bridgeRegistration = null;
  stopBackend();
}

async function startBackendOrUseConfiguredURL() {
  const result = await launchCoreBackend({
    env: process.env,
    isPackaged: app.isPackaged,
    repositoryRoot,
    hooks: {
      spawned(child) {
        backendProcess = child;
        backendReady = false;
        attachBackendLogging(child);
        child.once('error', (error) => {
          if (!backendStopping) console.error('[nusashell] backend process error:', error);
        });
        child.once('exit', (code, signal) => {
          if (!backendReady || backendStopping || applicationQuitting) return;
          const reason = signal ? `signal ${signal}` : `exit code ${code}`;
          console.error(`[nusashell] backend stopped unexpectedly (${reason})`);
          if (mainWindow && !mainWindow.isDestroyed()) {
            dialog.showErrorBox('NusaShell stopped', `The local NusaShell backend stopped (${reason}).`);
          }
          app.quit();
        });
      },
      onReady() {
        backendReady = true;
      },
    },
  });
  if (!result.child) {
    // An existing Core — configured URL, healthy install, or the
    // EADDRINUSE attach race — owns no child of ours to stop.
    backendProcess = null;
  }
  return result.url;
}

async function showCoreInstallDialog(error) {
  const command = installCommand(process.platform);
  while (true) {
    const result = await dialog.showMessageBox({
      type: 'warning',
      title: 'NusaShell Core belum terinstall',
      message: 'NusaShell Desktop membutuhkan NusaShell Core untuk berjalan.',
      detail: `${error.message}\n\nJalankan command berikut di terminal:\n\n${command}`,
      buttons: ['Copy command', 'Open installation docs', 'Retry', 'Quit'],
      defaultId: 2,
      cancelId: 3,
      noLink: true,
    });
    if (result.response === 0) {
      clipboard.writeText(command);
      continue;
    }
    if (result.response === 1) {
      shell.openExternal(installDocsURL()).catch((openError) => {
        console.error('[nusashell] failed to open installation docs:', openError);
      });
      continue;
    }
    return result.response === 2;
  }
}

function attachBackendLogging(child) {
  child.stdout?.on('data', (chunk) => process.stdout.write(`[nusashell] ${chunk}`));
  child.stderr?.on('data', (chunk) => process.stderr.write(`[nusashell] ${chunk}`));
}

function stopBackend() {
  if (!backendProcess || backendStopping) return;
  backendStopping = true;
  try {
    backendProcess.kill();
  } catch (error) {
    if (error.code !== 'ESRCH') console.error('[nusashell] failed to stop backend:', error);
  }
}

function createMainWindow(url) {
  const window = new BrowserWindow({
    width: 1440,
    height: 960,
    minWidth: 920,
    minHeight: 600,
    show: false,
    autoHideMenuBar: true,
    backgroundColor: '#121512',
    webPreferences: secureWebPreferences(),
  });

  nativeBrowser?.attach(window);
  window.webContents.setUserAgent(`${window.webContents.getUserAgent()} NusaShellDesktop/${app.getVersion()}`);

  window.once('ready-to-show', () => window.show());
  window.on('closed', () => {
    if (mainWindow === window) mainWindow = null;
  });
  window.webContents.once('did-finish-load', startPlacementProbe);
  window.loadURL(url.toString()).catch((error) => {
    failStartup(error);
  });
  return window;
}

// The Browser panel slot probe: while the main window is up and at least
// one native tab exists, read the slot the web UI drew every 100 ms and
// place the matching tab's view over it. A failed probe hides every
// native view; the loop itself never throws into the main process.
function startPlacementProbe() {
  placementTimer = setInterval(() => {
    const browser = nativeBrowser;
    const win = mainWindow;
    if (placementBusy || !browser || browser.tabCount === 0 || !win || win.isDestroyed()) return;
    placementBusy = true;
    void (async () => {
      try {
        const probe = await win.webContents.executeJavaScript(PROBE);
        browser.place(probe, win.webContents.getZoomFactor());
      } catch {
        try { browser.place(null, 1); } catch { /* hiding is best-effort */ }
      } finally {
        placementBusy = false;
      }
    })();
  }, 100);
}

function secureWebPreferences() {
  return {
    contextIsolation: true,
    nodeIntegration: false,
    sandbox: true,
    webSecurity: true,
    spellcheck: true,
  };
}

function configureWebContentsPolicy() {
  app.on('web-contents-created', (_event, contents) => {
    // Native tabs use their own partitions and install their own policy.
    if (contents.session !== session.defaultSession) return;
    contents.setWindowOpenHandler(({ url }) => {
      if (isSameOriginURL(url, applicationURL)) {
        return {
          action: 'allow',
          overrideBrowserWindowOptions: {
            webPreferences: secureWebPreferences(),
          },
        };
      }
      openExternalURL(url);
      return { action: 'deny' };
    });

    contents.on('will-navigate', (event, url) => {
      if (isSameOriginURL(url, applicationURL)) return;
      event.preventDefault();
      openExternalURL(url);
    });

    contents.on('will-redirect', (event, url) => {
      if (isSameOriginURL(url, applicationURL)) return;
      event.preventDefault();
      openExternalURL(url);
    });

    contents.on('context-menu', (_event, params) => {
      const ownerWindow = BrowserWindow.fromWebContents(contents);
      if (!ownerWindow || ownerWindow.isDestroyed()) return;
      const menu = Menu.buildFromTemplate(buildContextMenuTemplate({
        isEditable: params.isEditable,
        selectionText: params.selectionText,
      }));
      menu.popup({ window: ownerWindow });
    });
  });
}

function openExternalURL(value) {
  if (!isExternalHTTPURL(value)) return;
  shell.openExternal(value).catch((error) => {
    console.error('[nusashell] failed to open external URL:', error);
  });
}

function failStartup(error) {
  const message = error instanceof Error ? error.message : String(error);
  console.error(`[nusashell] failed to start: ${message}`);
  if (app.isReady()) dialog.showErrorBox('NusaShell could not start', message);
  stopBackend();
  app.quit();
}
