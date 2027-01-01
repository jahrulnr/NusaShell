'use strict';

const { app, BrowserWindow, Menu, Tray, clipboard, dialog, ipcMain, nativeImage, Notification, screen, session, shell } = require('electron');
const { randomBytes } = require('node:crypto');
const os = require('node:os');
const path = require('node:path');
const { buildContextMenuTemplate } = require('./context-menu.cjs');
const { startBrowserMCP, TOKEN_ENV } = require('./browser-mcp.cjs');
const { NativeBrowser, PROBE } = require('./native-browser.cjs');
const { launchCoreBackend } = require('./backend-launch.cjs');
const { startBridgeRegistration } = require('./desktop-bridge.cjs');
const { applyWindowAction } = require('./window-controls.cjs');
const { trackChildWindow } = require('./child-window.cjs');
const { buildTrayMenuTemplate } = require('./tray.cjs');
const { Companion, petsSupported } = require('./pets/companion.cjs');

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

const repositoryRoot = path.resolve(__dirname, '..', '..');

if (process.env.NUSASHELL_ELECTRON_USER_DATA) {
  app.setPath('userData', path.resolve(process.env.NUSASHELL_ELECTRON_USER_DATA));
}

// Chromium allows six connections per host, and the room's WebSocket, its
// terminal, and its browser preview each hold one. A single slow endpoint —
// a repository scan over a large folder, say — then leaves no socket free
// and every other request waits in the browser, which reads as the whole
// server hanging. Loopback is this app's own server, so its per-host limit
// is not needed.
app.commandLine.appendSwitch('ignore-connections-limit', '127.0.0.1,localhost');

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
// The tray indicator: held at module scope so Electron never garbage
// collects it while the app runs.
let tray = null;
// The desktop pet and its chat popup; null where the display cannot host it.
let companion = null;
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

  // macOS only: a click on the Dock icon brings back the closed window.
  app.on('activate', () => {
    if (mainWindow && !mainWindow.isDestroyed() && !mainWindow.isVisible()) showMainWindow();
  });
}

async function startApplication() {
  // The window bar's only IPC: the action is allowlisted in
  // window-controls.cjs and acts on the sender's own window.
  ipcMain.handle('nusashell:window-control', (event, action) => {
    const win = BrowserWindow.fromWebContents(event.sender);
    if (!win || win.isDestroyed()) return;
    applyWindowAction(win, action);
  });
  while (true) {
    try {
      applicationURL = await startBackendOrUseConfiguredURL();
      break;
    } catch (error) {
      if (error?.code === 'core_not_installed' || error?.code === 'core_not_started') {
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
  nativeBrowser = new NativeBrowser({
    Notification, onNotificationClick: showMainWindow,
    popupMenu: (template, window) => Menu.buildFromTemplate(template).popup({ window }),
  });
  bridgeToken = browserMCPToken ?? randomBytes(32).toString('hex');
  try {
    bridge = await startBrowserMCP(nativeBrowser, bridgeToken);
  } catch (error) {
    nativeBrowser.shutdown();
    nativeBrowser = null;
    throw error;
  }
  // The native tabs' certificate and sign-in challenges are app-level
  // events: dispatch them to the bridge's tab table. A webContents that
  // is no native tab — the shell's own window — falls through to the
  // same refusal/pass-through Chromium's defaults give.
  app.on('certificate-error', (event, webContents, url, error, certificate, callback) => {
    if (nativeBrowser) nativeBrowser.certificateError(event, webContents, url, error, certificate, callback);
    else callback(false);
  });
  app.on('login', (event, webContents, details, authInfo, callback) => {
    if (nativeBrowser) nativeBrowser.login(event, webContents, details, authInfo, callback);
    else callback();
  });
  console.info(`[nusashell-desktop] native browser bridge: ${bridge.url}`);
  bridgeRegistration = startBridgeRegistration({
    coreURL: applicationURL,
    endpoint: bridge.url,
    token: bridgeToken,
    log: console,
  });
  if (petsSupported({ ozonePlatform: app.commandLine.getSwitchValue('ozone-platform') })) {
    companion = new Companion({
      electron: { app, BrowserWindow, Menu, screen, session },
      coreURL: applicationURL,
      dataDir: app.getPath('userData'),
      codexHome: process.env.CODEX_HOME || path.join(os.homedir(), '.codex'),
      openMain: (hash) => (hash ? trayOpenHash(hash) : showMainWindow()),
      webPreferences: popupWebPreferences(),
      onChange: petChanged,
    });
  }
  // Settings → Pet asks here. Only the app's own page may: the popup has
  // no preload, and a frame from elsewhere is refused.
  ipcMain.handle('nusashell:pet', (event, action, arg) => {
    if (event.sender !== mainWindow?.webContents || !isSameOriginURL(event.senderFrame?.url, applicationURL)) {
      throw new Error('forbidden');
    }
    if (!companion) return action === 'list' ? null : undefined;
    return companion.handle(action, arg);
  });
  mainWindow = createMainWindow(applicationURL);
  // The tray is best-effort: a platform without a status notifier still
  // gets the full windowed app.
  try {
    tray = createTray();
    console.info('[nusashell] tray created');
  } catch (error) {
    console.error('[nusashell] tray unavailable:', error);
  }
  companion?.start();
}

// quitDesktop releases the Core lease, closes the loopback bridge and
// the native browser, then stops the backend — the teardown the first
// before-quit performs before the app quits again.
async function quitDesktop() {
  try { await bridgeRegistration?.stop(); } catch { /* the lease expires on its own */ }
  try { companion?.hide(); } catch { /* already gone */ }
  try { bridge?.close(); } catch { /* already closed */ }
  if (placementTimer !== null) {
    clearInterval(placementTimer);
    placementTimer = null;
  }
  try { nativeBrowser?.shutdown(); } catch { /* already stopped */ }
  bridge = null;
  nativeBrowser = null;
  bridgeRegistration = null;
  await stopBackend();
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
      message: 'NusaShell membutuhkan NusaShell Core untuk berjalan.',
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

// stopBackend asks the spawned Core to exit and resolves once it has —
// or after ten seconds, when SIGKILL finishes what SIGTERM started. An
// attached Core owns no child here and resolves at once.
function stopBackend() {
  const child = backendProcess;
  if (!child || backendStopping) return Promise.resolve();
  backendStopping = true;
  return new Promise((resolve) => {
    const force = setTimeout(() => {
      try { child.kill('SIGKILL'); } catch { /* already gone */ }
      resolve();
    }, 10_000);
    child.once('exit', () => {
      clearTimeout(force);
      resolve();
    });
    try {
      child.kill();
    } catch (error) {
      if (error.code !== 'ESRCH') console.error('[nusashell] failed to stop backend:', error);
      clearTimeout(force);
      resolve();
    }
  });
}

// showMainWindow is the tray's Show app and double-click: a missing or
// destroyed window is a no-op, a minimized one is restored first.
function showMainWindow() {
  if (!mainWindow || mainWindow.isDestroyed()) return;
  if (mainWindow.isMinimized()) mainWindow.restore();
  if (process.platform === 'darwin') app.focus({ steal: true });
  mainWindow.show();
  mainWindow.focus();
}

// trayOpenHash shows the window and points it at a hash route — the web
// app owns what the hash resolves to (#/boss becomes the boss room or
// its Settings card).
function trayOpenHash(hash) {
  showMainWindow();
  const win = mainWindow;
  if (!win || win.isDestroyed()) return;
  win.loadURL(new URL(hash, applicationURL).toString()).catch((error) => {
    console.error('[nusashell] tray navigation failed:', error);
  });
}

// restartDesktop relaunches the whole shell. The spawned Core is stopped
// and awaited inside quitDesktop so the new instance can bind the same
// port; an attached Core owns no child and keeps running, exactly like
// quit. applicationQuitting is set first so the exit does not re-enter
// the before-quit teardown.
async function restartDesktop() {
  applicationQuitting = true;
  await quitDesktop();
  app.relaunch();
  app.exit(0);
}

// createTray wires the indicator, its menu, and the platform click
// rules: Linux shows the attached menu on a single click itself and
// never emits 'click', while Windows and macOS pop it on 'click'; a
// double-click always shows the window.
function createTray() {
  let iconPath;
  if (process.platform === 'darwin') {
    // The macOS menu bar is 22pt tall: the glyph at 18pt, without the dark tile, reads like other menu bar items.
    iconPath = app.isPackaged
      ? path.join(process.resourcesPath, 'tray-icon-mac.png')
      : path.join(repositoryRoot, 'infrastructure', 'repository', 'appicon', 'nusashell-glyph.png');
  } else {
    iconPath = app.isPackaged
      ? path.join(process.resourcesPath, 'tray-icon.png')
      : path.join(repositoryRoot, 'infrastructure', 'repository', 'appicon', 'nusashell.png');
  }
  let icon = nativeImage.createFromPath(iconPath);
  if (process.platform === 'darwin') {
    icon = icon.resize({ width: 18, height: 18 });
  }
  const indicator = new Tray(icon);
  indicator.setToolTip('NusaShell');
  setTrayMenu(indicator);
  indicator.on('click', () => indicator.popUpContextMenu());
  indicator.on('double-click', showMainWindow);
  return indicator;
}

function setTrayMenu(indicator) {
  indicator.setContextMenu(Menu.buildFromTemplate(buildTrayMenuTemplate({
    onShow: showMainWindow,
    onOpenBoss: () => trayOpenHash('#/boss'),
    onNewThread: () => trayOpenHash('#/'),
    pet: companion && {
      shown: companion.enabled,
      onToggle: () => companion.setEnabled(!companion.enabled),
    },
    onRestart: () => { void restartDesktop(); },
    onQuit: () => app.quit(),
  })));
}

// petChanged keeps the tray's checkbox and an open Settings page on the
// pet's real state. Hiding the pet brings back a window it was standing in
// for, so the app is never left with nothing on screen.
function petChanged() {
  if (tray) setTrayMenu(tray);
  if (!mainWindow || mainWindow.isDestroyed()) return;
  mainWindow.webContents.send('nusashell:pet-changed');
  if (!companion.enabled && !mainWindow.isVisible()) showMainWindow();
}

function createMainWindow(url) {
  const window = new BrowserWindow({
    width: 1440,
    height: 960,
    minWidth: 920,
    minHeight: 600,
    show: false,
    autoHideMenuBar: true,
    frame: false,
    backgroundColor: '#121512',
    webPreferences: secureWebPreferences(),
  });

  nativeBrowser?.attach(window);
  window.webContents.setUserAgent(`${window.webContents.getUserAgent()} NusaShellDesktop/${app.getVersion()}`);

  // Shown when the page commits, over backgroundColor. ready-to-show waits
  // for a first paint, which a hidden window on Wayland may never get.
  window.webContents.once('did-navigate', () => window.show());
  // A tray/pet hide and show fires no DOM visibilitychange the page can
  // hear; the shell tells it directly so the freshness wake still runs.
  const wake = () => { if (!window.webContents.isDestroyed()) window.webContents.send('nusashell:window-wake'); };
  window.on('show', wake);
  window.on('restore', wake);
  // Closing the window leaves the app in the tray, on every system. Without
  // a tray or a pet nothing could bring the window back, so the close then
  // ends the app.
  window.on('close', (event) => {
    if (applicationQuitting || !(tray || companion?.enabled)) return;
    event.preventDefault();
    window.hide();
  });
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
  return { ...popupWebPreferences(), preload: path.join(__dirname, 'preload.cjs') };
}

// The pet's chat popup shows the same web app without the preload: no
// window controls in its narrow header, and no pet settings.
function popupWebPreferences() {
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
            // A link that opens a new window stays hidden until its page
            // commits; a download leaves only the Save dialog.
            show: false,
            title: 'NusaShell',
            autoHideMenuBar: true,
            webPreferences: secureWebPreferences(),
          },
        };
      }
      openExternalURL(url);
      return { action: 'deny' };
    });
    contents.on('did-create-window', trackChildWindow);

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
        hasImageContents: params.hasImageContents,
        copyImage: () => {
          if (!contents.isDestroyed()) contents.copyImageAt(params.x, params.y);
        },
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
