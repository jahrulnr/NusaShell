// #188 chapter 2b: the composer control row around the thread-settings
// chip — one popover trigger instead of the picker row, the ContextBar
// percentage on desktop, the five-target phone rule, the dictation
// takeover, the capped stacks, and the #175 measure guard.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { mockApi, sleep, calls, fireEvent } from './env.mjs';
import { before, test } from 'node:test';
import assert from 'node:assert/strict';

// The composer registers its measure on a ResizeObserver and a window
// resize listener; the double needs the observer to exist for either.
class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Composer } = await import('../components/composer.js');
const { room } = await import('../lib/chat.js');

// The DOM double applies no CSS, so "below sm" is read off the classes the
// row carries: a phone-hidden control has `hidden` plus an `sm:` display
// class. Counting targets means counting the row's buttons that do not
// carry the bare `hidden` marker — exactly what the media query would show.
const visibleTargets = (row) => [...row.querySelectorAll('button')]
  .filter((b) => !(b.getAttribute('class') || '').split(/\s+/).includes('hidden'));

// A MediaRecorder the dictation path can drive: start() answers a data
// chunk so the stop path sees audio, stop() reports through onstop.
class FakeMediaRecorder {
  static instances = [];
  constructor(stream) {
    this.stream = stream;
    this.state = 'inactive';
    this.mimeType = 'audio/webm';
    this.ondataavailable = null;
    this.onstop = null;
    this.stopped = false;
    FakeMediaRecorder.instances.push(this);
  }
  start() { this.state = 'recording'; this.ondataavailable?.({ data: new Blob(['mic']) }); }
  stop() {
    if (this.state !== 'recording') return;
    this.state = 'inactive';
    this.stopped = true;
    setTimeout(() => this.onstop?.(), 0);
  }
}

before(() => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: { transcription: { provider: 'or', model: 'stt-1' } } },
    // The transcription answer never lands, so a test can hold the
    // 'transcribing' phase still while it looks at the row.
    'POST /api/transcriptions': () => new Promise(() => {}),
  });
  Object.defineProperty(globalThis.navigator, 'mediaDevices', {
    value: { getUserMedia: async () => ({ getTracks: () => [{ stop() {} }] }) },
    configurable: true,
  });
  globalThis.MediaRecorder = FakeMediaRecorder;
});

const mount = async (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(40);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const rowOf = (host) => {
  const primary = [...host.querySelectorAll('button')].find((b) => ['Send', 'Steer', 'Add to queue'].includes(b.getAttribute('aria-label')));
  return primary ? primary.parentNode.parentNode : null;
};
const button = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label);
const chipButton = (host) => [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').startsWith('Thread settings'));
const capped = (root) => [...root.querySelectorAll('div')].filter((d) => {
  const c = d.getAttribute('class') || '';
  return c.includes('max-h-[20vh]') && c.includes('sm:max-h-[30vh]');
});

const chatRoom = (key, patch = {}) => {
  const r = room(key);
  r.id = r.key;
  r.draft = 'hello';
  // These rooms never fetch their detail, so the tray's roster read would
  // 404 and draw its error row — seed the read as answered-empty instead.
  r.execSessions = { status: 'ready', items: [], error: '', stopping: {}, stopErrors: {} };
  Object.assign(r, patch);
  return r;
};

const providerSel = {
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm1' },
};

// startDictation clicks the mic and waits for the recording pill — the
// settings check and getUserMedia are both async hops.
const startDictation = async (host) => {
  const mic = button(host, 'Dictate');
  assert.ok(mic, 'the dictate button is not in the row');
  mic.click();
  for (let i = 0; i < 30 && !button(host, 'Discard the recording'); i++) await sleep(10);
  assert.ok(button(host, 'Discard the recording'), 'the recording pill never appeared');
};

test('R1 desktop row: chip and ContextBar, no picker buttons', async () => {
  const r = chatRoom('c_row_r1', { ...providerSel, ctx: { estimate: 50_000, total: 200_000 } });
  const host = await mount(r);
  try {
    const row = rowOf(host);
    assert.ok(row, 'the control row is not found');
    // The shim splits selectors on whitespace, so a quoted value with a
    // space never matches — find the chip by its label prefix instead.
    const chip = [...row.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').startsWith('Thread settings'));
    assert.ok(chip, 'the thread-settings chip is missing');
    assert.equal(chip.getAttribute('aria-haspopup'), 'dialog');
    const bar = [...row.querySelectorAll('[role="img"]')]
      .find((el) => /context used|Context not reported/.test(el.getAttribute('aria-label') || ''));
    assert.ok(bar, 'the ContextBar is missing');
    assert.ok(bar.textContent.includes('25%'), 'the bar does not carry the percentage');
    const labels = [...row.querySelectorAll('button')].map((b) => b.getAttribute('aria-label') || '');
    assert.ok(!labels.some((l) => l.startsWith('Persona:')), 'a persona button is still in the row');
    assert.ok(!labels.includes('Composer options'), 'the sliders toggle is still in the row');
    assert.equal(row.querySelectorAll('button[aria-haspopup="dialog"]').length, 1, 'a second popover trigger is in the row');
  } finally { unmount(host); }
});

test('R2 phone target count: at most five controls below sm', async () => {
  const r = chatRoom('c_row_r2', providerSel);
  const host = await mount(r);
  try {
    const row = rowOf(host);
    const targets = visibleTargets(row);
    // Idle and not steerable: attach, chip, dictate, Send — four targets.
    assert.equal(targets.length, 4, `expected 4 phone targets, found ${targets.length}`);
    assert.ok(targets.length <= 5, 'the phone row exceeds five targets');
    const labels = targets.map((b) => b.getAttribute('aria-label'));
    for (const want of ['Attach files', 'Dictate', 'Send']) assert.ok(labels.includes(want), `missing ${want}`);
    assert.ok(labels.some((l) => l.startsWith('Thread settings')), 'the chip is not a target');
    // Item D: the phone targets are 40px, back to 32px from sm up.
    assert.ok(button(host, 'Attach files').getAttribute('class').includes('size-10'), 'attach lost its phone size');
    assert.ok(button(host, 'Dictate').getAttribute('class').includes('size-10'), 'dictate lost its phone size');
    assert.ok(button(host, 'Send').getAttribute('class').includes('h-10'), 'send lost its phone size');
  } finally { unmount(host); }
});

test('R3 steering below sm hides dictate and keeps five targets', async () => {
  const r = chatRoom('c_row_r3', { ...providerSel, live: { turnId: 't1', kind: 'send', terminal: false, steerable: true } });
  const host = await mount(r);
  try {
    const row = rowOf(host);
    const dictate = button(host, 'Dictate');
    assert.ok(dictate, 'the dictate control is not rendered while steering');
    const cls = dictate.getAttribute('class') || '';
    assert.ok(cls.split(/\s+/).includes('hidden'), 'dictate is not hidden below sm while steering');
    assert.ok(cls.includes('sm:inline-flex'), 'dictate has no sm display class to return with');
    assert.ok(button(host, 'More send options'), 'the steer chevron is missing');
    const targets = visibleTargets(row);
    assert.equal(targets.length, 5, `steering row shows ${targets.length} phone targets, expected 5`);
    assert.ok(targets.length <= 5);
  } finally { unmount(host); }
});

test('R4 dictation takeover while recording', async () => {
  const r = chatRoom('c_row_r4', { ...providerSel, ctx: { estimate: 50_000, total: 200_000 } });
  const host = await mount(r);
  try {
    await startDictation(host);
    assert.equal(chipButton(host), undefined, 'the chip stayed during recording');
    assert.equal(host.querySelector('[role="img"]'), null, 'the ContextBar stayed during recording');
    assert.equal(button(host, 'Attach files'), undefined, 'attach stayed during recording');
    assert.ok(button(host, 'Discard the recording'), 'the discard button is missing');
    assert.ok(button(host, 'Stop and transcribe'), 'the stop-transcribe button is missing');
    assert.ok(button(host, 'Send'), 'Send left the takeover row');
  } finally { unmount(host); }
});

test('R5 dictation takeover while transcribing', async () => {
  const r = chatRoom('c_row_r5', { ...providerSel, ctx: { estimate: 50_000, total: 200_000 } });
  const host = await mount(r);
  try {
    await startDictation(host);
    button(host, 'Stop and transcribe').click();
    for (let i = 0; i < 30 && !host.querySelector('[aria-label="Transcribing"]'); i++) await sleep(10);
    const pill = host.querySelector('[aria-label="Transcribing"]');
    assert.ok(pill, 'the transcribing pill never appeared');
    assert.equal(pill.getAttribute('role'), 'status');
    assert.equal(chipButton(host), undefined, 'the chip stayed during transcribing');
    assert.equal(host.querySelector('[role="img"]'), null, 'the ContextBar stayed during transcribing');
    assert.equal(button(host, 'Attach files'), undefined, 'attach stayed during transcribing');
    assert.ok(button(host, 'Send'), 'Send left the takeover row');
  } finally { unmount(host); }
});

test('R6 Tray and the in-box stack carry the height caps only with content', async () => {
  const empty = chatRoom('c_row_r6_empty', providerSel);
  let host = await mount(empty);
  try {
    assert.equal(host.querySelector('[data-tray]'), null, 'an empty tray rendered');
    assert.equal(capped(host).length, 0, 'an empty composer drew scroll wrappers');
  } finally { unmount(host); }

  const full = chatRoom('c_row_r6_full', {
    ...providerSel,
    steers: [{ inputId: 's1', text: 'steer this', state: 'pending' }],
    files: [{ key: 'f1', name: 'file.txt', size: 4, status: 'ready' }],
  });
  host = await mount(full);
  try {
    const tray = host.querySelector('[data-tray]');
    assert.ok(tray, 'the tray did not render its steer row');
    assert.ok((tray.getAttribute('class') || '').includes('max-h-[20vh]'), 'the tray lost its phone cap');
    assert.ok((tray.getAttribute('class') || '').includes('sm:max-h-[30vh]'), 'the tray lost its desktop cap');
    assert.ok(tray.querySelector('.overflow-y-auto')?.querySelector('[data-tray-row="steer"]'), 'the tray rows lost their scroll box');
    const wrappers = capped(host);
    assert.equal(wrappers.length, 2, `expected tray + stack wrappers, found ${wrappers.length}`);
  } finally { unmount(host); }
});

test('R7 resizeDraft writes nothing when the computed height is unchanged', async () => {
  const prevHeight = globalThis.innerHeight;
  globalThis.innerHeight = 500;
  const r = chatRoom('c_row_r7', providerSel);
  const host = await mount(r);
  try {
    const editor = host.querySelector('textarea[aria-label="Message"]');
    const mirror = host.querySelector('textarea.composer-measure');
    assert.ok(editor && mirror, 'the editor and its measure mirror both render');
    Object.defineProperty(mirror, 'scrollHeight', { get: () => 100, configurable: true });
    const writes = [];
    let height = editor.style.height;
    Object.defineProperty(editor.style, 'height', {
      configurable: true,
      get: () => height,
      set: (v) => { writes.push(v); height = v; },
    });
    // The window-resize path runs the same measure; the first pass lands
    // the stubbed 100px, the second computes the same value and must not
    // touch style.height again.
    fireEvent('resize');
    await sleep(20);
    assert.deepEqual(writes, ['100px'], 'the first measure did not write the new height');
    fireEvent('resize');
    await sleep(20);
    assert.deepEqual(writes, ['100px'], 'an unchanged computed height wrote style.height again');
  } finally {
    globalThis.innerHeight = prevHeight;
    unmount(host);
  }
});

test('R8 Escape during recording discards it', async () => {
  const r = chatRoom('c_row_r8', providerSel);
  const host = await mount(r);
  try {
    await startDictation(host);
    const beforeCalls = calls.length;
    const recorder = FakeMediaRecorder.instances.at(-1);
    const ta = host.querySelector('textarea[aria-label="Message"]');
    const esc = new Ev('keydown', { bubbles: true });
    esc.key = 'Escape';
    ta.dispatchEvent(esc);
    for (let i = 0; i < 30 && button(host, 'Discard the recording'); i++) await sleep(10);
    assert.equal(button(host, 'Discard the recording'), undefined, 'the recording pill stayed after Escape');
    assert.equal(recorder.stopped, true, 'the recorder was not stopped');
    assert.equal(calls.slice(beforeCalls).filter((c) => c.url.includes('/api/transcriptions')).length, 0, 'a discarded recording was transcribed');
    assert.equal(r.draft, 'hello', 'the draft changed during discard');
  } finally { unmount(host); }
});

// #188 ch.2d: while the turn can be steered the phone row has no dictate
// button, so the paperclip becomes the menu that carries it.
const steeringRoom = (key) => chatRoom(key, {
  ...providerSel,
  live: { turnId: 't1', kind: 'send', terminal: false, steerable: true },
});
// The shim's selector engine takes one simple selector per compound part,
// so the menu is found by reading the label off each dialog.
const attachMenu = () => [...doc.querySelectorAll('[role="dialog"]')]
  .find((d) => d.getAttribute('aria-label') === 'Attach menu');
const menuItem = (menu, text) => [...menu.querySelectorAll('button')].find((b) => b.textContent.trim() === text);

test('P1 steering makes the paperclip an attach menu; idle keeps the direct click', async () => {
  const r = steeringRoom('c_p1');
  const host = await mount(r);
  try {
    const input = host.querySelector('input[type="file"]');
    let fileClicks = 0;
    input.click = () => { fileClicks++; };
    const clip = button(host, 'Attach files');
    assert.ok(clip, 'the paperclip is missing while steering');
    assert.equal(clip.getAttribute('aria-label'), 'Attach files', 'the paperclip label changed');
    clip.click();
    await sleep(40);
    const menu = attachMenu();
    assert.ok(menu, 'the attach menu did not open');
    assert.ok(menuItem(menu, 'Attach files'), 'the Attach files item is missing');
    assert.ok(menuItem(menu, 'Dictate'), 'the Dictate item is missing');
    menuItem(menu, 'Attach files').click();
    await sleep(40);
    assert.equal(fileClicks, 1, 'Attach files did not click the file input');
    assert.ok(!attachMenu(), 'the menu stayed open after a pick');
  } finally { unmount(host); }

  const idle = chatRoom('c_p1_idle', providerSel);
  const host2 = await mount(idle);
  try {
    const input = host2.querySelector('input[type="file"]');
    let fileClicks = 0;
    input.click = () => { fileClicks++; };
    button(host2, 'Attach files').click();
    await sleep(40);
    assert.equal(fileClicks, 1, 'the idle paperclip did not click the file input');
    assert.ok(!attachMenu(), 'a menu opened while not steering');
  } finally { unmount(host2); }
});

test('P2 the Dictate item starts dictation once and closes; absent without a recorder', async () => {
  const r = steeringRoom('c_p2');
  const host = await mount(r);
  try {
    const before = FakeMediaRecorder.instances.length;
    button(host, 'Attach files').click();
    await sleep(40);
    const menu = attachMenu();
    assert.ok(menu, 'the attach menu did not open');
    const dictate = menuItem(menu, 'Dictate');
    assert.ok(dictate, 'the Dictate item is missing');
    dictate.click();
    for (let i = 0; i < 30 && !button(host, 'Discard the recording'); i++) await sleep(10);
    assert.ok(button(host, 'Discard the recording'), 'the recording pill never appeared');
    assert.equal(FakeMediaRecorder.instances.length - before, 1, 'voice.start did not run exactly once');
    assert.ok(!attachMenu(), 'the menu stayed open after Dictate');
  } finally { unmount(host); }

  const MR = globalThis.MediaRecorder;
  globalThis.MediaRecorder = undefined;
  const noRec = steeringRoom('c_p2_nr');
  const host2 = await mount(noRec);
  try {
    button(host2, 'Attach files').click();
    await sleep(40);
    const menu = attachMenu();
    assert.ok(menu, 'the attach menu did not open without a recorder');
    assert.ok(menuItem(menu, 'Attach files'), 'Attach files is missing without a recorder');
    assert.equal(menuItem(menu, 'Dictate'), undefined, 'Dictate rendered without a recorder');
  } finally {
    globalThis.MediaRecorder = MR;
    unmount(host2);
  }
});

test('P3 below sm while steering the row keeps five targets and the menu carries dictate', async () => {
  const r = steeringRoom('c_p3');
  const host = await mount(r);
  try {
    const row = rowOf(host);
    const dictate = button(host, 'Dictate');
    assert.ok(dictate, 'the dictate control is not rendered while steering');
    assert.ok((dictate.getAttribute('class') || '').split(/\s+/).includes('hidden'), 'dictate is not hidden below sm while steering');
    const targets = visibleTargets(row);
    assert.equal(targets.length, 5, `steering row shows ${targets.length} phone targets, expected 5`);
    assert.ok(targets.length <= 5, 'the phone row exceeds five targets');
    // The phone path to dictation is the paperclip menu.
    button(host, 'Attach files').click();
    await sleep(40);
    const menu = attachMenu();
    assert.ok(menu, 'the attach menu did not open');
    assert.ok(menuItem(menu, 'Dictate'), 'the menu has no Dictate item');
  } finally { unmount(host); }
});
