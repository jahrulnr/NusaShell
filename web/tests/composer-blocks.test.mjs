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
const { setDrag } = await import('../lib/dnd.js');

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

// A DataTransfer as a drop sees it: the dragstart writes, the drop reads.
class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; this.dropEffect = 'none'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}
// The composer's drop box — the rounded card holding the field and the chips.
const dropBox = (host) => {
  let box = editor(host);
  while (box && !(box.getAttribute?.('class') || '').includes('rounded-2xl')) box = box.parentNode;
  return box;
};
// dragDrop carries one candidate plus the rest of its selection, the way a
// Files pane drag of several selected rows arrives.
const dragDrop = (host, candidate, also = []) => {
  const dt = new FakeTransfer();
  setDrag({ dataTransfer: dt }, candidate, also);
  const over = new Ev('DragOver', { bubbles: true });
  over.dataTransfer = dt;
  dropBox(host).dispatchEvent(over);
  const drop = new Ev('Drop', { bubbles: true });
  drop.dataTransfer = dt;
  dropBox(host).dispatchEvent(drop);
  return { over, drop };
};
const droppedFiles = (host, dt) => {
  const drop = new Ev('Drop', { bubbles: true });
  drop.dataTransfer = dt;
  dropBox(host).dispatchEvent(drop);
  return drop;
};

test('C3 a drop of several selections lands each reference in order at the caret', async () => {
  const r = savedRoom('c_multi');
  const host = await mount(r);
  try {
    await type(host, r, 'lihat dong', 6);
    const file = (i) => ({ kind: 'file', id: `/w/${i}.txt`, name: `${i}.txt`, detail: `${i}.txt` });
    dragDrop(host, file('a'), [file('b'), file('c')]);
    await sleep(20);
    assert.equal(r.draft, 'lihat ./a.txt ./b.txt ./c.txt dong');
    assert.deepEqual(r.refs.map((x) => [x.label, x.start, x.end]), [
      ['./a.txt', 6, 13],
      ['./b.txt', 14, 21],
      ['./c.txt', 22, 29],
    ]);
    for (const ref of r.refs) assert.equal(r.draft.slice(ref.start, ref.end), ref.label, 'a selection points at other text');
    assert.deepEqual(r.refs.map((x) => x.id), ['/w/a.txt', '/w/b.txt', '/w/c.txt']);
  } finally { unmount(host); }
});

test('C4 a drop past the cap inserts nothing and says how to drop more', async () => {
  const r = savedRoom('c_cap');
  const host = await mount(r);
  try {
    await type(host, r, 'lihat dong', 6);
    const file = (i) => ({ kind: 'file', id: `/w/f${i}.txt`, name: `f${i}.txt`, detail: `f${i}.txt` });
    // The dragged row plus twenty more: one past the cap.
    dragDrop(host, file(0), Array.from({ length: 20 }, (_, i) => file(i + 1)));
    await sleep(20);
    assert.equal(r.draft, 'lihat dong', 'the capped drop changed the draft');
    assert.deepEqual(r.refs, [], 'the capped drop wrote selections');
    assert.equal(state.toasts.at(-1)?.message, 'Drop at most 20 items at once. For more, drop their folder.');
    assert.equal(state.toasts.at(-1)?.kind, 'info');
  } finally { unmount(host); }
});

test('C5 a drop holding a folder and a file attaches the file and says why the folder stayed', async () => {
  mockApi({
    'GET /api/commands': CATALOG,
    'GET /api/references': { items: [], truncated: false },
    'POST /api/uploads': { upload: { id: 'up_1', mediaType: 'text/plain', name: 'x.txt', size: 3 } },
  });
  const r = savedRoom('c_osdir');
  const host = await mount(r);
  try {
    await type(host, r, 'see');
    const file = new File(['abc'], 'x.txt', { type: 'text/plain' });
    // The browser lists a folder as an entry with no file behind it.
    const dt = {
      types: ['Files'],
      items: [
        { kind: 'file', webkitGetAsEntry: () => ({ isDirectory: true }), getAsFile: () => null },
        { kind: 'file', webkitGetAsEntry: () => ({ isDirectory: false }), getAsFile: () => file },
      ],
      files: [],
    };
    droppedFiles(host, dt);
    await sleep(30);
    assert.equal(state.toasts.at(-1)?.message, "Folders can't be uploaded. Drop the files inside instead.");
    assert.equal(state.toasts.at(-1)?.kind, 'info');
    assert.equal(r.files.length, 1, 'the file beside the folder did not attach');
    assert.equal(r.files[0].name, 'x.txt');
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/uploads').length, 1, 'the file did not upload');
  } finally { unmount(host); }
});

// The chip's close button takes the label out of the text with the chip, in
// one edit through applyEdit — the browser's execCommand path and the shim's
// plain one, with the nested input event execCommand fires in between.
test('C1 the chip close button removes the label from the draft and the chip', async () => {
  const text = 'ke ./src/app.js ya';
  const ref = { kind: 'file', id: '/w/src/app.js', label: './src/app.js', start: 3, end: 15 };
  // The same stub B9 drives: the browser writes the selection away and fires
  // its input event synchronously, before applyEdit reports the text itself.
  const execCommand = (cmd, _ui, data) => {
    const el = doc.activeElement;
    if (!el || typeof el.setSelectionRange !== 'function') return false;
    const s = el.selectionStart, e = el.selectionEnd;
    const ins = cmd === 'insertText' ? String(data ?? '') : '';
    el.value = el.value.slice(0, s) + ins + el.value.slice(e);
    el.setSelectionRange(s + ins.length, s + ins.length);
    el.dispatchEvent(new Ev('input', { bubbles: true }));
    return true;
  };
  for (const browser of [false, true]) {
    const r = savedRoom('c_chip_' + (browser ? 'exec' : 'plain'), { draft: text, refs: [ref] });
    const host = await mount(r);
    const prev = doc.execCommand;
    if (browser) doc.execCommand = execCommand;
    try {
      const el = await type(host, r, text, 15);
      const close = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Remove ./src/app.js');
      assert.ok(close, `the chip close button is missing (execCommand: ${browser})`);
      assert.equal(close.getAttribute('title'), 'Remove from the message');
      close.click();
      await sleep(20);
      assert.equal(r.draft, 'ke ya', `the label stayed in the draft: ${JSON.stringify(r.draft)}`);
      assert.equal(r.refs.length, 0, 'the chip stayed');
      assert.equal(host.textContent.includes('./src/app.js'), false, 'the chip is still drawn');
      assert.equal(el.value, 'ke ya', 'the field still shows the label');
      assert.equal(el.selectionStart, 3, 'the caret did not land where the label was');
    } finally {
      doc.execCommand = prev;
      unmount(host);
    }
  }
});

// A reference broken by a keystroke is kept in this page; typing the label
// whole again gives the chip back.
test('C2 a broken reference comes back when the label reads whole again', async () => {
  const label = 'Claude Duet - Claude';
  const text = 'ke ' + label;
  const r = savedRoom('c_relink', {
    draft: text,
    refs: [{ kind: 'browser_tab', id: 't1', label, start: 3, end: 23, url: 'https://a.test/' }],
  });
  const host = await mount(r);
  // A keystroke the shim cannot type for us: beforeinput records the caret,
  // then the input event carries the text the field now holds.
  const stroke = (el, inputType, next, caret) => {
    beforeinput(el, inputType);
    el.value = next;
    el.setSelectionRange(caret, caret);
    el.dispatchEvent(new Ev('input', { bubbles: true }));
  };
  try {
    const el = await type(host, r, text, 23);
    stroke(el, 'deleteContentBackward', 'ke Claude Duet - Claud', 22);
    await sleep(20);
    assert.equal(r.draft, 'ke Claude Duet - Claud');
    assert.equal(r.refs.length, 0, 'the broken label kept its selection');
    assert.equal(r.lostRefs.length, 1, 'the broken selection was not kept in the page');
    assert.equal(host.textContent.includes('Remove ' + label), false, 'the broken chip is still drawn');
    stroke(editor(host), 'insertText', text, 23);
    await sleep(20);
    assert.equal(r.draft, text);
    assert.equal(r.refs.length, 1, 'the chip did not come back');
    assert.deepEqual([r.refs[0].start, r.refs[0].end], [3, 23]);
    assert.equal(r.draft.slice(r.refs[0].start, r.refs[0].end), label);
    assert.equal(r.lostRefs.length, 0, 'the relinked selection stayed lost');
    assert.ok([...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Remove ' + label), 'the chip row did not draw it');
  } finally { unmount(host); }
});
