// #354: every image a tool result carries is its own reference source —
// the wire frame, the live segment, the card's media, the queue, and the
// composer's chips all handle each attachment, not just the last.
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
globalThis.HTMLElement = Element;
import { mockApi, sleep, calls } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { room } = await import('../lib/chat.js');
const { newTurn, applyFrame, liveSegments, snapshotSegments } = await import('../lib/turn.js');
const { ToolMedia } = await import('../components/media.js');
const { Composer } = await import('../components/composer.js');
const { liveReferences } = await import('../lib/references.js');

const providerSel = {
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm1' },
};

const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const keyR = (el) => fire(el, 'keydown', { key: 'r' });

const chatRoom = (key, patch = {}) => {
  const r = room(key);
  r.id = r.key;
  r.draft = '';
  r.refs = [];
  Object.assign(r, providerSel, patch);
  return r;
};

const attachments = (n) => Array.from({ length: n }, (_, i) => ({
  uri: `file:///data/conversations/c_room/tool-output/image-png-call1-${i}.png`,
  name: `image-png-call1-${i}.png`,
  mediaType: 'image/png',
  modality: 'image',
}));

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c_room' };
  state.rooms = {};
  state.sidebarOpen = false;
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/references': { items: [] },
  });
});

test('a turn.tool_result frame with four images yields four referenceable chips', async () => {
  // The wire path: tool_call announces the call, tool_result settles it
  // carrying every attachment the server kept.
  const t = newTurn({ turnId: 'turn_1', requestId: 'req_1', conversationId: 'c_room', kind: 'send', startedAt: Date.now() });
  applyFrame(t, { type: 'turn.tool_call', payload: { callId: 'call_1', name: 'generate_image', input: '{}' } });
  applyFrame(t, { type: 'turn.tool_result', payload: { callId: 'call_1', failed: false, attachments: attachments(4) } });
  const items = liveSegments(t, []);
  const tool = items.find((x) => x.kind === 'tool');
  assert.ok(tool, 'the tool segment did not survive liveSegments');
  assert.equal(tool.attachments?.length, 4, 'the segment kept every attachment');

  const r = chatRoom('c_room', { info: { ...providerSel.info, workspace: '/w/repo' } });
  const mediaHost = doc.createElement('div');
  doc.body.appendChild(mediaHost);
  render(html`<${ToolMedia} room=${r} list=${tool.attachments} />`, mediaHost);
  const composerHost = doc.createElement('div');
  doc.body.appendChild(composerHost);
  render(html`<${Composer} room=${r} />`, composerHost);
  await sleep(60);

  const wraps = mediaHost.querySelectorAll('[data-reference-kind="file"]');
  assert.equal(wraps.length, 4, 'every image attachment is a reference source');
  for (const wrap of wraps) {
    keyR(wrap);
    await sleep(50);
  }
  await sleep(60);

  assert.equal(r.refs.length, 4, `the draft carries four references, got ${r.refs.length}: ${r.draft}`);
  const live = liveReferences(r.draft, r.refs);
  assert.equal(live.length, 4, 'all four selections still match the draft text');
  assert.deepEqual(live.map((x) => x.id.split('/').pop()),
    attachments(4).map((a) => a.name), 'each chip names its own file, in order');
  render(null, mediaHost); mediaHost.remove();
  render(null, composerHost); composerHost.remove();
});

test('a resync snapshot tool part keeps its four images referenceable', async () => {
  // A gapped turn.watch answers with the server's bounded snapshot; the
  // tool part carries the same attachments the live tool_result frame did.
  const t = newTurn({ turnId: 'turn_2', requestId: 'req_2', conversationId: 'c_room', kind: 'send', startedAt: Date.now() });
  snapshotSegments(t, [{
    kind: 'tool', callId: 'call_9', name: 'generate_image', input: '{}', output: 'made 4 images',
    status: 'success', description: 'generate_image', attachments: attachments(4),
  }]);
  const items = liveSegments(t, []);
  const tool = items.find((x) => x.kind === 'tool');
  assert.ok(tool, 'the snapshot tool segment did not survive liveSegments');
  assert.equal(tool.attachments?.length, 4, 'the snapshot kept every attachment');

  const r = chatRoom('c_room', { info: { ...providerSel.info, workspace: '/w/repo' } });
  const mediaHost = doc.createElement('div');
  doc.body.appendChild(mediaHost);
  render(html`<${ToolMedia} room=${r} list=${tool.attachments} />`, mediaHost);
  const composerHost = doc.createElement('div');
  doc.body.appendChild(composerHost);
  render(html`<${Composer} room=${r} />`, composerHost);
  await sleep(60);

  const wraps = mediaHost.querySelectorAll('[data-reference-kind="file"]');
  assert.equal(wraps.length, 4, 'every snapshotted image is a reference source');
  for (const wrap of wraps) {
    keyR(wrap);
    await sleep(50);
  }
  await sleep(60);

  assert.equal(r.refs.length, 4, `the draft carries four references, got ${r.refs.length}: ${r.draft}`);
  const live = liveReferences(r.draft, r.refs);
  assert.equal(live.length, 4, 'all four selections still match the draft text');
  assert.deepEqual(live.map((x) => x.id.split('/').pop()),
    attachments(4).map((a) => a.name), 'each chip names its own file, in order');
  render(null, mediaHost); mediaHost.remove();
  render(null, composerHost); composerHost.remove();
});
