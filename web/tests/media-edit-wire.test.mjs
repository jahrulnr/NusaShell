// The turn.edit / turn.resume wire contract: what Retry, Regenerate, and an
// edit save actually put on the socket — the whole message body for an
// edit (text, references, kept file attachments, new uploads), the bare
// selection for a resume, and a studio room's retry routed through edit
// because the server refuses resume there.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, Ev, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

let ws;
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const button = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const edits = () => ws.sent.filter((c) => c.type === 'turn.edit');
const resumes = () => ws.sent.filter((c) => c.type === 'turn.resume');

const png = (name) => ({ mediaType: 'image/png', modality: 'image', uri: 'file:///' + name, name });

// A harness room whose last word is an unanswered prompt and a persisted
// failure — the state the failure card's Retry button answers.
const failedHarness = () => {
  const r = chat.room('c_hw');
  Object.assign(r, {
    messages: [{ id: 'u1', role: 'user', content: 'fix the cache', editable: true }],
    info: {
      runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'high',
      lifecycle: 'failed', failure: { status: 503, code: 'offline', message: 'upstream down' },
    },
    queue: [],
    hist: { items: [], more: false },
  });
  return r;
};

// A studio room holding one prompt with references, two file attachments,
// and an annotation screenshot at the tail — the stored shape an edit
// must keep straight. answered adds the reply a settled room carries.
const studioRoom = (answered = false) => {
  const r = chat.room('c_st');
  const prompt = {
    id: 'u1', role: 'user', content: 'draw a lighthouse', editable: true,
    references: [{ kind: 'file', id: '/p/ref.png', label: 'ref.png', start: 5, end: 12 }],
    attachments: [png('a.png'), png('b.png'), png('shot.png')],
    annotations: [{ marker: 1, screenshot: true, descriptor: { kind: 'page' } }],
  };
  const messages = answered
    ? [prompt, { id: 'a1', role: 'assistant', content: 'here it is', media: [] }]
    : [prompt];
  Object.assign(r, {
    messages,
    info: {
      runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1',
      studioParams: { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null },
      studioOptions: { endpoint: 'fast', options: { quality: 'high' }, providerOptions: {} },
      lifecycle: answered ? 'idle' : 'failed',
      failure: answered ? null : { status: 503, code: 'offline', message: 'upstream down' },
    },
    queue: [],
    hist: { items: [], more: false },
  });
  return r;
};

const scroller = () => ({ current: doc.createElement('div') });

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('a harness Retry sends turn.resume with only the picker selection', () => {
  const r = failedHarness();
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller()} />`);
  try {
    const retry = button(host, 'Retry');
    assert.ok(retry, 'the unanswered prompt did not offer Retry');
    retry.click();
  } finally { unmount(host); }
  assert.equal(resumes().length, 1);
  assert.equal(edits().length, 0);
  const payload = resumes()[0].payload;
  for (const key of Object.keys(payload)) {
    assert.ok(['providerId', 'modelId', 'effort', 'upstream', 'workspace'].includes(key), `resume payload carries ${key}`);
  }
  for (const key of ['content', 'messageId', 'references', 'uploads', 'keepAttachments', 'studio', 'studioParams', 'studioOptions', 'agentId']) {
    assert.equal(key in payload, false, `resume payload must not carry ${key}`);
  }
  assert.deepEqual([payload.providerId, payload.modelId, payload.effort], ['p', 'm', 'high']);
});

test('a studio Retry regenerates through turn.edit with the stored body', () => {
  const r = studioRoom();
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller()} />`);
  try {
    const retry = button(host, 'Retry');
    assert.ok(retry, 'the unanswered prompt did not offer Retry');
    retry.click();
  } finally { unmount(host); }
  assert.equal(resumes().length, 0, 'a studio room must never send turn.resume');
  assert.equal(edits().length, 1);
  const payload = edits()[0].payload;
  assert.equal(payload.messageId, 'u1');
  assert.equal(payload.content, 'draw a lighthouse');
  assert.deepEqual(payload.keepAttachments, [0, 1]);
  assert.deepEqual(payload.references, [{ kind: 'file', id: '/p/ref.png', label: 'ref.png', start: 5, end: 12 }]);
  assert.equal(payload.providerId, 'p');
  assert.equal(payload.modelId, 'img-1');
  assert.deepEqual(payload.studioParams, { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null });
  assert.deepEqual(payload.studioOptions, { endpoint: 'fast', options: { quality: 'high' }, providerOptions: {} });
  assert.equal('uploads' in payload, false);
});

test('a studio Regenerate sends the same stored body as Retry', () => {
  const r = studioRoom(true);
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller()} />`);
  try {
    const regenerate = button(host, 'Regenerate');
    assert.ok(regenerate, 'the settled studio room did not offer Regenerate');
    regenerate.click();
  } finally { unmount(host); }
  assert.equal(resumes().length, 0);
  assert.equal(edits().length, 1);
  const payload = edits()[0].payload;
  assert.equal(payload.messageId, 'u1');
  assert.equal(payload.content, 'draw a lighthouse');
  assert.deepEqual(payload.keepAttachments, [0, 1]);
  assert.deepEqual(payload.references, [{ kind: 'file', id: '/p/ref.png', label: 'ref.png', start: 5, end: 12 }]);
  assert.deepEqual(payload.studioParams, { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null });
  assert.deepEqual(payload.studioOptions, { endpoint: 'fast', options: { quality: 'high' }, providerOptions: {} });
});

test('editMessage keeps uploads and empty keeps honest on the wire', () => {
  const r = failedHarness();
  const msg = r.messages[0];

  r.pendingOpen = null;
  assert.equal(chat.editMessage(r, msg, { text: 'x', keep: [] }), true);
  let payload = edits().at(-1).payload;
  assert.deepEqual(payload.keepAttachments, []);
  assert.equal('uploads' in payload, false);
  assert.equal('references' in payload, false);

  r.pendingOpen = null;
  assert.equal(chat.editMessage(r, msg, { text: 'x', keep: [], uploads: ['u1'] }), true);
  payload = edits().at(-1).payload;
  assert.deepEqual(payload.uploads, ['u1']);
  assert.deepEqual(payload.keepAttachments, []);
});

test('editMessage refuses an empty body with nothing kept or uploaded', () => {
  const r = failedHarness();
  const msg = r.messages[0];
  const before = edits().length;
  assert.equal(chat.editMessage(r, msg, { text: '   ', keep: [], uploads: [] }), false);
  assert.equal(edits().length, before);
  assert.equal(r.pendingOpen, null);
  // A kept file is a body of its own — empty text still sends.
  assert.equal(chat.editMessage(r, msg, { text: '', keep: [0] }), true);
  assert.deepEqual(edits().at(-1).payload.keepAttachments, [0]);
  assert.equal(edits().at(-1).payload.content, '');
});

test('storedEditBody keeps every file index and never the screenshot tail', () => {
  const msg = {
    content: 'look at these',
    references: [{ kind: 'file', id: '/p/a.png', label: 'a.png', start: 0, end: 5 }],
    attachments: [png('a.png'), png('b.png'), png('shot1.png'), png('shot2.png')],
    annotations: [{ marker: 1, screenshot: true }, { marker: 2, screenshot: true }, { marker: 3 }],
  };
  const body = chat.storedEditBody(msg);
  assert.equal(body.text, 'look at these');
  assert.deepEqual(body.keep, [0, 1]);
  assert.equal(body.references, msg.references, 'references pass through as stored');
  assert.equal('uploads' in body, false);

  const noShots = chat.storedEditBody({ content: 'plain', attachments: [png('a.png')] });
  assert.deepEqual(noShots.keep, [0]);
  assert.equal('references' in noShots, false);
});

// A DataTransfer as a drop sees it: the dragstart writes, the drop reads.
class FakeTransfer {
  constructor() { this.store = new Map(); }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

test('a reference dropped on the edit sheet joins the body turn.edit carries', async () => {
  const { setDrag } = await import('../lib/dnd.js');
  const r = chat.room('c_esdrop');
  Object.assign(r, {
    messages: [{ id: 'u1', role: 'user', content: 'look at ', editable: true }],
    info: { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'high', lifecycle: 'idle' },
    queue: [],
    hist: { items: [], more: false },
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller()} />`);
  try {
    const edit = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Edit and regenerate');
    assert.ok(edit, 'the prompt offered no edit');
    edit.click();
    await sleep(10);
    const area = host.querySelector('textarea');
    assert.ok(area, 'the edit sheet did not open');
    // The sheet's card carries the drop handlers, not the field alone.
    let sheet = area;
    while (sheet && !(sheet.getAttribute?.('class') || '').includes('rounded-2xl')) sheet = sheet.parentNode;
    assert.ok(sheet, 'the edit sheet card did not render');

    area.setSelectionRange(8, 8);
    const dt = new FakeTransfer();
    setDrag({ dataTransfer: dt }, { kind: 'browser_tab', id: 't1', label: 'Alpha', url: 'https://x.test/' });
    const over = new Ev('DragOver', { bubbles: true });
    over.dataTransfer = dt;
    sheet.dispatchEvent(over);
    assert.equal(over.defaultPrevented, true, 'the edit sheet refused a dragged reference');
    const drop = new Ev('Drop', { bubbles: true });
    drop.dataTransfer = dt;
    sheet.dispatchEvent(drop);
    await sleep(10);
    // A controlled field's text: the property once written, else the attribute.
    const textOf = (el) => el?.value ?? el?.getAttribute?.('value');
    assert.equal(textOf(host.querySelector('textarea')), 'look at Alpha', 'the dropped label is not in the sheet text');

    const send = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Send');
    assert.ok(send, 'the edit sheet has no Send');
    send.click();
    await sleep(10);
    assert.equal(edits().length, 1, 'no turn.edit went out');
    const payload = edits()[0].payload;
    assert.equal(payload.content, 'look at Alpha');
    assert.deepEqual(payload.references, [
      { kind: 'browser_tab', id: 't1', label: 'Alpha', start: 8, end: 13, url: 'https://x.test/' },
    ]);
  } finally { unmount(host); }
});
