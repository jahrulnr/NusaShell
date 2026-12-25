// #295: Enter is the textarea's own newline — bare and Shift+Enter never
// cancel or submit, even with the reference picker open or a native command
// on the first line. Ctrl/⌘+Enter is the primary button's path (steer, run,
// or send); queue is the menu's own action. IME keys are never consumed.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { mockApi, sleep, calls, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Composer } = await import('../components/composer.js');
const chat = await import('../lib/chat.js');
const { room } = chat;
const { state, emit } = await import('../lib/store.js');

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');
const sentSteers = () => ws.sent.filter((c) => c.type === 'turn.steer');
const inputPosts = () => calls.filter((c) => c.method === 'POST' && /\/inputs$/.test(c.url));
const commandPosts = () => calls.filter((c) => c.method === 'POST' && c.url.endsWith('/commands'));

const native = (name) => ({ name, description: `${name} the room`, hint: '', source: 'native', enabled: true, reason: '' });
const CATALOG = { data: [native('compact'), native('clear'), native('fork')] };

const providerSel = {
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm1' },
};

before(() => {
  mockApi({
    'GET /api/commands': CATALOG,
    'GET /api/references': { items: [], truncated: false },
    'POST /api/conversations/': (call) => call.url.endsWith('/commands')
      ? { command: 'compact', conversation: { id: 'c_kb', title: 'Thread', providerId: 'p', modelId: 'm' } }
      : [201, { data: { inputId: 'in_q', position: 1 } }],
  });
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.convs.items = [];
  state.projects.items = [];
  calls.length = 0;
  ws.sent.length = 0;
});

const mount = async (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(50);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const savedRoom = (key, patch = {}) => {
  const r = room(key);
  r.id = key;
  r.draft = 'hello';
  r.catalog = { status: 'ready', items: CATALOG.data };
  Object.assign(r, providerSel, patch);
  return r;
};

const editor = (host) => host.querySelector('textarea[aria-label="Message"]');
// The shim's selector parser has no #id form; the attribute spelling works.
const menu = (host) => host.querySelector('[id="reference-menu"]');

// type puts text in the draft the way typing does, then parks the caret at
// the end so a "@"/"/" trigger opens the picker on the next render. The
// caret lands through the same trackCaret a click runs.
const type = async (host, r, text, caret = text.length) => {
  r.draft = text;
  emit();
  await sleep(20);
  const el = editor(host);
  el.setSelectionRange(caret, caret);
  el.click();
  await sleep(20);
  return el;
};

const key = (el, k, mods = {}) => {
  const ev = new Ev('keydown', { bubbles: true });
  ev.key = k;
  Object.assign(ev, mods);
  el.dispatchEvent(ev);
  return ev;
};

const noWires = () => {
  assert.equal(sentTurns().length, 0, 'a turn.send went out');
  assert.equal(sentSteers().length, 0, 'a turn.steer went out');
  assert.equal(inputPosts().length, 0, 'a queue POST went out');
  assert.equal(commandPosts().length, 0, 'a command POST went out');
};

test('K1 bare Enter and Shift+Enter insert a newline: not canceled, nothing sent', async () => {
  const r = savedRoom('c_k1');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hello');
    for (const mods of [{}, { shiftKey: true }]) {
      const ev = key(el, 'Enter', mods);
      assert.equal(ev.defaultPrevented, false, `Enter ${JSON.stringify(mods)} was canceled`);
      assert.equal(r.draft, 'hello', 'the draft was spent or rewritten');
    }
    noWires();
  } finally { unmount(host); }
});

test('K2 plain Enter with the picker open neither picks nor sends', async () => {
  state.convs.items = [{ id: 'c_other', label: 'wolf', title: 'Other room' }];
  const r = savedRoom('c_k2');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hi @wol');
    assert.ok(menu(host), 'the reference picker did not open');
    const ev = key(el, 'Enter');
    assert.equal(ev.defaultPrevented, false, 'Enter was canceled with the picker open');
    assert.equal(r.draft, 'hi @wol', 'the draft changed — a pick or a send happened');
    assert.ok(menu(host), 'the picker closed without a pick');
    noWires();
  } finally { unmount(host); }
});

test('K3 Ctrl+Enter sends the primary path; the draft keeps its newline', async () => {
  const r = savedRoom('c_k3');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'line one\nline two');
    const ev = key(el, 'Enter', { ctrlKey: true });
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(20);
    assert.equal(sentTurns().length, 1, 'no turn.send went out');
    assert.equal(sentTurns()[0].payload.content, 'line one\nline two', 'the multiline draft did not survive intact');
    assert.equal(sentTurns()[0].conversationId, 'c_k3');
    assert.equal(r.draft, '', 'a spent draft stayed in the box');
  } finally { unmount(host); }
});

test('K4 Ctrl+Enter with the picker open sends and dismisses without picking', async () => {
  state.convs.items = [{ id: 'c_other', label: 'wolf', title: 'Other room' }];
  const r = savedRoom('c_k4');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hi @wol');
    assert.ok(menu(host), 'the reference picker did not open');
    const ev = key(el, 'Enter', { ctrlKey: true });
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(20);
    assert.equal(sentTurns().length, 1, 'no turn.send went out');
    assert.equal(sentTurns()[0].payload.content, 'hi @wol', 'the draft sent something else');
    assert.equal(r.refs.length, 0, 'a reference was picked by the shortcut');
    assert.ok(!menu(host), 'the picker stayed open after Ctrl+Enter');
    assert.equal(r.draft, '', 'a spent draft stayed in the box');
  } finally { unmount(host); }
});

test('K5 Tab still picks the highlighted reference while the picker is open', async () => {
  state.convs.items = [{ id: 'c_other', label: 'wolf', title: 'Other room' }];
  const r = savedRoom('c_k5');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hi @wol');
    assert.ok(menu(host), 'the reference picker did not open');
    const ev = key(el, 'Tab');
    assert.equal(ev.defaultPrevented, true, 'Tab was not consumed by the picker');
    await sleep(20);
    assert.equal(r.draft, 'hi @wolf ', `the pick wrote "${r.draft}"`);
    assert.equal(r.refs.length, 1, 'the picked reference was not recorded');
    assert.equal(r.refs[0].id, 'c_other');
    noWires();
  } finally { unmount(host); }
});

test('K6 bare Enter on a native command line runs nothing and sends nothing', async () => {
  const r = savedRoom('c_k6', { draft: '/compact' });
  const host = await mount(r);
  try {
    const el = await type(host, r, '/compact');
    const ev = key(el, 'Enter');
    assert.equal(ev.defaultPrevented, false, 'Enter was canceled on a command line');
    await sleep(30);
    assert.equal(commandPosts().length, 0, 'the command ran on bare Enter');
    noWires();
    assert.equal(r.draft, '/compact', 'the command draft was spent');
  } finally { unmount(host); }
});

test('K7 Ctrl+Enter on /compact runs the command — no turn, no queue', async () => {
  const r = savedRoom('c_k7', { draft: '/compact' });
  const host = await mount(r);
  try {
    const el = await type(host, r, '/compact');
    const ev = key(el, 'Enter', { ctrlKey: true });
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(40);
    assert.equal(commandPosts().length, 1, 'the command did not run');
    assert.equal(commandPosts()[0].body.name, 'compact');
    assert.equal(sentTurns().length, 0, 'a turn.send went out for a command');
    assert.equal(inputPosts().length, 0, 'the command queued instead of running');
    assert.equal(r.draft, '', 'the command draft stayed in the box');
  } finally { unmount(host); }
});

test('K8 Ctrl/⌘+Enter steers a steerable turn — never queues', async () => {
  for (const mod of ['ctrlKey', 'metaKey']) {
    calls.length = 0;
    ws.sent.length = 0;
    const r = savedRoom(`c_k8_${mod}`, {
      draft: 'follow up',
      live: { turnId: 't1', kind: 'send', terminal: false, steerable: true },
    });
    const host = await mount(r);
    try {
      const el = await type(host, r, 'follow up');
      const ev = key(el, 'Enter', { [mod]: true });
      assert.equal(ev.defaultPrevented, true, `${mod}+Enter was not consumed`);
      await sleep(30);
      assert.equal(sentSteers().length, 1, `${mod}+Enter did not steer`);
      assert.equal(inputPosts().length, 0, `${mod}+Enter queued instead of steering`);
      assert.equal(sentTurns().length, 0, `${mod}+Enter sent a turn`);
    } finally { unmount(host); }
  }
});

test('K8b Alt+Enter is no longer a shortcut: not consumed, draft kept', async () => {
  const r = savedRoom('c_k8b', {
    draft: 'hello',
    live: { turnId: 't1', kind: 'send', terminal: false, steerable: true },
  });
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hello');
    const ev = key(el, 'Enter', { altKey: true });
    assert.equal(ev.defaultPrevented, false, 'Alt+Enter was consumed');
    await sleep(20);
    assert.equal(sentSteers().length, 0);
    assert.equal(inputPosts().length, 0);
    assert.equal(r.draft, 'hello');
  } finally { unmount(host); }
});

test('K9 a native command under Ctrl/⌘+Enter executes, it does not queue', async () => {
  const r = savedRoom('c_k9', { draft: '/compact' });
  const host = await mount(r);
  try {
    const el = await type(host, r, '/compact');
    const ev = key(el, 'Enter', { ctrlKey: true });
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(40);
    assert.equal(commandPosts().length, 1, 'the command did not run');
    assert.equal(inputPosts().length, 0, 'the command queued as a message');
    assert.equal(sentTurns().length, 0);
  } finally { unmount(host); }
});

test('K10 mixed chords are not shortcuts: nothing canceled, nothing sent', async () => {
  const r = savedRoom('c_k10');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hello');
    for (const mods of [
      { altKey: true, ctrlKey: true },
      { altKey: true, metaKey: true },
      { altKey: true, shiftKey: true },
      { ctrlKey: true, shiftKey: true },
      { ctrlKey: true, altKey: true, shiftKey: true },
    ]) {
      const ev = key(el, 'Enter', mods);
      assert.equal(ev.defaultPrevented, false, `mixed chord ${JSON.stringify(mods)} was consumed`);
    }
    assert.equal(r.draft, 'hello');
    noWires();
  } finally { unmount(host); }
});

test('K11 IME keys are never consumed: isComposing and Safari 229', async () => {
  const r = savedRoom('c_k11');
  const host = await mount(r);
  try {
    const el = await type(host, r, 'hello');
    for (const mods of [{ isComposing: true }, { keyCode: 229 }, { altKey: true, isComposing: true }, { ctrlKey: true, keyCode: 229 }]) {
      const ev = key(el, 'Enter', mods);
      assert.equal(ev.defaultPrevented, false, `IME key ${JSON.stringify(mods)} was consumed`);
    }
    assert.equal(r.draft, 'hello');
    noWires();
  } finally { unmount(host); }
});

test('K12 the affordances name the new chord: hint, title, shortcuts, menu Kbd', async () => {
  const r = savedRoom('c_k12');
  const host = await mount(r);
  try {
    const el = editor(host);
    assert.equal(el.getAttribute('enterkeyhint'), 'enter', 'the software keyboard lost its hint');
    const send = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Send');
    assert.ok(send, 'the primary button is missing');
    assert.equal(send.getAttribute('title'), 'Send (Ctrl+Enter)', 'the button title does not name Ctrl+Enter');
    assert.equal(send.getAttribute('aria-keyshortcuts'), 'Control+Enter Meta+Enter', 'aria-keyshortcuts missing');
  } finally { unmount(host); }

  const live = savedRoom('c_k12s', { live: { turnId: 't1', kind: 'send', terminal: false, steerable: true } });
  const host2 = await mount(live);
  try {
    [...host2.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'More send options').click();
    await sleep(30);
    const dialog = [...doc.querySelectorAll('[role="dialog"]')].find((d) => (d.textContent || '').includes('Steer this turn'));
    assert.ok(dialog, 'the send-options menu did not open');
    const kbd = [...dialog.querySelectorAll('kbd')].map((n) => n.textContent.trim()).filter(Boolean);
    assert.ok(kbd.includes('↵') && kbd.length === 2, `the steer row does not hint Ctrl+↵: ${kbd}`);
  } finally { unmount(host2); }
});

test('K13 Ctrl+Enter steers a declared turn — the primary path end to end', async () => {
  const r = savedRoom('c_k13', {
    draft: 'steer words',
    live: { turnId: 't1', kind: 'send', terminal: false, steerable: true },
  });
  const host = await mount(r);
  try {
    const el = await type(host, r, 'steer words');
    const ev = key(el, 'Enter', { ctrlKey: true });
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(20);
    assert.equal(sentSteers().length, 1, 'no turn.steer went out');
    assert.equal(sentSteers()[0].turnId, 't1');
    assert.equal(sentSteers()[0].payload.content, 'steer words');
    assert.equal(sentTurns().length, 0);
    assert.equal(inputPosts().length, 0);
  } finally { unmount(host); }
});
