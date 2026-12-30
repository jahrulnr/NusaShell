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
const studioCaps = await import('../lib/studio-capabilities.js');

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

const studioCapsReport = (media, parameters, references = {}) => ({
  media, status: 'ready', aggregated: false, endpoint: '', endpoints: [],
  options: [], providerOptions: [], unavailable: [], fetchedAt: '',
  studio: { parameters, references },
});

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
  studioCaps.clearStudioCaps();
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


test('a blocked staged param refuses the send before the wire; an unverified one may send', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => new URL(req.url, 'http://x').searchParams.get('model') === 'vid-1'
      ? studioCapsReport('video', { duration: { status: 'unsupported' } })
      : studioCapsReport('image', {}),
  });
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'video');
  chat.setSelection(room, { studioParams: { aspectRatio: '', size: '', resolution: '', count: 0, duration: 8, generateAudio: null } });
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);
  assert.equal(chat.submit(room, 'animate the lighthouse'), false, 'explicit unsupported evidence blocks before send');
  assert.ok(state.toasts.some((t) => t.message === 'Not supported by this model: Duration. Reset them before sending.' && t.kind === 'error'),
    JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 0, 'the refused send never reached the socket');
  assert.equal(chat.studioParams(room).duration, 8, 'the refused send keeps the staged value');

  state.toasts = [];
  mockApi({
    'GET /api/providers/p/media-capabilities': studioCapsReport('video', { duration: { status: 'unknown' } }),
  });
  studioCaps.clearStudioCaps();
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);
  assert.equal(chat.submit(room, 'animate the lighthouse'), true, 'unknown evidence is unverified, not blocked');
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 1, 'the unverified send went out');
  assert.equal(state.toasts.some((t) => t.message.includes('Not supported by this model:')), false, 'unknown evidence raises no send refusal');
});

test('blocked and over-maximum references refuse the send; unknown references may send', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': studioCapsReport('video', {}, {
      firstFrame: { status: 'unsupported' },
    }),
  });
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'video');
  const frame = { key: 'f1', status: 'ready', id: 'u1', mediaType: 'image/png', name: 'frame.png' };
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);

  assert.equal(chat.submit(room, 'animate this frame', [], [frame]), false, 'positive reference refusal blocks before send');
  assert.ok(state.toasts.some((t) => t.message === 'Not supported by this model: First frame. Remove them before sending.' && t.kind === 'error'),
    JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 0, 'the refused send never reached the socket');

  state.toasts = [];
  mockApi({
    'GET /api/providers/p/media-capabilities': studioCapsReport('video', {}, {
      audio: { status: 'supported', maxCount: 1 },
    }),
  });
  studioCaps.clearStudioCaps();
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);
  const audio = (key, id, name) => ({ key, status: 'ready', id, mediaType: 'audio/mpeg', name });
  assert.equal(chat.submit(room, 'use both scores', [], [audio('a', 'u1', 'one.mp3'), audio('b', 'u2', 'two.mp3')]), false,
    'a count outside positive endpoint evidence blocks before send');
  assert.ok(state.toasts.some((t) => t.message === 'Too many for this model: Audio references (2 attached; at most 1). Remove the extra references before sending.' && t.kind === 'error'),
    JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 0, 'the over-maximum send never reached the socket');

  state.toasts = [];
  mockApi({ 'GET /api/providers/p/media-capabilities': studioCapsReport('video', {}, {}) });
  studioCaps.clearStudioCaps();
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);
  assert.equal(chat.submit(room, 'animate this frame', [], [frame]), true, 'unknown reference evidence is unverified, not blocked');
  assert.equal(ws.sent.filter((c) => c.type === 'turn.send').length, 1, 'the unverified reference send went out');
});

test('studio edit regeneration applies the same parameter and reference gates', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': studioCapsReport('video', {
      duration: { status: 'unsupported' },
    }, {
      firstFrame: { status: 'unsupported' },
    }),
  });
  studioCaps.ensureStudioCaps('p', 'vid-1', '');
  await sleep(30);
  const r = chat.room('c_edit_gate');
  r.info = {
    runtime: 'studio', studio: 'video', providerId: 'p', modelId: 'vid-1',
    studioParams: { aspectRatio: '', size: '', resolution: '', count: 0, duration: 8, generateAudio: null },
    studioOptions: { endpoint: '', options: {}, providerOptions: {} },
  };
  const msg = { id: 'u1', role: 'user', content: 'animate it', editable: true };
  assert.equal(chat.editMessage(r, msg, chat.storedEditBody(msg)), false, 'a blocked staged parameter refuses regeneration');
  assert.ok(state.toasts.some((t) => t.message === 'Not supported by this model: Duration. Reset them before sending.' && t.kind === 'error'),
    JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.edit').length, 0, 'the refused edit never reached the socket');

  r.info.studioParams = { ...r.info.studioParams, duration: 0 };
  state.toasts = [];
  const withFrame = {
    ...msg,
    attachments: [{ mediaType: 'image/png', modality: 'image', name: 'frame.png', uri: 'file:///frame.png' }],
  };
  assert.equal(chat.editMessage(r, withFrame, chat.storedEditBody(withFrame), chat.fileAttachments(withFrame)), false,
    'a positively refused kept reference blocks regeneration');
  assert.ok(state.toasts.some((t) => t.message === 'Not supported by this model: First frame. Remove them before sending.' && t.kind === 'error'),
    JSON.stringify(state.toasts));
  assert.equal(ws.sent.filter((c) => c.type === 'turn.edit').length, 0, 'the reference refusal never reached the socket');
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
    assert.equal(labels.includes('Attach files'), true, 'unknown reference evidence keeps the neutral attachment path');
    assert.equal(labels.includes('Add reference images'), false, 'unknown evidence does not claim reference support');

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

test('the studio attachment affordance follows positive reference evidence', async () => {
  let reports = {};
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => {
      const model = new URL(req.url, 'http://x').searchParams.get('model');
      return studioCapsReport(model === 'vid-1' ? 'video' : 'image', {}, reports[model] || {});
    },
  });
  const prime = async (model, endpoint = '') => {
    const entry = studioCaps.ensureStudioCaps('p', model, endpoint);
    await entry.flight;
  };
  const mountComposer = (room) => {
    const host = doc.createElement('div');
    doc.body.appendChild(host);
    render(html`<${Composer} room=${room} />`, host);
    return host;
  };
  const unmount = (host) => { render(null, host); host.remove(); };
  const labels = (host) => [...host.querySelectorAll('button')].map((b) => b.getAttribute('aria-label') || '');

  reports = { 'img-1': { image: { status: 'supported', maxCount: 0 } } };
  const imageRoom = chat.freshRoom();
  chat.setStudioMode(imageRoom, 'image');
  await prime('img-1', 'fast');
  let host = mountComposer(imageRoom);
  try {
    assert.equal(labels(host).includes('Add reference images'), true, 'positive image evidence keeps the specific reference action');
  } finally { unmount(host); }

  reports = { 'img-1': { image: { status: 'unsupported' } } };
  studioCaps.clearStudioCaps();
  await prime('img-1', 'fast');
  host = mountComposer(imageRoom);
  try {
    assert.equal(labels(host).includes('Attach files'), false, 'positive refusal of every reference hides the generic action');
    assert.equal(labels(host).includes('Add reference images'), false, 'positive refusal keeps no affirmative reference action');
  } finally { unmount(host); }

  reports = { 'vid-1': { firstFrame: { status: 'supported', maxCount: 1 } } };
  const videoRoom = chat.freshRoom();
  chat.setStudioMode(videoRoom, 'video');
  studioCaps.clearStudioCaps();
  await prime('vid-1');
  host = mountComposer(videoRoom);
  try {
    assert.equal(labels(host).includes('Attach files'), true, 'partial or unknown evidence keeps the neutral action');
    assert.equal(labels(host).includes('Add a first frame, a last frame, or audio'), false,
      'partial evidence must not claim every video reference kind');
  } finally { unmount(host); }

  reports = {
    'vid-1': {
      firstFrame: { status: 'supported', maxCount: 1 },
      lastFrame: { status: 'supported', maxCount: 1 },
      audio: { status: 'supported', maxCount: 0 },
    },
  };
  studioCaps.clearStudioCaps();
  await prime('vid-1');
  host = mountComposer(videoRoom);
  try {
    assert.equal(labels(host).includes('Add a first frame, a last frame, or audio'), true,
      'complete positive video evidence earns the specific action');
  } finally { unmount(host); }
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
// and speech models, and 'img-b2' is untyped with no modalities — positive
// evidence it cannot serve, so neither a role nor the fallback may take it.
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

test('a role model without declared type or modalities does not resolve', () => {
  mediaCatalog();
  state.modelRoles = { image: { provider: 'pb', model: 'img-b2' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  // Untyped with no positive modalities is no evidence: the role is
  // wrong_type and the seed falls back like any unresolved role.
  assert.equal(sel.providerId, 'pa');
  assert.equal(sel.modelId, 'img-a1');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.resolved, false);
  assert.equal(seed.role.problem, 'wrong_type');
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
  assert.ok(notice2.includes('No fallback video model is available. Configure one in Settings → Models.'), notice2);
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

test('untyped models serve only through declared output modalities', () => {
  const serves = studioCaps.studioModelServes;
  const bare = { id: 'u0' };
  const imgOut = { id: 'u1', outputModalities: ['image'] };
  const vidOut = { id: 'u2', outputModalities: ['video'] };
  const audioOut = { id: 'u3', outputModalities: ['audio', 'text'] };
  const wrongType = { id: 'u4', modelType: 'video', outputModalities: ['image'] };
  assert.equal(serves(bare, 'image'), false, 'no type and no modalities is no evidence');
  assert.equal(serves(imgOut, 'image'), true);
  assert.equal(serves(imgOut, 'video'), false, 'image output does not serve video');
  assert.equal(serves(vidOut, 'video'), true);
  assert.equal(serves(vidOut, 'image'), false);
  assert.equal(serves(audioOut, 'image'), false, 'audio output implies no image');
  assert.equal(serves(audioOut, 'speech'), false, 'audio output never implies speech');
  assert.equal(serves(audioOut, 'music'), false, 'audio output never implies music');
  assert.equal(serves(imgOut, 'speech'), false);
  assert.equal(serves(imgOut, 'music'), false);
  assert.equal(serves(wrongType, 'image'), false, 'a declared wrong type vetoes even promising modalities');
  assert.equal(serves(wrongType, 'video'), true);
  assert.equal(serves(null, 'image'), false);
  assert.equal(serves(imgOut, 'bogus'), false);
});

test('text-speech serves the speech kind only while it takes text', () => {
  const serves = studioCaps.studioModelServes;
  const dual = { id: 'dual', modelType: 'text-speech', inputModalities: ['text'], outputModalities: ['text', 'audio'] };
  const dualOpen = { id: 'dual-open', modelType: 'text-speech' };
  const deaf = { id: 'deaf', modelType: 'text-speech', inputModalities: ['audio'] };
  const plainSpeech = { id: 'tts', modelType: 'speech' };
  const plainText = { id: 'chat', modelType: 'text' };
  const audioChat = { id: 'audio-chat', outputModalities: ['text', 'audio'] };
  assert.equal(serves(dual, 'speech'), true, 'the declared dual type serves speech');
  assert.equal(serves(dualOpen, 'speech'), true, 'undeclared inputs fail open, like AcceptsInput');
  assert.equal(serves(deaf, 'speech'), false, 'no text input, no speech leg');
  assert.equal(serves(dual, 'image'), false);
  assert.equal(serves(dual, 'video'), false);
  assert.equal(serves(dual, 'music'), false);
  assert.equal(serves(plainSpeech, 'speech'), true, 'a declared speech model still serves');
  assert.equal(serves(plainText, 'speech'), false, 'a text model is not speech');
  assert.equal(serves(audioChat, 'speech'), false, 'audio output alone never implies speech');
});

test('a text-speech model is listed for speech studios and wins the role seed', () => {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'a-tts', name: 'A Speech', modelType: 'speech', inputModalities: ['text'] },
    { id: 'z-dual', name: 'Z Dual', modelType: 'text-speech', inputModalities: ['text', 'audio'], outputModalities: ['text', 'audio'] },
    { id: 'm-chat', name: 'M Chat', modelType: 'text' },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { speech: { provider: 'p', model: 'z-dual' } };
  const listed = studioCatalogGroups(state.providers.items, 'speech').flatMap((g) => g.models.map((m) => m.id));
  assert.deepEqual(listed.sort(), ['a-tts', 'z-dual'], 'the speech studio lists speech and text-speech models, not chat');
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'speech');
  const sel = chat.selection(room);
  assert.equal(sel.providerId, 'p');
  assert.equal(sel.modelId, 'z-dual', 'the assigned text-speech model resolves for the speech role');
  const seed = chat.studioSeed(room, 'speech');
  assert.equal(seed.role.problem, '');
  assert.equal(seed.role.resolved, true);
});

test('an untyped model with image modalities is listed and seeded for image only', () => {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'a-none', name: 'A Untyped Nothing' },
    { id: 'u-img', name: 'Untyped Image', outputModalities: ['image'] },
    { id: 't-img', name: 'Typed Image', modelType: 'image' },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = {};
  // 'A Untyped Nothing' sorts first by name; only positive evidence may
  // win the seed, so the typed model takes it.
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).modelId, 't-img');
  const listed = studioCatalogGroups(state.providers.items, 'image').flatMap((g) => g.models.map((m) => m.id));
  assert.deepEqual(listed.sort(), ['t-img', 'u-img'], 'the modality-positive untyped model is listed, the bare one is not');
  assert.deepEqual(studioCatalogGroups(state.providers.items, 'video'), [], 'image modalities never serve video');
  assert.deepEqual(studioCatalogGroups(state.providers.items, 'speech'), [], 'nothing here serves speech');
  assert.deepEqual(studioCatalogGroups(state.providers.items, 'music'), [], 'nothing here serves music');
});

test('a broken provider is no fresh fallback and its role names the break', () => {
  state.providers = { status: 'ready', error: null, items: [
    { id: 'pb', name: 'Beta', broken: true, models: [{ id: 'img-b1', name: 'B Image', modelType: 'image' }] },
    { id: 'pa', name: 'Alpha', models: [{ id: 'img-a1', name: 'A Image', modelType: 'image' }] },
  ] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: { provider: 'pb', model: 'img-b1' } };
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  const sel = chat.selection(room);
  assert.equal(sel.providerId, 'pa', 'the broken provider is skipped for the fallback');
  assert.equal(sel.modelId, 'img-a1');
  const seed = chat.studioSeed(room, 'image');
  assert.equal(seed.role.problem, 'broken_provider');
  assert.equal(seed.role.resolved, false);
  const notice = chat.studioSeedNotice(room);
  assert.ok(notice.includes('points at Beta / B Image, which is unavailable because the provider is broken'), notice);
  assert.ok(notice.includes('This thread will use A Image unless you choose another model'), notice);

  // With nothing else to fall back to, the same role reports the break and
  // the exact no-fallback tail.
  state.providers.items = [{ id: 'pb', name: 'Beta', broken: true, models: [{ id: 'img-b1', name: 'B Image', modelType: 'image' }] }];
  chat.setStudioMode(room, 'image');
  const notice2 = chat.studioSeedNotice(room);
  assert.ok(notice2.includes('is unavailable because the provider is broken'), notice2);
  assert.ok(notice2.includes('No fallback image model is available. Configure one in Settings → Models.'), notice2);
});

test('a fresh agent draft pick survives the studio round trip', () => {
  mediaCatalog();
  state.modelRoles = {};
  const room = chat.freshRoom();
  room.draft = 'keep this draft';
  room.refs = [{ kind: 'file', name: 'a.png' }];
  chat.setSelection(room, { runtime: 'harness', providerId: 'pa', modelId: 'chat-a', effort: 'high', upstream: 'u-1', personaId: 'p1', fusionId: '' });
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).runtime, 'studio');
  chat.setStudioMode(room, '');
  const sel = chat.selection(room);
  assert.equal(sel.runtime, 'harness');
  assert.equal(sel.providerId, 'pa');
  assert.equal(sel.modelId, 'chat-a');
  assert.equal(sel.effort, 'high');
  assert.equal(sel.upstream, 'u-1');
  assert.equal(sel.personaId, 'p1');
  assert.equal(room.draft, 'keep this draft', 'the draft text is untouched');
  assert.equal(room.refs.length, 1, 'references are untouched');
});

test('a fresh agent-runtime pick and its staged options survive the round trip', () => {
  mediaCatalog();
  state.agents = { status: 'ready', error: null, items: [{ id: 'devin', name: 'Devin' }] };
  state.modelRoles = {};
  const room = chat.freshRoom();
  chat.setSelection(room, { runtime: 'agent', agentId: 'devin', modelId: '', effort: 'low', upstream: '', personaId: 'p1',
    agentOptions: { mode: 'plan' } });
  chat.setStudioMode(room, 'image');
  assert.equal(chat.selection(room).runtime, 'studio');
  chat.setStudioMode(room, '');
  const sel = chat.selection(room);
  assert.equal(sel.runtime, 'agent');
  assert.equal(sel.agentId, 'devin');
  assert.equal(sel.effort, 'low');
  assert.equal(sel.personaId, 'p1');
  assert.deepEqual(room.sel.agentOptions, { mode: 'plan' }, 'the staged agent options came back with the pick');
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
