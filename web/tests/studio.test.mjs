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
    { id: 'mus-1', name: 'Music One', modelType: 'music', listed: false, inputModalities: ['text', 'image'], mediaOptions: { endpoint: '', options: { duration: 30 }, providerOptions: {} } },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: { provider: 'p', model: 'img-1' }, video: { provider: 'p', model: 'vid-1' }, speech: {}, music: { provider: 'p', model: 'mus-1' } };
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
  assert.deepEqual(studioCatalogGroups(state.providers.items, 'music')[0].models.map((m) => m.id), ['mus-1']);
});

test('a fresh music studio send carries the kind and the role-seeded binding', () => {
  const home = chat.freshRoom();
  chat.setStudioMode(home, 'music');
  assert.equal(chat.studioKind(home), 'music');
  assert.equal(chat.submit(home, 'a chiptune loop'), true);
  const sent = ws.sent.find((c) => c.type === 'turn.send');
  assert.equal(sent.payload.studio, 'music');
  assert.equal(sent.payload.providerId, 'p');
  assert.equal(sent.payload.modelId, 'mus-1');
  assert.deepEqual(sent.payload.studioOptions, { endpoint: '', options: { duration: 30 }, providerOptions: {} });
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
    assert.equal(labels.includes('Add reference images'), true, 'an image-input model keeps reference images');

    chat.setStudioMode(room, 'speech');
    render(html`<${Composer} room=${room} />`, host);
    const speechLabels = [...host.querySelectorAll('button')].map((b) => b.getAttribute('aria-label') || '');
    assert.equal(host.querySelector('textarea').getAttribute('placeholder'), 'Text to read aloud…');
    assert.equal(speechLabels.includes('Attach files'), false, 'speech has no file input');
    assert.equal(speechLabels.includes('Add reference images'), false, 'speech has no file input');
    assert.equal(speechLabels.includes('Add a first frame, a last frame, or audio'), false, 'speech has no file input');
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
  assert.equal(generationSummary('music', { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: null }, { endpoint: '', options: { duration: 30 }, providerOptions: {} }), '30');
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

test('the generation chip carries the summary and stays for optionless speech', async () => {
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
    const speechChip = host.querySelector('button[aria-haspopup="dialog"]');
    assert.ok(speechChip, 'a speech room shows the chip: its panel carries the model pick');
    assert.equal(speechChip.getAttribute('aria-label'), 'Generation: Default');
  } finally {
    render(null, host);
    host.remove();
    mockApi();
  }
});

// A catalog wide enough to tell role order from array order: 'Zed' sits
// first in the array but last by name, 'Alpha'/'Beta' carry image, video,
// and speech models, and 'img-b2' is never typed so only an exact id can
// find it.
const mediaCatalog = () => {
  state.providers = { status: 'ready', error: null, items: [
    { id: 'pz', name: 'Zed', models: [
      { id: 'img-z1', name: 'Z Image', modelType: 'image' },
    ]},
    { id: 'pa', name: 'Alpha', models: [
      { id: 'img-a2', name: 'A Image Two', modelType: 'image' },
      { id: 'img-a1', name: 'A Image One', modelType: 'image', mediaOptions: { endpoint: 'e-a1', options: { q: 'a1' }, providerOptions: { 'e-a1': { seed: 1 } } } },
      { id: 'chat-a', name: 'A Chat', modelType: 'chat' },
    ]},
    { id: 'pb', name: 'Beta', models: [
      { id: 'img-b1', name: 'B Image One', modelType: 'image', mediaOptions: { endpoint: 'e-b', options: { q: 'b' }, providerOptions: { 'e-b': { seed: 2 } } } },
      { id: 'img-b2', name: 'B Image Untyped' },
      { id: 'vid-b1', name: 'B Video', modelType: 'video' },
      { id: 'tts-b1', name: 'B Speech', modelType: 'speech' },
    ]},
  ]};
  state.agents = { status: 'ready', error: null, items: [] };
};

test('the image role beats a stale same-type last pick', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b1' } };
  state.prefs.lastModel = { runtime: 'harness', providerId: 'pa', modelId: 'img-a1', effort: 'high', upstream: '' };
  state.threadDefault = null;
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  assert.equal(sel.providerId, 'pb');
  assert.equal(sel.modelId, 'img-b1');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.resolved, true);
  assert.equal(seed.role.problem, '');
});

test('the role wins even when its provider is not first in the catalog', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b1' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  // 'pa' sorts first by name and 'pz' sits first in the array; neither may
  // pull the seed away from the role's provider.
  assert.equal(sel.providerId, 'pb');
  assert.equal(sel.modelId, 'img-b1');
});

test('a role model without a declared type resolves by exact id', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b2' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  assert.equal(sel.providerId, 'pb');
  assert.equal(sel.modelId, 'img-b2');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.resolved, true);
  assert.equal(seed.role.problem, '');
});

test('a role model declared as another type stays unresolved', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'vid-b1' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  // The deterministic fallback is the first image model in display order.
  assert.equal(sel.providerId, 'pa');
  assert.equal(sel.modelId, 'img-a1');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.resolved, false);
  assert.equal(seed.role.problem, 'wrong_type');
});

test('an empty role falls back in display order, not array order', () => {
  mediaCatalog();
  state.modelRoles = {};
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).providerId, 'pa');
  assert.equal(chat.selection(room).modelId, 'img-a1');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.assigned, false);
  // Reversing both arrays must not move the seed.
  state.providers.items = [...state.providers.items].reverse().map((p) => ({ ...p, models: [...p.models].reverse() }));
  const seed2 = chat.studioSeed(room, 'image');
  assert.equal(seed2.providerId, 'pa');
  assert.equal(seed2.modelId, 'img-a1');
});

test('mode hopping returns to the image role, not a stale pick', () => {
  mediaCatalog();
  state.modelRoles = {
    image: { provider: 'pb', model: 'img-b1' },
    video: { provider: 'pb', model: 'vid-b1' },
    speech: {},
  };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).modelId, 'img-b1');
  chat.setStudioMode(room, 'video');
  assert.equal(chat.selection(room).modelId, 'vid-b1');
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  assert.equal(sel.providerId, 'pb');
  assert.equal(sel.modelId, 'img-b1');
});

test('leaving studio mode restores the agent pick without touching lastModel', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b1' } };
  state.prefs.lastModel = { runtime: 'harness', providerId: 'pa', modelId: 'chat-a', effort: 'high', upstream: 'u-1' };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).providerId, 'pb');
  chat.setStudioMode(room, '');
  const sel = chat.selection(room);
  assert.equal(sel.runtime, 'harness');
  assert.equal(sel.providerId, 'pa');
  assert.equal(sel.modelId, 'chat-a');
  assert.deepEqual(state.prefs.lastModel, { runtime: 'harness', providerId: 'pa', modelId: 'chat-a', effort: 'high', upstream: 'u-1' });
});

test('an empty studio seed inherits neither the thread default nor lastModel', () => {
  state.providers = { status: 'ready', error: null, items: [
    { id: 'pc', name: 'Chat Provider', models: [{ id: 'chat-1', name: 'Chat One', modelType: 'chat' }] },
  ]};
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: {} };
  state.threadDefault = { agent: '', provider: 'pc', model: 'chat-1', effort: 'high' };
  state.prefs.lastModel = { runtime: 'harness', providerId: 'pc', modelId: 'chat-1', effort: 'high', upstream: '' };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  assert.equal(sel.runtime, '');
  assert.equal(sel.providerId, '');
  assert.equal(sel.modelId, '');
  assert.equal(chat.submit(room, 'draw a fox'), false);
  assert.ok(state.toasts.some((t) => t.message === 'Choose a model before sending.'), JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 0, 'a studio send carried the chat model');
  chat.setStudioMode(room, '');
  const back = chat.selection(room);
  assert.equal(back.providerId, 'pc');
  assert.equal(back.modelId, 'chat-1');
});

test('setStudioModel rebinds options atomically and the next send carries them', () => {
  mediaCatalog();
  state.modelRoles = {};
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).modelId, 'img-a1');
  const b1 = state.providers.items.find((p) => p.id === 'pb').models.find((m) => m.id === 'img-b1');
  assert.equal(chat.setStudioModel(room, 'pb', 'img-b1'), true);
  assert.equal(chat.selection(room).providerId, 'pb');
  assert.equal(chat.selection(room).modelId, 'img-b1');
  assert.deepEqual(room.sel.studioOptions, { endpoint: 'e-b', options: { q: 'b' }, providerOptions: { 'e-b': { seed: 2 } } });
  assert.notStrictEqual(room.sel.studioOptions.options, b1.mediaOptions.options);
  assert.notStrictEqual(room.sel.studioOptions.providerOptions, b1.mediaOptions.providerOptions);
  assert.equal(chat.setStudioModel(room, 'pb', 'gone'), false);
  assert.equal(chat.setStudioModel(room, 'ghost', 'img-b1'), false);
  assert.equal(chat.submit(room, 'draw a fox'), true);
  const sent = ws.sent.find((c) => c.type === 'turn.send');
  assert.equal(sent.payload.studio, 'image');
  assert.equal(sent.payload.providerId, 'pb');
  assert.equal(sent.payload.modelId, 'img-b1');
  assert.deepEqual(sent.payload.studioOptions, { endpoint: 'e-b', options: { q: 'b' }, providerOptions: { 'e-b': { seed: 2 } } });
});

test('an existing studio room keeps its binding while the role stays resolved', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b1' } };
  const room = chat.room('c_studio');
  room.info = { runtime: 'studio', studio: 'image', providerId: 'pa', modelId: 'img-a1' };
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.providerId, 'pa');
  assert.equal(seed.modelId, 'img-a1');
  assert.equal(seed.role.resolved, true);
  assert.equal(seed.role.providerId, 'pb');
  assert.equal(seed.role.modelId, 'img-b1');
});

test('setStudioModel re-picking the selected model keeps edited options', () => {
  mediaCatalog();
  state.modelRoles = {};
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  chat.setSelection(room, { studioOptions: { endpoint: 'custom', options: { q: 'mine' }, providerOptions: { custom: { seed: 9 } } } });
  assert.equal(chat.setStudioModel(room, 'pa', 'img-a1'), true);
  assert.deepEqual(room.sel.studioOptions, { endpoint: 'custom', options: { q: 'mine' }, providerOptions: { custom: { seed: 9 } } });
  assert.equal(chat.setStudioModel(room, 'pb', 'img-b1'), true);
  assert.deepEqual(room.sel.studioOptions, { endpoint: 'e-b', options: { q: 'b' }, providerOptions: { 'e-b': { seed: 2 } } });
});

test('the seed notice names the unresolved role until a model is picked', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'gone-img' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const notice = chat.studioSeedNotice(room);
  assert.ok(notice.includes('Settings → Models → Image points at Beta / gone-img'), notice);
  assert.ok(notice.includes('no longer in the catalog'), notice);
  assert.ok(notice.includes('A Image One unless you choose another model'), notice);
  assert.equal(chat.setStudioModel(room, 'pa', 'img-a2'), true);
  assert.equal(chat.studioSeedNotice(room), '');
});

test('the notice says wrong type and no fallback in its own words', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'vid-b1' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const notice = chat.studioSeedNotice(room);
  assert.ok(notice.includes('B Video, which is not an image model'), notice);
  assert.ok(notice.includes('A Image One unless you choose another model'), notice);

  state.providers.items = [{ id: 'pa', name: 'Alpha', models: [{ id: 'chat-a', name: 'A Chat', modelType: 'chat' }] }];
  state.modelRoles = { video: { provider: 'ghost', model: 'vid-x' } };
  chat.setStudioMode(room, 'video');
  const notice2 = chat.studioSeedNotice(room);
  assert.ok(notice2.includes('Settings → Models → Video points at ghost / vid-x'), notice2);
  assert.ok(notice2.includes('No fallback video model is available.'), notice2);
});

test('the composer shows the seed notice in the binding line slot', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'gone-img' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Composer} room=${room} />`, host);
    const line = host.querySelector('[data-binding-line]');
    assert.ok(line, 'the notice renders in the binding line slot');
    assert.ok(line.textContent.includes('no longer in the catalog'), line.textContent);
    assert.ok(line.textContent.includes('unless you choose another model'), line.textContent);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('applying a settings document updates the roles a fresh seed reads', () => {
  mediaCatalog();
  state.modelRoles = {};
  chat.applyModelSettings({ models: { threads: null, image: { provider: 'pb', model: 'img-b1' } } });
  assert.equal(state.modelRoles.image.provider, 'pb');
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).providerId, 'pb');
  assert.equal(chat.selection(room).modelId, 'img-b1');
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
