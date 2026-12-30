// browser-devices.cjs — owner pickers for WebUSB, WebHID, and Web
// Serial (#541). installWiredDevicePickers wires the session's three
// device-chooser events to the shared chooser window: the requester is
// proven by its frame or contents origin — HTTP(S) only, never a
// top-page URL fallback — one chooser runs per WebContents, and
// navigation, a crashed renderer, or destruction cancels it. Electron's
// own in-memory device grants remember the chosen id; this module
// stores nothing and never logs identifiers or device names.
const { choosePickerItem } = require('./capture-picker.cjs');

// serialName is the Serial row's display text: the display name when
// the port has one, disambiguated by the port name when they differ —
// never the serial number or the opaque port id.
function serialName(port) {
  const display = typeof port?.displayName === 'string' ? port.displayName : '';
  const portName = typeof port?.portName === 'string' ? port.portName : '';
  if (display && portName && display !== portName) return `${display} (${portName})`;
  return display || portName || 'Serial port';
}

// WIRED_KINDS is each chooser's copy and field mapping. USB and HID
// share the (event, {deviceList, frame}, callback) shape; Serial has
// its own (event, portList, contents, callback).
const WIRED_KINDS = {
  usb: {
    copy: (origin) => ({
      title: 'Choose a USB device',
      heading: 'Choose a USB device',
      explanation: `${origin} wants to connect to a USB device.`,
      empty: 'No USB devices found. Connect a device and try again.',
      action: 'Connect',
    }),
    name: (device) => (typeof device?.productName === 'string' && device.productName) || 'USB device',
    deviceId: (device) => device?.deviceId,
  },
  hid: {
    copy: (origin) => ({
      title: 'Choose an HID device',
      heading: 'Choose an HID device',
      explanation: `${origin} wants to connect to an HID device.`,
      empty: 'No HID devices found. Connect a device and try again.',
      action: 'Connect',
    }),
    name: (device) => (typeof device?.name === 'string' && device.name) || 'HID device',
    deviceId: (device) => device?.deviceId,
  },
  serial: {
    copy: (origin) => ({
      title: 'Choose a serial port',
      heading: 'Choose a serial port',
      explanation: `${origin} wants to connect to a serial port.`,
      empty: 'No serial ports found. Connect a device and try again.',
      action: 'Connect',
    }),
    name: serialName,
    deviceId: (port) => port?.portId,
  },
};

// installWiredDevicePickers attaches the three chooser listeners to one
// session. fromFrame resolves a chooser event's WebFrameMain to its
// WebContents; toOrigin reduces an origin string to the HTTP(S) origin
// or null. A request whose frame or contents is missing, stale,
// destroyed, crashed, or whose origin is not HTTP(S) is cancelled
// before any window opens.
function installWiredDevicePickers({ session, BrowserWindow, fromFrame, toOrigin, chooseItem = choosePickerItem }) {
  const pending = new Map();

  const usableContents = (contents) => !!contents
    && !(contents.isDestroyed?.() ?? false)
    && !(contents.isCrashed?.() ?? false);

  const settle = (contents, entry, respond) => {
    if (entry.settled) return;
    entry.settled = true;
    if (pending.get(contents) === entry) pending.delete(contents);
    entry.cleanup();
    respond();
  };

  const cancelEntry = (contents) => {
    const entry = pending.get(contents);
    if (!entry) return;
    try { entry.abort.abort(); } catch { /* signal already closed */ }
    settle(contents, entry, entry.cancel);
  };

  // watchContents cancels the pending chooser when its requester goes
  // away: any navigation, a crashed renderer, or destruction.
  const watchContents = (contents) => {
    const cancel = () => cancelEntry(contents);
    contents.on('did-start-navigation', cancel);
    contents.on('render-process-gone', cancel);
    contents.once('destroyed', cancel);
    return () => {
      contents.off('did-start-navigation', cancel);
      contents.off('render-process-gone', cancel);
      contents.off('destroyed', cancel);
    };
  };

  // runChooser opens the picker for the request's snapshot and answers
  // the Chromium callback exactly once: the picked device's id, or the
  // kind's cancel value when nothing valid was chosen.
  const runChooser = (contents, entry, spec, origin, devices) => {
    const items = devices.map((device) => ({ name: spec.name(device) }));
    Promise.resolve()
      .then(() => chooseItem({
        BrowserWindow,
        items,
        copy: spec.copy(origin),
        signal: entry.abort.signal,
      }))
      .then((picked) => {
        const index = picked ? items.indexOf(picked) : -1;
        const device = index >= 0 ? devices[index] : null;
        const id = device ? spec.deviceId(device) : null;
        settle(contents, entry, () => (
          typeof id === 'string' && id.length > 0 ? entry.pick(id) : entry.cancel()
        ));
      })
      .catch(() => settle(contents, entry, entry.cancel));
  };

  // frameChooser is the shared USB/HID route: the event carries the
  // requesting frame and the device snapshot.
  const frameChooser = (kind) => (event, details, callback) => {
    event.preventDefault();
    const spec = WIRED_KINDS[kind];
    let contents = null;
    let origin = null;
    let devices = [];
    try {
      const { deviceList, frame } = details ?? {};
      contents = frame ? fromFrame(frame) : null;
      origin = toOrigin(frame?.origin);
      devices = Array.isArray(deviceList) ? deviceList : [];
    } catch {
      contents = null;
      origin = null;
      devices = [];
    }
    const entry = {
      abort: new AbortController(),
      cleanup: () => {},
      settled: false,
      pick: (id) => { try { callback(id); } catch { /* request already gone */ } },
      cancel: () => { try { callback(); } catch { /* request already gone */ } },
    };
    if (!usableContents(contents) || origin === null || pending.has(contents)) {
      entry.cancel();
      return;
    }
    pending.set(contents, entry);
    entry.cleanup = watchContents(contents);
    runChooser(contents, entry, spec, origin, devices);
  };

  // serialChooser is the Serial route: the event carries the port
  // snapshot and the requesting WebContents directly.
  const serialChooser = (event, portList, contents, callback) => {
    event.preventDefault();
    const spec = WIRED_KINDS.serial;
    let origin = null;
    try { origin = toOrigin(contents?.mainFrame?.origin); } catch { origin = null; }
    const entry = {
      abort: new AbortController(),
      cleanup: () => {},
      settled: false,
      pick: (id) => { try { callback(id); } catch { /* request already gone */ } },
      cancel: () => { try { callback(''); } catch { /* request already gone */ } },
    };
    const ports = Array.isArray(portList) ? portList : [];
    if (!usableContents(contents) || origin === null || pending.has(contents)) {
      entry.cancel();
      return;
    }
    pending.set(contents, entry);
    entry.cleanup = watchContents(contents);
    runChooser(contents, entry, spec, origin, ports);
  };

  session.on('select-usb-device', frameChooser('usb'));
  session.on('select-hid-device', frameChooser('hid'));
  session.on('select-serial-port', serialChooser);
}

module.exports = { installWiredDevicePickers };
