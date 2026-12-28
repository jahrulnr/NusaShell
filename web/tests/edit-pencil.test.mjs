// The Edit pencil is the server's answer, not a guess: only a line the wire
// marks editable offers Edit, a busy room offers none, and the text alone
// never decides it. A studio room's Regenerate follows the same field.
import { sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const scroller = () => ({ current: doc.createElement('div') });
const button = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const pencil = (host) => [...host.querySelectorAll('button')]
  .some((b) => b.getAttribute('aria-label') === 'Edit and regenerate');

beforeEach(() => {
  state.rooms = {};
  state.deleting = [];
});

const show = async (id, messages, info = { runtime: 'harness' }) => {
  const r = chat.room(id);
  Object.assign(r, { messages, info, infoStatus: 'ready', queue: [], hist: { items: [], more: false } });
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller()} />`);
  await until(() => host.querySelector('.msg-with-actions'), 'the user message did not render');
  return { host, r };
};

test('a stored owner message the server marks editable offers the pencil', async () => {
  const { host } = await show('c_own', [{ id: 'u1', role: 'user', content: 'typed here', editable: true }]);
  try {
    assert.equal(pencil(host), true, 'the editable owner line offered no Edit');
  } finally { unmount(host); }
});

test('a channel line, a relay, and a dispatch offer no pencil', async () => {
  const cases = [
    ['c_chat_guest', {
      id: 'u1', role: 'user', userType: 'origin', content: 'ship it',
      chat: { channel: 'whatsapp', sender: 'Ana', owner: false, quote: '', lost: 0 },
    }],
    ['c_chat_own', {
      id: 'u1', role: 'user', userType: 'origin', content: 'ship it',
      chat: { channel: 'telegram', sender: '', owner: true, quote: '', lost: 0 },
    }],
    ['c_relay', {
      id: 'u1', role: 'user', userType: 'relay', content: 'another thread said so',
      relay: { id: 'c_other', label: 'otter', title: 'Planner' },
    }],
    ['c_dispatch', {
      id: 'u1', role: 'user', userType: 'dispatch', content: 'run the watch',
      dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' },
    }],
  ];
  for (const [id, msg] of cases) {
    const { host } = await show(id, [msg]);
    try {
      assert.equal(pencil(host), false, `${id} offered an Edit the server would refuse`);
    } finally { unmount(host); }
  }
});

test('the pencil hides while the room is busy and returns when the turn settles', async () => {
  const { host, r } = await show('c_busy', [{ id: 'u1', role: 'user', content: 'typed here', editable: true }]);
  const paint = async () => {
    render(html`<${Transcript} room=${r} scroller=${scroller()} />`, host);
    await sleep(20);
  };
  try {
    assert.equal(pencil(host), true);
    r.pendingOpen = { requestId: 'req-1', kind: 'send', text: 'typed here' };
    await paint();
    assert.equal(pencil(host), false, 'a busy room still offered Edit');
    r.pendingOpen = null;
    await paint();
    assert.equal(pencil(host), true, 'the pencil did not come back once the turn settled');
  } finally { unmount(host); }
});

test('an owner message that starts with a relay head keeps its pencil', async () => {
  const head = '[From thread @raven Audit (c_4TCLFPOTI7LSWB4FYSYZWY4V5N)]\n'
    + '[Your answer here does not reach that thread. Use the send tool.]\n\nhere is the file';
  const { host } = await show('c_headtext', [{ id: 'u1', role: 'user', content: head, editable: true }]);
  try {
    assert.equal(pencil(host), true, 'the text decided instead of the field');
  } finally { unmount(host); }
});

const studioRoom = (id, editable) => {
  const r = chat.room(id);
  Object.assign(r, {
    messages: [
      { id: 'u1', role: 'user', content: 'draw a lighthouse', ...(editable ? { editable: true } : {}) },
      { id: 'a1', role: 'assistant', content: 'here it is', media: [] },
    ],
    info: { runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1', lifecycle: 'idle' },
    queue: [],
    hist: { items: [], more: false },
  });
  return r;
};

test('a studio room offers Regenerate only when its last prompt is editable', async () => {
  const yes = studioRoom('c_st_yes', true);
  const hostYes = mount(html`<${Transcript} room=${yes} scroller=${scroller()} />`);
  try {
    await until(() => button(hostYes, 'Regenerate'), 'the editable studio prompt offered no Regenerate');
  } finally { unmount(hostYes); }

  const no = studioRoom('c_st_no', false);
  const hostNo = mount(html`<${Transcript} room=${no} scroller=${scroller()} />`);
  try {
    await sleep(40);
    assert.equal(button(hostNo, 'Regenerate'), undefined, 'a prompt the server did not mark editable offered Regenerate');
  } finally { unmount(hostNo); }
});
