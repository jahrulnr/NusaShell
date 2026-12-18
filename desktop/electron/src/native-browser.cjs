'use strict';

const { randomUUID } = require('node:crypto');
const { BaseWindow, WebContentsView, session } = require('electron');
const { BrowserToolError } = require('./browser-mcp.cjs');

const WINDOW_TITLE = 'NusaShell Browser';
const MAX_ROOMS = 32;
const MAX_TABS = 12;
const MAX_SNAPSHOT_LINES = 300;
const MAX_PNG_BYTES = 4 * 1024 * 1024;

function pageURL(value) {
  try {
    const url = new URL(value);
    if ((url.protocol === 'http:' || url.protocol === 'https:') && !url.username && !url.password) return url;
  } catch {
    // Treat parse errors and unsupported URLs identically.
  }
  return null;
}

function metadata(tab) {
  return {
    tabId: tab.id,
    url: tab.contents.getURL().slice(0, 4096),
    title: tab.contents.getTitle().slice(0, 512),
  };
}

function deadline(promise, ms, onTimeout) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => {
      reject(new BrowserToolError('page_timeout: Native browser operation timed out'));
      onTimeout?.();
    }, ms);
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

class NativeBrowser {
  #rooms = new Map();
  #tabs = new Map();
  #stopped = false;

  async open({ roomId, url }) {
    const target = pageURL(url);
    if (!target) throw new BrowserToolError('unsupported_url: An HTTP(S) URL without credentials is required');
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    if (this.#tabs.size >= MAX_TABS) throw new BrowserToolError('tab_limit: Close a native browser tab and try again');
    let browsingSession = this.#rooms.get(roomId);
    if (!browsingSession) {
      // Electron retains sessions for the lifetime of the process. Bound the
      // total allocations, even if all tabs of an old room have been closed.
      if (this.#rooms.size >= MAX_ROOMS) {
        throw new BrowserToolError('room_limit: Restart Desktop before opening another native browser room');
      }
      browsingSession = session.fromPartition(`nusashell-browser-${randomUUID()}`, { cache: false });
      browsingSession.setPermissionCheckHandler(() => false);
      browsingSession.setPermissionRequestHandler((_contents, _permission, reply) => reply(false));
      browsingSession.setDevicePermissionHandler(() => false);
      browsingSession.on('will-download', (event) => event.preventDefault());
      this.#rooms.set(roomId, browsingSession);
    }

    const window = new BaseWindow({
      title: WINDOW_TITLE, width: 1040, height: 760, minWidth: 400, minHeight: 320,
      maxWidth: 2560, maxHeight: 1600, show: false, backgroundColor: '#ffffff',
    });
    try {
      const view = new WebContentsView({
        webPreferences: {
          session: browsingSession, sandbox: true, contextIsolation: true, nodeIntegration: false,
          webSecurity: true, webviewTag: false, disableDialogs: true,
        },
      });
      const contents = view.webContents;
      const tab = { id: randomUUID(), roomId, window, contents, busy: false };
      this.#tabs.set(tab.id, tab);
      // BaseWindow does not automatically destroy child WebContentsViews.
      window.once('closed', () => {
        this.#tabs.delete(tab.id);
        if (!contents.isDestroyed()) contents.close({ waitForBeforeUnload: false });
      });
      contents.once('destroyed', () => { if (!window.isDestroyed()) window.destroy(); });
      contents.once('render-process-gone', () => { if (!window.isDestroyed()) window.destroy(); });
      contents.setWindowOpenHandler(() => ({ action: 'deny' }));
      contents.on('will-navigate', (event) => { if (!pageURL(event.url)) event.preventDefault(); });
      contents.on('will-redirect', (event) => { if (event.isMainFrame && !pageURL(event.url)) event.preventDefault(); });
      contents.on('did-navigate', (_event, url) => {
        const origin = pageURL(url)?.origin;
        window.setTitle(origin ? `${WINDOW_TITLE} — ${origin}` : WINDOW_TITLE);
      });
      window.contentView.addChildView(view);
      const layout = () => {
        const { width, height } = window.getContentBounds();
        view.setBounds({ x: 0, y: 0, width, height });
      };
      window.on('resize', layout);
      layout();
      const result = await this.#navigate(tab, target);
      this.show({ roomId, tabId: tab.id });
      return result;
    } catch (error) {
      if (!window.isDestroyed()) window.destroy();
      throw error;
    }
  }

  list({ roomId }) {
    return { tabs: [...this.#tabs.values()].filter((tab) => tab.roomId === roomId && !tab.contents.isDestroyed()).map(metadata) };
  }

  async navigate({ roomId, tabId, url }) {
    const tab = this.#tab(roomId, tabId);
    const target = pageURL(url);
    if (!target) throw new BrowserToolError('unsupported_url: An HTTP(S) URL without credentials is required');
    return this.#navigate(tab, target);
  }

  async #navigate(tab, target) {
    return this.#operation(tab, async () => {
      try {
        await deadline(tab.contents.loadURL(target.href), 20000, () => {
          if (!tab.contents.isDestroyed()) tab.contents.stop();
        });
      } catch (error) {
        if (error instanceof BrowserToolError) throw error;
        throw new BrowserToolError('navigation_failed: The native browser could not load the page');
      }
      return metadata(tab);
    });
  }

  show({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    if (tab.window.isMinimized()) tab.window.restore();
    tab.window.show();
    tab.window.focus();
    tab.contents.focus();
    return metadata(tab);
  }

  close({ roomId, tabId }) {
    this.#tab(roomId, tabId).window.destroy();
    return { closed: true };
  }

  async snapshot({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const debuggerClient = tab.contents.debugger;
      debuggerClient.attach('1.3');
      try {
        const { nodes } = await deadline(debuggerClient.sendCommand('Accessibility.getFullAXTree'), 5000);
        const lines = [];
        let truncated = false;
        for (const node of nodes) {
          if (node.ignored || !node.role?.value) continue;
          if (lines.length === MAX_SNAPSHOT_LINES) {
            truncated = true;
            break;
          }
          // Don't serialize Chromium's form values or CDP backend node IDs.
          const name = String(node.name?.value ?? '');
          if (name.length > 160) truncated = true;
          lines.push(`${node.role.value}${name ? ` ${JSON.stringify(name.slice(0, 160))}` : ''}`);
        }
        return { ...metadata(tab), text: lines.join('\n'), truncated };
      } finally {
        if (!tab.contents.isDestroyed() && debuggerClient.isAttached()) debuggerClient.detach();
      }
    });
  }

  async screenshot({ roomId, tabId }) {
    const tab = this.#tab(roomId, tabId);
    return this.#operation(tab, async () => {
      const image = await deadline(tab.contents.capturePage(), 5000);
      if (image.isEmpty()) throw new BrowserToolError('capture_failed: The native tab has no frame to capture');
      const png = image.toPNG();
      if (png.length > MAX_PNG_BYTES) throw new BrowserToolError('capture_too_large: Resize the tab and try again');
      return png;
    });
  }

  #tab(roomId, tabId) {
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    const tab = this.#tabs.get(tabId);
    if (!tab || tab.roomId !== roomId || tab.window.isDestroyed() || tab.contents.isDestroyed()) {
      throw new BrowserToolError('tab_not_found: No native browser tab with that ID in this room');
    }
    return tab;
  }

  async #operation(tab, run) {
    if (tab.busy || tab.contents.isLoadingMainFrame()) throw new BrowserToolError('tab_busy: Wait for the native tab to finish');
    tab.busy = true;
    try {
      return await run();
    } finally {
      tab.busy = false;
    }
  }

  stop() {
    this.#stopped = true;
    for (const tab of this.#tabs.values()) {
      if (!tab.window.isDestroyed()) tab.window.destroy();
    }
  }
}

module.exports = { NativeBrowser };
