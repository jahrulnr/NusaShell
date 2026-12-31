import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { setTimeout as delay } from 'node:timers/promises';
import test from 'node:test';
import vm from 'node:vm';
import { chooseCaptureSource, choosePermissionPrompt, permissionPromptCopy, CAPTURE_PICKER_CHANNEL } from '../src/capture-picker.cjs';
import {
  FETCH_QUEUE_CAP, NAV_RING_CAP, MAX_PROFILES, NativeBrowser, PROBE, ProfileSessions, STILL_CLEAR, fetchAnswerPlan,
  fetchContinueAll, fetchPause, fetchTakeAnswer, fetchWait, identityCommands, inputGate, listGate, navEvent, navListeners,
  operationGate, placeNativeView, profileApplyPlan, ringDrain, unpackedExtension, validProfileName,
} from '../src/native-browser.cjs';

const tabs = [
  { id: 'tab-1', roomId: 'room-a', device: { responsive: true, width: 0, height: 0 } },
  { id: 'tab-2', roomId: 'room-b', device: { responsive: true, width: 0, height: 0 } },
];

const probe = {
  conversationId: 'room-a',
  tabId: 'tab-1',
  x: 100,
  y: 80,
  width: 640,
  height: 480,
  covered: false,
};

test('a matching tab gets the probed bounds at zoom 1', () => {
  assert.deepEqual(placeNativeView({ probe, tabs, zoomFactor: 1 }), {
    tabId: 'tab-1',
    bounds: { x: 100, y: 80, width: 640, height: 480 },
    scale: null,
    covered: false,
  });
});

test('window zoom 1.25 scales the responsive bounds without a device scale', () => {
  assert.deepEqual(placeNativeView({ probe, tabs, zoomFactor: 1.25 }), {
    tabId: 'tab-1',
    bounds: { x: 125, y: 100, width: 800, height: 600 },
    scale: null,
    covered: false,
  });
});

test('responsive device fills the slot at scale 1', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: true, width: 0, height: 0 } }],
    zoomFactor: 1,
  }), {
    tabId: 'tab-1', bounds: { x: 10, y: 20, width: 1000, height: 600 }, scale: null, covered: false,
  });
});

test('responsive device fills the scaled slot at window zoom 2', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: true, width: 0, height: 0 } }],
    zoomFactor: 2,
  }), {
    tabId: 'tab-1', bounds: { x: 20, y: 40, width: 2000, height: 1200 }, scale: null, covered: false,
  });
});

test('a portrait device is centered and scaled to fit the slot', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: false, width: 400, height: 800 } }],
    zoomFactor: 1,
  }), {
    tabId: 'tab-1', bounds: { x: 360, y: 20, width: 300, height: 600 }, scale: 0.75, covered: false,
  });
});

test('a wide device is centered and scaled to fit the slot', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: false, width: 1200, height: 800 } }],
    zoomFactor: 1,
  }), {
    tabId: 'tab-1', bounds: { x: 60, y: 20, width: 900, height: 600 }, scale: 0.75, covered: false,
  });
});

test('a smaller device is centered without scaling up', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: false, width: 800, height: 500 } }],
    zoomFactor: 1,
  }), {
    tabId: 'tab-1', bounds: { x: 110, y: 70, width: 800, height: 500 }, scale: 1, covered: false,
  });
});

test('a device equal to the slot remains at scale 1', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: false, width: 1000, height: 600 } }],
    zoomFactor: 1,
  }), {
    tabId: 'tab-1', bounds: { x: 10, y: 20, width: 1000, height: 600 }, scale: 1, covered: false,
  });
});

test('window zoom scales slot and device before fitting', () => {
  assert.deepEqual(placeNativeView({
    probe: { ...probe, x: 10, y: 20, width: 1000, height: 600 },
    tabs: [{ id: 'tab-1', roomId: 'room-a', device: { responsive: false, width: 400, height: 800 } }],
    zoomFactor: 2,
  }), {
    tabId: 'tab-1', bounds: { x: 720, y: 40, width: 600, height: 1200 }, scale: 1.5, covered: false,
  });
});

test('a covered probe returns the uncovered placement with covered set', () => {
  assert.deepEqual(placeNativeView({ probe: { ...probe, covered: true }, tabs, zoomFactor: 1 }), {
    tabId: 'tab-1',
    bounds: { x: 100, y: 80, width: 640, height: 480 },
    scale: null,
    covered: true,
  });
});

test('a wrong conversationId returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, conversationId: 'room-c' }, tabs, zoomFactor: 1 }), null);
});

test('a wrong tabId returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, tabId: 'tab-9' }, tabs, zoomFactor: 1 }), null);
});

test('a null probe returns null', () => {
  assert.equal(placeNativeView({ probe: null, tabs, zoomFactor: 1 }), null);
});

test('a tabs list with no matching roomId returns null', () => {
  assert.equal(placeNativeView({ probe, tabs: [{ id: 'tab-9', roomId: 'room-c' }], zoomFactor: 1 }), null);
});

// fakeWindow is the window shape attach/place/#drop touch: a contentView
// that records which window holds each view, the visibility and
// minimize state the host probe reads, a 'closed' emitter, and destroy
// tracking. The stash is the same shape — a window that is never shown.
const fakeWindow = (name) => {
  const win = {
    name,
    destroyed: false,
    visible: true,
    minimized: false,
    closedHandlers: [],
    added: [],
    removed: [],
    contentView: null,
    isDestroyed() { return win.destroyed; },
    isVisible() { return win.visible; },
    isMinimized() { return win.minimized; },
    once(event, fn) { if (event === 'closed') win.closedHandlers.push(fn); },
    close() { for (const fn of [...win.closedHandlers]) fn(); },
    destroy() { win.destroyed = true; },
    webContents: { executeJavaScript: () => Promise.resolve(true) },
  };
  win.contentView = {
    addChildView(view) { win.added.push(view); view.parent = win; },
    removeChildView(view) { win.removed.push(view); if (view.parent === win) view.parent = null; },
  };
  return win;
};

// placeBrowser is the fake-tab setup the place() tests share: a debugger
// that records every sendCommand, a view that records bounds and
// visibility and knows which window holds it, and one opened tab —
// stashed on open, like the real shell. sent is cleared by each test
// after the open-time commands so only place()'s own sends are asserted.
// ctl holds the cover and capture seams: programs are the
// executeJavaScript calls the host window saw, captureCount counts
// capturePage calls, and capture is the capturePage implementation a
// test swaps for a reject, a stall, or an empty frame. stashes lists the
// stash windows the factory made; host and view are the live handles.
const placeBrowser = async (host, options = {}) => {
  const sent = [];
  const boundsCalls = [];
  const visibilityCalls = [];
  let visible = false;
  let bounds = { x: 0, y: 0, width: 0, height: 0 };
  const ctl = {
    programs: [],
    handlers: {},
    viewFactoryCalls: [],
    throttled: true,
    captureCount: 0,
    historyClears: 0,
    capture: async () => ({
      isEmpty: () => false,
      toJPEG: () => Buffer.from('jpeg-frame'),
      toPNG: () => Buffer.from('png-frame'),
    }),
  };
  let url = 'about:blank';
  let scriptSeq = 0;
  const contents = {
    destroyed: false,
    debugger: {
      isAttached: () => false,
      attach: () => {},
      detach: () => {},
      on: () => {},
      sendCommand: (method, params) => {
        sent.push([method, params]);
        if (method === 'Page.addScriptToEvaluateOnNewDocument') return Promise.resolve({ identifier: `cdp-${++scriptSeq}` });
        if (method === 'Page.captureScreenshot') return Promise.resolve({ data: Buffer.from('devtools-frame').toString('base64') });
        return Promise.resolve({ cssLayoutViewport: { clientWidth: 1000, clientHeight: 600 } });
      },
    },
    handlers: {},
    once(event, fn) { this.handlers[`once:${event}`] = fn; },
    on(name, fn) {
      const earlier = this.handlers[name];
      const combined = earlier ? (...args) => { earlier(...args); fn(...args); } : fn;
      this.handlers[name] = combined;
      ctl.handlers[name] = combined;
    },
    setBackgroundThrottling: (allowed) => { ctl.throttled = allowed; },
    isDestroyed: () => contents.destroyed,
    getUserAgent: () => 'SmokeBrowser/1.0',
    setWindowOpenHandler: (fn) => { ctl.windowOpenHandler = fn; },
    loadURL: async (next, loadOptions) => { url = next; contents.lastLoadOptions = loadOptions; },
    getURL: () => url,
    getTitle: () => 'Example',
    isLoadingMainFrame: () => false,
    navigationHistory: {
      canGoBack: () => false, canGoForward: () => false, goBack() {}, goForward() {},
      clear() { ctl.historyClears++; },
    },
    capturePage: () => {
      ctl.captureCount++;
      return ctl.capture();
    },
    close() {
      contents.destroyed = true;
      contents.handlers['once:destroyed']?.();
    },
    stop() {},
    focus() {},
  };
  const view = {
    webContents: contents,
    parent: null,
    setVisible: (next) => { visible = next; visibilityCalls.push(next); },
    getVisible: () => visible,
    setBounds: (next) => { boundsCalls.push(next); bounds = next; },
    getBounds: () => bounds,
  };
  const { popupViewFactory, ...browserOptions } = options;
  let firstView = true;
  const stashes = [];
  const browser = new NativeBrowser({
    profiles: { entry: () => ({ session: {} }) },
    viewFactory: (spec) => {
      ctl.viewFactoryCalls.push(spec);
      if (firstView) { firstView = false; return view; }
      return popupViewFactory ? popupViewFactory(spec) : view;
    },
    spacerFactory: () => ({ spacer: true }),
    stashFactory: () => {
      const win = fakeWindow('stash');
      stashes.push(win);
      return win;
    },
    ...browserOptions,
  });
  const hostWin = fakeWindow('host');
  hostWin.webContents.executeJavaScript = (program) => {
    ctl.programs.push(program);
    return Promise.resolve(true);
  };
  browser.attach(host ?? hostWin);
  const opened = await browser.open({ roomId: 'room-a', profile: 'work' });
  await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://example.test/', wait: true });
  return { browser, opened, sent, boundsCalls, visibilityCalls, ctl, host: host ?? hostWin, stashes, view, contents };
};

// settleCover waits out the capture and paint promises a covered place()
// leaves in flight, so assertions see the finished state.
const settleCover = () => delay(20);

const popupContents = (sent, loadCalls = []) => {
  const handlers = new Map();
  let attached = false;
  let destroyed = false;
  let url = 'about:blank';
  let seq = 0;
  return {
    handlers,
    debugger: {
      isAttached: () => attached,
      attach: () => { attached = true; },
      detach: () => { attached = false; },
      on: (name, fn) => handlers.set(`debugger:${name}`, fn),
      sendCommand: (method, params) => {
        sent.push([method, params]);
        if (method === 'Page.addScriptToEvaluateOnNewDocument') return Promise.resolve({ identifier: `popup-cdp-${++seq}` });
        return Promise.resolve({ cssLayoutViewport: { clientWidth: 400, clientHeight: 300 } });
      },
    },
    once: (name, fn) => handlers.set(`once:${name}`, fn),
    on: (name, fn) => handlers.set(name, fn),
    setBackgroundThrottling() {},
    isDestroyed: () => destroyed,
    getUserAgent: () => 'PopupBrowser/1.0',
    setWindowOpenHandler: (fn) => handlers.set('window-open', fn),
    loadURL: async (next, options) => { loadCalls.push([next, options]); url = next; },
    getURL: () => url,
    getTitle: () => 'Popup',
    isLoadingMainFrame: () => false,
    navigationHistory: { canGoBack: () => false, canGoForward: () => false, goBack() {}, goForward() {}, clear() {} },
    capturePage: async () => ({ isEmpty: () => true, toJPEG: () => Buffer.from(''), toPNG: () => Buffer.from('') }),
    close() { destroyed = true; handlers.get('once:destroyed')?.(); },
    stop() {}, focus() {},
    fire(name, ...args) { handlers.get(name)?.(...args); },
  };
};

const popupView = (webContents) => {
  let visible = false;
  let bounds = { x: 0, y: 0, width: 0, height: 0 };
  return {
    webContents, parent: null,
    setVisible(value) { visible = value; }, getVisible() { return visible; },
    setBounds(value) { bounds = value; }, getBounds() { return bounds; },
  };
};

test('NativeBrowser.place sets responsive bounds and visibility without a scale override', async () => {
  const { browser, opened, sent, boundsCalls, visibilityCalls } = await placeBrowser();
  sent.length = 0;

  browser.place({
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  }, 1);

  assert.deepEqual(boundsCalls, [
    { x: 0, y: 0, width: 1280, height: 800 },
    { x: 10, y: 20, width: 1000, height: 600 },
  ]);
  assert.deepEqual(visibilityCalls, [true, true]);
  assert.deepEqual(sent, [], 'place sent a CDP command for a responsive tab');
});

test('NativeBrowser.place sends a device tab scale through setDeviceMetricsOverride only on change', async () => {
  const { browser, opened, sent, boundsCalls } = await placeBrowser();
  await browser.device({
    roomId: 'room-a', tabId: opened.tabId,
    width: 400, height: 800, dpr: 2, mobile: true,
    touch: false, userAgent: '', responsive: false, zoom: 100,
  });
  assert.deepEqual(sent.find(([m]) => m === 'Emulation.setUserAgentOverride'),
    ['Emulation.setUserAgentOverride', { userAgent: '' }],
    'device "" must clear the override, not substitute the real UA');
  sent.length = 0;
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };

  browser.place(slot, 1);

  assert.deepEqual(boundsCalls, [
    { x: 0, y: 0, width: 1280, height: 800 },
    { x: 0, y: 0, width: 400, height: 800 },
    { x: 360, y: 20, width: 300, height: 600 },
  ]);
  assert.deepEqual(sent, [[
    'Emulation.setDeviceMetricsOverride',
    { width: 400, height: 800, deviceScaleFactor: 2, mobile: true, scale: 0.75 },
  ]]);

  browser.place(slot, 1);
  assert.equal(sent.length, 1, 'place resent an unchanged scale');

  browser.place({ ...slot, width: 500, height: 400 }, 1);
  assert.equal(sent.length, 2);
  assert.deepEqual(sent[1], [
    'Emulation.setDeviceMetricsOverride',
    { width: 400, height: 800, deviceScaleFactor: 2, mobile: true, scale: 0.5 },
  ]);
});

test('page zoom lays the page out on fewer pixels and draws them larger, placed, resized, and stashed', async () => {
  const { browser, opened, sent } = await placeBrowser();
  const id = opened.tabId;
  const device = (fields) => browser.device({
    roomId: 'room-a', tabId: id, width: 0, height: 0, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: true, zoom: 100, ...fields,
  });
  const slot = { conversationId: 'room-a', tabId: id, x: 0, y: 0, width: 800, height: 600, covered: false };
  const metrics = () => sent.filter(([method]) => method.endsWith('DeviceMetricsOverride')).map(([, params]) => params);
  browser.place(slot, 1);
  sent.length = 0;

  await device({ zoom: 200 });
  const zoomed = { width: 400, height: 300, deviceScaleFactor: 0, mobile: false, scale: 2 };
  assert.deepEqual(metrics(), [zoomed], 'the zoom was sent twice, or not at all');
  await browser.mouse({ roomId: 'room-a', tabId: id, type: 'move', x: 100, y: 50 });
  const { x, y } = sent.filter(([method]) => method === 'Input.dispatchMouseEvent').at(-1)[1];
  assert.deepEqual({ x, y }, { x: 200, y: 100 }, 'input missed the zoomed page');
  browser.place({ ...slot, width: 1000 }, 1);
  assert.deepEqual(metrics().at(-1), { ...zoomed, width: 500 }, 'a resized panel kept the old page width');
  browser.place({ ...slot, width: 1000 }, 1);
  assert.equal(metrics().length, 2, 'an unchanged placement sent the zoom again');

  await device({ responsive: false, width: 400, height: 800, dpr: 2, mobile: true, zoom: 125 });
  assert.deepEqual(metrics().at(-1), { width: 320, height: 640, deviceScaleFactor: 2.5, mobile: true, scale: 0.9375 });
  await device({ zoom: 100 });
  assert.deepEqual(metrics().at(-1), {}, 'a responsive tab at 100% kept a metrics override');
});

test('a place() inside a responsive 100% zoom reset cannot re-apply the old zoom', async () => {
  const { browser, opened, sent, contents } = await placeBrowser();
  const id = opened.tabId;
  const device = (fields) => browser.device({
    roomId: 'room-a', tabId: id, width: 0, height: 0, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: true, zoom: 100, ...fields,
  });
  const slot = { conversationId: 'room-a', tabId: id, x: 0, y: 0, width: 800, height: 600, covered: false };
  const metricsOverride = 'Emulation.setDeviceMetricsOverride';
  const metricsClear = 'Emulation.clearDeviceMetricsOverride';
  browser.place(slot, 1);
  await device({ zoom: 200 });
  sent.length = 0;

  const realSend = contents.debugger.sendCommand;
  let releaseTouch;
  const touchGate = new Promise((resolve) => { releaseTouch = resolve; });
  let touchRecorded;
  const touchSeen = new Promise((resolve) => { touchRecorded = resolve; });
  contents.debugger.sendCommand = (method, params) => {
    if (method === 'Emulation.setTouchEmulationEnabled') {
      sent.push([method, params]);
      touchRecorded();
      return touchGate;
    }
    return realSend(method, params);
  };

  const reset = device({ zoom: 100 });
  await touchSeen;
  try {
    // The gap: clearDeviceMetricsOverride already went out and the touch
    // send is still pending. tab.device must already read the reset, so
    // this place() sizes the page for zoom 100 and sends no override.
    browser.place(slot, 1);
    const clearAt = sent.findIndex(([method]) => method === metricsClear);
    assert.ok(clearAt >= 0, 'the reset never cleared the metrics override');
    assert.equal(
      sent.slice(clearAt + 1).filter(([method]) => method === metricsOverride).length, 0,
      'place() inside the reset gap re-applied the stale zoom override');
  } finally {
    releaseTouch();
  }
  await reset;
  assert.equal(sent.filter(([method]) => method === metricsClear).length, 1);
  assert.equal(sent.filter(([method]) => method === metricsOverride).length, 0,
    `a metrics override survived the 100% reset: ${JSON.stringify(sent.filter(([m]) => m.includes('DeviceMetrics')))}`);
});

test('a failed device emulation send restores the previous device for the next place()', async () => {
  const { browser, opened, sent, contents } = await placeBrowser();
  const id = opened.tabId;
  const device = (fields) => browser.device({
    roomId: 'room-a', tabId: id, width: 0, height: 0, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: true, zoom: 100, ...fields,
  });
  const slot = { conversationId: 'room-a', tabId: id, x: 0, y: 0, width: 800, height: 600, covered: false };
  browser.place(slot, 1);
  await device({ zoom: 50 });
  sent.length = 0;

  const realSend = contents.debugger.sendCommand;
  let failMetrics = true;
  contents.debugger.sendCommand = (method, params) => {
    if (method === 'Emulation.setDeviceMetricsOverride' && failMetrics) {
      failMetrics = false;
      sent.push([method, params]);
      return Promise.reject(new Error('metrics send failed'));
    }
    return realSend(method, params);
  };

  await assert.rejects(device({ zoom: 200 }), /metrics send failed/);
  browser.place(slot, 1);
  assert.deepEqual(sent.at(-1), [
    'Emulation.setDeviceMetricsOverride',
    { width: 1600, height: 1200, deviceScaleFactor: 0, mobile: false, scale: 0.5 },
  ], 'place() did not restore the previous zoom-50 metrics');
});

test('popup handler requires one recent activation and consumes it', async () => {
  const { ctl } = await placeBrowser();
  assert.equal(ctl.windowOpenHandler({ url: 'https://popup.test/' }).action, 'deny');
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  assert.equal(ctl.windowOpenHandler({ url: 'https://popup.test/' }).action, 'allow');
  assert.equal(ctl.windowOpenHandler({ url: 'https://again.test/' }).action, 'deny');
});

test('popup activation accepts keyDown except Escape and expires after five seconds', async () => {
  const { ctl } = await placeBrowser();
  ctl.handlers['before-input-event']({ preventDefault() {} }, { type: 'keyDown', key: 'Escape' });
  assert.equal(ctl.windowOpenHandler({ url: 'https://popup.test/' }).action, 'deny');
  ctl.handlers['before-input-event']({ preventDefault() {} }, { type: 'keyDown', key: 'Enter' });
  assert.equal(ctl.windowOpenHandler({ url: 'https://popup.test/' }).action, 'allow');
  const now = Date.now;
  try {
    Date.now = () => 10000;
    ctl.handlers['before-input-event']({ preventDefault() {} }, { type: 'keyDown', key: 'Enter' });
    Date.now = () => 15001;
    assert.equal(ctl.windowOpenHandler({ url: 'https://expired.test/' }).action, 'deny');
  } finally { Date.now = now; }
});

test('popup handler refuses unsupported and credentialed URLs but allows blank URLs', async () => {
  const { ctl } = await placeBrowser();
  for (const url of ['data:text/html,x', 'file:///x', 'https://user:pw@x.test/']) {
    ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
    assert.equal(ctl.windowOpenHandler({ url }).action, 'deny', url);
  }
  for (const url of ['', 'about:blank']) {
    ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
    assert.equal(ctl.windowOpenHandler({ url }).action, 'allow', url);
  }
});

test('popup adoption uses a guest WebContents, lists its opener, and does not reload it', async () => {
  const popupSent = [];
  const loadCalls = [];
  const guest = popupContents(popupSent, loadCalls);
  const { browser, opened, ctl } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents(popupSent, loadCalls)),
  });
  browser.place({ conversationId: 'room-a', tabId: opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const answer = ctl.windowOpenHandler({ url: 'https://popup.test/', referrer: { url: 'https://example.test/' } });
  const returned = answer.createWindow({ webContents: guest });
  assert.equal(returned, guest);
  assert.equal(ctl.viewFactoryCalls.at(-1).webContents, guest);
  assert.deepEqual(loadCalls, []);
  const result = await browser.list({ roomId: 'room-a' });
  assert.equal(result.tabs.length, 2);
  assert.equal(result.tabs[0].openerId, undefined);
  assert.equal(result.tabs[1].openerId, opened.tabId);
  assert.ok(ctl.programs.some((p) => p.includes('nusashell:browser-tabs')));
});

test('popup without a guest loads its address with the referrer', async () => {
  const popupSent = [];
  const loadCalls = [];
  const { browser, ctl } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents(popupSent, loadCalls)),
  });
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const answer = ctl.windowOpenHandler({ url: 'https://popup.test/path', referrer: { url: 'https://example.test/from' } });
  answer.createWindow({});
  await delay(0);
  assert.deepEqual(loadCalls, [['https://popup.test/path', { httpReferrer: { url: 'https://example.test/from' } }]]);
  assert.equal((await browser.list({ roomId: 'room-a' })).tabs.length, 2);
});

test('popup inherits identity, touch, scripts and phone metrics; script removal uses its own CDP id', async () => {
  const popupSent = [];
  const loadCalls = [];
  const { browser, opened, ctl } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents(popupSent, loadCalls)),
  });
  await browser.device({ roomId: 'room-a', tabId: opened.tabId, width: 400, height: 800, dpr: 2, mobile: true, touch: true, userAgent: 'DeviceUA', responsive: false, zoom: 100 });
  await browser.identity({ roomId: 'room-a', tabId: opened.tabId, userAgent: 'IdentityUA', locale: 'fr-FR', timezone: 'Europe/Paris' });
  const script = await browser.addInitScript({ roomId: 'room-a', tabId: opened.tabId, source: 'window.popupScript = 1', runImmediately: false });
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const guest = popupContents(popupSent, loadCalls);
  ctl.windowOpenHandler({ url: 'https://popup.test/' }).createWindow({ webContents: guest });
  const popupId = (await browser.list({ roomId: 'room-a' })).tabs[1].tabId;
  const removed = await browser.removeInitScript({ roomId: 'room-a', tabId: popupId, identifier: script.identifier });
  await delay(10);
  assert.deepEqual(removed, { removed: true });
  assert.ok(popupSent.some(([m, p]) => m === 'Emulation.setUserAgentOverride' && p.userAgent === 'IdentityUA'));
  assert.ok(popupSent.some(([m, p]) => m === 'Emulation.setLocaleOverride' && p.locale === 'fr-FR'));
  assert.ok(popupSent.some(([m, p]) => m === 'Emulation.setTimezoneOverride' && p.timezoneId === 'Europe/Paris'));
  assert.ok(popupSent.some(([m, p]) => m === 'Emulation.setTouchEmulationEnabled' && p.enabled));
  assert.ok(popupSent.some(([m, p]) => m === 'Emulation.setDeviceMetricsOverride' && p.width === 400 && p.height === 800 && p.deviceScaleFactor === 2 && p.mobile));
  assert.ok(popupSent.some(([m, p]) => m === 'Page.addScriptToEvaluateOnNewDocument' && p.source === 'window.popupScript = 1' && p.runImmediately === true));
  assert.ok(popupSent.some(([m, p]) => m === 'Page.removeScriptToEvaluateOnNewDocument' && p.identifier === 'popup-cdp-1'));
});

test('tab limit dispatches browser-open only for a shown opener with an accepted address', async () => {
  const shown = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents([])),
  });
  for (let i = 1; i < 12; i++) await shown.browser.open({ roomId: 'room-a', profile: 'work' });
  shown.browser.place({ conversationId: 'room-a', tabId: shown.opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  shown.ctl.programs.length = 0;
  shown.ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  assert.equal(shown.ctl.windowOpenHandler({ url: 'https://limit.test/' }).action, 'deny');
  assert.equal(shown.ctl.programs.filter((p) => p.includes('nusashell:browser-open')).length, 1);

  const hidden = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents([])),
  });
  for (let i = 1; i < 12; i++) await hidden.browser.open({ roomId: 'room-a', profile: 'work' });
  hidden.browser.place(null, 1);
  hidden.ctl.programs.length = 0;
  hidden.ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  assert.equal(hidden.ctl.windowOpenHandler({ url: 'https://limit.test/' }).action, 'deny');
  assert.equal(hidden.ctl.programs.filter((p) => p.includes('nusashell:browser-open')).length, 0);
});

test('popup dialog events dismiss dialogs and accept beforeunload', async () => {
  const popupSent = [];
  const { ctl } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents(popupSent)),
  });
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const guest = popupContents(popupSent);
  ctl.windowOpenHandler({ url: 'https://popup.test/' }).createWindow({ webContents: guest });
  const handler = guest.handlers.get('debugger:message');
  handler({}, 'Page.javascriptDialogOpening', { type: 'alert' });
  handler({}, 'Page.javascriptDialogOpening', { type: 'beforeunload' });
  await delay(0);
  assert.ok(popupSent.some(([m, p]) => m === 'Page.handleJavaScriptDialog' && p.accept === false));
  assert.ok(popupSent.some(([m, p]) => m === 'Page.handleJavaScriptDialog' && p.accept === true));
});

test('popup destroyed drops it, and an adopted popup can itself open one', async () => {
  const popupSent = [];
  const { browser, opened, ctl } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents(popupSent)),
  });
  ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const outer = popupContents(popupSent);
  ctl.windowOpenHandler({ url: 'https://popup.test/' }).createWindow({ webContents: outer });
  const outerId = (await browser.list({ roomId: 'room-a' })).tabs[1].tabId;
  outer.handlers.get('before-mouse-event')({}, { type: 'mouseDown', button: 'left' });
  const nested = popupContents(popupSent);
  const nestedAnswer = outer.handlers.get('window-open')({ url: 'https://nested.test/' });
  assert.equal(nestedAnswer.action, 'allow');
  assert.equal(nestedAnswer.createWindow({ webContents: nested }), nested);
  assert.equal((await browser.list({ roomId: 'room-a' })).tabs.length, 3);
  outer.handlers.get('once:destroyed')();
  assert.equal((await browser.list({ roomId: 'room-a' })).tabs.length, 2);
  assert.equal((await browser.list({ roomId: 'room-a' })).tabs[1].openerId, outerId);
  assert.ok(opened.tabId);
});

test('destroyed dispatches browser-tabs once only for a shown popup', async () => {
  const shown = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents([])),
  });
  shown.browser.place({ conversationId: 'room-a', tabId: shown.opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  shown.ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const shownPopup = popupContents([]);
  const shownAnswer = shown.ctl.windowOpenHandler({ url: 'https://shown-popup.test/' });
  shownAnswer.createWindow({ webContents: shownPopup });
  const popupID = (await shown.browser.list({ roomId: 'room-a' })).tabs[1].tabId;
  shown.ctl.programs.length = 0;
  shown.browser.place({ conversationId: 'room-a', tabId: popupID, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  shownPopup.close();
  assert.equal(shown.ctl.programs.filter((p) => p.includes('nusashell:browser-tabs')).length, 1,
    'shown popup destruction did not dispatch exactly once');

  const hidden = await placeBrowser(undefined, {
    popupViewFactory: (spec) => popupView(spec.webContents ?? popupContents([])),
  });
  hidden.browser.place(null, 1);
  hidden.ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'left' });
  const hiddenPopup = popupContents([]);
  const hiddenAnswer = hidden.ctl.windowOpenHandler({ url: 'https://hidden-popup.test/' });
  hiddenAnswer.createWindow({ webContents: hiddenPopup });
  hidden.ctl.programs.length = 0;
  hiddenPopup.close();
  assert.equal(hidden.ctl.programs.filter((p) => p.includes('nusashell:browser-tabs')).length, 0,
    'hidden popup destruction dispatched browser-tabs');

  const ordinary = await placeBrowser();
  ordinary.browser.place({ conversationId: 'room-a', tabId: ordinary.opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  ordinary.ctl.programs.length = 0;
  ordinary.contents.close();
  assert.equal(ordinary.ctl.programs.filter((p) => p.includes('nusashell:browser-tabs')).length, 0,
    'ordinary shown tab destruction dispatched browser-tabs');
});

test("the owner's right-click in the shown page opens the menu, an agent's does not", async () => {
  const menus = [];
  const { browser, opened, ctl, host } = await placeBrowser(undefined, { popupMenu: (...args) => menus.push(args) });
  const params = { x: 5, y: 6, hasImageContents: true };
  const press = () => ctl.handlers['before-mouse-event']({}, { type: 'mouseDown', button: 'right', x: 5, y: 6 });
  const rightClick = () => { press(); ctl.handlers['context-menu']({}, params); };
  rightClick();
  assert.equal(menus.length, 0, 'a tab the panel does not show opened a menu');
  browser.place({ conversationId: 'room-a', tabId: opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  const agent = browser.mouse({ roomId: 'room-a', tabId: opened.tabId, type: 'press', x: 5, y: 6, button: 'right', clickCount: 1 });
  press();
  await agent;
  ctl.handlers['context-menu']({}, params);
  assert.equal(menus.length, 0, "an agent's right-click opened a menu");
  rightClick();
  assert.equal(menus.length, 1);
  const [template, win] = menus[0];
  assert.equal(win, host);
  assert.ok(template.some((entry) => entry.label === 'Inspect'), 'the page menu template reached popupMenu');
});

// showTab places the opened tab and fires one owner context-menu event,
// returning the captured template for click assertions.
const menuFor = async (browser, opened, ctl, menus, params) => {
  browser.place({ conversationId: 'room-a', tabId: opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  ctl.handlers['context-menu']({}, params);
  return menus.at(-1);
};
const menuItem = (template, label) => template.find((entry) => entry.label === label);

test('downloads are refused unless the owner saved that address from the menu', async () => {
  const sesHandlers = {};
  const fakeSes = {
    setPermissionCheckHandler() {}, setPermissionRequestHandler() {}, setDisplayMediaRequestHandler() {},
    on: (name, fn) => { sesHandlers[name] = fn; },
  };
  const messages = [];
  const profiles = new ProfileSessions(() => fakeSes, MAX_PROFILES, {
    app: { getPath: (name) => (name === 'downloads' ? '/dl' : '/x') },
    dialog: { showMessageBox: async (opts) => { messages.push(opts); } },
  });
  const menus = [];
  const { browser, opened, ctl, contents } = await placeBrowser(undefined, {
    profiles,
    popupMenu: (template) => menus.push(template),
    clipboard: { writeText: async () => {} },
  });
  const saved = [];
  contents.downloadURL = (url) => saved.push(url);
  const template = await menuFor(browser, opened, ctl, menus, { x: 1, y: 1, linkURL: 'https://x.test/f.bin' });
  menuItem(template, 'Save Link As…').click();
  assert.deepEqual(saved, ['https://x.test/f.bin'], 'the menu save did not reach downloadURL');

  const willDownload = (url) => {
    const state = { prevented: false, options: {}, done: null, updated: null, cancels: 0 };
    const item = {
      getURLChain: () => [url],
      getFilename: () => 'f.bin',
      setSaveDialogOptions: (options) => Object.assign(state.options, options),
      on: (event, fn) => { if (event === 'updated') state.updated = fn; },
      once: (event, fn) => { if (event === 'done') state.done = fn; },
      cancel: () => { state.cancels++; },
    };
    sesHandlers['will-download']({ preventDefault: () => { state.prevented = true; } }, item);
    return state;
  };

  const refused = willDownload('https://x.test/auto.bin');
  assert.equal(refused.prevented, true, 'a page-started download was not refused');
  assert.equal(refused.options.defaultPath, undefined);

  const allowed = willDownload('https://x.test/f.bin');
  assert.equal(allowed.prevented, false, 'the owner-saved download was refused');
  assert.equal(allowed.options.defaultPath, '/dl/f.bin');
  allowed.done(null, 'interrupted');
  assert.deepEqual(messages, [{ type: 'error', message: 'Download failed', detail: 'f.bin' }]);

  const again = willDownload('https://x.test/f.bin');
  assert.equal(again.prevented, true, 'a second download of the same address passed');
});

test('download failure reporting: updated-interrupted boxes once and cancels, the rest stays quiet', async () => {
  const sesHandlers = {};
  const fakeSes = {
    setPermissionCheckHandler() {}, setPermissionRequestHandler() {}, setDisplayMediaRequestHandler() {},
    on: (name, fn) => { sesHandlers[name] = fn; },
  };
  const messages = [];
  const profiles = new ProfileSessions(() => fakeSes, MAX_PROFILES, {
    app: { getPath: (name) => (name === 'downloads' ? '/dl' : '/x') },
    dialog: { showMessageBox: async (opts) => { messages.push(opts); } },
  });
  const menus = [];
  const { browser, opened, ctl, contents } = await placeBrowser(undefined, {
    profiles,
    popupMenu: (template) => menus.push(template),
    clipboard: { writeText: async () => {} },
  });
  contents.downloadURL = () => {};
  for (const url of ['https://x.test/f.bin', 'https://x.test/g.bin', 'https://x.test/h.bin']) {
    const template = await menuFor(browser, opened, ctl, menus, { x: 1, y: 1, linkURL: url });
    menuItem(template, 'Save Link As…').click();
  }

  const willDownload = (url) => {
    const state = { done: null, updated: null, cancels: 0 };
    const item = {
      getURLChain: () => [url],
      getFilename: () => url.split('/').pop(),
      setSaveDialogOptions: () => {},
      on: (event, fn) => { if (event === 'updated') state.updated = fn; },
      once: (event, fn) => { if (event === 'done') state.done = fn; },
      cancel: () => { state.cancels++; },
    };
    sesHandlers['will-download']({ preventDefault: () => {} }, item);
    return state;
  };

  // Resumable failure: 'updated' interrupted reports and cancels; the
  // 'done' cancelled that follows must not box a second time.
  const resumed = willDownload('https://x.test/f.bin');
  resumed.updated(null, 'progressing');
  assert.equal(messages.length, 0, 'a progressing update reported a failure');
  resumed.updated(null, 'interrupted');
  assert.equal(messages.length, 1);
  assert.equal(resumed.cancels, 1);
  resumed.done(null, 'cancelled');
  assert.equal(messages.length, 1, 'done cancelled added a second box');
  assert.equal(resumed.cancels, 1);

  // Plain failure: 'done' interrupted alone still reports one box.
  const direct = willDownload('https://x.test/g.bin');
  direct.updated(null, 'progressing');
  assert.equal(messages.length, 1);
  direct.done(null, 'interrupted');
  assert.equal(messages.length, 2);
  assert.equal(direct.cancels, 0, 'a finished download was cancelled');

  // A cancelled download alone reports nothing.
  const cancelled = willDownload('https://x.test/h.bin');
  cancelled.done(null, 'cancelled');
  assert.equal(messages.length, 2, 'a cancelled download reported a failure');
});

test('a spelling suggestion calls replaceMisspelling with the suggestion alone', async () => {
  const menus = [];
  const { browser, opened, ctl, contents } = await placeBrowser(undefined, {
    popupMenu: (template) => menus.push(template),
  });
  const calls = [];
  contents.replaceMisspelling = (...args) => { calls.push(args); };
  const template = await menuFor(browser, opened, ctl, menus, {
    x: 1, y: 1, isEditable: true, selectionText: '', misspelledWord: 'helo',
    dictionarySuggestions: ['hello', 'help'],
    editFlags: { canUndo: false, canRedo: false, canCut: false, canCopy: true, canPaste: true, canSelectAll: true },
  });
  menuItem(template, 'hello').click();
  await delay(10);
  assert.deepEqual(calls, [['hello']], 'replaceMisspelling did not get exactly the suggestion');
});

test('copying an image or a frame from a zoomed page aims at the page, Inspect at the view', async () => {
  const menus = [];
  const { browser, opened, ctl, contents } = await placeBrowser(undefined, { popupMenu: (template) => menus.push(template) });
  const calls = [];
  for (const name of ['copyImageAt', 'copyVideoFrameAt', 'saveVideoFrameAs', 'inspectElement']) {
    contents[name] = (...args) => { calls.push([name, ...args]); };
  }
  contents.openDevTools = () => {};
  const media = { x: 300, y: 150, srcURL: 'https://x.test/m', hasImageContents: true, mediaFlags: { inError: false, canSave: true } };
  await menuFor(browser, opened, ctl, menus, { ...media, mediaType: 'image' });
  await browser.device({ roomId: 'room-a', tabId: opened.tabId, width: 0, height: 0, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: true, zoom: 150 });
  const image = await menuFor(browser, opened, ctl, menus, { ...media, mediaType: 'image' });
  const video = await menuFor(browser, opened, ctl, menus, { ...media, mediaType: 'video' });
  menuItem(image, 'Copy Image').click();
  menuItem(video, 'Copy Video Frame').click();
  menuItem(video, 'Save Video Frame As…').click();
  menuItem(image, 'Inspect').click();
  assert.deepEqual(calls, [
    ['copyImageAt', 200, 100], ['copyVideoFrameAt', 200, 100], ['saveVideoFrameAs', 200, 100], ['inspectElement', 300, 150],
  ]);
});

test('Open Link in New Tab reaches the host page with the url JSON-escaped', async () => {
  const menus = [];
  const { browser, opened, ctl } = await placeBrowser(undefined, { popupMenu: (template) => menus.push(template) });
  const url = 'https://x.test/a"b';
  const template = await menuFor(browser, opened, ctl, menus, { x: 1, y: 1, linkURL: url });
  menuItem(template, 'Open Link in New Tab').click();
  const program = ctl.programs.at(-1);
  assert.ok(program.includes('nusashell:browser-open'), 'no browser-open dispatch reached the host page');
  assert.ok(program.includes(JSON.stringify(url)), `the url was not JSON-escaped: ${program}`);
});

test('a menu click after the tab was destroyed does nothing and does not throw', async () => {
  const copied = [];
  const menus = [];
  const { browser, opened, ctl, contents } = await placeBrowser(undefined, {
    popupMenu: (template) => menus.push(template),
    clipboard: { writeText: (text) => { copied.push(text); return Promise.resolve(); } },
  });
  const template = await menuFor(browser, opened, ctl, menus, { x: 1, y: 1, linkURL: 'https://x.test/' });
  const programs = ctl.programs.length;
  contents.close();
  menuItem(template, 'Copy Link Address').click();
  menuItem(template, 'Open Link in New Tab').click();
  await delay(10);
  assert.deepEqual(copied, [], 'a dead tab wrote to the clipboard');
  assert.equal(ctl.programs.length, programs, 'a dead tab dispatched to the host page');
});

test("Ctrl+F in the page opens the panel's find, but an agent's own keys stay in the page", async () => {
  const { browser, opened, ctl, host, contents } = await placeBrowser();
  let focused = 0;
  host.webContents.focus = () => { focused++; };
  const press = (input) => {
    let kept = true;
    ctl.handlers['before-input-event']({ preventDefault: () => { kept = false; } }, { type: 'keyDown', key: 'f', control: true, meta: false, alt: false, shift: false, ...input });
    return kept;
  };
  assert.equal(press({}), true, 'a tab the panel does not show took the shortcut');
  browser.place({ conversationId: 'room-a', tabId: opened.tabId, x: 0, y: 0, width: 800, height: 600, covered: false }, 1);
  ctl.programs.length = 0;
  for (const input of [{ control: false }, { shift: true }, { key: 'g' }, { type: 'keyUp' }]) assert.equal(press(input), true);
  assert.equal(press({}), false);
  assert.equal(press({ control: false, meta: true, key: 'F' }), false);
  assert.equal(focused, 2);
  assert.equal(ctl.programs.filter((p) => p.includes('nusashell:browser-find')).length, 2);
  let during;
  const debug = contents.debugger;
  const send = debug.sendCommand;
  debug.sendCommand = (method, params) => {
    if (method === 'Input.dispatchKeyEvent') during = press({});
    return send(method, params);
  };
  await browser.keyEvent({ roomId: 'room-a', tabId: opened.tabId, type: 'keyDown', key: 'f', code: 'KeyF', text: '', windowsVirtualKeyCode: 70, modifiers: 2 });
  assert.equal(during, true, "an agent's Ctrl+F opened the owner's find");
});

test('native mouse and wheel scale page CSS coordinates using the current placement', async () => {
  const { browser, opened, sent } = await placeBrowser();
  const id = opened.tabId;
  const device = (width, height, responsive = false) => browser.device({
    roomId: 'room-a', tabId: id, width, height, dpr: 2, mobile: !responsive,
    touch: !responsive, userAgent: '', responsive, zoom: 100,
  });
  const place = (width, height) => browser.place({
    conversationId: 'room-a', tabId: id, x: 0, y: 0, width, height, covered: false,
  }, 1);
  const lastInput = () => sent.filter(([method]) => method === 'Input.dispatchMouseEvent').at(-1)[1];

  await device(400, 800);
  place(500, 500);
  for (const type of ['move', 'press', 'release']) {
    await browser.mouse({ roomId: 'room-a', tabId: id, type, x: 125, y: 90, button: 'left', clickCount: 1 });
    assert.deepEqual(lastInput(), {
      type: { move: 'mouseMoved', press: 'mousePressed', release: 'mouseReleased' }[type],
      x: 78.125, y: 56.25, ...(type === 'move' ? {} : { button: 'left', clickCount: 1 }),
    }, `${type} did not map page CSS pixels through scale 0.625`);
  }
  await browser.wheel({ roomId: 'room-a', tabId: id, x: 125, y: 90, deltaX: 0, deltaY: 300 });
  assert.deepEqual(lastInput(), {
    type: 'mouseWheel', x: 78.125, y: 56.25, deltaX: 0, deltaY: 300, pointerType: 'mouse',
  });

  await device(0, 0, true);
  place(500, 500);
  await browser.mouse({ roomId: 'room-a', tabId: id, type: 'move', x: 125, y: 90 });
  assert.deepEqual(lastInput(), { type: 'mouseMoved', x: 125, y: 90 }, 'responsive input was changed');

  await device(400, 800);
  place(500, 500);
  await device(800, 1000);
  await browser.mouse({ roomId: 'room-a', tabId: id, type: 'move', x: 125, y: 90 });
  assert.deepEqual(lastInput(), { type: 'mouseMoved', x: 62.5, y: 45 }, 'a device re-place did not use its new scale 0.5');
});

// A covered probe keeps the shown view up while its still is captured
// and painted, then hides it — the slot's CSS background is the page.
test('a covered probe keeps the shown view up until the still paints, then hides it', async () => {
  const { browser, opened, visibilityCalls, ctl } = await placeBrowser();
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  browser.place(slot, 1);
  visibilityCalls.length = 0;

  browser.place({ ...slot, covered: true }, 1);
  assert.deepEqual(visibilityCalls, [], 'the covered probe hid the view before its still');

  await settleCover();
  assert.equal(ctl.captureCount, 1, 'the cover never captured the page');
  const paint = ctl.programs.find((p) => p.includes('data:image/jpeg;base64,'));
  assert.ok(paint, 'no still paint reached the host window');
  assert.ok(paint.includes(opened.tabId), 'the still paint does not name the tab');
  assert.deepEqual(visibilityCalls, [false], 'the view did not hide after the still');
});

test('repeated covered probes run exactly one capture, in flight or after', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  const covered = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: true,
  };
  browser.place({ ...covered, covered: false }, 1);

  browser.place(covered, 1);
  browser.place(covered, 1);
  browser.place(covered, 1);
  await settleCover();
  assert.equal(ctl.captureCount, 1, 'covered probes while the run was in flight captured again');

  browser.place(covered, 1);
  browser.place(covered, 1);
  await settleCover();
  assert.equal(ctl.captureCount, 1, 'a covered probe after the run captured again');
});

test('an uncovered probe before the capture resolves never hides the view or paints', async () => {
  const { browser, opened, visibilityCalls, ctl } = await placeBrowser();
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  browser.place(slot, 1);
  visibilityCalls.length = 0;

  let release;
  ctl.capture = () => new Promise((resolve) => {
    release = () => resolve({ isEmpty: () => false, toJPEG: () => Buffer.from('jpeg-frame') });
  });
  browser.place({ ...slot, covered: true }, 1);
  browser.place(slot, 1);
  release();
  await settleCover();

  assert.ok(!visibilityCalls.includes(false), 'the live view was hidden for a still that never painted');
  assert.equal(ctl.programs.length, 0, 'a still painted after the slot moved on');
});

test('the still clears one probe tick after the live view returns, and only once', async () => {
  const { browser, opened, visibilityCalls, ctl } = await placeBrowser();
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  browser.place(slot, 1);
  browser.place({ ...slot, covered: true }, 1);
  await settleCover();
  const clears = () => ctl.programs.filter((p) => p === STILL_CLEAR).length;
  assert.equal(clears(), 0);

  visibilityCalls.length = 0;
  browser.place(slot, 1);
  assert.equal(clears(), 0, 'the still cleared in the tick the live view returned');
  assert.deepEqual(visibilityCalls, [true]);

  browser.place(slot, 1);
  assert.equal(clears(), 1, 'the still did not clear on the next probe');
  browser.place(slot, 1);
  assert.equal(clears(), 1, 'the still cleared twice');
});

test('a covered probe for a tab that was not shown hides it without a capture', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  const other = await browser.open({ roomId: 'room-b', profile: 'work' });
  await browser.navigate({ roomId: 'room-b', tabId: other.tabId, url: 'https://b.test/', wait: true });
  browser.place({
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  }, 1);

  browser.place({
    conversationId: 'room-b', tabId: other.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: true,
  }, 1);
  await settleCover();

  assert.equal(ctl.captureCount, 0, 'a covered probe captured a tab that was never shown');
});

test('a rejected or stalled capture still hides the covered view', async () => {
  const first = await placeBrowser();
  const slot = {
    conversationId: 'room-a', tabId: first.opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  first.browser.place(slot, 1);
  first.visibilityCalls.length = 0;
  first.ctl.capture = async () => { throw new Error('no frame'); };
  first.browser.place({ ...slot, covered: true }, 1);
  await settleCover();
  assert.deepEqual(first.visibilityCalls, [false], 'a rejected capture left the view up');
  assert.equal(first.ctl.programs.length, 0, 'a rejected capture painted a still');

  const second = await placeBrowser();
  const stalled = { ...slot, tabId: second.opened.tabId };
  second.browser.place(stalled, 1);
  second.visibilityCalls.length = 0;
  second.ctl.capture = () => new Promise(() => {});
  second.browser.place({ ...stalled, covered: true }, 1);
  await delay(500);
  assert.deepEqual(second.visibilityCalls, [false], 'a stalled capture left the view up past the deadline');
  assert.equal(second.ctl.programs.length, 0, 'a stalled capture painted a still');
});

test('a covered probe naming another tab clears the still on the slot', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  const other = await browser.open({ roomId: 'room-b', profile: 'work' });
  await browser.navigate({ roomId: 'room-b', tabId: other.tabId, url: 'https://b.test/', wait: true });
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  browser.place(slot, 1);
  browser.place({ ...slot, covered: true }, 1);
  await settleCover();
  const clears = () => ctl.programs.filter((p) => p === STILL_CLEAR).length;
  assert.equal(clears(), 0);

  browser.place({
    conversationId: 'room-b', tabId: other.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: true,
  }, 1);
  assert.equal(clears(), 1, "another tab's covered probe kept the still");
});

test('the still paint positions the captured frame in CSS pixels at the view\'s place', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  await browser.device({
    roomId: 'room-a', tabId: opened.tabId,
    width: 400, height: 800, dpr: 2, mobile: true,
    touch: false, userAgent: '', responsive: false, zoom: 100,
  });
  const slot = {
    conversationId: 'room-a', tabId: opened.tabId,
    x: 100, y: 80, width: 640, height: 480, covered: false,
  };
  browser.place(slot, 1.25);
  browser.place({ ...slot, covered: true }, 1.25);
  await settleCover();

  const paint = ctl.programs.find((p) => p.includes('data:image/jpeg;base64,'));
  assert.ok(paint, 'no still paint reached the host window');
  const still = JSON.parse(/const still = (\{[^\n]*\});/.exec(paint)[1]);
  assert.equal(still.tabId, opened.tabId);
  assert.ok(still.url.startsWith('data:image/jpeg;base64,'));
  // Device 400x800 fit into the 640x480 slot at zoom 1.25 shows as
  // 240x480 CSS px centered in it: x 200, y 0 from the slot's corner.
  assert.deepEqual(
    { x: still.x, y: still.y, width: still.width, height: still.height },
    { x: 200, y: 0, width: 240, height: 480 },
  );
});

test('a host without webContents or a refused paint still hides the covered view', async () => {
  const bare = await placeBrowser({
    isDestroyed: () => false,
    isVisible: () => true,
    isMinimized: () => false,
    once: () => {},
    contentView: { addChildView: () => {}, removeChildView: () => {} },
  });
  const slot = {
    conversationId: 'room-a', tabId: bare.opened.tabId,
    x: 10, y: 20, width: 1000, height: 600, covered: false,
  };
  bare.browser.place(slot, 1);
  bare.visibilityCalls.length = 0;
  bare.browser.place({ ...slot, covered: true }, 1);
  await settleCover();
  assert.deepEqual(bare.visibilityCalls, [false], 'a missing host webContents left the view up');

  const refused = await placeBrowser({
    isDestroyed: () => false,
    isVisible: () => true,
    isMinimized: () => false,
    once: () => {},
    contentView: { addChildView: () => {}, removeChildView: () => {} },
    webContents: { executeJavaScript: () => Promise.reject(new Error('no window')) },
  });
  const other = { ...slot, tabId: refused.opened.tabId };
  refused.browser.place(other, 1);
  refused.visibilityCalls.length = 0;
  refused.browser.place({ ...other, covered: true }, 1);
  await settleCover();
  assert.deepEqual(refused.visibilityCalls, [false], 'a refused paint left the view up');
});

test('a degenerate visible rect returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, width: 0 }, tabs, zoomFactor: 1 }), null);
  assert.equal(placeNativeView({ probe: { ...probe, height: -4 }, tabs, zoomFactor: 1 }), null);
});

// The P1a-R gate rule: the live reads and load controls (state, show,
// close, stop, reload — every op that passes { live: true }) never wait
// on a busy or loading tab and never mark it busy; loaders (navigate,
// history, and every other op) still refuse both.
const idleTab = { busy: false, contents: { isLoadingMainFrame: () => false } };
const busyTab = { busy: true, contents: { isLoadingMainFrame: () => false } };
const loadingTab = { busy: false, contents: { isLoadingMainFrame: () => true } };
const promptTab = { busy: false, authPrompt: {}, contents: { isLoadingMainFrame: () => true } };

test('live operations never gate on busy or loading and never mark busy', () => {
  for (const tab of [idleTab, busyTab, loadingTab]) {
    assert.deepEqual(operationGate(tab, true), { blocked: false, mark: false },
      `live op gated on ${JSON.stringify({ busy: tab.busy, loading: tab.contents.isLoadingMainFrame() })}`);
  }
});

test('other operations refuse a busy or loading tab and mark an idle one', () => {
  assert.deepEqual(operationGate(busyTab, false), { blocked: true });
  assert.deepEqual(operationGate(loadingTab, false), { blocked: true });
  assert.deepEqual(operationGate(idleTab, false), { blocked: false, mark: true });
});

test('the tab list is a live read: busy or loading tabs never block it', () => {
  for (const tabs of [[idleTab], [busyTab], [loadingTab], [idleTab, busyTab, loadingTab]]) {
    assert.deepEqual(listGate(tabs), { blocked: false },
      `list gated on ${JSON.stringify(tabs.map((t) => ({ busy: t.busy })))}`);
  }
});

// P3b1: evaluate(live:true) and nav_drain resolve to the same live gate
// class as state/stop/reload — a live evaluate on a busy or loading tab
// is not refused, while live:false keeps the loader gate (tab_busy).
test('the live gate class admits busy and loading tabs for live ops only', () => {
  for (const tab of [idleTab, busyTab, loadingTab]) {
    assert.deepEqual(operationGate(tab, true), { blocked: false, mark: false },
      `live op gated on busy=${tab.busy} loading=${tab.contents.isLoadingMainFrame()}`);
  }
  assert.deepEqual(operationGate(busyTab, false), { blocked: true });
  assert.deepEqual(operationGate(loadingTab, false), { blocked: true });
});

// #356: a tab parked on its sign-in prompt is not rendering — the load
// waits on credentials — so the loading check lifts for ordinary ops
// while busy still refuses and a loading tab without a prompt still
// blocks.
test('an open sign-in prompt lifts the loading gate but not the busy one', () => {
  assert.deepEqual(operationGate(promptTab, false), { blocked: false, mark: true });
  assert.deepEqual(operationGate({ ...promptTab, busy: true }, false), { blocked: true });
  assert.deepEqual(operationGate({ ...promptTab, authPrompt: null }, false), { blocked: true });
});

// wait:false navigate is a live operation: it starts the load and answers
// at once with page.loading true, even while the frame reports loading —
// and it never marks the tab busy, so the next link opens too. A waited
// navigate on the same tab is still refused.
test('navigate wait:false answers at once on a loading tab and marks nothing busy', async () => {
  const { browser, opened, contents } = await placeBrowser();
  const instant = contents.loadURL;
  const pending = [];
  contents.loadURL = () => new Promise((resolve) => { pending.push(resolve); });
  contents.isLoadingMainFrame = () => true;

  const started = Date.now();
  const res = await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://slow.test/', wait: false });
  assert.ok(Date.now() - started < 2000, 'wait:false navigate did not answer promptly');
  assert.equal(res.page.loading, true, 'the answer did not report the started load');

  const second = await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://next.test/', wait: false });
  assert.equal(second.page.loading, true, 'the second link was not accepted while the first loads');
  await assert.rejects(
    browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://third.test/', wait: true }),
    /tab_busy/,
  );

  // The started loads left no busy mark: once the frame stops reporting
  // loading a waited navigate is admitted again.
  contents.loadURL = instant;
  contents.isLoadingMainFrame = () => false;
  for (const resolve of pending) resolve();
  await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://done.test/', wait: true });
});

// The same live admission holds while a waited navigate itself holds the
// tab busy: a clicked link still opens, a second waited call does not.
test('navigate wait:false is accepted while a waited navigate holds the tab busy', async () => {
  const { browser, opened, contents } = await placeBrowser();
  const instant = contents.loadURL;
  const pending = [];
  // The frame reads not-loading while the load's promise is still out —
  // the shape a busy tab takes once its load event already fired.
  contents.loadURL = () => new Promise((resolve) => { pending.push(resolve); });

  const parked = browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://slow.test/', wait: true });
  const link = await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://next.test/', wait: false });
  assert.equal(typeof link.page, 'object');
  await assert.rejects(
    browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://third.test/', wait: true }),
    /tab_busy/,
  );

  contents.loadURL = instant;
  for (const resolve of pending) resolve();
  await parked;
});

// The hidden-tab input rule: mouse, wheel, key_event, and insert_text
// refuse a view the Browser panel does not show — dispatched input is
// dropped or stalls there — before any CDP call. The fake carries no
// debugger at all, so a gate that reached for one would throw a
// different error than tab_hidden.
test('inputGate refuses a hidden tab and admits a shown one', () => {
  const hidden = { view: { getVisible: () => false } };
  const err = inputGate(hidden);
  assert.ok(err, 'hidden tab admitted');
  assert.match(err.message, /^tab_hidden: The native tab is not shown in the Browser panel$/);
  assert.equal(inputGate({ view: { getVisible: () => true } }), null);
});

// ---------- P2b2-E: Fetch pause queue ----------

// fetchTab is a tab-shaped fake: the queue state fetchPause/fetchWait
// share plus a debugger that records every CDP command instead of
// reaching Electron.
const fetchTab = (pauseMs = 60000) => {
  const sent = [];
  return {
    sent,
    tab: {
      contents: {
        debugger: {
          sendCommand: (method, params) => {
            sent.push([method, params]);
            return Promise.resolve({});
          },
        },
      },
      fetch: { queue: [], waiter: null, seq: 0, pauseMs, armed: true, enabled: true, responseStage: true },
    },
  };
};

const pauseParams = (id, over = {}) => ({
  requestId: id,
  request: { url: `http://x.test/${id}`, method: 'GET', headers: { accept: '*/*' } },
  resourceType: 'Fetch',
  ...over,
});

test('fetchPause queues a request-stage pause and fetchWait delivers it once', async () => {
  const { tab } = fetchTab();
  fetchPause(tab, pauseParams('cdp-1'));
  const first = await fetchWait(tab, 0);
  assert.equal(first.request.stage, 'request');
  assert.equal(first.request.url, 'http://x.test/cdp-1');
  assert.equal(first.request.method, 'GET');
  assert.equal(first.request.resourceType, 'Fetch');
  assert.equal(first.request.requestId, 'f1-cdp-1');
  assert.deepEqual(first.request.headers, { accept: '*/*' });
  assert.equal(first.request.responseStatus, undefined);
  assert.equal(first.request.responseHeaders, undefined);
  assert.deepEqual(await fetchWait(tab, 0), { request: null }, 'the delivered pause was handed out twice');
});

test('request headers pass whole: a 5000-char cookie and 80 headers survive', async () => {
  const { tab } = fetchTab();
  const headers = { Cookie: `session=${'c'.repeat(5000)}` };
  for (let i = 0; i < 79; i++) headers[`x-h${i}`] = `v${i}`;
  fetchPause(tab, pauseParams('cdp-big', { request: { url: 'http://x.test/big', method: 'GET', headers } }));
  const { request } = await fetchWait(tab, 0);
  assert.equal(Object.keys(request.headers).length, 80);
  assert.equal(request.headers.Cookie, headers.Cookie);
});

test('a response-stage pause carries status and the whole header list to the waiter', async () => {
  const { tab } = fetchTab();
  fetchPause(tab, {
    requestId: 'cdp-2',
    request: { url: 'http://x.test/r', method: 'GET', headers: {} },
    resourceType: 'XHR',
    responseStatusCode: 200,
    responseHeaders: [
      { name: 'Set-Cookie', value: 'a=1' },
      { name: 'Set-Cookie', value: 'b='.repeat(1500) },
      { name: 'Content-Type', value: 'application/json' },
    ],
  });
  const { request } = await fetchWait(tab, 0);
  assert.equal(request.stage, 'response');
  assert.equal(request.responseStatus, 200);
  assert.deepEqual(request.responseHeaders, [
    { name: 'Set-Cookie', value: 'a=1' },
    { name: 'Set-Cookie', value: 'b='.repeat(1500) },
    { name: 'Content-Type', value: 'application/json' },
  ]);
});

test('the pause past the queue cap is continued at once, unchanged', async () => {
  const { tab, sent } = fetchTab();
  for (let i = 1; i <= FETCH_QUEUE_CAP; i++) fetchPause(tab, pauseParams(`cdp-${i}`));
  assert.equal(tab.fetch.queue.length, FETCH_QUEUE_CAP);
  fetchPause(tab, pauseParams('cdp-over'));
  assert.equal(tab.fetch.queue.length, FETCH_QUEUE_CAP, 'the overflow pause was queued');
  const continued = sent.filter(([method]) => method === 'Fetch.continueRequest');
  assert.equal(continued.length, 1);
  assert.equal(continued[0][1].requestId, 'cdp-over');
  fetchContinueAll(tab);
});

test('an unanswered pause is continued unchanged when its timer fires', async () => {
  const { tab, sent } = fetchTab(40);
  fetchPause(tab, pauseParams('cdp-t'));
  await delay(140);
  assert.equal(tab.fetch.queue.length, 0);
  const continued = sent.find(([method]) => method === 'Fetch.continueRequest');
  assert.ok(continued, 'the pause timer never continued the request');
  assert.equal(continued[1].requestId, 'cdp-t');
});

test('a response-stage pause times out into a bare Fetch.continueResponse', async () => {
  const { tab, sent } = fetchTab(40);
  fetchPause(tab, {
    requestId: 'cdp-rs',
    request: { url: 'http://x.test/rs', method: 'GET', headers: {} },
    resourceType: 'Document',
    responseStatusCode: 200,
    responseHeaders: [{ name: 'X-A', value: '1' }],
  });
  await delay(140);
  const continued = sent.find(([method]) => method === 'Fetch.continueResponse');
  assert.ok(continued, 'the response pause never continued');
  assert.deepEqual(continued[1], { requestId: 'cdp-rs' },
    'an untouched response continues with requestId only — code and headers go on as they came');
});

test('fetchTakeAnswer removes a queued pause and clears its timer', async () => {
  const { tab, sent } = fetchTab(30);
  fetchPause(tab, pauseParams('cdp-a'));
  fetchPause(tab, pauseParams('cdp-b'));
  assert.equal(fetchTakeAnswer(tab, 'f1-cdp-a').cdpId, 'cdp-a');
  assert.equal(fetchTakeAnswer(tab, 'f9-missing'), null);
  await delay(100);
  const continued = sent.filter(([method]) => method === 'Fetch.continueRequest').map(([, params]) => params.requestId);
  assert.deepEqual(continued, ['cdp-b'], 'the answered pause still timed out, or the miss consumed one');
});

test('fetchContinueAll continues every queued pause unchanged and empties the queue', async () => {
  const { tab, sent } = fetchTab();
  fetchPause(tab, pauseParams('cdp-1'));
  fetchPause(tab, {
    requestId: 'cdp-2',
    request: { url: 'http://x.test/cdp-2', method: 'GET', headers: {} },
    resourceType: 'XHR',
    responseStatusCode: 200,
    responseHeaders: [{ name: 'a', value: 'b' }],
  });
  fetchContinueAll(tab);
  assert.equal(tab.fetch.queue.length, 0);
  assert.deepEqual(sent.map(([method]) => method).sort(), ['Fetch.continueRequest', 'Fetch.continueResponse']);
  const responseContinue = sent.find(([method]) => method === 'Fetch.continueResponse');
  assert.deepEqual(responseContinue[1], { requestId: 'cdp-2' },
    'fetchContinueAll re-sent the response headers — duplicates collapse');
});

test('fetchWait wakes on the next pause and refuses a second concurrent waiter', async () => {
  const { tab } = fetchTab();
  const pending = fetchWait(tab, 800);
  const second = fetchWait(tab, 800);
  await assert.rejects(second, /tab_busy/);
  fetchPause(tab, pauseParams('cdp-w'));
  const { request } = await pending;
  assert.equal(request.requestId, 'f1-cdp-w');
  assert.deepEqual(await fetchWait(tab, 30), { request: null }, 'an empty queue waited past its timeout');
});

test('fetchAnswerPlan enforces the stage rules and builds CDP params', () => {
  const reqEntry = { stage: 'request', cdpId: 'cdp-r', responseStatus: undefined, responseHeaders: undefined };
  const resEntry = { stage: 'response', cdpId: 'cdp-s', responseStatus: 201, responseHeaders: [{ name: 'X-A', value: '1' }] };
  assert.throws(() => fetchAnswerPlan(resEntry, { action: 'fulfill' }), /invalid_arguments/);
  assert.throws(() => fetchAnswerPlan(resEntry, { action: 'continue' }), /invalid_arguments/);
  assert.throws(() => fetchAnswerPlan(reqEntry, { action: 'continueResponse' }), /invalid_arguments/);
  const fulfill = fetchAnswerPlan(reqEntry, {
    action: 'fulfill', headers: { 'Content-Type': 'text/plain' }, bodyBase64: 'aGk=',
  });
  assert.equal(fulfill.method, 'Fetch.fulfillRequest');
  assert.deepEqual(fulfill.params, {
    requestId: 'cdp-r', responseCode: 200,
    responseHeaders: [{ name: 'Content-Type', value: 'text/plain' }], body: 'aGk=',
  });
  assert.equal(fetchAnswerPlan(reqEntry, { action: 'fulfill', status: 404 }).params.responseCode, 404);
  assert.equal(fetchAnswerPlan(reqEntry, { action: 'fulfill' }).params.responseHeaders, undefined);
  assert.equal(fetchAnswerPlan(reqEntry, { action: 'fulfill' }).params.body, undefined);
  assert.deepEqual(fetchAnswerPlan(reqEntry, { action: 'fail' }).params, { requestId: 'cdp-r', errorReason: 'Failed' });
  assert.equal(fetchAnswerPlan(reqEntry, { action: 'fail', errorReason: 'BlockedByClient' }).params.errorReason, 'BlockedByClient');
  const cont = fetchAnswerPlan(reqEntry, { action: 'continue', url: 'http://x.test/new', headers: { a: 'b' } });
  assert.equal(cont.method, 'Fetch.continueRequest');
  assert.deepEqual(cont.params, { requestId: 'cdp-r', url: 'http://x.test/new', headers: [{ name: 'a', value: 'b' }] });
  const cr = fetchAnswerPlan(resEntry, { action: 'continueResponse' });
  assert.equal(cr.method, 'Fetch.continueResponse');
  assert.deepEqual(cr.params, { requestId: 'cdp-s' },
    'no responseHeaders means the response continues as it came');
  const cookies = [
    { name: 'Set-Cookie', value: 'a=1' },
    { name: 'Set-Cookie', value: 'b='.repeat(3000) },
  ];
  assert.deepEqual(fetchAnswerPlan(resEntry, { action: 'continueResponse', responseHeaders: cookies }).params, {
    requestId: 'cdp-s', responseCode: 201, responseHeaders: cookies,
  });
  assert.deepEqual(fetchAnswerPlan(resEntry, { action: 'continueResponse', responseHeaders: [] }).params, {
    requestId: 'cdp-s', responseCode: 201, responseHeaders: [],
  }, 'an empty list is given — the response goes on with no headers');
  assert.equal(fetchAnswerPlan(resEntry, { action: 'fail' }).method, 'Fetch.failRequest');
});

// The armed-once rule: fetchEnable/fetchDisable only choose which pauses
// the Core sees. A pause outside that choice is continued at once and
// never queued, so switching routes cannot fail a request in flight.
const responsePauseParams = (id) => ({
  requestId: id,
  request: { url: `http://x.test/${id}`, method: 'GET', headers: {} },
  resourceType: 'XHR',
  responseStatusCode: 200,
  responseHeaders: [{ name: 'X-A', value: '1' }],
});

test('disabled fetch continues a request and a response pause at once, never queued', async () => {
  const { tab, sent } = fetchTab();
  tab.fetch.enabled = false;
  tab.fetch.responseStage = false;
  fetchPause(tab, pauseParams('cdp-off-req'));
  fetchPause(tab, responsePauseParams('cdp-off-res'));
  assert.equal(tab.fetch.queue.length, 0, 'an unasked pause was queued');
  assert.deepEqual(await fetchWait(tab, 0), { request: null });
  assert.deepEqual(sent, [
    ['Fetch.continueRequest', { requestId: 'cdp-off-req' }],
    ['Fetch.continueResponse', { requestId: 'cdp-off-res' }],
  ]);
});

test('request-only fetch queues the request pause and continues the response pause at once', async () => {
  const { tab, sent } = fetchTab();
  tab.fetch.responseStage = false;
  fetchPause(tab, pauseParams('cdp-req-only'));
  fetchPause(tab, responsePauseParams('cdp-res-only'));
  assert.equal(tab.fetch.queue.length, 1, 'the response pause was queued');
  const { request } = await fetchWait(tab, 0);
  assert.equal(request.requestId, 'f1-cdp-req-only');
  const continued = sent.filter(([method]) => method === 'Fetch.continueResponse');
  assert.deepEqual(continued, [['Fetch.continueResponse', { requestId: 'cdp-res-only' }]]);
});

test('request-and-response fetch queues both stages', async () => {
  const { tab, sent } = fetchTab();
  fetchPause(tab, pauseParams('cdp-both-req'));
  fetchPause(tab, responsePauseParams('cdp-both-res'));
  assert.equal(tab.fetch.queue.length, 2, 'a stage the Core asked for was not queued');
  assert.equal(sent.filter(([method]) => method.startsWith('Fetch.continue')).length, 0,
    'an asked-for pause was continued at once');
});

// ---------- P3b1: navigation ring ----------

// navTab is the tab shape navEvent/ringDrain share: contents getters plus
// the per-tab nav ring { seq, events }.
const navTab = (url = 'http://x.test/a', title = 'Title') => ({
  contents: {
    getURL: () => url,
    getTitle: () => title,
    isDestroyed: () => false,
  },
  nav: { seq: 0, events: [] },
});

test('navEvent records a navigate event with capped url and title', () => {
  const tab = navTab(`http://x.test/${'u'.repeat(5000)}`, 't'.repeat(600));
  navEvent(tab);
  const ev = tab.nav.events[0];
  assert.equal(ev.kind, 'navigate');
  assert.equal(ev.seq, 1);
  assert.equal(ev.url.length, 4096);
  assert.equal(ev.title.length, 512);
  assert.equal(typeof ev.time, 'number');
});

test('navEvent omits the title when the page has none yet', () => {
  const tab = navTab('http://x.test/', '');
  navEvent(tab);
  assert.equal('title' in tab.nav.events[0], false);
  const titled = navTab('http://x.test/', 'Later');
  navEvent(titled);
  assert.equal(titled.nav.events[0].title, 'Later');
});

test('the nav ring caps at NAV_RING_CAP and ringDrain reports evictions as dropped', () => {
  const tab = navTab();
  for (let i = 0; i < NAV_RING_CAP + 5; i++) navEvent(tab);
  assert.equal(tab.nav.events.length, NAV_RING_CAP);
  assert.equal(tab.nav.seq, NAV_RING_CAP + 5);
  const first = ringDrain(tab.nav, 0, 500);
  assert.equal(first.events.length, 500);
  assert.equal(first.events[0].seq, 6, 'the five oldest events were evicted');
  assert.equal(first.last, 505);
  assert.equal(first.dropped, 5);
  const rest = ringDrain(tab.nav, first.last, 500);
  assert.equal(rest.events.length, 500);
  assert.equal(rest.events[0].seq, 506);
  assert.equal(rest.last, 1005);
  assert.equal(rest.dropped, 0);
  const empty = ringDrain(tab.nav, 1005, 10);
  assert.deepEqual(empty.events, []);
  assert.equal(empty.last, 1005);
  assert.equal(empty.dropped, 0);
});

test('ringDrain honours limit and the after cursor', () => {
  const tab = navTab();
  for (let i = 0; i < 7; i++) navEvent(tab);
  const page = ringDrain(tab.nav, 2, 3);
  assert.deepEqual(page.events.map((e) => e.seq), [3, 4, 5]);
  assert.equal(page.last, 5);
  assert.equal(page.dropped, 0);
});

// ---------- P4c1: profiles, identity, apply, loaded nav ----------

test('validProfileName accepts the profile name rule and rejects the rest', () => {
  for (const name of ['default', 'work_1', 'A-B_c9', 'x'.repeat(64)]) {
    assert.equal(validProfileName(name), true, name);
  }
  for (const name of ['', 'a/b', '../x', 'a b', 'a.b', 'x'.repeat(65), 'a$b', null, 7]) {
    assert.equal(validProfileName(name), false, JSON.stringify(name));
  }
});

// fakeSession is the minimal session shape ProfileSessions touches at
// creation: the four security hooks every native partition keeps.
const fakeSession = (partition) => ({
  partition,
  setPermissionCheckHandler() {},
  setPermissionRequestHandler() {},
  setDisplayMediaRequestHandler() {},
  on() {},
});

test('ProfileSessions caches one session per profile and caps at MAX_PROFILES', () => {
  const made = [];
  const sessions = new ProfileSessions((partition) => {
    const ses = fakeSession(partition);
    made.push(ses);
    return ses;
  }, 3);
  const work = sessions.entry('work');
  assert.equal(sessions.entry('work'), work, 'the same profile must reuse its session');
  const other = sessions.entry('other');
  assert.notEqual(other, work, 'a different profile gets its own session');
  assert.equal(made.length, 2);
  assert.equal(work.session.partition, 'persist:nusashell-profile-work');
  assert.equal(other.session.partition, 'persist:nusashell-profile-other');
  sessions.entry('third');
  assert.throws(() => sessions.entry('fourth'), /profile_limit/);
  assert.equal(sessions.entry('work'), work, 'a cached profile still resolves at the cap');
  assert.equal(made.length, 3);
  assert.equal(MAX_PROFILES, 32);
});

// permissionFixture builds a ProfileSessions whose sessions capture the
// permission handlers while the ui seams record the permission prompt
// and the macOS media consent calls — the surface #541's approval flow
// runs through. entry(profile) returns that profile's captured handlers
// and an ask() that fires its request handler; the async prompt/OS
// answers land after a delay(0) flush. Grants live per entry, so a
// second profile gets its own handlers through the same fixture.
const permissionFixture = ({
  platform = 'linux', response = 1, chooseImpl, mediaImpl,
  sources = [], getSourcesImpl, pickerImpl, browserWindow,
} = {}) => {
  const prompts = [];
  const mediaCalls = [];
  const captureCalls = [];
  const pickerCalls = [];
  const entries = new Map();
  const sessions = new ProfileSessions((partition) => {
    if (!entries.has(partition)) {
      const handlers = {};
      entries.set(partition, {
        handlers,
        session: {
          setPermissionCheckHandler: (fn) => { handlers.check = fn; },
          setPermissionRequestHandler: (fn) => { handlers.request = fn; },
          setDisplayMediaRequestHandler: (fn, opts) => {
            handlers.displayMedia = fn;
            handlers.displayMediaOpts = opts;
          },
          on: (event, fn) => { (handlers.events ??= {})[event] = fn; },
        },
      });
    }
    return entries.get(partition).session;
  }, MAX_PROFILES, {
    platform,
    choosePermissionPrompt: (args) => {
      prompts.push(args);
      return (chooseImpl ?? (async () => response === 1))(args);
    },
    systemPreferences: {
      askForMediaAccess: (kind) => {
        mediaCalls.push(kind);
        return (mediaImpl ?? (() => Promise.resolve(true)))(kind);
      },
    },
    BrowserWindow: browserWindow ?? class {},
    desktopCapturer: {
      getSources: (options) => {
        captureCalls.push(options);
        return (getSourcesImpl ?? (() => Promise.resolve(sources)))(options);
      },
    },
    chooseCaptureSource: (args) => {
      pickerCalls.push(args);
      return (pickerImpl ?? (async () => null))(args);
    },
  });
  const entry = (profile = 'work') => {
    sessions.entry(profile);
    const { handlers } = entries.get(`persist:nusashell-profile-${profile}`);
    const contents = { getURL: () => 'https://page.test/' };
    const ask = (permission, details = {}) => {
      const replies = [];
      handlers.request(contents, permission, (ok) => replies.push(ok), details);
      return replies;
    };
    return { handlers, ask };
  };
  return { entry, prompts, mediaCalls, captureCalls, pickerCalls, sessions };
};

// #541: clipboard-sanitized-write is granted outright — a copy button
// must never error — and so is persistent-storage, which only asks that
// the origin's data not be evicted. Every other permission reflects the
// entry's in-memory grants, which start empty.
test('profile sessions grant clipboard automatically and checks start denied', async () => {
  const { entry, prompts } = permissionFixture();
  const { handlers, ask } = entry();
  const replies = ask('clipboard-sanitized-write');
  await delay(0);
  assert.deepEqual(replies, [true], 'clipboard write must grant without a prompt');
  assert.equal(prompts.length, 0, 'the automatic permission opened a prompt');
  for (const permission of ['clipboard-read', 'media', 'geolocation']) {
    assert.equal(handlers.check(null, permission, 'https://site.test'), false, `check handler answered ${permission}`);
  }
  assert.equal(handlers.check(null, 'clipboard-sanitized-write', 'https://other.test'), true);
});

// A site asking to keep its storage asks the browser not to evict it; it
// grants no access, so the profile partition answers it without a dialog.
test('persistent storage is granted without a prompt', async () => {
  const { entry, prompts } = permissionFixture();
  const { handlers, ask } = entry();
  assert.deepEqual(ask('persistent-storage', { requestingUrl: 'http://127.0.0.1:11597/' }), [true],
    'persistent-storage must grant without a prompt');
  await delay(0);
  assert.equal(prompts.length, 0, 'persistent-storage opened a prompt');
  assert.equal(handlers.check(null, 'persistent-storage', 'http://127.0.0.1:11597/'), true);
});

// #541: WebUSB, WebHID, and Web Serial never take the generic dialog or
// a stored grant — the session's chooser events open the owner picker,
// and the permission check only lets a real HTTP(S) requester reach it
// (serial additionally requires the main frame).
test('wired-device permissions reach the chooser route, never the generic grant', async () => {
  const { entry, prompts } = permissionFixture();
  const { handlers, ask } = entry();
  assert.equal(handlers.device, undefined, 'the deny-all device handler is gone');
  for (const event of ['select-usb-device', 'select-hid-device', 'select-serial-port']) {
    assert.equal(typeof handlers.events[event], 'function', `${event} chooser not installed`);
  }
  assert.equal(handlers.check(null, 'usb', 'https://site.test'), true, 'usb check must pass a real origin');
  assert.equal(handlers.check(null, 'hid', 'https://site.test'), true, 'hid check must pass a real origin');
  assert.equal(handlers.check(null, 'usb', 'file:///etc/passwd'), false, 'usb check passed a non-http origin');
  assert.equal(handlers.check(null, 'usb', 'about:blank'), false, 'usb check passed an opaque origin');
  assert.equal(handlers.check(null, 'usb', 'https://other.test', { securityOrigin: 'https://real.test' }), true,
    'usb check must honor the security origin');
  assert.equal(handlers.check(null, 'serial', 'https://site.test'), false, 'serial check passed without the main frame');
  assert.equal(handlers.check(null, 'serial', 'https://site.test', { isMainFrame: false }), false,
    'serial check passed a subframe');
  assert.equal(handlers.check(null, 'serial', 'https://site.test', { isMainFrame: true }), true,
    'serial check must pass the main frame on a real origin');
  for (const permission of ['usb', 'hid', 'serial']) {
    assert.deepEqual(ask(permission, { requestingUrl: 'https://site.test/' }), [false],
      `${permission} request must refuse — the chooser is the consent path`);
  }
  await delay(0);
  assert.equal(prompts.length, 0, 'a wired-device request opened a prompt');
});

test('an approved permission is remembered for its origin and permission', async () => {
  const allow = permissionFixture({ response: 1 });
  const work = allow.entry();
  const granted = work.ask('geolocation', { requestingUrl: 'https://site.test/app' });
  await delay(0);
  assert.deepEqual(granted, [true], 'Allow must grant the request');
  assert.equal(allow.prompts.length, 1);
  assert.deepEqual(allow.prompts[0].request, {
    permission: 'geolocation',
    url: 'https://site.test/app',
    mediaTypes: undefined,
  });
  assert.equal(allow.mediaCalls.length, 0, 'a non-macOS platform called the OS consent API');
  assert.equal(work.handlers.check(null, 'geolocation', 'https://site.test'), true,
    'the check must reflect the stored grant');
  assert.equal(work.handlers.check(null, 'geolocation', 'https://other.test'), false,
    'a grant leaked to another origin');
  const again = work.ask('geolocation', { requestingUrl: 'https://site.test/other' });
  await delay(0);
  assert.deepEqual(again, [true]);
  assert.equal(allow.prompts.length, 1, 'a granted permission prompted again');
  work.ask('notifications', { requestingUrl: 'https://site.test/' });
  await delay(0);
  assert.equal(allow.prompts.length, 2, 'a different permission must still ask');

  const deny = permissionFixture({ response: 0 });
  const deniedWork = deny.entry();
  const denied = deniedWork.ask('notifications', { requestingUrl: 'https://site.test/' });
  await delay(0);
  assert.deepEqual(denied, [false], 'Block must refuse the request');
  assert.equal(deny.prompts.length, 1);
  assert.equal(deniedWork.handlers.check(null, 'notifications', 'https://site.test'), false,
    'a denial stored a grant');
  deniedWork.ask('notifications', { requestingUrl: 'https://site.test/' });
  await delay(0);
  assert.equal(deny.prompts.length, 2, 'a denied permission must ask again');

  const failing = permissionFixture({ chooseImpl: () => Promise.reject(new Error('no display')) });
  const failedWork = failing.entry();
  const failed = failedWork.ask('geolocation', {});
  await delay(0);
  assert.deepEqual(failed, [false], 'a failed prompt must refuse the request');
  assert.equal(failedWork.handlers.check(null, 'geolocation', 'https://page.test'), false,
    'a failed prompt stored a grant');

  const fallback = permissionFixture({ response: 1 });
  const fallbackWork = fallback.entry();
  fallbackWork.ask('geolocation', {});
  await delay(0);
  assert.equal(fallback.prompts[0].request.url, 'https://page.test/',
    'the prompt falls back to the page URL without requestingUrl');
});

test('media grants stay separate per type and the prompt names the requested devices', async () => {
  const fixture = permissionFixture({ response: 1 });
  const work = fixture.entry();
  const mic = work.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio'] });
  await delay(0);
  assert.deepEqual(mic, [true]);
  assert.deepEqual(fixture.prompts[0].request, {
    permission: 'media',
    url: 'https://site.test/',
    mediaTypes: ['audio'],
  });
  assert.equal(work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'audio' }), true,
    'the microphone grant must answer its media check');
  assert.equal(work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'video' }), false,
    'the microphone grant leaked to the camera');
  assert.equal(work.handlers.check(null, 'media', 'https://site.test', {}), false,
    'a missing media type must require both grants');
  assert.equal(work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'hologram' }), false,
    'an unknown media type must require both grants');

  const cam = work.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['video'] });
  await delay(0);
  assert.deepEqual(cam, [true]);
  assert.equal(fixture.prompts.length, 2, 'camera consent must ask separately after microphone');
  assert.deepEqual(fixture.prompts[1].request.mediaTypes, ['video']);
  const av = work.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.deepEqual(av, [true]);
  assert.equal(fixture.prompts.length, 2, 'a fully granted media request prompted again');
  assert.equal(work.handlers.check(null, 'media', 'https://site.test', {}), true,
    'both media grants must satisfy a typeless check');

  const combo = permissionFixture({ response: 1 });
  const comboWork = combo.entry();
  comboWork.ask('media', { requestingUrl: 'https://a.test/', mediaTypes: ['audio', 'video', 'audio'] });
  await delay(0);
  assert.deepEqual(combo.prompts[0].request.mediaTypes, ['audio', 'video'],
    'a camera-and-microphone request must carry both deduplicated types');
});

test('grants never cross origins or profiles', async () => {
  const fixture = permissionFixture({ response: 1 });
  const work = fixture.entry('work');
  work.ask('media', { requestingUrl: 'https://a.test/', mediaTypes: ['audio'] });
  await delay(0);
  assert.equal(work.handlers.check(null, 'media', 'https://a.test', { mediaType: 'audio' }), true);
  assert.equal(work.handlers.check(null, 'media', 'https://b.test', { mediaType: 'audio' }), false,
    'a grant leaked to another origin');
  work.ask('media', { requestingUrl: 'https://b.test/', mediaTypes: ['audio'] });
  await delay(0);
  assert.equal(fixture.prompts.length, 2, 'a new origin must ask for its own consent');

  const personal = fixture.entry('personal');
  personal.ask('geolocation', { requestingUrl: 'https://a.test/' });
  await delay(0);
  assert.equal(personal.handlers.check(null, 'geolocation', 'https://a.test'), true);
  assert.equal(work.handlers.check(null, 'geolocation', 'https://a.test'), false,
    'a grant leaked to another profile');
});

test('an approved media request on macOS needs OS camera and microphone consent', async () => {
  const both = permissionFixture({ platform: 'darwin', response: 1 });
  const bothWork = both.entry();
  const replies = bothWork.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio', 'video', 'audio'] });
  await delay(0);
  assert.deepEqual(both.mediaCalls, ['microphone', 'camera'], 'each distinct media type maps to its OS consent');
  assert.deepEqual(replies, [true]);
  assert.equal(bothWork.handlers.check(null, 'media', 'https://site.test', { mediaType: 'audio' }), true);
  assert.equal(bothWork.handlers.check(null, 'media', 'https://site.test', { mediaType: 'video' }), true);

  const micDenied = permissionFixture({
    platform: 'darwin', response: 1,
    mediaImpl: (kind) => Promise.resolve(kind !== 'microphone'),
  });
  const refusedWork = micDenied.entry();
  const refused = refusedWork.ask('media', { mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.deepEqual(refused, [false], 'a refused OS permission denies the request');
  assert.equal(refusedWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'audio' }), false,
    'a refused request stored the microphone grant');
  assert.equal(refusedWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'video' }), false,
    'a refused request stored the camera grant');

  const camDenied = permissionFixture({
    platform: 'darwin', response: 1,
    mediaImpl: (kind) => Promise.resolve(kind !== 'camera'),
  });
  const camDeniedWork = camDenied.entry();
  const camDeniedReplies = camDeniedWork.ask('media', { mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.deepEqual(camDeniedReplies, [false], 'a camera refusal must fail the combined request');
  assert.equal(camDeniedWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'audio' }), false,
    'a camera denial stored the microphone grant');
  assert.equal(camDeniedWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'video' }), false,
    'a camera denial stored the camera grant');

  const camFails = permissionFixture({
    platform: 'darwin', response: 1,
    mediaImpl: (kind) => (kind === 'camera' ? Promise.reject(new Error('tcc')) : Promise.resolve(true)),
  });
  const failsWork = camFails.entry();
  const failed = failsWork.ask('media', { mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.deepEqual(failed, [false], 'an OS consent failure denies the request');
  assert.equal(failsWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'audio' }), false,
    'a failed request stored the microphone grant');
  assert.equal(failsWork.handlers.check(null, 'media', 'https://page.test', { mediaType: 'video' }), false,
    'a failed request stored the camera grant');

  const partial = permissionFixture({
    platform: 'darwin', response: 1,
    mediaImpl: (kind) => Promise.resolve(kind === 'microphone'),
  });
  const partialWork = partial.entry();
  const micOnly = partialWork.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio'] });
  await delay(0);
  assert.deepEqual(micOnly, [true]);
  const combo = partialWork.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.deepEqual(combo, [false], 'the camera refusal must fail the combined request');
  assert.equal(partialWork.handlers.check(null, 'media', 'https://site.test', { mediaType: 'audio' }), true,
    'the earlier microphone grant must survive the failed request');
  assert.equal(partialWork.handlers.check(null, 'media', 'https://site.test', { mediaType: 'video' }), false,
    'the refused camera must not be granted');

  const siteDenied = permissionFixture({ platform: 'darwin', response: 0 });
  const denied = siteDenied.entry().ask('media', { mediaTypes: ['audio'] });
  await delay(0);
  assert.deepEqual(denied, [false]);
  assert.equal(siteDenied.mediaCalls.length, 0, 'OS consent ran before site approval');

  const geo = permissionFixture({ platform: 'darwin', response: 1 });
  const geoWork = geo.entry();
  const granted = geoWork.ask('geolocation', {});
  await delay(0);
  assert.deepEqual(granted, [true], 'non-media permissions skip the OS consent');
  assert.equal(geo.mediaCalls.length, 0);
  assert.equal(geoWork.handlers.check(null, 'geolocation', 'https://page.test'), true,
    'a non-media grant must answer its check');
});

test('ambiguous media requests are refused before any consent path', async () => {
  const fixture = permissionFixture({ platform: 'darwin', response: 1 });
  const work = fixture.entry();
  // Legitimate grants first: this runtime cannot tell screen capture's
  // media request (empty mediaTypes) from a device request before the
  // gate, so even with both device grants stored an ambiguous request
  // must not auto-approve.
  work.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio', 'video'] });
  await delay(0);
  assert.equal(fixture.prompts.length, 1, 'the legitimate request must ask once');
  assert.deepEqual(fixture.mediaCalls, ['microphone', 'camera'], 'the legitimate request ran OS consent');
  const checksBefore = [
    work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'audio' }),
    work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'video' }),
  ];
  assert.deepEqual(checksBefore, [true, true], 'both device grants must be stored');

  const badDetails = [
    ['absent', {}],
    ['empty', { mediaTypes: [] }],
    ['string', { mediaTypes: 'audio' }],
    ['object', { mediaTypes: { 0: 'audio' } }],
    ['null', { mediaTypes: null }],
    ['number', { mediaTypes: 42 }],
    ['unknown', { mediaTypes: ['hologram'] }],
    ['mixed known/unknown', { mediaTypes: ['audio', 'telepathy'] }],
    ['mixed non-string', { mediaTypes: ['video', 1] }],
  ];
  for (const [label, details] of badDetails) {
    const replies = work.ask('media', { requestingUrl: 'https://site.test/', ...details });
    await delay(0);
    assert.deepEqual(replies, [false], `${label} mediaTypes must be refused exactly once`);
  }
  assert.equal(fixture.prompts.length, 1, 'an ambiguous request opened a prompt');
  assert.deepEqual(fixture.mediaCalls, ['microphone', 'camera'],
    'an ambiguous request ran OS consent or changed it');
  assert.deepEqual([
    work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'audio' }),
    work.handlers.check(null, 'media', 'https://site.test', { mediaType: 'video' }),
  ], checksBefore, 'an ambiguous request changed the stored grants');

  const valid = work.ask('media', { requestingUrl: 'https://site.test/', mediaTypes: ['audio'] });
  await delay(0);
  assert.deepEqual(valid, [true], 'a legitimate request must still use the stored grants');
  assert.equal(fixture.prompts.length, 1, 'the valid request prompted again');
});

test('media requests on Linux and Windows never call the macOS consent APIs', async () => {
  for (const platform of ['linux', 'win32']) {
    const fixture = permissionFixture({ platform, response: 1 });
    const work = fixture.entry();
    const replies = work.ask('media', { mediaTypes: ['audio', 'video'] });
    await delay(0);
    assert.deepEqual(replies, [true], `${platform} media request`);
    assert.equal(fixture.mediaCalls.length, 0, `${platform} called the macOS consent API`);
    assert.equal(work.handlers.check(null, 'media', 'https://page.test', {}), true,
      `${platform} must reflect the stored media grants`);
  }
});

test('origins that do not parse are never cached', async () => {
  const fixture = permissionFixture({ response: 1 });
  const work = fixture.entry();
  const odd = { getURL: () => 'about:blank' };
  const replies = [];
  work.handlers.request(odd, 'geolocation', (ok) => replies.push(ok), { requestingUrl: 'not a url' });
  await delay(0);
  assert.deepEqual(replies, [true], 'an invalid origin still answers the request');
  assert.equal(fixture.prompts.length, 1);
  work.handlers.request(odd, 'geolocation', (ok) => replies.push(ok), { requestingUrl: 'not a url' });
  await delay(0);
  assert.equal(fixture.prompts.length, 2, 'an invalid origin prompted a cached grant');
});

// captureRequest is the display media handler's request shape; askCapture
// fires it and returns the callback's stream answers after the async
// enumeration and picker settle.
const captureRequest = (over = {}) => ({
  frame: null, securityOrigin: 'https://site.test', videoRequested: true,
  audioRequested: false, userGesture: true, ...over,
});
const askCapture = (handlers, request) => {
  const replies = [];
  handlers.displayMedia(request, (streams) => replies.push(streams));
  return replies;
};

test('display capture enumerates screens and windows and answers the picked source', async () => {
  const screen = { name: 'Screen 1', thumbnail: null };
  const win = { name: 'Window: Doc', thumbnail: null };
  const fixture = permissionFixture({
    sources: [screen, win],
    pickerImpl: async (args) => args.sources[1],
  });
  const { handlers } = fixture.entry();
  const replies = askCapture(handlers, captureRequest());
  await delay(0);
  assert.deepEqual(replies, [{ video: win }], 'the callback must receive the picked source');
  assert.deepEqual(fixture.captureCalls, [{
    types: ['screen', 'window'],
    thumbnailSize: { width: 240, height: 135 },
  }], 'getSources must enumerate screens and windows at picker thumbnail size');
  assert.equal(handlers.displayMediaOpts.useSystemPicker, true,
    'the macOS system picker option must be enabled');
  assert.equal(fixture.pickerCalls.length, 1);
  assert.equal(fixture.pickerCalls[0].origin, 'https://site.test',
    'the picker must name the requesting security origin');
  assert.deepEqual(fixture.pickerCalls[0].sources, [screen, win]);
});

test('display capture adds loopback audio only on Windows when requested', async () => {
  const source = { name: 'Screen 1' };
  for (const [platform, audioRequested, expected] of [
    ['win32', true, { video: source, audio: 'loopback' }],
    ['win32', false, { video: source }],
    ['linux', true, { video: source }],
    ['darwin', true, { video: source }],
  ]) {
    const fixture = permissionFixture({
      platform, sources: [source],
      pickerImpl: async ({ sources }) => sources[0],
    });
    const replies = askCapture(fixture.entry().handlers, captureRequest({ audioRequested }));
    await delay(0);
    assert.deepEqual(replies, [expected], `${platform} audioRequested=${audioRequested}`);
  }
});

test('display capture answers null on cancel, empty sources, and failures', async () => {
  const cancelled = permissionFixture({ sources: [{ name: 'Screen' }], pickerImpl: async () => null });
  const cancelledReplies = askCapture(cancelled.entry().handlers, captureRequest());
  await delay(0);
  assert.deepEqual(cancelledReplies, [null], 'a picker cancel must answer null');

  const empty = permissionFixture({ sources: [] });
  const emptyReplies = askCapture(empty.entry().handlers, captureRequest());
  await delay(0);
  assert.deepEqual(emptyReplies, [null], 'no sources must answer null');
  assert.equal(empty.pickerCalls.length, 0, 'an empty source list still opened the picker');

  const broken = permissionFixture({ getSourcesImpl: () => Promise.reject(new Error('no sources')) });
  const brokenReplies = askCapture(broken.entry().handlers, captureRequest());
  await delay(0);
  assert.deepEqual(brokenReplies, [null], 'a getSources failure must answer null');
  assert.equal(broken.pickerCalls.length, 0, 'a getSources failure still opened the picker');

  const pickerFails = permissionFixture({
    sources: [{ name: 'Screen' }],
    pickerImpl: () => Promise.reject(new Error('picker crashed')),
  });
  const failedReplies = askCapture(pickerFails.entry().handlers, captureRequest());
  await delay(0);
  assert.deepEqual(failedReplies, [null], 'a picker failure must answer null');
});

test('display-capture requests are refused without a prompt or a stored grant', async () => {
  const fixture = permissionFixture({ response: 1 });
  const work = fixture.entry();
  const replies = work.ask('display-capture', { requestingUrl: 'https://site.test/' });
  await delay(0);
  assert.deepEqual(replies, [false], 'display-capture must be refused on this runtime');
  assert.equal(fixture.prompts.length, 0, 'display-capture opened the generic prompt');
  assert.equal(work.handlers.check(null, 'display-capture', 'https://site.test'), false,
    'display-capture stored a grant');
  const again = work.ask('display-capture', { requestingUrl: 'https://site.test/' });
  await delay(0);
  assert.deepEqual(again, [false], 'a repeated display-capture request must stay refused');
  assert.equal(fixture.prompts.length, 0, 'a repeated display-capture request opened the prompt');
});

// fakePickerWindow is the BrowserWindow seam chooseCaptureSource drives:
// an EventEmitter pair so tests can fire ipc-message, did-fail-load, and
// closed exactly like a real window.
const fakePickerWindow = (made, options) => {
  const contents = new EventEmitter();
  const win = new EventEmitter();
  win.webContents = contents;
  win.options = options;
  win.closed = false;
  win.isDestroyed = () => win.closed;
  win.close = () => { if (!win.closed) { win.closed = true; win.emit('closed'); } };
  win.show = () => {};
  win.focus = () => {};
  win.loadURL = (url) => { win.url = url; return Promise.resolve(); };
  made.push(win);
  return win;
};

test('chooseCaptureSource settles once on choice, cancel, close, and load failure', async () => {
  const made = [];
  function FakeBrowserWindow(options) { return fakePickerWindow(made, options); }
  const sources = [
    { name: 'Screen 1', thumbnail: { toJPEG: () => Buffer.from([1, 2, 3]) } },
    { name: 'Window: Doc', thumbnail: null },
  ];

  let pending = chooseCaptureSource({ BrowserWindow: FakeBrowserWindow, sources, origin: 'https://site.test' });
  await delay(0);
  const picked = made.at(-1);
  const page = decodeURIComponent(picked.url);
  assert.match(page, /<title>Share your screen<\/title>/);
  assert.match(page, /Choose what to share/);
  assert.match(page, /"explanation":"https:\/\/site\.test wants to share your screen or a window\."/);
  assert.match(page, /wants to share your screen or a window\./);
  assert.match(page, /No screens or windows available\./);
  assert.match(page, />Cancel<\/button>/);
  assert.match(page, /id="share" type="button" disabled>Share<\/button>/);
  assert.match(page, /Screen 1/);
  assert.match(page, /data:image\/jpeg;base64,AQID/);
  assert.equal(picked.options.webPreferences.contextIsolation, true);
  assert.equal(picked.options.webPreferences.nodeIntegration, false);
  assert.equal(picked.options.webPreferences.sandbox, true);
  assert.match(picked.options.webPreferences.preload, /capture-picker-preload\.cjs$/);
  picked.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { index: 1 });
  assert.equal(await pending, sources[1], 'a selection must resolve the original source object');
  assert.equal(picked.closed, true, 'the picker stayed open after a selection');

  pending = chooseCaptureSource({ BrowserWindow: FakeBrowserWindow, sources, origin: 'https://site.test' });
  await delay(0);
  const cancelled = made.at(-1);
  cancelled.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  assert.equal(await pending, null, 'a cancel must resolve null');
  assert.equal(cancelled.closed, true);

  pending = chooseCaptureSource({ BrowserWindow: FakeBrowserWindow, sources, origin: 'https://site.test' });
  await delay(0);
  const closed = made.at(-1);
  closed.emit('closed');
  assert.equal(await pending, null, 'closing the window must resolve null');

  function FailingWindow(options) {
    const win = fakePickerWindow(made, options);
    win.loadURL = () => Promise.reject(new Error('load failed'));
    return win;
  }
  assert.equal(
    await chooseCaptureSource({ BrowserWindow: FailingWindow, sources, origin: 'https://site.test' }),
    null, 'a load failure must resolve null');

  function BrokenWindow() { throw new Error('no display'); }
  assert.equal(
    await chooseCaptureSource({ BrowserWindow: BrokenWindow, sources, origin: 'https://site.test' }),
    null, 'a window failure must resolve null');

  pending = chooseCaptureSource({ BrowserWindow: FakeBrowserWindow, sources, origin: 'https://site.test' });
  await delay(0);
  const twice = made.at(-1);
  twice.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { index: 0 });
  twice.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  twice.emit('closed');
  assert.equal(await pending, sources[0], 'the picker must settle exactly once');
});

// #541: the permission prompt names every permission in plain language —
// a media request names the devices its types ask for, and a permission
// the table does not know falls back to its raw name.
test('permissionPromptCopy gives each permission its plain-language question and detail', () => {
  assert.deepEqual(permissionPromptCopy('geolocation'), {
    question: 'Allow this site to know your location?',
    detail: 'The site can ask where you are while it is open in this tab.',
  });
  assert.deepEqual(permissionPromptCopy('notifications'), {
    question: 'Allow this site to send you notifications?',
    detail: 'The site can show desktop notifications while NusaShell is running.',
  });
  assert.deepEqual(permissionPromptCopy('media', ['audio']), {
    question: 'Allow this site to use your microphone?',
    detail: 'The site can record audio while this tab is open.',
  });
  assert.deepEqual(permissionPromptCopy('media', ['video']), {
    question: 'Allow this site to use your camera?',
    detail: 'The site can record video while this tab is open.',
  });
  assert.deepEqual(permissionPromptCopy('media', ['audio', 'video']), {
    question: 'Allow this site to use your camera and microphone?',
    detail: 'The site can record video and audio while this tab is open.',
  });
  assert.deepEqual(permissionPromptCopy('carrier-pigeon'), {
    question: 'Allow this site to use the carrier-pigeon permission?',
    detail: 'The site asked for a permission NusaShell Desktop has no plain name for. Allow it only if you trust the site.',
  });
});

test('choosePermissionPrompt resolves true only on Allow and settles once', async () => {
  const made = [];
  const BrowserWindow = function (options) { return fakePickerWindow(made, options); };
  const request = { permission: 'geolocation', url: 'https://site.test/app' };

  let pending = choosePermissionPrompt({ BrowserWindow, request });
  await delay(0);
  const allowed = made.at(-1);
  const page = decodeURIComponent(allowed.url);
  assert.match(page, /<title>Allow this site to know your location\?<\/title>/);
  assert.match(page, /Allow this site to know your location\?/);
  assert.match(page, /https:\/\/site\.test\/app/);
  assert.match(page, /The site can ask where you are while it is open in this tab\./);
  assert.match(page, /remembered until you quit NusaShell Desktop/);
  assert.match(page, />Block<\/button>/);
  assert.match(page, /id="allow" type="button">Allow<\/button>/);
  assert.match(page, /getElementById\('allow'\)\.focus\(\)/, 'Allow must take the default focus');
  assert.match(page, /Escape/);
  assert.equal(allowed.options.width, 420);
  assert.equal(allowed.options.height, 240);
  assert.equal(allowed.options.resizable, false);
  assert.equal(allowed.options.alwaysOnTop, true);
  assert.equal(allowed.options.backgroundColor, '#242424', 'the prompt window starts on the message-bubble surface');
  assert.match(page, /body \{ background: #242424; color: #e8e6e3; \}/, 'the prompt page paints the user bubble surface');
  assert.equal(allowed.options.webPreferences.contextIsolation, true);
  assert.equal(allowed.options.webPreferences.nodeIntegration, false);
  assert.equal(allowed.options.webPreferences.sandbox, true);
  assert.equal(allowed.options.webPreferences.webSecurity, true);
  assert.match(allowed.options.webPreferences.preload, /capture-picker-preload\.cjs$/);
  allowed.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { choose: true });
  allowed.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { choose: false });
  allowed.emit('closed');
  assert.equal(await pending, true, 'Allow must resolve true');
  assert.equal(allowed.closed, true, 'the prompt stayed open after Allow');

  pending = choosePermissionPrompt({ BrowserWindow, request });
  await delay(0);
  made.at(-1).webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { choose: false });
  assert.equal(await pending, false, 'Block must resolve false');

  pending = choosePermissionPrompt({ BrowserWindow, request });
  await delay(0);
  made.at(-1).webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  assert.equal(await pending, false, 'a cancel must resolve false');

  pending = choosePermissionPrompt({ BrowserWindow, request });
  await delay(0);
  made.at(-1).emit('closed');
  assert.equal(await pending, false, 'closing the window must resolve false');

  function FailingWindow(options) {
    const win = fakePickerWindow(made, options);
    win.loadURL = () => Promise.reject(new Error('load failed'));
    return win;
  }
  assert.equal(
    await choosePermissionPrompt({ BrowserWindow: FailingWindow, request }),
    false, 'a load failure must resolve false');

  const controller = new AbortController();
  pending = choosePermissionPrompt({ BrowserWindow, request, signal: controller.signal });
  await delay(0);
  const aborted = made.at(-1);
  controller.abort();
  assert.equal(await pending, false, 'an abort must resolve false');
  assert.equal(aborted.closed, true, 'an abort must close the prompt');

  const late = new AbortController();
  late.abort();
  assert.equal(
    await choosePermissionPrompt({ BrowserWindow, request, signal: late.signal }),
    false, 'a pre-aborted signal must resolve false');
});

test('identityCommands sends the user agent as received — "" clears the override', () => {
  assert.deepEqual(
    identityCommands({ userAgent: 'Bot/2.0', locale: 'id-ID', timezone: 'Asia/Jakarta' }),
    [
      { method: 'Emulation.setUserAgentOverride', params: { userAgent: 'Bot/2.0' } },
      { method: 'Emulation.setLocaleOverride', params: { locale: 'id-ID' } },
      { method: 'Emulation.setTimezoneOverride', params: { timezoneId: 'Asia/Jakarta' } },
    ]);
  assert.deepEqual(
    identityCommands({ userAgent: '', locale: '', timezone: '' }),
    [
      { method: 'Emulation.setUserAgentOverride', params: { userAgent: '' } },
      { method: 'Emulation.setLocaleOverride', params: {} },
      { method: 'Emulation.setTimezoneOverride', params: { timezoneId: '' } },
    ], 'empty fields clear the overrides — "" restores the client hints a real-UA override would keep emptied');
});

test('navEvent records a loaded event with the finished title', () => {
  const tab = navTab('http://x.test/done', 'Done Title');
  navEvent(tab, 'loaded');
  const ev = tab.nav.events[0];
  assert.equal(ev.kind, 'loaded');
  assert.equal(ev.title, 'Done Title');
  assert.ok(ev.url.endsWith('/done'));
  assert.equal(typeof ev.time, 'number');
});

test('navListeners maps did-finish-load to loaded and ignores subframe moves', () => {
  const handlers = new Map();
  const contents = {
    on: (event, fn) => handlers.set(event, fn),
    isDestroyed: () => false,
    getURL: () => 'http://x.test/loaded',
    getTitle: () => 'Loaded',
  };
  const tab = { contents, nav: { seq: 0, events: [] } };
  navListeners(contents, tab);
  handlers.get('did-finish-load')();
  assert.equal(tab.nav.events.length, 1);
  assert.equal(tab.nav.events[0].kind, 'loaded');
  handlers.get('did-navigate-in-page')({}, 'http://x.test/sub', false);
  assert.equal(tab.nav.events.length, 1, 'a subframe in-page move was recorded');
  handlers.get('did-navigate-in-page')({}, 'http://x.test/main', true);
  assert.equal(tab.nav.events.length, 2);
  assert.equal(tab.nav.events[1].kind, 'navigate');
});

// #366: a tab opens on about:blank and that commit is setup, not a
// visit — the nav ring stays empty until the first real page, whose
// commit ends blank and clears the history so Back can never reach
// about:blank.
const blankNavTab = () => {
  const handlers = new Map();
  const state = { url: 'about:blank', clears: 0 };
  const contents = {
    on: (event, fn) => handlers.set(event, fn),
    isDestroyed: () => false,
    getURL: () => state.url,
    getTitle: () => 't',
    navigationHistory: { clear: () => { state.clears++; } },
  };
  const tab = { contents, blank: true, loadError: null, nav: { seq: 0, events: [] } };
  navListeners(contents, tab);
  return { handlers, state, tab };
};

test('navListeners keeps the blank commit out of the nav ring', () => {
  const { handlers, state, tab } = blankNavTab();
  handlers.get('did-navigate')({}, 'about:blank');
  handlers.get('did-finish-load')();
  assert.equal(tab.nav.events.length, 0, 'the blank commit was recorded');
  assert.equal(tab.blank, true);
  assert.equal(state.clears, 0);

  state.url = 'https://x.test/first';
  handlers.get('did-navigate')({}, state.url);
  handlers.get('did-finish-load')();
  assert.equal(tab.blank, false);
  assert.equal(state.clears, 1, 'the first real page did not clear the history');
  assert.deepEqual(tab.nav.events.map((ev) => ev.kind), ['navigate', 'loaded']);
  assert.equal(tab.nav.events[0].url, state.url, "the first real page is not the ring's first entry");
});

test('navListeners ends blank on a failed first load but not on an abort', () => {
  const { handlers, state, tab } = blankNavTab();
  handlers.get('did-fail-load')({}, -3, 'ERR_ABORTED', 'https://x.test/', true);
  assert.equal(tab.blank, true, 'an aborted first load ended blank');
  assert.equal(tab.loadError, null);
  assert.equal(state.clears, 0);

  handlers.get('did-fail-load')({}, -105, 'ERR_NAME_NOT_RESOLVED', 'https://x.test/', true);
  assert.equal(tab.blank, false, 'the error page did not end blank');
  assert.equal(state.clears, 1, 'the error page did not clear the history');
  assert.ok(tab.loadError);
  handlers.get('did-finish-load')();
  assert.equal(tab.nav.events.length, 0, 'the error page finish was recorded');
});

test('a first real navigation clears the blank history entry', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  assert.equal(ctl.historyClears, 0, 'open cleared the history');
  await browser.navigate({ roomId: 'room-a', tabId: opened.tabId, url: 'https://example.test/', wait: true });
  assert.equal(ctl.historyClears, 0, 'navigate itself cleared the history');
  ctl.handlers['did-navigate']({}, 'https://example.test/', 200, 'OK');
  assert.equal(ctl.historyClears, 1);
  const state = await browser.state({ roomId: 'room-a', tabId: opened.tabId });
  assert.equal(state.page.canGoBack, false);
});

test('a blank tab reports an empty title so the client names it "New tab"', async () => {
  const { browser } = await placeBrowser();
  const blank = await browser.open({ roomId: 'room-a', profile: 'work' });
  assert.equal(blank.page.url, 'about:blank');
  assert.equal(blank.page.title, '', 'the blank document titled itself after its address');
  const state = await browser.state({ roomId: 'room-a', tabId: blank.tabId });
  assert.equal(state.page.title, '');
});

test('a blank tab names its pending address until any page commits', async () => {
  const { browser, ctl } = await placeBrowser();
  const blank = await browser.open({ roomId: 'room-a', profile: 'work' });
  const started = await browser.navigate({ roomId: 'room-a', tabId: blank.tabId, url: 'https://pending.test/', wait: false });
  assert.equal(started.page.pendingUrl, 'https://pending.test/', 'the started load names its address while the tab is blank');
  // The fake never fires did-navigate, so the tab is still blank: state
  // and list keep reporting the pending address.
  const pending = await browser.state({ roomId: 'room-a', tabId: blank.tabId });
  assert.equal(pending.page.pendingUrl, 'https://pending.test/');
  // A commit — here the error page's — ends blank and the pending
  // address is gone.
  ctl.handlers['did-fail-load']({}, -105, 'ERR_NAME_NOT_RESOLVED', 'https://pending.test/', true);
  const failed = await browser.state({ roomId: 'room-a', tabId: blank.tabId });
  assert.equal(failed.page.pendingUrl, undefined, 'the error page still carries the pending address');
  assert.equal(failed.page.error?.url, 'https://pending.test/');
});

// requestedUrl is the address the current history entry was asked for —
// Page.getNavigationHistory's userTypedURL — so a link finds the tab a
// redirect landed on, by either address.
test('a navigation reports the address it was asked for', async () => {
  const { browser, opened, ctl, contents } = await placeBrowser();
  contents.debugger.sendCommand = (method) => {
    if (method === 'Page.getNavigationHistory') {
      return Promise.resolve({ currentIndex: 1, entries: [
        { url: 'https://a.test/', userTypedURL: 'https://a.test/' },
        { url: 'https://a.test/new', userTypedURL: 'https://a.test/old' },
      ] });
    }
    return Promise.resolve({ cssLayoutViewport: { clientWidth: 1000, clientHeight: 600 } });
  };
  ctl.handlers['did-navigate']({}, 'https://a.test/new', 200, 'OK');
  await delay(0);
  const state = await browser.state({ roomId: 'room-a', tabId: opened.tabId });
  assert.equal(state.page.requestedUrl, 'https://a.test/old', 'the redirected page did not name its asked-for address');
});

// A pushState move inherits the asked-for address of the entry before
// it: the page moved on from what was asked for, and nothing is reported.
test('an in-page move away from the asked-for page reports no requestedUrl', async () => {
  const { browser, opened, ctl, contents } = await placeBrowser();
  contents.debugger.sendCommand = (method) => {
    if (method === 'Page.getNavigationHistory') {
      return Promise.resolve({ currentIndex: 1, entries: [
        { url: 'https://a.test/repo', userTypedURL: 'https://a.test/repo' },
        { url: 'https://a.test/repo/issues', userTypedURL: 'https://a.test/repo' },
      ] });
    }
    return Promise.resolve({ cssLayoutViewport: { clientWidth: 1000, clientHeight: 600 } });
  };
  ctl.handlers['did-navigate-in-page']({}, 'https://a.test/repo/issues', true);
  await delay(0);
  const state = await browser.state({ roomId: 'room-a', tabId: opened.tabId });
  assert.equal(state.page.requestedUrl, undefined, 'a pushState move kept the asked-for address');
});

// A history read that answers after a newer navigation began is stale:
// it must not overwrite the newer address.
test('a late history answer of an older navigation does not win', async () => {
  const { browser, opened, ctl, contents } = await placeBrowser();
  const pending = [];
  contents.debugger.sendCommand = (method) => {
    if (method === 'Page.getNavigationHistory') return new Promise((resolve) => pending.push(resolve));
    return Promise.resolve({ cssLayoutViewport: { clientWidth: 1000, clientHeight: 600 } });
  };
  ctl.handlers['did-navigate']({}, 'https://a.test/old', 200, 'OK');
  ctl.handlers['did-navigate-in-page']({}, 'https://a.test/new', true);
  assert.equal(pending.length, 2, 'the navigations did not each ask for history');
  pending[1]({ currentIndex: 1, entries: [
    { url: 'https://a.test/', userTypedURL: 'https://a.test/' },
    { url: 'https://a.test/new', userTypedURL: 'https://a.test/new' },
  ] });
  await delay(0);
  pending[0]({ currentIndex: 1, entries: [
    { url: 'https://a.test/', userTypedURL: 'https://a.test/' },
    { url: 'https://a.test/old', userTypedURL: 'https://a.test/old' },
  ] });
  await delay(0);
  const state = await browser.state({ roomId: 'room-a', tabId: opened.tabId });
  assert.equal(state.page.requestedUrl, 'https://a.test/new', 'the older navigation overwrote the newer address');
});

test('profileApplyPlan maps an empty proxy to direct and splits extensions', () => {
  const probes = { isDir: () => true, hasManifest: () => true };
  const plan = profileApplyPlan({ proxy: '', extensions: ['/ext/a', '/ext/b'] }, probes);
  assert.deepEqual(plan.proxy, { mode: 'direct' });
  assert.deepEqual(plan.loads, ['/ext/a', '/ext/b']);
  assert.deepEqual(plan.skips, []);
  const proxied = profileApplyPlan({ proxy: 'http://127.0.0.1:8888', extensions: [] }, probes);
  assert.deepEqual(proxied.proxy, { proxyRules: 'http://127.0.0.1:8888' });
  assert.deepEqual(proxied.loads, []);
});

test('unpackedExtension loads only absolute directories holding a manifest', () => {
  const all = { isDir: () => true, hasManifest: () => true };
  assert.equal(unpackedExtension('/opt/ext-a', all), true);
  assert.equal(unpackedExtension('relative/ext', all), false, 'a relative path is not loadable');
  assert.equal(unpackedExtension('/opt/file.txt', { isDir: () => false, hasManifest: () => true }), false);
  assert.equal(unpackedExtension('/opt/ext-b', { isDir: () => true, hasManifest: () => false }), false);
  const plan = profileApplyPlan({ proxy: '', extensions: ['/ok', '/file', '/nomanifest'] }, {
    isDir: (p) => p !== '/file',
    hasManifest: (p) => p !== '/nomanifest',
  });
  assert.deepEqual(plan.loads, ['/ok']);
  assert.deepEqual(plan.skips, ['/file', '/nomanifest'], 'non-directories and manifest-less dirs are reported, not dropped');
});

// ---------- PROBE ----------

// probeRun evaluates the real PROBE string against a stub DOM: one slot at
// the measured Browser-pane rect (x 863.7–1400, y 228–900 on a 1400x900
// viewport), every sample point hitting a child the slot contains unless
// outsideCenter is set, and the case's overlay stubs.
const SLOT_RECT = { left: 863.734375, top: 228, right: 1400, bottom: 900, width: 536.265625, height: 672 };

function probeRun({ overlays = [], outsideCenter = false } = {}) {
  const child = {};
  const outsider = {};
  const slot = {
    dataset: { conversationId: 'room-a', tabId: 'tab-1' },
    getBoundingClientRect: () => SLOT_RECT,
    contains: (el) => el === child || el?.insideSlot === true,
  };
  const x = Math.max(0, SLOT_RECT.left);
  const y = Math.max(0, SLOT_RECT.top);
  const w = Math.min(1400, SLOT_RECT.right) - x;
  const h = Math.min(900, SLOT_RECT.bottom) - y;
  const centerX = x + w / 2;
  const centerY = y + h / 2;
  const document = {
    querySelector: (sel) => (sel === '[data-native-browser-slot]' ? slot : null),
    querySelectorAll: () => overlays.map((o) => o.el),
    elementFromPoint: (px, py) =>
      outsideCenter && Math.abs(px - centerX) < 0.001 && Math.abs(py - centerY) < 0.001 ? outsider : child,
  };
  const window = { innerWidth: 1400, innerHeight: 900 };
  return vm.runInNewContext(PROBE, { document, window });
}

function overlay(rect, { insideSlot = false, containsSlot = false } = {}) {
  return {
    el: {
      insideSlot,
      getBoundingClientRect: () => rect,
      contains: (el) => containsSlot && el != null,
    },
  };
}

test('PROBE covers the slot when an open overlay intersects it between the samples', () => {
  // The measured Device-list geometry: its box meets the slot's top-right
  // corner yet misses every one of the five sample points.
  const r = probeRun({ overlays: [overlay({ left: 1264, top: 183.5, right: 1392, bottom: 313.5, width: 128, height: 130 })] });
  assert.equal(r.covered, true);
});

test('PROBE ignores an overlay that does not reach the slot', () => {
  // The measured Profile-list geometry sits fully above the slot.
  const r = probeRun({ overlays: [overlay({ left: 1100.484375, top: 78.5, right: 1212.484375, bottom: 112.5, width: 112, height: 34 })] });
  assert.equal(r.covered, false);
});

test('PROBE ignores a zero-size overlay inside the slot area', () => {
  const r = probeRun({ overlays: [overlay({ left: 900, top: 300, right: 900, bottom: 300, width: 0, height: 0 })] });
  assert.equal(r.covered, false);
});

test('PROBE ignores an overlay inside the slot', () => {
  const r = probeRun({ overlays: [overlay({ left: 900, top: 300, right: 1200, bottom: 500, width: 300, height: 200 }, { insideSlot: true })] });
  assert.equal(r.covered, false);
});

test('PROBE ignores an overlay that contains the slot', () => {
  const r = probeRun({ overlays: [overlay({ left: 0, top: 0, right: 1400, bottom: 900, width: 1400, height: 900 }, { containsSlot: true })] });
  assert.equal(r.covered, false);
});

test('PROBE reports the clipped slot rect when nothing covers it', () => {
  const r = probeRun();
  assert.equal(r.covered, false);
  assert.deepEqual({ x: r.x, y: r.y, width: r.width, height: r.height },
    { x: 863.734375, y: 228, width: 536.265625, height: 672 });
  assert.equal(r.conversationId, 'room-a');
  assert.equal(r.tabId, 'tab-1');
});

test('PROBE covers on a non-slot sample hit', () => {
  const r = probeRun({ outsideCenter: true });
  assert.equal(r.covered, true);
});

test('native_desktop_notify shows a Notification and click raises the window', async () => {
  const made = [];
  class FakeNotification {
    static supported = true;
    static isSupported() { return FakeNotification.supported; }
    constructor(options) { this.options = options; this.shown = 0; this.handlers = {}; made.push(this); }
    once(event, fn) { this.handlers[event] = fn; }
    emit(event) { this.handlers[event]?.(); }
    show() { this.shown++; }
  }
  let clicks = 0;
  const browser = new NativeBrowser({ Notification: FakeNotification, onNotificationClick: () => clicks++ });
  const reply = await browser.notify({ title: 'T', body: 'B' });
  assert.deepEqual(reply, { shown: true });
  assert.equal(made.length, 1);
  assert.deepEqual(made[0].options, { title: 'T', body: 'B' });
  assert.equal(made[0].shown, 1);
  made[0].emit('click');
  assert.equal(clicks, 1);
});

test('native_desktop_notify fails when notifications are unsupported', async () => {
  class FakeNotification {
    static isSupported() { return false; }
  }
  const browser = new NativeBrowser({ Notification: FakeNotification });
  await assert.rejects(browser.notify({ title: 'T', body: 'B' }), /desktop notifications are not supported here/);
});

// ---------- #364: the stash — off-screen tabs get a real page size ----------

const slotFor = (tabId, over = {}) => ({
  conversationId: 'room-a', tabId,
  x: 10, y: 20, width: 1000, height: 600, covered: false, ...over,
});

test('open stashes the view at the default size and input refuses it', async () => {
  const { browser, opened, view, stashes, host } = await placeBrowser();
  assert.equal(stashes.length, 1, 'open did not create the stash window');
  assert.equal(view.parent, stashes[0], 'the view is not inside the stash');
  assert.notEqual(view.parent, host);
  assert.deepEqual(view.getBounds(), { x: 0, y: 0, width: 1280, height: 800 });
  assert.equal(view.getVisible(), true);
  await assert.rejects(
    browser.mouse({ roomId: 'room-a', tabId: opened.tabId, type: 'move', x: 10, y: 10 }),
    /tab_hidden/,
  );
});

test('place moves a stashed tab to the host once and input reaches it', async () => {
  const { browser, opened, view, host, stashes, sent } = await placeBrowser();
  const slot = slotFor(opened.tabId);
  browser.place(slot, 1);
  assert.equal(view.parent, host);
  assert.equal(view.getVisible(), true);
  browser.place(slot, 1);
  // The spacer goes in and out once, after the view: without it the page
  // keeps visibilityState 'hidden' after the move.
  assert.equal(host.added.length, 2, 'the second identical place re-added the view');
  assert.equal(host.added[0], view);
  assert.equal(host.added[1].spacer, true);
  assert.deepEqual(host.removed, [host.added[1]]);
  assert.equal(stashes[0].removed.length, 0);
  sent.length = 0;
  await browser.mouse({ roomId: 'room-a', tabId: opened.tabId, type: 'move', x: 10, y: 10 });
  assert.equal(sent.filter(([method]) => method === 'Input.dispatchMouseEvent').length, 1);
});

test('a hidden tab is captured from the stash at its pane size and placed back', async () => {
  const { browser, opened, view, host, stashes } = await placeBrowser();
  const slot = slotFor(opened.tabId);
  browser.place(slot, 1);
  browser.place(null, 1);
  assert.equal(view.parent, host);
  assert.equal(view.getVisible(), false);
  const shot = await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(shot.mimeType, 'image/jpeg');
  assert.equal(view.parent, stashes[0], 'the capture did not move the view to the stash');
  assert.deepEqual(view.getBounds(), { x: 0, y: 0, width: 1000, height: 600 },
    'the stash did not use the last pane size');
  browser.place(slot, 1);
  assert.equal(view.parent, host);
  assert.equal(view.getVisible(), true);
});

test('a stashed capture retries an empty frame', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  let calls = 0;
  ctl.capture = async () => {
    calls += 1;
    return calls < 3
      ? { isEmpty: () => true, toJPEG: () => Buffer.alloc(0) }
      : { isEmpty: () => false, toJPEG: () => Buffer.from('jpeg-frame') };
  };
  const shot = await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(shot.mimeType, 'image/jpeg');
  assert.equal(calls, 3);
});

test('a stashed capture retries a rejected attempt', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  let calls = 0;
  ctl.capture = async () => {
    calls += 1;
    if (calls === 1) throw new Error('UnknownVizError: no frame yet');
    return { isEmpty: () => false, toJPEG: () => Buffer.from('jpeg-frame') };
  };
  const shot = await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(shot.mimeType, 'image/jpeg');
  assert.equal(calls, 2);
});

test('a stashed capture that never answers fails at its limit', async () => {
  const { browser, opened, ctl } = await placeBrowser(null, { stashAttemptMs: 30, stashCaptureMs: 120 });
  ctl.capture = () => new Promise(() => {});
  await assert.rejects(
    browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' }),
    /capture_failed: The native tab has no frame to capture/,
  );
});

test('an on-screen capture is a single attempt and an empty frame fails at once', async () => {
  const { browser, opened, view, host, ctl, boundsCalls } = await placeBrowser();
  browser.place(slotFor(opened.tabId), 1);
  const boundsBefore = boundsCalls.length;
  let calls = 0;
  ctl.capture = async () => {
    calls += 1;
    return { isEmpty: () => true, toJPEG: () => Buffer.alloc(0) };
  };
  await assert.rejects(
    browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' }),
    /capture_failed/,
  );
  assert.equal(calls, 1, 'the on-screen capture retried');
  assert.equal(view.parent, host, 'the on-screen capture moved the view');
  assert.equal(boundsCalls.length, boundsBefore, 'the on-screen capture changed the bounds');
});

test('a page drawn at a scale is captured by DevTools, not by capturePage', async () => {
  // Fit to the pane, page zoom, and window zoom each draw the page at a scale.
  const cases = [
    ['fit', { responsive: false, width: 810, height: 1440 }, 100, 1],
    ['page zoom', { responsive: true, width: 1000, height: 600 }, 200, 1],
    ['window zoom', { responsive: false, width: 400, height: 300 }, 100, 1.5],
  ];
  for (const [name, device, zoom, windowZoom] of cases) {
    const { browser, opened, sent, ctl } = await placeBrowser();
    const slot = slotFor(opened.tabId);
    browser.place(slot, windowZoom);
    await browser.device({ roomId: 'room-a', tabId: opened.tabId, dpr: 1, mobile: false, touch: false, userAgent: '', ...device, zoom });
    browser.place(slot, windowZoom);
    await new Promise((resolve) => setImmediate(resolve));
    ctl.captureCount = 0;
    sent.length = 0;
    const shot = await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
    assert.deepEqual(shot, { data: Buffer.from('devtools-frame'), mimeType: 'image/jpeg' }, name);
    assert.deepEqual(sent.filter(([method]) => method === 'Page.captureScreenshot'),
      [['Page.captureScreenshot', { format: 'jpeg', quality: 75 }]], name);
    assert.equal(ctl.captureCount, 0, `${name}: capturePage ran on a scaled page`);

    browser.place({ ...slot, covered: true }, windowZoom);
    await settleCover();
    assert.ok(ctl.programs.some((p) => p.includes(Buffer.from('devtools-frame').toString('base64'))),
      `${name}: the still behind a menu is not the whole page`);
    assert.equal(ctl.captureCount, 0, `${name}: the still came from capturePage`);
  }
});

test('a hidden host stashes captures while a minimized one stays on screen', async () => {
  const hidden = await placeBrowser();
  hidden.browser.place(slotFor(hidden.opened.tabId), 1);
  hidden.host.visible = false;
  hidden.host.minimized = false;
  hidden.browser.place(slotFor(hidden.opened.tabId), 1);
  assert.equal(hidden.view.getVisible(), false, 'the hidden host still showed the tab');
  assert.equal(hidden.view.parent, hidden.host);
  await hidden.browser.screenshot({ roomId: 'room-a', tabId: hidden.opened.tabId, format: 'jpeg' });
  assert.equal(hidden.view.parent, hidden.stashes[0], 'the hidden-host capture stayed in the host');

  const mini = await placeBrowser();
  mini.browser.place(slotFor(mini.opened.tabId), 1);
  mini.host.visible = false;
  mini.host.minimized = true;
  mini.browser.place(slotFor(mini.opened.tabId), 1);
  assert.equal(mini.view.getVisible(), true, 'a minimized host hid the tab');
  mini.ctl.captureCount = 0;
  await mini.browser.screenshot({ roomId: 'room-a', tabId: mini.opened.tabId, format: 'jpeg' });
  assert.equal(mini.ctl.captureCount, 1);
  assert.equal(mini.view.parent, mini.host, 'the minimized tab left the host');
});

test('a stashed tab draws unthrottled until the panel takes it back', async () => {
  const { browser, opened, ctl } = await placeBrowser();
  const navigated = () => ctl.handlers['did-navigate']({}, 'https://example.test/', 200, 'OK');
  assert.equal(ctl.throttled, false, 'the stashed tab was left throttled');
  // A new renderer and an error page start throttled again.
  ctl.throttled = true;
  navigated();
  assert.equal(ctl.throttled, false, 'a navigation in the stash left the tab throttled');
  ctl.throttled = true;
  await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(ctl.throttled, false, 'the capture ran on a throttled tab');

  browser.place(slotFor(opened.tabId), 1);
  assert.equal(ctl.throttled, true, 'the tab in the panel is not throttled again');
  navigated();
  assert.equal(ctl.throttled, true, 'a navigation in the panel turned throttling off');
});

test('a stashed capture waits for the page to draw first', async () => {
  const { browser, opened, sent, ctl } = await placeBrowser();
  sent.length = 0;
  let before = null;
  const { capture } = ctl;
  ctl.capture = () => {
    before = sent.filter(([method]) => method === 'Runtime.evaluate').map(([, params]) => params.expression);
    return capture();
  };
  await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(before.length, 1);
  assert.match(before[0], /requestAnimationFrame/);
});

test('a stashed capture parked on a sign-in prompt skips the draw wait', async () => {
  const { browser, opened, contents, sent } = await placeBrowser(null, { stashAttemptMs: 30, stashCaptureMs: 200 });
  sent.length = 0;
  browser.login({ preventDefault() {} }, contents, { url: 'https://example.test/' },
    { isProxy: false, realm: 'Staff Only' }, () => {});
  // The parked page answers no script: Runtime.evaluate never resolves.
  contents.debugger.sendCommand = (method, params) => {
    sent.push([method, params]);
    return method === 'Runtime.evaluate' ? new Promise(() => {}) : Promise.resolve({});
  };
  const shot = await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'png' });
  assert.equal(shot.mimeType, 'image/png');
  assert.equal(sent.filter(([method]) => method === 'Runtime.evaluate').length, 0,
    'the draw wait ran while the sign-in prompt was open');
});

test('a stashed device tab captures at device size without scale and re-places with it', async () => {
  const { browser, opened, view, stashes, sent, host } = await placeBrowser();
  const slot = slotFor(opened.tabId, { width: 500, height: 500 });
  await browser.device({
    roomId: 'room-a', tabId: opened.tabId,
    width: 400, height: 800, dpr: 2, mobile: true,
    touch: false, userAgent: '', responsive: false, zoom: 100,
  });
  browser.place(slot, 1);
  sent.length = 0;
  host.visible = false;
  host.minimized = false;
  browser.place(slot, 1);
  await browser.screenshot({ roomId: 'room-a', tabId: opened.tabId, format: 'jpeg' });
  assert.equal(view.parent, stashes[0]);
  assert.deepEqual(view.getBounds(), { x: 0, y: 0, width: 400, height: 800 });
  const overrides = sent.filter(([method]) => method === 'Emulation.setDeviceMetricsOverride');
  assert.equal(overrides.length, 1);
  assert.deepEqual(overrides[0][1],
    { width: 400, height: 800, deviceScaleFactor: 2, mobile: true },
    'the stash override kept a scale');
  host.visible = true;
  browser.place(slot, 1);
  const scaled = sent.filter(([method, params]) =>
    method === 'Emulation.setDeviceMetricsOverride' && params.scale !== undefined);
  assert.equal(scaled.length, 1, 'place did not send the scale again');
  assert.equal(scaled[0][1].scale, 0.625);
});

test('device back to responsive restores the pane size or the default in the stash', async () => {
  const first = await placeBrowser();
  await first.browser.device({
    roomId: 'room-a', tabId: first.opened.tabId,
    width: 400, height: 800, dpr: 2, mobile: true,
    touch: false, userAgent: '', responsive: false, zoom: 100,
  });
  assert.deepEqual(first.view.getBounds(), { x: 0, y: 0, width: 400, height: 800 });
  await first.browser.device({
    roomId: 'room-a', tabId: first.opened.tabId,
    width: 0, height: 0, dpr: 1, mobile: false,
    touch: false, userAgent: '', responsive: true, zoom: 100,
  });
  assert.deepEqual(first.view.getBounds(), { x: 0, y: 0, width: 1280, height: 800 });

  const second = await placeBrowser();
  second.browser.place(slotFor(second.opened.tabId), 1);
  second.browser.place(null, 1);
  await second.browser.screenshot({ roomId: 'room-a', tabId: second.opened.tabId, format: 'jpeg' });
  await second.browser.device({
    roomId: 'room-a', tabId: second.opened.tabId,
    width: 400, height: 800, dpr: 2, mobile: true,
    touch: false, userAgent: '', responsive: false, zoom: 100,
  });
  assert.deepEqual(second.view.getBounds(), { x: 0, y: 0, width: 400, height: 800 });
  await second.browser.device({
    roomId: 'room-a', tabId: second.opened.tabId,
    width: 0, height: 0, dpr: 1, mobile: false,
    touch: false, userAgent: '', responsive: true, zoom: 100,
  });
  assert.deepEqual(second.view.getBounds(), { x: 0, y: 0, width: 1000, height: 600 });
});

test('the host closing drops every tab and destroys the stash', async () => {
  const { browser, opened, view, host, stashes } = await placeBrowser();
  assert.equal(view.parent, stashes[0]);
  host.close();
  assert.equal(browser.tabCount, 0);
  assert.equal(view.parent, null);
  assert.equal(stashes[0].destroyed, true);
});

test('a stashed tab close leaves the stash and shutdown destroys it', async () => {
  const { browser, opened, view, stashes } = await placeBrowser();
  await browser.close({ roomId: 'room-a', tabId: opened.tabId });
  assert.equal(view.parent, null);
  assert.deepEqual(stashes[0].removed, [view]);
  browser.shutdown();
  assert.equal(stashes[0].destroyed, true);
});

test('a second Core-opened tab loads in the background until the slot names it', async () => {
  // The agent-page open: the thread already shows one tab, and Core opens
  // another without activating — the shell must keep it stashed, refuse
  // its input, and take no focus, then show it only when the panel's
  // probe names it.
  const secondSent = [];
  const secondLoads = [];
  let secondFocused = 0;
  let secondView = null;
  let secondContents = null;
  const { browser, opened, host, stashes } = await placeBrowser(undefined, {
    popupViewFactory: (spec) => {
      secondContents = popupContents(secondSent, secondLoads);
      const focus = secondContents.focus;
      secondContents.focus = () => { secondFocused++; focus(); };
      secondView = popupView(secondContents);
      return secondView;
    },
  });
  browser.place(slotFor(opened.tabId), 1);

  const second = await browser.open({ roomId: 'room-a', profile: 'work' });
  assert.notEqual(second.tabId, opened.tabId);
  await browser.navigate({ roomId: 'room-a', tabId: second.tabId, url: 'http://127.0.0.1:8123/', wait: false });
  await delay(0);

  assert.equal(secondView.parent?.name, 'stash', 'the background tab did not stay in the stash');
  assert.notEqual(secondView.parent, host);
  assert.equal(secondFocused, 0, 'a hidden tab took focus');
  assert.deepEqual(secondLoads.map(([u]) => u), ['about:blank', 'http://127.0.0.1:8123/'],
    'the background tab did not load its page');
  await assert.rejects(
    browser.mouse({ roomId: 'room-a', tabId: second.tabId, type: 'move', x: 10, y: 10 }),
    /tab_hidden/,
    'input reached a tab the panel does not show',
  );
  // The shown tab is untouched: the probe still names the first one.
  browser.place(slotFor(opened.tabId), 1);
  assert.equal(secondView.parent?.name, 'stash');

  // The owner's own switch is the probe naming the new tab — then it
  // takes the slot and its input works.
  browser.place(slotFor(second.tabId), 1);
  assert.equal(secondView.parent, host);
  await browser.mouse({ roomId: 'room-a', tabId: second.tabId, type: 'move', x: 10, y: 10 });
  assert.equal(secondSent.filter(([m]) => m === 'Input.dispatchMouseEvent').length, 1);
});
