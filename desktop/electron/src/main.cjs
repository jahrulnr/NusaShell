'use strict';

const { app, BrowserWindow, Menu, clipboard, dialog, session, shell } = require('electron');
const path = require('node:path');
const { buildContextMenuTemplate } = require('./context-menu.cjs');
const { startBrowserMCP, TOKEN_ENV } = require('./browser-mcp.cjs');
const { NativeBrowser } = require('./native-browser.cjs');
const { launchCoreBackend } = require('./backend-launch.cjs');
const { desktopRequestHeaders } = require('./desktop-admission.cjs');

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
let nativeBrowser = null;
let devBrowserMCP = null;
// coreDesktop is the private bridge + admission secret of the Core this
// Electron spawned — null whenever an existing Core is used instead.
let coreDesktop = null;
let desktopToken = null;
let desktopCoreOrigin = null;
let desktopAdmissionInstalled = false;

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

  app.on('before-quit', () => {
    applicationQuitting = true;
    stopDesktopBridges();
    stopBackend();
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
  mainWindow = createMainWindow(applicationURL);
  if (browserMCPToken !== undefined) {
    // The opt-in developer MCP is a separate server with its own token —
    // it never shares the spawned Core's bridge credential.
    nativeBrowser = new NativeBrowser();
    devBrowserMCP = await startBrowserMCP(nativeBrowser, browserMCPToken);
    if (!mainWindow || applicationQuitting) {
      stopDesktopBridges();
      return;
    }
    console.info(`[nusashell-desktop] native browser MCP: ${devBrowserMCP.url}`);
  }
}

// stopDesktopBridges releases every native-browser server this process
// runs — the opt-in dev MCP and the spawned Core's private bridge — plus
// the WebSocket admission listener and secret. Idempotent.
function stopDesktopBridges() {
  devBrowserMCP?.close();
  devBrowserMCP = null;
  coreDesktop?.close();
  coreDesktop = null;
  nativeBrowser?.stop();
  nativeBrowser = null;
  desktopToken = null;
  desktopCoreOrigin = null;
  removeDesktopAdmission();
}

// installDesktopAdmission adds the spawned Core's /api/ws upgrade header —
// once, from this one place, and only while a spawned Core is in use. The
// listener always answers callback() and preserves request headers; the
// token itself never reaches the renderer, preload, or logs.
function installDesktopAdmission() {
  if (desktopAdmissionInstalled) return;
  session.defaultSession.webRequest.onBeforeSendHeaders((details, callback) => {
    callback({
      requestHeaders: desktopRequestHeaders(details.requestHeaders, details, {
        token: desktopToken,
        coreOrigin: desktopCoreOrigin,
      }),
    });
  });
  desktopAdmissionInstalled = true;
}

function removeDesktopAdmission() {
  if (!desktopAdmissionInstalled) return;
  session.defaultSession.webRequest.onBeforeSendHeaders(null);
  desktopAdmissionInstalled = false;
}

async function startBackendOrUseConfiguredURL() {
  const result = await launchCoreBackend({
    env: process.env,
    isPackaged: app.isPackaged,
    repositoryRoot,
    createNativeBrowser: () => new NativeBrowser(),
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
  if (result.desktop) {
    coreDesktop = result.desktop;
    desktopToken = result.desktop.token;
    desktopCoreOrigin = result.url.origin;
    installDesktopAdmission();
  } else {
    // An existing Core — configured URL, healthy install, or the
    // EADDRINUSE attach race — gets no bridge and no admission header.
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

  window.once('ready-to-show', () => window.show());
  window.on('closed', () => {
    if (mainWindow === window) {
      mainWindow = null;
      stopDesktopBridges();
    }
  });
  window.loadURL(url.toString()).catch((error) => {
    failStartup(error);
  });
  return window;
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
