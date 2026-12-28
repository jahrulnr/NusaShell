// A user line that is not the owner's names its sender in the transcript:
// automation, board, a bare relay, and a fusion handoff. The owner's own
// line has no head, and a foreign line has no Edit.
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

beforeEach(() => {
  state.rooms = {};
  state.deleting = [];
});

const show = async (id, messages, info = { runtime: 'harness', projectId: 'p1' }) => {
  const r = chat.room(id);
  Object.assign(r, {
    messages, info, infoStatus: 'ready', queue: [], hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  await until(() => host.querySelector('.msg-with-actions'), 'the user message did not render');
  return { host, r };
};

const editOf = (host) => [...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Edit and regenerate');

test('an automation prompt names the automation and has no Edit', async () => {
  const { host } = await show('c_auto', [{
    id: 'u1', role: 'user', userType: 'dispatch', content: 'run the watch',
    dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' },
  }]);
  try {
    const head = host.querySelector('[data-sender-head]');
    assert.ok(head, 'the automation head is missing');
    assert.match(head.textContent, /Automation/);
    assert.match(head.textContent, /WEC CVE watch/);
    assert.equal(head.getAttribute('href'), '#/settings/automations/au_1');
    assert.equal(editOf(host), false);
  } finally { unmount(host); }
});

test('a board prompt assigned by the owner names the ticket', async () => {
  const { host } = await show('c_board', [{
    id: 'u1', role: 'user', userType: 'dispatch', content: 'do the ticket',
    dispatch: { source: 'board', ref: '448', name: 'Sender heads', projectId: 'p1', by: { kind: 'owner' } },
  }]);
  try {
    const head = host.querySelector('[data-sender-head]');
    assert.match(head.textContent, /Board/);
    assert.match(head.textContent, /#448/);
    assert.match(head.textContent, /Sender heads/);
    assert.match(head.textContent, /Assigned by you/);
    assert.equal(editOf(host), false);
  } finally { unmount(host); }
});

test('a board prompt assigned by a thread names that thread', async () => {
  const { host } = await show('c_board2', [{
    id: 'u1', role: 'user', userType: 'dispatch', content: 'do the ticket',
    dispatch: { source: 'board', ref: '448', name: 'Sender heads', projectId: 'p1', by: { kind: 'thread', name: 'hornet', id: 'c_h' } },
  }]);
  try {
    assert.match(host.querySelector('[data-sender-head]').textContent, /Assigned by @hornet/);
  } finally { unmount(host); }
});

test('a bare relay names Another thread', async () => {
  const { host } = await show('c_bare', [{ id: 'u1', role: 'user', userType: 'relay', content: 'older words' }]);
  try {
    const head = host.querySelector('[data-sender-head]');
    assert.ok(head);
    assert.match(head.textContent, /Another thread/);
    assert.equal(editOf(host), false);
  } finally { unmount(host); }
});

test('a handoff with a lead id opens that lead', async () => {
  const { host } = await show('c_side', [{
    id: 'u1', role: 'user', userType: 'relay', content: 'brief',
    handoff: { kind: 'update', id: 'c_lead', label: 'dragonfly' },
  }], { runtime: 'harness', sidekickOf: 'c_other' });
  try {
    const head = host.querySelector('[data-sender-head]');
    assert.match(head.textContent, /Fusion lead/);
    assert.match(head.textContent, /Update from the lead/);
    assert.match(head.textContent, /@dragonfly/);
    assert.equal(head.getAttribute('href'), '#/c/c_lead');
  } finally { unmount(host); }
});

test('a handoff without a lead id opens the room lead', async () => {
  const { host } = await show('c_side2', [{
    id: 'u1', role: 'user', userType: 'relay', content: 'brief',
    handoff: { kind: 'next' },
  }], { runtime: 'harness', sidekickOf: 'c_lead' });
  try {
    assert.equal(host.querySelector('[data-sender-head]').getAttribute('href'), '#/c/c_lead');
  } finally { unmount(host); }
});

test('the owner line has no sender head and keeps Edit', async () => {
  const { host } = await show('c_own', [{ id: 'u1', role: 'user', content: 'hello there', editable: true }]);
  try {
    assert.equal(host.querySelector('[data-sender-head]'), null);
    assert.equal(editOf(host), true);
  } finally { unmount(host); }
});

test('copying a foreign line copies the body alone', async () => {
  const writes = [];
  Object.defineProperty(globalThis.navigator, 'clipboard', {
    configurable: true,
    value: { writeText: async (t) => { writes.push(t); } },
  });
  const { host } = await show('c_copy', [{
    id: 'u1', role: 'user', userType: 'dispatch', content: 'run the watch',
    dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' },
  }]);
  try {
    [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Copy message').click();
    await until(() => writes.length === 1, 'the copy never reached the clipboard');
    assert.equal(writes[0], 'run the watch');
  } finally { unmount(host); }
});

test('the ticket head opens the room board pane', async () => {
  const { host, r } = await show('c_ticket', [{
    id: 'u1', role: 'user', userType: 'dispatch', content: 'do the ticket',
    dispatch: { source: 'board', ref: '448', name: 'Sender heads', projectId: 'p1', by: { kind: 'owner' } },
  }]);
  try {
    const head = host.querySelector('[data-sender-head]');
    assert.equal(head.tagName, 'BUTTON');
    head.click();
    assert.equal(r.pane, 'board');
    assert.equal(r.paneLast, 'board');
    assert.equal(r.boardOpen?.ref, '448');
  } finally { unmount(host); }
});
