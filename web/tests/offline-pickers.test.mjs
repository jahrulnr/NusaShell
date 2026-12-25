// #322: the Speech and Speech to text pickers on Settings → Models →
// Audio offer the installed offline engines as one "This computer
// (offline)" group. The cloud role wins when set; an empty role shows
// the offline selection while the status says ready; picking an offline
// entry writes the cloud role cleared plus the offline leaf in one
// settings call.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Models } from '../components/models.js';
import { resetOffline, offlineSnapshot } from '../lib/offline.js';

installDOM();

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const STT_MODELS = [
  { id: 'ggml-tiny', label: 'Whisper tiny — fastest, rough accuracy', sizeBytes: 77_691_713, installed: true },
  { id: 'ggml-small', label: 'Whisper small — recommended default (id + en)', sizeBytes: 487_601_967, installed: true },
  { id: 'ggml-large-v3-turbo', label: 'Whisper large-v3-turbo — most accurate', sizeBytes: 1_624_555_275, installed: false },
];
const TTS_VOICES = [
  { id: 'id_ID-news_tts-medium', label: 'Indonesian news voice (medium)', language: 'id_ID', sizeBytes: 63_219_593, installed: true, licence: null },
  { id: 'en_US-libritts_r-medium', label: 'English librivox voice (medium)', language: 'en_US', sizeBytes: 61_000_000, installed: false, licence: null },
];

const offlineStatus = (stt = {}, tts = {}) => ({
  platform: 'linux/amd64',
  stt: {
    supported: true, engineInstalled: true, models: STT_MODELS, selectedModel: 'ggml-small',
    language: 'auto', ready: true, installing: false, ...stt,
  },
  tts: {
    supported: true, engineInstalled: true, pythonFound: true, pythonVersion: '3.12.8',
    voices: TTS_VOICES, selectedVoice: 'id_ID-news_tts-medium', ready: true, installing: false, ...tts,
  },
});

const providers = () => {
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'tts-cloud', name: 'Cloud voice', modelType: 'speech' },
      { id: 'stt-cloud', name: 'Cloud ear', modelType: 'transcription' },
    ] }],
    status: 'ready', error: null,
  };
  state.agents = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
};

let host = null;
beforeEach(() => {
  resetOffline();
  providers();
  doc.body.textContent = '';
});
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  mockApi();
});

const mountAudio = async (settings, offline) => {
  mockApi({
    'GET /api/settings': settings,
    'GET /api/model-presets': { data: [] },
    'GET /api/media/offline': offlineStatus(offline?.stt, offline?.tts),
    'PATCH /api/settings': { models: {}, media: {} },
  });
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Models} arg="audio" />`, host);
  await until(() => offlineSnapshot().status === 'ready', 'the offline status never loaded');
  // The cards' subscribed snapshot lands a render after the module's own
  // read settles; give preact's queued render a beat before the pickers
  // are inspected.
  await sleep(30);
};

const roleCard = (title) => [...doc.querySelectorAll('section')].find((s) =>
  [...s.querySelectorAll('span.font-medium')].some((sp) => sp.textContent.trim() === title));
const picker = async (title) => {
  // The DOM shim's selector engine splits on whitespace even inside quotes,
  // so an aria-label with a space cannot be a selector — match the
  // attribute instead, the way models.test.mjs does.
  const el = () => roleCard(title)?.querySelectorAll('select')
    .find((s) => s.getAttribute('aria-label') === title);
  await until(() => el()?._slim, `${title} picker never mounted`);
  return el();
};
// slimData is the picker's pushed option tree: flat entries plus
// { label, options } groups.
const slimData = (el) => el._slim.data;
const offlineGroup = (el) => slimData(el).find((d) => d.label === 'This computer (offline)');
const selectedValue = (el) => {
  const flat = [];
  for (const d of slimData(el)) {
    if (d.options) flat.push(...d.options); else flat.push(d);
  }
  return flat.find((o) => o.selected)?.value;
};

test('a set cloud role stays selected and the offline group still lists installed entries', async () => {
  await mountAudio(
    { models: { speech: { provider: 'or', model: 'tts-cloud' }, transcription: { provider: 'or', model: 'stt-cloud' } } },
    {},
  );
  const speech = await picker('Speech');
  assert.equal(selectedValue(speech), 'p:or\ntts-cloud', 'the cloud model lost its selection');
  await until(() => offlineGroup(speech), 'the Speech picker has no offline group');
  const voiceGroup = offlineGroup(speech);
  assert.deepEqual(voiceGroup.options.map((o) => o.value), ['o:id_ID-news_tts-medium'],
    'the offline group lists only installed voices');
  assert.equal(voiceGroup.options[0].selected, false, 'an offline entry is selected while the cloud role is set');

  const sttPicker = await picker('Speech to text');
  assert.equal(selectedValue(sttPicker), 'p:or\nstt-cloud');
  await until(() => offlineGroup(sttPicker), 'the Speech to text picker has no offline group');
  const sttOpts = offlineGroup(sttPicker)?.options || [];
  assert.deepEqual(sttOpts.map((o) => o.value).sort(), ['o:ggml-small', 'o:ggml-tiny'],
    'the offline group lists only installed models');
});

test('an empty role shows the ready offline selection', async () => {
  await mountAudio({ models: {} }, {});
  const sttPicker = await picker('Speech to text');
  await until(() => selectedValue(sttPicker) === 'o:ggml-small', 'the ready offline model is not selected');
  const speech = await picker('Speech');
  await until(() => selectedValue(speech) === 'o:id_ID-news_tts-medium', 'the ready offline voice is not selected');
});

test('an empty role with nothing installed keeps the none state and no offline group', async () => {
  await mountAudio({ models: {} }, {
    stt: { models: STT_MODELS.map((m) => ({ ...m, installed: false })), ready: false, selectedModel: 'ggml-small' },
    tts: { voices: TTS_VOICES.map((v) => ({ ...v, installed: false })), ready: false, selectedVoice: '' },
  });
  for (const title of ['Speech to text', 'Speech']) {
    const el = await picker(title);
    assert.equal(offlineGroup(el), undefined, `${title} offered an offline group with nothing installed`);
    assert.equal(selectedValue(el), '', `${title} shows a selection with nothing installed`);
  }
});

test('picking an offline entry writes the cloud role cleared plus the offline leaf in one call', async () => {
  await mountAudio({ models: {} }, {
    tts: { voices: TTS_VOICES.map((v) => ({ ...v, installed: true })) },
  });
  const sttPicker = await picker('Speech to text');
  sttPicker._slim.events.afterChange([{ value: 'o:ggml-tiny' }]);
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'), 'the offline pick never saved');
  const patches = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings');
  assert.equal(patches.length, 1, 'the offline pick wrote more than once');
  assert.deepEqual(patches[0].body.values, {
    'models.transcription.provider': '',
    'models.transcription.model': '',
    'media.stt_offline_model': 'ggml-tiny',
  });

  calls.length = 0;
  const speech = await picker('Speech');
  await until(() => offlineGroup(speech)?.options.some((o) => o.value === 'o:en_US-libritts_r-medium'),
    'the picked voice is not an offered offline option');
  speech._slim.events.afterChange([{ value: 'o:en_US-libritts_r-medium' }]);
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'), 'the voice pick never saved');
  const ttsPatches = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings');
  assert.equal(ttsPatches.length, 1, 'the voice pick wrote more than once');
  assert.deepEqual(ttsPatches[0].body.values, {
    'models.speech.provider': '',
    'models.speech.model': '',
    'media.tts_offline_voice': 'en_US-libritts_r-medium',
  });
});
