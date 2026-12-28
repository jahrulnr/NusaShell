// The composer's drawn draft blocks: a layer behind the textarea draws
// code boxes and quotes while the draft stays plain Markdown. These tests
// drive the field the way typing does — beforeinput events — and read what
// lands in the room's draft.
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

const native = (name) => ({ name, description: `${name} the room`, hint: '', source: 'native', enabled: true, reason: '' });
const CATALOG = { data: [native('compact')] };

const providerSel = {
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm1' },
};

before(() => {
  mockApi({
    'GET /api/commands': CATALOG,
    'GET /api/references': { items: [], truncated: false },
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
  r.catalog = { status: 'ready', items: CATALOG.data };
  Object.assign(r, providerSel, patch);
  return r;
};

const editor = (host) => host.querySelector('textarea[aria-label="Message"]');
const layer = (host) => host.querySelector('.composer-marks');

const type = async (host, r, text, caret = text.length) => {
  r.draft = text;
  emit();
  await sleep(20);
  const el = editor(host);
  el.value = text;
  el.setSelectionRange(caret, caret);
  el.click();
  await sleep(20);
  return el;
};

// beforeinput drives the field the way a keystroke does: the composer
// records the selection, draftEdit answers the block-edge edit, and
// applyEdit writes it — the fallback path in the shim, execCommand in a
// browser.
const beforeinput = (el, inputType, data = null, mods = {}) => {
  // Preact registers the prop under its literal name, "BeforeInput".
  const ev = new Ev('BeforeInput', { bubbles: true, cancelable: true, inputType, data, ...mods });
  el.dispatchEvent(ev);
  return ev;
};

test('B1 an ordinary draft draws no layer', async () => {
  const r = savedRoom('c_b1');
  const host = await mount(r);
  try {
    await type(host, r, 'just a message');
    assert.equal(layer(host), null, 'a marks layer rendered for a plain draft');
    assert.equal(editor(host).getAttribute('class').includes('composer-marked'), false);
  } finally { unmount(host); }
});

test('B2 a fenced draft draws the layer and marks the field', async () => {
  const r = savedRoom('c_b2');
  const host = await mount(r);
  try {
    await type(host, r, '```js\ncode\n```\n');
    const marks = layer(host);
    assert.ok(marks, 'no marks layer for a fenced draft');
    assert.ok(marks.getAttribute('aria-hidden') === 'true');
    assert.ok(host.querySelector('.draft-code'), 'no code box drawn');
    assert.ok(host.querySelector('.draft-info'), 'the language label is missing');
    const cls = editor(host).getAttribute('class') || '';
    assert.ok(cls.split(/\s+/).includes('composer-marked'), 'the field is not marked while the layer draws');
  } finally { unmount(host); }
});

test('B3 a quote draft draws the bar', async () => {
  const r = savedRoom('c_b3');
  const host = await mount(r);
  try {
    await type(host, r, '> quoted\n');
    assert.ok(layer(host), 'no marks layer for a quote');
    assert.ok(host.querySelector('.draft-quote'), 'no quote bar drawn');
  } finally { unmount(host); }
});

test('B4 typing the third backtick writes the closed block', async () => {
  const r = savedRoom('c_b4');
  const host = await mount(r);
  try {
    const el = await type(host, r, '``', 2);
    const ev = beforeinput(el, 'insertText', '`');
    assert.equal(ev.defaultPrevented, true, 'the fence completion was not consumed');
    await sleep(20);
    assert.equal(r.draft, '```\n\n```\n', `the draft is ${JSON.stringify(r.draft)}`);
    assert.ok(layer(host), 'the closed block did not draw');
    assert.ok(host.querySelector('.draft-hint'), 'the language hint is missing');
  } finally { unmount(host); }
});

test('B5 references before and after a block edit survive', async () => {
  const r = savedRoom('c_b5', {
    refs: [
      { kind: 'conversation', id: 'c_a', label: '@wolf', start: 0, end: 5 },
      { kind: 'conversation', id: 'c_b', label: '@cat', start: 9, end: 13 },
    ],
  });
  const host = await mount(r);
  try {
    // '@wolf\n``\n@cat' — caret after the two ticks.
    const el = await type(host, r, '@wolf\n``\n@cat', 8);
    beforeinput(el, 'insertText', '`');
    await sleep(20);
    assert.equal(r.draft, '@wolf\n```\n\n```\n@cat');
    assert.equal(r.refs.length, 2, `references lost: ${JSON.stringify(r.refs)}`);
    assert.equal(r.draft.slice(r.refs[0].start, r.refs[0].end), '@wolf');
    assert.equal(r.draft.slice(r.refs[1].start, r.refs[1].end), '@cat');
  } finally { unmount(host); }
});

test('B9 the execCommand path keeps references the nested input moved', async () => {
  const r = savedRoom('c_b9', {
    refs: [{ kind: 'conversation', id: 'c_b', label: '@cat', start: 3, end: 7 }],
  });
  const host = await mount(r);
  // Chrome's execCommand writes the insertion into the field and fires a
  // bubbling input event synchronously; applyEdit then reports the same
  // text itself. The stub does both, in that order.
  const prev = doc.execCommand;
  doc.execCommand = (cmd, _ui, text) => {
    const el = doc.activeElement;
    if (!el || typeof el.setSelectionRange !== 'function') return false;
    const s = el.selectionStart, e = el.selectionEnd;
    const ins = cmd === 'insertText' ? String(text ?? '') : '';
    el.value = el.value.slice(0, s) + ins + el.value.slice(e);
    const at = s + ins.length;
    el.setSelectionRange(at, at);
    el.dispatchEvent(new Ev('input', { bubbles: true }));
    return true;
  };
  try {
    // '``\n@cat' — the reference sits after the edit point.
    const el = await type(host, r, '``\n@cat', 2);
    beforeinput(el, 'insertText', '`');
    await sleep(20);
    assert.equal(r.draft, '```\n\n```\n@cat');
    assert.equal(r.refs.length, 1, `references lost: ${JSON.stringify(r.refs)}`);
    assert.equal(r.refs[0].start, 9, `reference at ${r.refs[0].start}, want 9`);
    assert.equal(r.draft.slice(r.refs[0].start, r.refs[0].end), '@cat');
  } finally {
    doc.execCommand = prev;
    unmount(host);
  }
});

test('B6 Enter on an empty quote line ends the quote', async () => {
  const r = savedRoom('c_b6');
  const host = await mount(r);
  try {
    const el = await type(host, r, '> a\n> ', 6);
    const ev = beforeinput(el, 'insertLineBreak');
    assert.equal(ev.defaultPrevented, true);
    await sleep(20);
    assert.equal(r.draft, '> a\n\n', `the draft is ${JSON.stringify(r.draft)}`);
  } finally { unmount(host); }
});

test('B7 an IME composition is never a block edit', async () => {
  const r = savedRoom('c_b7');
  const host = await mount(r);
  try {
    const el = await type(host, r, '``', 2);
    const ev = beforeinput(el, 'insertText', '`', { isComposing: true });
    assert.equal(ev.defaultPrevented, false, 'a composing event was consumed');
    await sleep(20);
    assert.equal(r.draft, '``', 'the draft changed under composition');
  } finally { unmount(host); }
});

test('B8 Ctrl+Enter still sends a blocked draft', async () => {
  const r = savedRoom('c_b8');
  const host = await mount(r);
  try {
    const el = await type(host, r, '```\ncode\n```\n');
    assert.ok(layer(host), 'no layer for the fenced draft');
    const ev = new Ev('keydown', { bubbles: true, ctrlKey: true });
    ev.key = 'Enter';
    el.dispatchEvent(ev);
    assert.equal(ev.defaultPrevented, true, 'Ctrl+Enter was not consumed');
    await sleep(30);
    assert.equal(sentTurns().length, 1, 'no turn.send went out');
    assert.equal(sentTurns()[0].payload.content, '```\ncode\n```');
  } finally { unmount(host); }
});
