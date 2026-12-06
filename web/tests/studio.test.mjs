// Studio rooms: a fresh send carries the medium, model, call-owned params,
// and capability options; the picker catalog keeps media models hidden from
// chat visible here; the composer drops agent-only controls.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');
const { studioCatalogGroups, ModelPicker } = await import('../components/pickers.js');
const { GenerationPicker, generationSummary } = await import('../components/studio.js');

let ws;
const imageModel = {
  id: 'img-1', name: 'Image One', modelType: 'image', listed: false,
  inputModalities: ['text', 'image'], outputModalities: ['image'],
  mediaOptions: { endpoint: 'fast', options: { quality: 'high' }, providerOptions: { fast: { seed: 7 } } },
};
const catalog = () => {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'chat-1', name: 'Chat One', modelType: 'chat', listed: true },
    imageModel,
    { id: 'vid-1', name: 'Video One', modelType: 'video', listed: false, inputModalities: ['text', 'image', 'audio'] },
    { id: 'tts-1', name: 'Speech One', modelType: 'speech', listed: false, inputModalities: ['text'] },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: { provider: 'p', model: 'img-1' }, video: { provider: 'p', model: 'vid-1' }, speech: {} };
};

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.prefs = {};
  ws.sent.length = 0;
  chat.navigate('#/');
  catalog();
});

test('a fresh studio send carries kind, binding, params, and options', () => {
  const home = chat.freshRoom();
  chat.setStudioMode(home, 'image');
  chat.setSelection(home, { studioParams: { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null } });
  assert.equal(chat.submit(home, 'draw a lighthouse'), true);
  const sent = ws.sent.find((c) => c.type === 'turn.send');
  assert.equal(sent.payload.studio, 'image');
  assert.equal(sent.payload.providerId, 'p');
  assert.equal(sent.payload.modelId, 'img-1');
  assert.deepEqual(sent.payload.studioParams, { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null });
  assert.deepEqual(sent.payload.studioOptions, imageModel.mediaOptions);
  assert.equal(sent.payload.agentId, undefined);
  assert.equal(sent.payload.effort, undefined);
  assert.equal(sent.payload.upstream, undefined);
});

test('the studio catalog filter keeps unlisted media models and drops other kinds', () => {
  const groups = studioCatalogGroups(state.providers.items, 'image');
  assert.equal(groups.length, 1);
  assert.deepEqual(groups[0].models.map((m) => m.id), ['img-1']);
  assert.equal(studioCatalogGroups(state.providers.items, 'video')[0].models[0].id, 'vid-1');
  assert.deepEqual(studioCatalogGroups(state.providers.items, 'speech')[0].models.map((m) => m.id), ['tts-1']);
});

test('the studio composer hides persona and agent-only controls', () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Composer} room=${room} />`, host);
    const labels = [...host.querySelectorAll('button')].map((b) => b.getAttribute('aria-label') || '');
    assert.equal(labels.some((x) => x.startsWith('Persona')), false);
    assert.equal(host.querySelector('[role="img"]'), null, 'the context ring is agent-chat only');
    assert.equal(host.querySelector('textarea').getAttribute('placeholder'), 'Describe the image…');
    const attach = host.querySelector('input[type="file"]');
    assert.equal(attach.getAttribute('accept'), 'image/*');
    assert.equal(labels.includes('Attach files'), true, 'an image-input model keeps reference images');

    chat.setStudioMode(room, 'speech');
    render(html`<${Composer} room=${room} />`, host);
    const speechLabels = [...host.querySelectorAll('button')].map((b) => b.getAttribute('aria-label') || '');
    assert.equal(host.querySelector('textarea').getAttribute('placeholder'), 'Text to read aloud…');
    assert.equal(speechLabels.includes('Attach files'), false, 'speech has no file input');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the generation chip summary names params, options, and defaults', () => {
  const params = { aspectRatio: '16:9', size: '2K', resolution: '', count: 2, duration: 0, generateAudio: null };
  assert.equal(generationSummary('image', params, { endpoint: '', options: {}, providerOptions: {} }), '16:9 · ×2 · 2K');
  assert.equal(generationSummary('image', { ...params, count: 1 }, { endpoint: '', options: { quality: 'high', size: 'x' }, providerOptions: {} }), '16:9 · 2K · high · x');
  assert.equal(generationSummary('video', { aspectRatio: '9:16', size: '', resolution: '1080p', count: 0, duration: 8, generateAudio: false }, null), '9:16 · 1080p · 8s · audio off');
  assert.equal(generationSummary('video', { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: true }, null), 'audio on');
  assert.equal(generationSummary('speech', { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: null }, { endpoint: '', options: { voice: 'alloy' }, providerOptions: {} }), 'alloy');
  assert.equal(generationSummary('image', { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: null }, null), 'Default');
});

test('the studio model picker renders no generation band', async () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${ModelPicker} room=${room} />`, host);
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    const e = new Ev('click', { bubbles: true });
    Object.assign(e, { detail: 0 });
    trigger.dispatchEvent(e);
    await sleep(30);
    const panel = doc.querySelector('[role="dialog"]');
    assert.ok(panel, 'the model panel opened');
    assert.equal(panel.textContent.includes('Parameters'), false, 'no params section inside the model picker');
    assert.equal(panel.textContent.includes('Model options'), false, 'no model options inside the model picker');
    assert.equal(panel.querySelector('[data-scroll="controls"]'), null, 'the picker has no second scroll band in a studio room');
    assert.equal(panel.textContent.includes('Image One'), true, 'the filtered list still names the image model');
    assert.equal(panel.textContent.includes('Chat One'), false, 'chat models stay out of the studio list');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the generation chip carries the summary and hides for optionless speech', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => req.url.includes('model=tts-1')
      ? { media: 'speech', status: 'ready', aggregated: false, endpoint: '', endpoints: [], options: [], providerOptions: [], unavailable: [], fetchedAt: '' }
      : { media: 'image', status: 'ready', aggregated: false, endpoint: '', endpoints: [], options: [{ key: 'quality', label: 'Quality', type: 'enum', values: ['low', 'high'] }], providerOptions: [], unavailable: [], fetchedAt: '' },
  });
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  chat.setSelection(room, { studioParams: { aspectRatio: '16:9', size: '', resolution: '', count: 0, duration: 0, generateAudio: null } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    const chip = host.querySelector('button[aria-haspopup="dialog"]');
    assert.ok(chip, 'an image room with a model shows the chip');
    assert.equal(chip.getAttribute('aria-label'), 'Generation: 16:9 · high', 'params then the model option values');

    chat.setStudioMode(room, 'speech');
    chat.setSelection(room, { providerId: 'p', modelId: 'tts-1', runtime: 'studio' });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(60);
    assert.equal(host.querySelector('button[aria-haspopup="dialog"]'), null, 'a speech model with no editable options has no chip');
  } finally {
    render(null, host);
    host.remove();
    mockApi();
  }
});

// Every composer mounts the generation chip, so the media read it makes must be
// a studio room's own: a chat room reads no capabilities for its text model.
test('a chat composer reads no media capabilities', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': { media: 'image', status: 'unsupported', aggregated: false, endpoint: '', endpoints: [], options: [], providerOptions: [], unavailable: [], fetchedAt: '' },
  });
  const room = chat.freshRoom();
  chat.setSelection(room, { runtime: 'harness', providerId: 'p', modelId: 'chat-1' });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    assert.equal(calls.filter((c) => c.url.includes('/media-capabilities')).length, 0, 'a chat room asked for media options');
    assert.equal(host.querySelector('button[aria-haspopup="dialog"]'), null, 'a chat room shows no generation chip');
  } finally {
    render(null, host);
    host.remove();
    mockApi();
  }
});
