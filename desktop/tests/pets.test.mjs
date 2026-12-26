import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { NOTICE_MIN_MS, NOTICE_MS, PHRASES, PetActivity, followActivity } from '../src/pets/activity.cjs';
import { Companion, petsSupported } from '../src/pets/companion.cjs';
import { PET_SIZE, gazeHeading, homePosition, insideOutline, keepInside, popupBounds } from '../src/pets/geometry.cjs';
import { ANIMATIONS, BUILTIN_KEY, PetLibrary, webpSize } from '../src/pets/library.cjs';

// ---------- library ----------

// sheet is a WebP header of the given size: all the library reads.
function sheet(width, height) {
  const head = Buffer.alloc(40);
  head.write('RIFF', 0, 'latin1');
  head.write('WEBPVP8X', 8, 'latin1');
  head.writeUIntLE(width - 1, 24, 3);
  head.writeUIntLE(height - 1, 27, 3);
  return head;
}

function scratch(t) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pets-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const codexHome = path.join(root, 'codex');
  const add = (folder, manifest, size = [1536, 2288], { parent = 'pets', file = 'pet.json' } = {}) => {
    const dir = path.join(codexHome, parent, folder);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, file), typeof manifest === 'string' ? manifest : JSON.stringify(manifest));
    if (size) fs.writeFileSync(path.join(dir, 'spritesheet.webp'), sheet(...size));
    return dir;
  };
  return { root, add, library: new PetLibrary({ dir: path.join(root, 'mine'), codexHome }) };
}
const v2 = (displayName) => ({ id: displayName, displayName, spriteVersionNumber: 2 });

test('the built-in robot is a valid pet and the fallback for a missing one', (t) => {
  const { library } = scratch(t);
  const [robot, ...rest] = library.list();
  assert.equal(robot.key, BUILTIN_KEY);
  assert.equal(robot.error, undefined);
  assert.equal(robot.version, 2);
  assert.deepEqual(rest, []);
  assert.equal(library.find('custom:gone').key, BUILTIN_KEY);
});

test('version 2 and 3 pets import; every other pet says why it cannot', (t) => {
  const { root, add, library } = scratch(t);
  add('two', v2('Two'));
  add('three', { displayName: 'Three', spriteVersionNumber: 3 }, [1536, 3536]);
  add('one', { displayName: 'One' }, [1536, 1872]);
  add('squashed', v2('Squashed'), [1536, 3536]);
  add('sheetless', v2('Sheetless'), null);
  add('broken', '{');
  fs.writeFileSync(path.join(root, 'secret.webp'), sheet(1536, 2288));
  add('escape', { ...v2('Escape'), spritesheetPath: '../../../secret.webp' });
  const linked = add('linked', v2('Linked'), null);
  fs.symlinkSync(path.join(root, 'secret.webp'), path.join(linked, 'spritesheet.webp'));

  const errors = Object.fromEntries(library.importable().map((pet) => [pet.folder, pet.error]));
  assert.deepEqual(errors, {
    two: undefined,
    three: undefined,
    one: 'Sprite version 1 is not supported',
    squashed: 'The sprite sheet is not 1536×2288 WebP',
    sheetless: 'The sprite sheet is missing',
    broken: 'pet.json cannot be read',
    escape: 'The sprite sheet is outside the pet folder',
    linked: 'The sprite sheet is outside the pet folder',
  });
  assert.throws(() => library.import('one'), /not supported/);
  assert.throws(() => library.import('../two'), /no longer/);
  assert.equal(library.import('two'), 'custom:two');
  assert.equal(library.import('three'), 'custom:three');
  assert.deepEqual(library.list().map((pet) => pet.name), ['NusaShell robot', 'Three', 'Two']);
});

test('an imported pet outlives ChatGPT, is replaced only on request, and can be removed', (t) => {
  const { root, add, library } = scratch(t);
  add('fox', v2('Fox'));
  library.import('fox');
  add('fox', v2('New fox'));
  assert.equal(library.importable()[0].installed, true);
  assert.throws(() => library.import('fox'), /already imported/);
  assert.equal(library.find('custom:fox').name, 'Fox');
  library.import('fox', { replace: true });
  fs.rmSync(path.join(root, 'codex'), { recursive: true });
  assert.equal(library.find('custom:fox').name, 'New fox');
  assert.deepEqual(fs.readdirSync(library.dir), ['fox']);
  library.remove('custom:fox');
  assert.equal(library.list().length, 1);
  assert.throws(() => library.remove(BUILTIN_KEY), /cannot be removed/);
});

test("ChatGPT's older avatars import too, and lose to pets/ on the same name", (t) => {
  const { add, library } = scratch(t);
  const old = { parent: 'avatars', file: 'avatar.json' };
  add('cat', v2('Old cat'), undefined, old);
  add('cat', v2('Cat'));
  add('dog', v2('Dog'), undefined, old);
  assert.deepEqual(library.importable().map((pet) => pet.name), ['Cat', 'Dog']);
  library.import('dog');
  assert.equal(library.find('custom:dog').name, 'Dog');
});

test('every animation fits its sheet, and WebP sizes read from each header kind', () => {
  for (const animations of Object.values(ANIMATIONS)) {
    assert.deepEqual(Object.keys(animations).sort(), ['done', 'error', 'idle', 'run-left', 'run-right', 'thinking']);
    for (const { delays } of Object.values(animations)) assert.ok(delays.length <= 8);
  }
  assert.deepEqual(webpSize(sheet(1536, 3536)), { width: 1536, height: 3536 });
  assert.equal(webpSize(Buffer.from('not a picture, and long enough to try')), null);
});

// ---------- activity ----------

const frame = (state, turnId = 't1', payload = {}) => ({
  type: 'conversation.activity', conversationId: `c-${turnId}`, turnId, payload: { state, ...payload },
});

function activity(t) {
  t.mock.timers.enable({ apis: ['setTimeout', 'setInterval', 'Date'] });
  const seen = [];
  const pet = new PetActivity((view) => seen.push(view.title || view.animation));
  t.after(() => pet.reset());
  return { pet, seen, tick: (ms) => t.mock.timers.tick(ms) };
}

test('a turn makes the pet think, react, and rest', (t) => {
  const { pet, seen, tick } = activity(t);
  pet.receive(frame('opened'));
  assert.equal(pet.current.detail, PHRASES[0]);
  tick(5000);
  assert.equal(pet.current.detail, PHRASES[1]);
  pet.receive(frame('completed'));
  assert.equal(pet.current.animation, 'done');
  assert.equal(pet.current.conversationId, 'c-t1');
  tick(NOTICE_MS);
  assert.equal(pet.current.animation, 'idle');
  pet.receive(frame('opened', 't2'));
  pet.receive(frame('failed', 't2'));
  assert.equal(pet.current.animation, 'error');
  assert.deepEqual(seen, ['Thinking…', 'Thinking…', 'Done', 'idle', 'Thinking…', 'Needs attention']);
});

test('one thread finishing does not hide that another still works', (t) => {
  const { pet, tick } = activity(t);
  pet.receive(frame('opened', 't1'));
  pet.receive(frame('opened', 't2'));
  pet.receive(frame('completed', 't1'));
  assert.equal(pet.current.animation, 'done');
  tick(NOTICE_MS);
  assert.equal(pet.current.animation, 'thinking');
});

test('new work waits only until the reaction has been seen', (t) => {
  const { pet, tick } = activity(t);
  pet.receive(frame('opened', 't1'));
  pet.receive(frame('completed', 't1'));
  pet.receive(frame('opened', 't2'));
  assert.equal(pet.current.animation, 'done');
  tick(NOTICE_MIN_MS);
  assert.equal(pet.current.animation, 'thinking');
});

test('unattended turns, turns it never saw open, and a lost socket leave it at rest', (t) => {
  const { pet, seen } = activity(t);
  for (const origin of ['automation', 'event']) {
    pet.receive(frame('opened', origin, { origin }));
    pet.receive(frame('completed', origin, { origin }));
  }
  pet.receive(frame('completed', 'unseen'));
  pet.receive({ type: 'resource.changed', payload: { kind: 'ticket' } });
  assert.deepEqual(seen, []);
  pet.receive(frame('opened'));
  pet.reset();
  assert.equal(pet.current.animation, 'idle');
});

test('the activity socket carries the sign-in, resets on a drop, and reconnects', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const sockets = [];
  class FakeSocket extends EventTarget {
    constructor(url, options) { super(); Object.assign(this, { url: String(url), options }); sockets.push(this); }
    close() { this.closed = true; }
  }
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  const frames = [];
  let drops = 0;
  const stop = followActivity({
    url: new URL('http://127.0.0.1:10994/'),
    headers: async () => ({ Cookie: 'session=1' }),
    onFrame: (value) => frames.push(value),
    onDrop: () => { drops += 1; },
    WebSocketImpl: FakeSocket,
  });
  await settle();
  assert.equal(sockets[0].url, 'ws://127.0.0.1:10994/api/ws');
  assert.deepEqual(sockets[0].options.headers, { Origin: 'http://127.0.0.1:10994', Cookie: 'session=1' });
  sockets[0].dispatchEvent(Object.assign(new Event('message'), { data: '{"type":"x"}' }));
  sockets[0].dispatchEvent(Object.assign(new Event('message'), { data: 'not json' }));
  assert.deepEqual(frames, [{ type: 'x' }]);
  sockets[0].dispatchEvent(new Event('close'));
  assert.equal(drops, 1);
  t.mock.timers.tick(3000);
  await settle();
  assert.equal(sockets.length, 2);
  stop();
  assert.equal(sockets[1].closed, true);
  sockets[1].dispatchEvent(new Event('close'));
  assert.equal(drops, 1);
});

// ---------- geometry ----------

const area = { x: 0, y: 30, width: 1600, height: 970 };

test('the chat opens on the roomier side, level with the pet, and never off screen', () => {
  const size = { width: 376, height: 640 };
  const right = { ...PET_SIZE, ...homePosition(area) };
  assert.deepEqual(popupBounds(right, area, size), { x: right.x - 376, y: right.y + 300 - 640, ...size });
  assert.equal(popupBounds({ ...PET_SIZE, x: 10, y: 600 }, area, size).x, 250);
  assert.equal(popupBounds({ ...PET_SIZE, x: 10, y: 40 }, area, size).y, area.y);
  assert.deepEqual(popupBounds({ ...PET_SIZE, x: 0, y: 0 }, { x: 0, y: 0, width: 300, height: 400 }, size),
    { x: 0, y: 0, width: 300, height: 400 });
});

test('a pet dropped over an edge comes back whole', () => {
  assert.deepEqual(keepInside({ ...PET_SIZE, x: -90, y: 2000 }, area), { ...PET_SIZE, x: 0, y: 700 });
});

test('the gaze runs clockwise from up, and rests when the cursor is on the pet or far away', () => {
  const center = { x: 500, y: 500 };
  const at = (x, y) => gazeHeading(center, { x: 500 + x, y: 500 + y });
  assert.deepEqual([at(0, -100), at(100, -100), at(100, 0), at(0, 100), at(-100, 0), at(-10, -100)], [0, 2, 4, 8, 12, 0]);
  assert.deepEqual([at(5, 5), at(0, -900)], [-1, -1]);
});

test('the pet runs on Windows, macOS, and an X11 display', () => {
  const x11 = { DISPLAY: ':1', XDG_SESSION_TYPE: 'x11' };
  const wayland = { DISPLAY: ':0', WAYLAND_DISPLAY: 'wayland-0', XDG_SESSION_TYPE: 'wayland' };
  assert.equal(petsSupported({ platform: 'linux', env: x11 }), true);
  assert.equal(petsSupported({ platform: 'linux', env: wayland }), false);
  assert.equal(petsSupported({ platform: 'linux', env: wayland, ozonePlatform: 'x11' }), true);
  assert.equal(petsSupported({ platform: 'linux', env: {} }), false);
  assert.equal(petsSupported({ platform: 'win32', env: {} }), true);
  assert.equal(petsSupported({ platform: 'darwin', env: {} }), true);
});

test("insideOutline is the pet's clickable area", () => {
  const rects = [{ x: 10, y: 20, width: 30, height: 4 }];
  const on = (x, y) => insideOutline(rects, { x, y });
  assert.equal(on(10, 20), true);
  assert.equal(on(39, 23), true);
  assert.equal(on(40, 20), false);
  assert.equal(on(10, 24), false);
  assert.equal(on(9, 20), false);
  assert.equal(insideOutline([], { x: 10, y: 20 }), false);
});

// ---------- companion ----------

// A Companion on a fake Electron: enough of the window, screen, session,
// and app surface for show() and the click-through poll, recording the
// calls the platform branches make. coreURL points at a dead port so the
// activity socket fails fast; hide() at the end leaves nothing open.
function companionFixture(t, platform) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pets-companion-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.mkdirSync(path.join(root, 'data'), { recursive: true });
  const workArea = { x: 0, y: 0, width: 1600, height: 1000 };
  const cursor = { x: 0, y: 0 };
  const windows = [];
  class FakeWindow {
    constructor(options) {
      Object.assign(this, { options, x: options.x, y: options.y });
      this.ipcHandlers = {};
      this.ignoreCalls = [];
      this.shapeCalls = [];
      this.webContents = {
        setWindowOpenHandler() {},
        on() {},
        send() {},
        ipc: { on: (channel, handler) => { this.ipcHandlers[channel] = handler; } },
      };
      windows.push(this);
    }
    setAlwaysOnTop() {}
    setVisibleOnAllWorkspaces() {}
    setIgnoreMouseEvents(value) { this.ignoreCalls.push(value); }
    setShape(rects) { this.shapeCalls.push(rects); }
    getBounds() { return { x: this.x, y: this.y, width: this.options.width, height: this.options.height }; }
    setBounds(bounds) { this.x = bounds.x; this.y = bounds.y; }
    getPosition() { return [this.x, this.y]; }
    showInactive() {}
    isVisible() { return true; }
    isDestroyed() { return false; }
    isMinimized() { return false; }
    restore() {}
    focus() {}
    hide() {}
    destroy() {}
    loadFile() { return Promise.resolve(); }
    loadURL() { return Promise.resolve(); }
    on() {}
  }
  const electron = {
    app: { focus() {} },
    BrowserWindow: FakeWindow,
    Menu: { buildFromTemplate: () => ({ popup() {} }) },
    screen: {
      getPrimaryDisplay: () => ({ workArea }),
      getDisplayNearestPoint: () => ({ workArea }),
      getDisplayMatching: () => ({ workArea }),
      getCursorScreenPoint: () => ({ ...cursor }),
      on() {},
      off() {},
    },
    session: { defaultSession: { cookies: { get: async () => [] } } },
  };
  const companion = new Companion({
    electron,
    coreURL: new URL('http://127.0.0.1:1/'),
    dataDir: path.join(root, 'data'),
    codexHome: path.join(root, 'codex'),
    openMain: () => {},
    webPreferences: {},
    onChange: () => {},
    platform,
  });
  t.after(() => companion.hide());
  return { companion, cursor, windows };
}

test('on macOS the pet polls the cursor and switches click-through itself', (t) => {
  const { companion, cursor, windows } = companionFixture(t, 'darwin');
  companion.setEnabled(true);
  const win = windows[0];
  assert.equal(win.options.type, 'panel');
  assert.equal(win.options.acceptFirstMouse, true);
  assert.equal(win.ignoreCalls.at(-1), true);

  const rects = [{ x: 0, y: 0, width: 100, height: 100 }];
  win.ipcHandlers['pet:shape']({}, rects);
  assert.equal(companion.outline, rects);
  const at = (x, y) => { const b = win.getBounds(); cursor.x = b.x + x; cursor.y = b.y + y; };

  at(50, 50);
  companion.touch();
  assert.equal(win.ignoreCalls.at(-1), false);
  at(200, 250);
  companion.touch();
  assert.equal(win.ignoreCalls.at(-1), true);

  const calls = win.ignoreCalls.length;
  companion.touch();
  companion.touch();
  assert.equal(win.ignoreCalls.length, calls);

  at(50, 50);
  companion.touch();
  assert.equal(win.ignoreCalls.at(-1), false);
  win.ipcHandlers['pet:drag']({}, { x: 20, y: 20 });
  at(900, 900);
  const duringDrag = win.ignoreCalls.length;
  companion.touch();
  assert.equal(win.ignoreCalls.length, duringDrag);
  assert.equal(win.ignoreCalls.at(-1), false);
  win.ipcHandlers['pet:drag']({}, null);

  companion.hide();
  assert.equal(win.shapeCalls.length, 0);
});

test('on Windows and Linux the window keeps its shape instead', (t) => {
  for (const platform of ['win32', 'linux']) {
    const { companion, windows } = companionFixture(t, platform);
    companion.setEnabled(true);
    const win = windows.at(-1);
    const rects = [{ x: 0, y: 0, width: 100, height: 100 }];
    win.ipcHandlers['pet:shape']({}, rects);
    assert.deepEqual(win.shapeCalls, [rects]);
    assert.equal(win.ignoreCalls.length, 0);
    assert.equal('type' in win.options, false);
    assert.equal('acceptFirstMouse' in win.options, false);
    companion.hide();
  }
});
