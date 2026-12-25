'use strict';

// The desktop companion: the pet's own transparent window, the chat popup
// beside it, and the settings both keep. The pet window only draws; every
// decision is made here.
//
// Click-through is the window's shape. Outside setShape's rectangles the
// window does not exist for the pointer, so a click beside the pet lands on
// whatever is under it. setIgnoreMouseEvents(true, {forward: true}) is no
// substitute on X11: it swallows the presses it should pass on. macOS has no
// setShape, so there touch() switches setIgnoreMouseEvents as the cursor
// comes and goes.

const fs = require('node:fs');
const path = require('node:path');

const { PetActivity, followActivity } = require('./activity.cjs');
const { PET_SIZE, gazeHeading, homePosition, insideOutline, keepInside, popupBounds } = require('./geometry.cjs');
const { ANIMATIONS, BUILTIN_KEY, CELL, GAZE_ROW, PetLibrary } = require('./library.cjs');

const POPUP_SIZE = Object.freeze({ width: 376, height: 640 });
const POPUP_MIN = Object.freeze({ width: 340, height: 420 });
const GAZE_POLL_MS = 100;
const DRAG_POLL_MS = 16;
const TOUCH_POLL_MS = 30;
// Horizontal travel before a dragged pet turns the other way.
const TURN_PX = 16;

// petsSupported: the pet places itself on screen and cuts its own outline.
// Native Wayland gives a window neither, so Linux takes an X11 display.
function petsSupported({ platform = process.platform, env = process.env, ozonePlatform = '' } = {}) {
  if (platform === 'win32' || platform === 'darwin') return true;
  if (platform !== 'linux' || !env.DISPLAY) return false;
  if (ozonePlatform) return ozonePlatform === 'x11';
  return env.XDG_SESSION_TYPE !== 'wayland' && !env.WAYLAND_DISPLAY;
}

class Companion {
  constructor({ electron, coreURL, dataDir, codexHome, openMain, webPreferences, onChange, platform = process.platform }) {
    Object.assign(this, { electron, coreURL, openMain, webPreferences, onChange });
    this.mac = platform === 'darwin';
    this.settingsFile = path.join(dataDir, 'pet.json');
    this.settings = { enabled: false, pet: BUILTIN_KEY, position: null, popup: null };
    try {
      Object.assign(this.settings, JSON.parse(fs.readFileSync(this.settingsFile, 'utf8')));
    } catch (error) {
      if (error.code !== 'ENOENT') console.error('[nusashell] pet settings unreadable, using defaults:', error.message);
    }
    this.library = new PetLibrary({ dir: path.join(dataDir, 'pets'), codexHome });
    this.window = null;
    this.popup = null;
    this.activity = new PetActivity(() => this.pose());
    this.stopFollowing = null;
    this.gazeTimer = null;
    this.touchTimer = null;
    this.dragTimer = null;
    this.drag = null;
    this.heading = -1;
    this.outline = [];
    this.touchable = true;
    this.onDisplays = () => this.settle();
  }

  get enabled() { return this.settings.enabled; }

  start() {
    if (this.settings.enabled) this.show();
  }

  save(patch) {
    Object.assign(this.settings, patch);
    try {
      const staged = `${this.settingsFile}.${process.pid}.tmp`;
      fs.writeFileSync(staged, `${JSON.stringify(this.settings, null, 2)}\n`);
      fs.renameSync(staged, this.settingsFile);
    } catch (error) {
      console.error('[nusashell] pet settings not saved:', error.message);
    }
  }

  setEnabled(enabled) {
    if (enabled === this.settings.enabled) return;
    this.save({ enabled });
    if (enabled) this.show();
    else this.hide();
    this.onChange();
  }

  setPet(key) {
    const pet = this.library.find(key);
    if (pet.key !== key) throw new Error('That pet is not installed');
    this.save({ pet: key });
    this.dress();
    this.onChange();
  }

  importPet(folder, replace) {
    const key = this.library.import(folder, { replace });
    if (key === this.settings.pet) this.dress();
    this.onChange();
    return key;
  }

  removePet(key) {
    this.library.remove(key);
    if (key === this.settings.pet) this.save({ pet: BUILTIN_KEY });
    this.dress();
    this.onChange();
  }

  // ---------- the pet window ----------

  show() {
    const { BrowserWindow, screen } = this.electron;
    const area = this.settings.position
      ? screen.getDisplayNearestPoint(this.settings.position).workArea
      : screen.getPrimaryDisplay().workArea;
    const place = keepInside({ ...PET_SIZE, ...(this.settings.position ?? homePosition(area)) }, area);
    const win = new BrowserWindow({
      ...place,
      frame: false,
      transparent: true,
      resizable: false,
      focusable: false,
      skipTaskbar: true,
      hasShadow: false,
      // A panel takes a click without bringing the app forward.
      ...(this.mac ? { type: 'panel', acceptFirstMouse: true } : {}),
      show: false,
      title: 'NusaShell pet',
      webPreferences: {
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        backgroundThrottling: false,
        // Its own empty session: the pet page never shares the app's
        // cookies or its navigation policy.
        partition: 'nusashell-pet',
        preload: path.join(__dirname, 'pet-preload.cjs'),
      },
    });
    this.window = win;
    win.setAlwaysOnTop(true, 'floating');
    // Without skipTransformProcessType macOS takes the app out of the Dock.
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true, skipTransformProcessType: true });
    win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
    win.webContents.on('will-navigate', (event) => event.preventDefault());
    win.webContents.ipc.on('pet:ready', () => {
      this.dress();
      win.showInactive();
    });
    win.webContents.ipc.on('pet:shape', (_event, rects) => {
      if (!Array.isArray(rects) || rects.length === 0) return;
      if (this.mac) this.outline = rects;
      else win.setShape(rects);
    });
    win.webContents.ipc.on('pet:drag', (_event, grip) => {
      if (grip) this.startDrag(grip);
      else this.endDrag();
    });
    win.webContents.ipc.on('pet:click', () => this.togglePopup());
    win.webContents.ipc.on('pet:open', () => this.openMain());
    win.webContents.ipc.on('pet:menu', () => this.menu());
    win.on('closed', () => {
      if (this.window !== win) return;
      this.window = null;
      this.halt();
    });
    win.loadFile(path.join(__dirname, 'pet.html')).catch((error) => {
      console.error('[nusashell] pet window failed to load:', error.message);
    });
    this.gazeTimer = setInterval(() => this.gaze(), GAZE_POLL_MS);
    if (this.mac) {
      this.outline = [];
      this.touchable = true;
      this.touch();
      this.touchTimer = setInterval(() => this.touch(), TOUCH_POLL_MS);
    }
    screen.on('display-removed', this.onDisplays);
    screen.on('display-metrics-changed', this.onDisplays);
    this.stopFollowing = followActivity({
      url: this.coreURL,
      headers: () => this.cookieHeader(),
      onFrame: (frame) => this.activity.receive(frame),
      onDrop: () => this.activity.reset(),
    });
  }

  hide() {
    this.popup?.destroy();
    this.popup = null;
    this.window?.destroy();
    this.window = null;
    this.halt();
  }

  halt() {
    clearInterval(this.gazeTimer);
    clearInterval(this.touchTimer);
    clearInterval(this.dragTimer);
    this.drag = null;
    this.stopFollowing?.();
    this.stopFollowing = null;
    this.activity.reset();
    this.electron.screen.off('display-removed', this.onDisplays);
    this.electron.screen.off('display-metrics-changed', this.onDisplays);
  }

  // The Core may ask for a sign-in; the pet uses the one the app's own
  // window already has.
  async cookieHeader() {
    const cookies = await this.electron.session.defaultSession.cookies.get({ url: this.coreURL.toString() });
    if (cookies.length === 0) return {};
    return { Cookie: cookies.map(({ name, value }) => `${name}=${value}`).join('; ') };
  }

  dress() {
    if (!this.window) return;
    const pet = this.library.find(this.settings.pet);
    try {
      this.window.webContents.send('pet:dress', {
        sheet: fs.readFileSync(pet.sheet),
        animations: ANIMATIONS[pet.version],
        cell: CELL,
        gazeRow: GAZE_ROW,
      });
      this.pose();
    } catch (error) {
      console.error('[nusashell] pet sprite unreadable:', error.message);
    }
  }

  // pose sends what the pet shows now. A drag outranks the activity, and
  // only an idle pet looks around.
  pose() {
    if (!this.window) return;
    const { animation, title, detail } = this.activity.current;
    this.window.webContents.send('pet:pose', {
      animation: this.drag?.run || animation,
      heading: animation === 'idle' && !this.drag ? this.heading : -1,
      title,
      detail,
    });
  }

  gaze() {
    if (!this.window || this.drag || this.activity.current.animation !== 'idle') return;
    const { x, y, width, height } = this.window.getBounds();
    const center = { x: x + width / 2, y: y + height - CELL.height / 2 };
    const heading = gazeHeading(center, this.electron.screen.getCursorScreenPoint());
    if (heading === this.heading) return;
    this.heading = heading;
    this.pose();
  }

  // touch is click-through where setShape does not exist (macOS): the window
  // takes the mouse only while the cursor is on the outline. A drag keeps it.
  touch() {
    if (!this.window || this.drag) return;
    const { x, y } = this.window.getBounds();
    const cursor = this.electron.screen.getCursorScreenPoint();
    const touchable = insideOutline(this.outline, { x: cursor.x - x, y: cursor.y - y });
    if (touchable === this.touchable) return;
    this.touchable = touchable;
    this.window.setIgnoreMouseEvents(!touchable);
  }

  // startDrag keeps the spot the owner pressed (grip) under the cursor,
  // wherever the cursor has got to by the time this runs.
  startDrag(grip) {
    if (!this.window || this.drag) return;
    const { screen } = this.electron;
    const [x] = this.window.getPosition();
    this.drag = { dx: Math.round(grip.x), dy: Math.round(grip.y), turn: x + grip.x, run: '' };
    this.dragTimer = setInterval(() => {
      const at = screen.getCursorScreenPoint();
      // setBounds, not setPosition: a fixed-size window otherwise drifts
      // in size on a scaled display.
      this.window.setBounds({ ...PET_SIZE, x: at.x - this.drag.dx, y: at.y - this.drag.dy });
      const run = at.x > this.drag.turn ? 'run-right' : 'run-left';
      if (run === this.drag.run) this.drag.turn = at.x;
      else if (Math.abs(at.x - this.drag.turn) >= TURN_PX) {
        Object.assign(this.drag, { run, turn: at.x });
        this.pose();
      }
      this.placePopup();
    }, DRAG_POLL_MS);
  }

  endDrag() {
    if (!this.drag) return;
    clearInterval(this.dragTimer);
    this.drag = null;
    this.settle();
    const [x, y] = this.window.getPosition();
    this.save({ position: { x, y } });
    this.pose();
  }

  // settle puts the pet back on screen: dropped over an edge, or left
  // behind by a display that went away.
  settle() {
    if (!this.window || this.drag) return;
    const bounds = this.window.getBounds();
    const { workArea } = this.electron.screen.getDisplayMatching(bounds);
    this.window.setBounds(keepInside({ ...bounds, ...PET_SIZE }, workArea));
    this.placePopup();
  }

  menu() {
    const { Menu } = this.electron;
    Menu.buildFromTemplate([
      { label: 'Open NusaShell', click: () => this.openMain() },
      { label: 'Pet settings', click: () => this.openMain('#/settings/pet') },
      { type: 'separator' },
      { label: 'Hide pet', click: () => this.setEnabled(false) },
    ]).popup({ window: this.window });
  }

  // ---------- the chat popup ----------

  // togglePopup opens the thread the bubble speaks about, and otherwise
  // leaves the popup where the owner left it.
  togglePopup() {
    const { conversationId } = this.activity.current;
    if (this.popup?.isVisible()) {
      this.popup.hide();
      return;
    }
    if (!this.popup) this.createPopup(conversationId);
    else if (conversationId) this.loadThread(conversationId);
    this.placePopup();
    if (this.mac) this.electron.app.focus({ steal: true });
    this.popup.show();
    this.popup.focus();
  }

  createPopup(conversationId) {
    const { BrowserWindow } = this.electron;
    const popup = new BrowserWindow({
      ...(this.settings.popup ?? POPUP_SIZE),
      minWidth: POPUP_MIN.width,
      minHeight: POPUP_MIN.height,
      frame: false,
      skipTaskbar: true,
      show: false,
      backgroundColor: '#121512',
      title: 'NusaShell chat',
      webPreferences: this.webPreferences,
    });
    this.popup = popup;
    popup.setAlwaysOnTop(true, 'floating');
    // Closing it from the keyboard only puts it away; the draft stays.
    popup.on('close', (event) => {
      if (this.popup !== popup) return;
      event.preventDefault();
      popup.hide();
    });
    popup.on('resized', () => this.savePopupSize());
    popup.on('hide', () => this.savePopupSize());
    popup.on('closed', () => { if (this.popup === popup) this.popup = null; });
    this.loadThread(conversationId);
  }

  savePopupSize() {
    const { width, height } = this.popup?.getBounds() ?? POPUP_SIZE;
    const kept = this.settings.popup ?? POPUP_SIZE;
    if (width !== kept.width || height !== kept.height) this.save({ popup: { width, height } });
  }

  loadThread(conversationId) {
    const url = new URL(conversationId ? `#/c/${encodeURIComponent(conversationId)}` : '#/', this.coreURL);
    this.popup.loadURL(url.toString()).catch((error) => {
      console.error('[nusashell] pet chat failed to load:', error.message);
    });
  }

  placePopup() {
    if (!this.popup || !this.window) return;
    const pet = this.window.getBounds();
    const { workArea } = this.electron.screen.getDisplayMatching(pet);
    this.popup.setBounds(popupBounds(pet, workArea, this.settings.popup ?? POPUP_SIZE));
  }

  // ---------- the Settings page ----------

  // handle answers the web client's Settings → Pet page.
  handle(action, arg = {}) {
    switch (action) {
      case 'list': {
        const row = ({ key, folder, name, description, builtin, installed, error }) => (
          { key, folder, name, description, builtin, installed, error });
        return {
          enabled: this.settings.enabled,
          pet: this.library.find(this.settings.pet).key,
          pets: this.library.list().map(row),
          importable: this.library.importable().map(row),
        };
      }
      case 'enable': return this.setEnabled(arg.enabled === true);
      case 'choose': return this.setPet(arg.key);
      case 'import': return this.importPet(arg.folder, arg.replace === true);
      case 'remove': return this.removePet(arg.key);
      case 'sheet': {
        const pet = arg.folder
          ? this.library.importable().find((item) => item.folder === arg.folder)
          : this.library.list().find((item) => item.key === arg.key);
        return pet?.sheet ? fs.readFileSync(pet.sheet) : null;
      }
      default: throw new Error('invalid_pet_action');
    }
  }
}

module.exports = { Companion, petsSupported };
