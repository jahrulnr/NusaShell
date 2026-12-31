import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import Module, { createRequire } from 'node:module';
import test from 'node:test';

// main.cjs is the shell's main process: it reaches Electron and its sibling
// modules through CommonJS requires. Loading it here with those edges
// replaced by fakes runs the real window wiring — the part that decides when
// the main window becomes visible — with no Electron process and no display.
//
// The event under test: a hidden window on Wayland never gets a first paint,
// so Electron's ready-to-show never fires. The window must therefore show
// when its page commits, which is what did-navigate reports.

class FakeWebContents extends EventEmitter {
  constructor() {
    super();
    this.userAgent = '';
    this.session = { id: 'default' };
  }

  getUserAgent() { return this.userAgent; }
  setUserAgent(value) { this.userAgent = value; }
  loadURL() { return Promise.resolve(); }
  setWindowOpenHandler() {}
  send() {}
  executeJavaScript() { return Promise.resolve({}); }
  getZoomFactor() { return 1; }
  isDestroyed() { return false; }
}

const startupErrors = [];
const switches = [];
let createdWindow = null;
let windowCreated = () => {};
const created = new Promise((resolve) => { windowCreated = resolve; });

class FakeBrowserWindow extends EventEmitter {
  constructor(options) {
    super();
    this.options = options;
    this.webContents = new FakeWebContents();
    this.visible = Boolean(options?.show);
    createdWindow = this;
    windowCreated(this);
  }

  static fromWebContents() { return null; }
  loadURL(url) { this.loadedURL = url; return this.webContents.loadURL(url); }
  show() { this.visible = true; this.emit('show'); }
  hide() { this.visible = false; }
  isVisible() { return this.visible; }
  isMinimized() { return false; }
  isDestroyed() { return false; }
  restore() {}
  focus() {}
  getBounds() { return { x: 0, y: 0, width: 1440, height: 960 }; }
}

function fakeElectron() {
  const app = Object.assign(new EventEmitter(), {
    requestSingleInstanceLock: () => true,
    whenReady: () => Promise.resolve(),
    setPath() {},
    getPath: () => '/tmp/nusashell-desktop-window-show',
    getVersion: () => '0.2.1-test',
    isPackaged: false,
    isReady: () => true,
    quit() {},
    exit() {},
    relaunch() {},
    commandLine: { getSwitchValue: () => '', appendSwitch: (name, value) => switches.push([name, value]) },
  });
  class FakeTray extends EventEmitter {
    setToolTip() {}
    setContextMenu() {}
    popUpContextMenu() {}
  }
  return {
    app,
    BrowserWindow: FakeBrowserWindow,
    Menu: { setApplicationMenu() {}, buildFromTemplate: (template) => ({ template, popup() {} }) },
    Tray: FakeTray,
    clipboard: { writeText() {} },
    dialog: {
      showMessageBox: async () => ({ response: 0 }),
      showErrorBox(title, message) { startupErrors.push(`${title}: ${message}`); },
    },
    ipcMain: { handle() {}, on() {} },
    nativeImage: { createFromPath: () => ({ resize: () => ({}) }) },
    Notification: class {},
    screen: { on() {}, getAllDisplays: () => [] },
    session: { defaultSession: { id: 'default' } },
    shell: { openExternal: async () => {} },
  };
}

// The sibling modules main.cjs would otherwise start: the native browser
// bridge, the Core backend, the pet companion, and the bridge lease.
const siblingFakes = {
  './native-browser.cjs': {
    NativeBrowser: class {
      attach() {}
      shutdown() {}
      certificateError() {}
      login() {}
    },
    PROBE: 'probe',
  },
  './browser-mcp.cjs': {
    startBrowserMCP: async () => ({ url: 'http://127.0.0.1:1/mcp', close() {} }),
    TOKEN_ENV: 'NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN',
  },
  './backend-launch.cjs': {
    launchCoreBackend: async () => ({ url: new URL('http://127.0.0.1:18620/'), child: null }),
  },
  './desktop-bridge.cjs': {
    startBridgeRegistration: () => ({ stop: async () => {} }),
  },
  './pets/companion.cjs': {
    Companion: class {},
    petsSupported: () => false,
  },
};

test('the main window shows when its page commits, not only on ready-to-show', async (t) => {
  const originalLoad = Module._load;
  Module._load = function load(request, parent, isMain) {
    if (request === 'electron') return fakeElectron();
    if (Object.hasOwn(siblingFakes, request)) return siblingFakes[request];
    return originalLoad.call(this, request, parent, isMain);
  };
  t.after(() => { Module._load = originalLoad; });

  const require = createRequire(import.meta.url);
  require('../src/main.cjs');

  const window = await created;
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(startupErrors, [], 'the shell started cleanly');
  assert.equal(window.loadedURL, 'http://127.0.0.1:18620/');
  assert.deepEqual(switches, [['ignore-connections-limit', '127.0.0.1,localhost']], 'loopback keeps no per-host connection limit');
  assert.equal(window.options.show, false, 'the window is created hidden');
  assert.equal(window.isVisible(), false, 'nothing shows it before the page loads');

  window.webContents.emit('did-navigate', {}, 'http://127.0.0.1:18620/');
  assert.equal(window.isVisible(), true, 'the window is visible once the page commits; no ready-to-show was emitted');
  assert.equal(createdWindow, window);
});
