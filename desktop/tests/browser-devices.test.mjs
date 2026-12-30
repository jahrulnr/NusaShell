import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { installWiredDevicePickers } from '../src/browser-devices.cjs';
import { choosePickerItem, CAPTURE_PICKER_CHANNEL } from '../src/capture-picker.cjs';
import { pageOrigin } from '../src/native-browser.cjs';

const delay = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms));

const preventable = () => ({
  prevented: false,
  preventDefault() { this.prevented = true; },
});

// fakeContents is the minimal WebContents shape the pickers touch:
// evented, with the liveness queries Electron answers.
const fakeContents = () => {
  const contents = new EventEmitter();
  contents.state = { destroyed: false, crashed: false };
  contents.isDestroyed = () => contents.state.destroyed;
  contents.isCrashed = () => contents.state.crashed;
  contents.destroy = () => { contents.state.destroyed = true; contents.emit('destroyed'); };
  return contents;
};

// wiredFixture installs the pickers on a fake session, captures the
// three chooser listeners and every chooseItem call, and maps chooser
// frames to contents the way webContents.fromFrame would.
const wiredFixture = (chooseItem, { fromFrame } = {}) => {
  const listeners = new Map();
  const frames = new Map();
  const calls = [];
  installWiredDevicePickers({
    session: { on: (event, fn) => listeners.set(event, fn) },
    BrowserWindow: class {},
    fromFrame: fromFrame ?? ((frame) => frames.get(frame) ?? null),
    toOrigin: pageOrigin,
    chooseItem: async (args) => {
      calls.push(args);
      return chooseItem ? chooseItem(args) : null;
    },
  });
  return { listeners, frames, calls };
};

// fireFrame runs a USB/HID chooser listener; replies collects the raw
// callback argument — undefined marks the no-argument cancel.
const fireFrame = (listeners, kind, { deviceList = [], frame = null } = {}) => {
  const replies = [];
  const event = preventable();
  listeners.get(`select-${kind}-device`)(event, { deviceList, frame }, (id) => replies.push(id));
  return { event, replies };
};

const fireSerial = (listeners, { portList = [], contents = null } = {}) => {
  const replies = [];
  const event = preventable();
  listeners.get('select-serial-port')(event, portList, contents, (id) => replies.push(id));
  return { event, replies };
};

test('the usb chooser answers the picked device id and carries its copy', async () => {
  const { listeners, frames, calls } = wiredFixture((args) => args.items[0]);
  const contents = fakeContents();
  const frame = { origin: 'https://embed.test' };
  frames.set(frame, contents);
  const { event, replies } = fireFrame(listeners, 'usb', {
    deviceList: [{ deviceId: 'usb-1', productName: 'Keyboard' }, { deviceId: 'usb-2' }],
    frame,
  });
  assert.equal(event.prevented, true, 'the chooser did not preventDefault');
  await delay(0);
  assert.deepEqual(replies, ['usb-1'], 'the picked device id must reach the callback');
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].items, [{ name: 'Keyboard' }, { name: 'USB device' }],
    'usb rows prefer productName with the exact fallback');
  assert.equal(calls[0].copy.title, 'Choose a USB device');
  assert.equal(calls[0].copy.heading, 'Choose a USB device');
  assert.equal(calls[0].copy.explanation, 'https://embed.test wants to connect to a USB device.');
  assert.equal(calls[0].copy.empty, 'No USB devices found. Connect a device and try again.');
  assert.equal(calls[0].copy.action, 'Connect');
});

test('the hid chooser answers the picked device id and carries its copy', async () => {
  const { listeners, frames, calls } = wiredFixture((args) => args.items[1]);
  const contents = fakeContents();
  const frame = { origin: 'https://site.test' };
  frames.set(frame, contents);
  const { event, replies } = fireFrame(listeners, 'hid', {
    deviceList: [{ deviceId: 'hid-1', name: 'Touchpad' }, { deviceId: 'hid-2' }],
    frame,
  });
  assert.equal(event.prevented, true);
  await delay(0);
  assert.deepEqual(replies, ['hid-2'], 'the second device id must reach the callback');
  assert.deepEqual(calls[0].items, [{ name: 'Touchpad' }, { name: 'HID device' }],
    'hid rows prefer name with the exact fallback');
  assert.equal(calls[0].copy.title, 'Choose an HID device');
  assert.equal(calls[0].copy.heading, 'Choose an HID device');
  assert.equal(calls[0].copy.explanation, 'https://site.test wants to connect to an HID device.');
  assert.equal(calls[0].copy.empty, 'No HID devices found. Connect a device and try again.');
  assert.equal(calls[0].copy.action, 'Connect');
});

test('the serial chooser answers the picked port id and disambiguates its name', async () => {
  const { listeners, calls } = wiredFixture((args) => args.items[1]);
  const contents = fakeContents();
  contents.mainFrame = { origin: 'https://site.test' };
  const { event, replies } = fireSerial(listeners, {
    portList: [
      { portId: 'ser-1', portName: '/dev/ttyUSB0' },
      { portId: 'ser-2', portName: '/dev/ttyS0', displayName: 'USB Serial' },
      { portId: 'ser-3', displayName: 'GPS' },
    ],
    contents,
  });
  assert.equal(event.prevented, true);
  await delay(0);
  assert.deepEqual(replies, ['ser-2'], 'the picked port id must reach the callback');
  assert.deepEqual(calls[0].items, [
    { name: '/dev/ttyUSB0' },
    { name: 'USB Serial (/dev/ttyS0)' },
    { name: 'GPS' },
  ], 'serial rows prefer displayName, disambiguated by portName');
  assert.equal(calls[0].copy.title, 'Choose a serial port');
  assert.equal(calls[0].copy.heading, 'Choose a serial port');
  assert.equal(calls[0].copy.explanation, 'https://site.test wants to connect to a serial port.');
  assert.equal(calls[0].copy.empty, 'No serial ports found. Connect a device and try again.');
  assert.equal(calls[0].copy.action, 'Connect');
});

test('serial copy uses the contents main-frame origin, not a frame detail', async () => {
  const { listeners, calls } = wiredFixture(() => null);
  const contents = fakeContents();
  contents.mainFrame = { origin: 'https://owner.test' };
  fireSerial(listeners, { portList: [{ portId: 'ser-1', portName: '/dev/ttyUSB0' }], contents });
  await delay(0);
  assert.equal(calls[0].copy.explanation, 'https://owner.test wants to connect to a serial port.');
});

test('wired choosers cancel on no pick, empty snapshots, and invalid choices', async () => {
  const { listeners, frames, calls } = wiredFixture(() => null);
  const frame = { origin: 'https://site.test' };
  const hidFrame = { origin: 'https://hid.test' };
  // One pending chooser per contents — each empty snapshot gets its own requester.
  const usbContents = fakeContents();
  const hidContents = fakeContents();
  const serialContents = fakeContents();
  serialContents.mainFrame = { origin: 'https://site.test' };
  frames.set(frame, usbContents);
  frames.set(hidFrame, hidContents);

  const usbEmpty = fireFrame(listeners, 'usb', { deviceList: [], frame });
  const hidEmpty = fireFrame(listeners, 'hid', { deviceList: [], frame: hidFrame });
  const serialEmpty = fireSerial(listeners, { portList: [], contents: serialContents });
  await delay(0);
  assert.deepEqual(usbEmpty.replies, [undefined], 'usb cancel must call callback()');
  assert.deepEqual(hidEmpty.replies, [undefined], 'hid cancel must call callback()');
  assert.deepEqual(serialEmpty.replies, [''], 'serial cancel must call callback("")');
  assert.equal(calls.length, 3, 'empty snapshots still open the chooser so the owner sees the empty state');
  assert.deepEqual(calls[0].items, [], 'the usb chooser saw an empty item list');
  assert.equal(calls[0].copy.empty, 'No USB devices found. Connect a device and try again.');

  // A picker result that is not one of the request's own items cancels.
  const forged = wiredFixture(() => ({ name: 'Forged device' }));
  const dead = fakeContents();
  const badFrame = { origin: 'https://site.test' };
  forged.frames.set(badFrame, dead);
  const bad = fireFrame(forged.listeners, 'usb', { deviceList: [{ deviceId: 'usb-1' }], frame: badFrame });
  await delay(0);
  assert.deepEqual(bad.replies, [undefined], 'a foreign picker result must cancel');
});

test('wired choosers deny missing, opaque, or destroyed requesters', async () => {
  const { listeners, frames, calls } = wiredFixture((args) => args.items[0]);
  const contents = fakeContents();
  const good = { origin: 'https://site.test' };
  frames.set(good, contents);

  // No frame at all.
  assert.deepEqual(fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'd' }] }).replies, [undefined]);
  // Opaque origin — "null" is what WebFrameMain.origin reports for it.
  const opaque = { origin: 'null' };
  frames.set(opaque, contents);
  assert.deepEqual(fireFrame(listeners, 'hid', { deviceList: [{ deviceId: 'd' }], frame: opaque }).replies, [undefined]);
  // A frame whose contents cannot be resolved.
  const orphan = { origin: 'https://site.test' };
  assert.deepEqual(fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'd' }], frame: orphan }).replies, [undefined]);
  // A non-http(s) origin.
  const file = { origin: 'file:///etc/passwd' };
  frames.set(file, contents);
  assert.deepEqual(fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'd' }], frame: file }).replies, [undefined]);
  // A destroyed contents.
  const dead = fakeContents();
  dead.destroy();
  const deadFrame = { origin: 'https://site.test' };
  frames.set(deadFrame, dead);
  assert.deepEqual(fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'd' }], frame: deadFrame }).replies, [undefined]);
  // Serial: destroyed contents and missing main frame.
  assert.deepEqual(fireSerial(listeners, { portList: [{ portId: 'p' }], contents: dead }).replies, ['']);
  const noFrame = fakeContents();
  assert.deepEqual(fireSerial(listeners, { portList: [{ portId: 'p' }], contents: noFrame }).replies, [''],
    'serial without a main frame must deny');
  await delay(0);
  assert.equal(calls.length, 0, 'a denied requester must never reach the chooser');
});

test('a frame that throws while read settles the chooser as a cancel', async () => {
  const { listeners, frames, calls } = wiredFixture((args) => args.items[0]);
  const contents = fakeContents();

  // Electron can invalidate a frame while its chooser event is still
  // being read: the origin getter throws for both USB and HID.
  const invalidated = { get origin() { throw new Error('frame detached'); } };
  frames.set(invalidated, contents);
  for (const kind of ['usb', 'hid']) {
    const { event, replies } = fireFrame(listeners, kind, {
      deviceList: [{ deviceId: 'd-1' }], frame: invalidated,
    });
    assert.equal(event.prevented, true, `${kind} must still preventDefault`);
    assert.deepEqual(replies, [undefined], `${kind} must cancel with an empty callback()`);
  }

  // fromFrame throwing settles the same way.
  const throwing = wiredFixture((args) => args.items[0], {
    fromFrame: () => { throw new Error('frame already gone'); },
  });
  const { event: thrownEvent, replies: thrownReplies } = fireFrame(throwing.listeners, 'usb', {
    deviceList: [{ deviceId: 'd-2' }], frame: { origin: 'https://site.test' },
  });
  assert.equal(thrownEvent.prevented, true);
  assert.deepEqual(thrownReplies, [undefined], 'a fromFrame failure must cancel with callback()');

  // A details object whose frame getter throws is the same missing frame.
  const evilDetails = { deviceList: [{ deviceId: 'd-3' }] };
  Object.defineProperty(evilDetails, 'frame', { get() { throw new Error('details gone'); } });
  const detailReplies = [];
  const detailEvent = preventable();
  listeners.get('select-usb-device')(detailEvent, evilDetails, (id) => detailReplies.push(id));
  assert.equal(detailEvent.prevented, true);
  assert.deepEqual(detailReplies, [undefined]);

  assert.equal(calls.length, 0, 'a throwing frame must never reach the chooser');
  assert.equal(throwing.calls.length, 0);

  // Nothing stayed pending: the same contents still gets its chooser on
  // a later valid request.
  const good = { origin: 'https://site.test' };
  frames.set(good, contents);
  const ok = fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'usb-ok' }], frame: good });
  await delay(0);
  assert.deepEqual(ok.replies, ['usb-ok'], 'a later valid request must still reach its chooser');
  assert.equal(calls.length, 1);
});

test('navigation cancels the pending chooser and aborts its signal', async () => {
  const { listeners, frames, calls } = wiredFixture(() => new Promise(() => {}));
  const contents = fakeContents();
  const frame = { origin: 'https://site.test' };
  frames.set(frame, contents);
  const { replies } = fireFrame(listeners, 'usb', { deviceList: [{ deviceId: 'usb-1' }], frame });
  await delay(0);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].signal.aborted, false);
  contents.emit('did-start-navigation', {}, 'https://site.test/next', false, true);
  await delay(0);
  assert.deepEqual(replies, [undefined], 'navigation must cancel the pending chooser');
  assert.equal(calls[0].signal.aborted, true, 'the abort signal must reach the picker');
  contents.emit('did-start-navigation', {}, 'https://site.test/again', false, true);
  contents.emit('render-process-gone');
  assert.equal(replies.length, 1, 'the chooser must settle exactly once');
});

test('crash and destruction cancel the pending chooser', async () => {
  const { listeners, frames } = wiredFixture(() => new Promise(() => {}));
  const crashed = fakeContents();
  const hidFrame = { origin: 'https://site.test' };
  frames.set(hidFrame, crashed);
  const hid = fireFrame(listeners, 'hid', { deviceList: [{ deviceId: 'hid-1' }], frame: hidFrame });
  const destroyed = fakeContents();
  const serial = fireSerial(listeners, { portList: [{ portId: 'ser-1' }], contents: destroyed });
  await delay(0);
  crashed.emit('render-process-gone');
  destroyed.destroy();
  await delay(0);
  assert.deepEqual(hid.replies, [undefined]);
  assert.deepEqual(serial.replies, ['']);
});

test('a competing request on the same contents cancels only itself', async () => {
  const gates = [];
  const { listeners, frames, calls } = wiredFixture(
    (args) => new Promise((resolve) => gates.push(() => resolve(args.items[0]))));
  const contents = fakeContents();
  const frame = { origin: 'https://site.test' };
  frames.set(frame, contents);
  const first = [];
  const second = [];
  listeners.get('select-usb-device')(preventable(), { deviceList: [{ deviceId: 'usb-1' }], frame },
    (id) => first.push(id));
  await delay(0);
  listeners.get('select-hid-device')(preventable(), { deviceList: [{ deviceId: 'hid-1' }], frame },
    (id) => second.push(id));
  await delay(0);
  assert.deepEqual(second, [undefined], 'the competing request must cancel itself');
  assert.equal(calls.length, 1, 'the competing request must not open a second chooser');
  gates[0]();
  await delay(0);
  assert.deepEqual(first, ['usb-1'], 'the first chooser must still complete');

  // A different contents runs its own chooser concurrently.
  const other = fakeContents();
  const otherFrame = { origin: 'https://other.test' };
  frames.set(otherFrame, other);
  const third = [];
  listeners.get('select-usb-device')(preventable(), { deviceList: [{ deviceId: 'usb-2' }], frame: otherFrame },
    (id) => third.push(id));
  await delay(0);
  assert.equal(calls.length, 2, 'a different requester must get its own chooser');
  gates[1]();
  await delay(0);
  assert.deepEqual(third, ['usb-2']);
});

// fakePickerWindow is the BrowserWindow seam choosePickerItem drives:
// an EventEmitter pair so tests can fire ipc-message, will-navigate, and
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
  contents.setWindowOpenHandler = (fn) => { win.openHandler = fn; };
  made.push(win);
  return win;
};

const WIRED_COPY = {
  title: 'Choose a USB device',
  heading: 'Choose a USB device',
  explanation: 'https://site.test wants to connect to a USB device.',
  empty: 'No USB devices found. Connect a device and try again.',
  action: 'Connect',
};

test('choosePickerItem resolves the exact selected item and settles once', async () => {
  const made = [];
  const items = [{ name: 'Dev A' }, { name: 'Dev B' }];
  const pending = choosePickerItem({
    BrowserWindow: function (options) { return fakePickerWindow(made, options); },
    items, copy: WIRED_COPY,
  });
  await delay(0);
  const win = made[0];
  const page = decodeURIComponent(win.url);
  assert.match(page, /<title>Choose a USB device<\/title>/);
  assert.match(page, /aria-pressed/);
  assert.match(page, /overflow-wrap: anywhere/);
  win.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { index: 1 });
  win.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  win.emit('closed');
  assert.equal(await pending, items[1], 'the picker must resolve the exact item object');
  assert.equal(win.closed, true, 'the picker stayed open after a selection');
});

test('choosePickerItem cancels on cancel, invalid index, and out-of-range index', async () => {
  const made = [];
  const items = [{ name: 'Dev A' }];
  const BrowserWindow = function (options) { return fakePickerWindow(made, options); };

  let pending = choosePickerItem({ BrowserWindow, items, copy: WIRED_COPY });
  await delay(0);
  made.at(-1).webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { index: 9 });
  assert.equal(await pending, null, 'an out-of-range index must cancel');

  pending = choosePickerItem({ BrowserWindow, items, copy: WIRED_COPY });
  await delay(0);
  made.at(-1).webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { index: 'x' });
  assert.equal(await pending, null, 'a non-integer index must cancel');

  pending = choosePickerItem({ BrowserWindow, items, copy: WIRED_COPY });
  await delay(0);
  made.at(-1).webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  assert.equal(await pending, null, 'a cancel must resolve null');
});

test('choosePickerItem abort resolves null, closes the window, and a pre-abort skips it', async () => {
  const made = [];
  const BrowserWindow = function (options) { return fakePickerWindow(made, options); };
  const controller = new AbortController();
  const pending = choosePickerItem({
    BrowserWindow, items: [{ name: 'Dev' }], copy: WIRED_COPY, signal: controller.signal,
  });
  await delay(0);
  const win = made[0];
  controller.abort();
  assert.equal(await pending, null, 'an abort must resolve null');
  assert.equal(win.closed, true, 'an abort must close the picker');

  const late = new AbortController();
  late.abort();
  assert.equal(
    await choosePickerItem({ BrowserWindow, items: [{ name: 'Dev' }], copy: WIRED_COPY, signal: late.signal }),
    null, 'a pre-aborted signal must resolve null');
  assert.equal(made.length, 1, 'a pre-aborted signal must not open a window');
});

test('choosePickerItem denies navigation and new windows from its page', async () => {
  const made = [];
  const pending = choosePickerItem({
    BrowserWindow: function (options) { return fakePickerWindow(made, options); },
    items: [{ name: 'Dev' }], copy: WIRED_COPY,
  });
  await delay(0);
  const win = made[0];
  assert.equal(typeof win.openHandler, 'function', 'no window-open handler was installed');
  assert.deepEqual(win.openHandler({ url: 'https://evil.test' }), { action: 'deny' });
  const nav = preventable();
  win.webContents.emit('will-navigate', nav, 'https://evil.test/');
  assert.equal(nav.prevented, true, 'renderer navigation was not prevented');
  win.webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  assert.equal(await pending, null);
});

test('wired picker rows carry no thumbnail and the page escapes its copy', async () => {
  const made = [];
  const pending = choosePickerItem({
    BrowserWindow: function (options) { return fakePickerWindow(made, options); },
    items: [{ name: 'Dev <script>' }],
    copy: { ...WIRED_COPY, title: 'T <b>', explanation: 'o <script> r' },
  });
  await delay(0);
  const page = decodeURIComponent(made[0].url);
  assert.ok(page.includes('"items":[{"name":"Dev \\u003cscript>"}]'),
    'item JSON must escape < so a name cannot break the script tag');
  assert.ok(!page.includes('"thumb"'), 'wired rows must not carry a thumbnail key — no placeholder renders');
  assert.match(page, /<title>T &lt;b&gt;<\/title>/);
  assert.match(page, /\\u003c/);
  made[0].webContents.emit('ipc-message', {}, CAPTURE_PICKER_CHANNEL, { cancel: true });
  assert.equal(await pending, null);
});
