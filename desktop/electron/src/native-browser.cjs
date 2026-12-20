'use strict';

const { randomUUID } = require('node:crypto');
const { WebContentsView, session } = require('electron');
const { BrowserToolError } = require('./browser-mcp.cjs');

const MAX_ROOMS = 32;
const MAX_TABS = 12;
const MAX_SNAPSHOT_LINES = 300;
const MAX_PNG_BYTES = 4 * 1024 * 1024;

// PROBE is the whole program the main window runs every 100 ms while a
// native tab exists: it reads the Browser panel slot the web UI draws for
// the active tab — element [data-native-browser-slot] with
// data-conversation-id and data-tab-id — and reports the slot's
// viewport-clipped rectangle plus whether DOM content covers it. Nothing
// else from the page is trusted: the returned id pair is matched against
// the tab table before a view is shown. No interpolation; the string is
// the program executeJavaScript evaluates.
const PROBE = `(() => {
  const slot = document.querySelector('[data-native-browser-slot]');
  if (!slot) return null;
  const rect = slot.getBoundingClientRect();
  const x = Math.max(0, rect.left);
  const y = Math.max(0, rect.top);
  const width = Math.min(window.innerWidth, rect.right) - x;
  const height = Math.min(window.innerHeight, rect.bottom) - y;
  const points = [
    [x + width / 2, y + height / 2],
    [x + 4, y + 4],
    [x + width - 4, y + 4],
    [x + 4, y + height - 4],
    [x + width - 4, y + height - 4],
  ];
  let covered = false;
  for (const [px, py] of points) {
    const hit = document.elementFromPoint(px, py);
    if (hit && !slot.contains(hit)) {
      covered = true;
      break;
    }
  }
  return {
    conversationId: slot.dataset.conversationId ?? null,
    tabId: slot.dataset.tabId ?? null,
    x,
    y,
    width,
    height,
    covered,
  };
})()`;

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

// placeNativeView decides which native tab view, if any, belongs over the
// probed slot: the tab whose room and id the slot names, at the slot's
// rectangle scaled by the window's zoom factor. Pure — the probe result
// and the tab table are the only inputs, so the rule is unit tested
// without Electron. Returns { tabId, bounds } or null to hide everything.
function placeNativeView({ probe, tabs, zoomFactor }) {
  if (!probe || probe.covered) return null;
  const tab = tabs.find((t) => t.roomId === probe.conversationId && t.id === probe.tabId);
  if (!tab) return null;
  const { x, y, width, height } = probe;
  if (![x, y, width, height].every(Number.isFinite) || width <= 0 || height <= 0) return null;
  const zoom = Number.isFinite(zoomFactor) && zoomFactor > 0 ? zoomFactor : 1;
  return {
    tabId: tab.id,
    bounds: {
      x: Math.round(x * zoom),
      y: Math.round(y * zoom),
      width: Math.round(width * zoom),
      height: Math.round(height * zoom),
    },
  };
}

class NativeBrowser {
  #rooms = new Map();
  #tabs = new Map();
  #host = null;
  #shown = null;
  #stopped = false;

  // attach names the desktop main window the tab views live inside. open
  // refuses until it runs.
  attach(window) {
    this.#host = window;
  }

  get tabCount() {
    return this.#tabs.size;
  }

  async open({ roomId, url }) {
    const target = pageURL(url);
    if (!target) throw new BrowserToolError('unsupported_url: An HTTP(S) URL without credentials is required');
    if (this.#stopped) throw new BrowserToolError('browser_unavailable: Native browser is shutting down');
    const host = this.#host;
    if (!host || host.isDestroyed()) {
      throw new BrowserToolError('browser_unavailable: The desktop window is not attached');
    }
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

    const view = new WebContentsView({
      webPreferences: {
        session: browsingSession, sandbox: true, contextIsolation: true, nodeIntegration: false,
        webSecurity: true, webviewTag: false, disableDialogs: true,
      },
    });
    view.setVisible(false);
    const contents = view.webContents;
    const tab = { id: randomUUID(), roomId, view, contents, busy: false };
    this.#tabs.set(tab.id, tab);
    contents.once('destroyed', () => this.#drop(tab));
    contents.once('render-process-gone', () => this.#drop(tab));
    contents.setWindowOpenHandler(() => ({ action: 'deny' }));
    contents.on('will-navigate', (event) => { if (!pageURL(event.url)) event.preventDefault(); });
    contents.on('will-redirect', (event) => { if (event.isMainFrame && !pageURL(event.url)) event.preventDefault(); });
    try {
      host.contentView.addChildView(view);
      const result = await this.#navigate(tab, target);
      this.show({ roomId, tabId: tab.id });
      return result;
    } catch (error) {
      this.#drop(tab);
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
    if (tab.id === this.#shown) tab.contents.focus();
    return metadata(tab);
  }

  close({ roomId, tabId }) {
    this.#drop(this.#tab(roomId, tabId));
    return { closed: true };
  }

  // place applies one probe result: the matched tab's view takes the
  // slot's bounds and shows, every other view hides. A null probe — no
  // slot, a covered slot, or no matching tab — hides everything.
  place(probe, zoomFactor) {
    const placement = placeNativeView({
      probe,
      tabs: [...this.#tabs.values()],
      zoomFactor,
    });
    for (const tab of this.#tabs.values()) {
      if (placement && tab.id === placement.tabId) {
        tab.view.setBounds(placement.bounds);
        tab.view.setVisible(true);
      } else {
        tab.view.setVisible(false);
      }
    }
    this.#shown = placement ? placement.tabId : null;
  }

  // #drop forgets one tab and detaches its view: out of the host's view
  // tree, its contents closed. Idempotent — the map entry is the guard,
  // so the destroyed/render-process-gone paths and close() can share it.
  #drop(tab) {
    if (!this.#tabs.delete(tab.id)) return;
    if (this.#shown === tab.id) this.#shown = null;
    const host = this.#host;
    if (host && !host.isDestroyed()) {
      try {
        host.contentView.removeChildView(tab.view);
      } catch {
        // The view is already detached.
      }
    }
    if (!tab.contents.isDestroyed()) tab.contents.close({ waitForBeforeUnload: false });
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
    if (!tab || tab.roomId !== roomId || tab.contents.isDestroyed()) {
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
    for (const tab of [...this.#tabs.values()]) this.#drop(tab);
    this.#shown = null;
  }
}

module.exports = { NativeBrowser, placeNativeView, PROBE };
