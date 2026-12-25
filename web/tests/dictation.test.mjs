// #338: the dictation preflight asks the same question POST
// /api/transcriptions answers — a complete cloud transcription role
// proceeds without an offline read; without one, GET
// /api/media/offline's stt.ready decides, and a failed read is an error,
// not an unset model. The shared useDictation hook is exercised through
// the rendered composer.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { mockApi, sleep, calls } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

// The composer registers its measure on a ResizeObserver and a window
// resize listener; the double needs the observer to exist for either.
class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

// A MediaRecorder the dictation path can drive: start() answers a data
// chunk so the stop path sees audio, stop() reports through onstop.
class FakeMediaRecorder {
  static instances = [];
  constructor(stream) {
    this.stream = stream;
    this.state = 'inactive';
    this.mimeType = 'audio/webm';
    this.ondataavailable = null;
    this.onstop = null;
    this.stopped = false;
    FakeMediaRecorder.instances.push(this);
  }
  start() { this.state = 'recording'; this.ondataavailable?.({ data: new Blob(['mic']) }); }
  stop() {
    if (this.state !== 'recording') return;
    this.state = 'inactive';
    this.stopped = true;
    setTimeout(() => this.onstop?.(), 0);
  }
}

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Composer } = await import('../components/composer.js');
const { room } = await import('../lib/chat.js');
const { state, dismissToast } = await import('../lib/store.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let micCalls = 0;
const mediaDevices = {
  getUserMedia: async () => {
    micCalls += 1;
    return { getTracks: () => [{ stop() {} }] };
  },
};

beforeEach(() => {
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  FakeMediaRecorder.instances.length = 0;
  micCalls = 0;
  Object.defineProperty(globalThis.navigator, 'mediaDevices', { value: mediaDevices, configurable: true });
  globalThis.MediaRecorder = FakeMediaRecorder;
});

const mount = async (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(40);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const button = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label);

const chatRoom = (key) => {
  const r = room(key);
  r.id = r.key;
  r.draft = 'hello';
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' };
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm1' };
  return r;
};

// startDictation clicks the mic and waits for the recording pill — the
// settings and offline checks and getUserMedia are all async hops.
const startDictation = async (host) => {
  const mic = button(host, 'Dictate');
  assert.ok(mic, 'the dictate button is not in the row');
  mic.click();
  for (let i = 0; i < 30 && !button(host, 'Discard the recording'); i++) await sleep(10);
  assert.ok(button(host, 'Discard the recording'), 'the recording pill never appeared');
};

const offlineCalls = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/media/offline');
const toastWith = (message) => state.toasts.find((t) => t.message === message);

test('a cloud transcription role records without reading offline status', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: { transcription: { provider: 'or', model: 'stt-1' } } },
    'GET /api/media/offline': { stt: { ready: true } },
  });
  const r = chatRoom('c_dict_cloud');
  const host = await mount(r);
  try {
    await startDictation(host);
    assert.equal(offlineCalls().length, 0, 'a set cloud role still read offline status');
    assert.equal(micCalls, 1, 'the microphone never opened');
    assert.equal(FakeMediaRecorder.instances.length, 1, 'the recorder never started');
  } finally { unmount(host); }
});

test('an empty cloud role with a ready offline model records, submits the audio, and lands the text', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: { transcription: { provider: '', model: '' } } },
    'GET /api/media/offline': { stt: { ready: true, selectedModel: 'ggml-small' } },
    'POST /api/transcriptions': { text: 'halo dunia' },
  });
  const r = chatRoom('c_dict_offline');
  const host = await mount(r);
  try {
    await startDictation(host);
    assert.equal(offlineCalls().length, 1, 'the offline status was never read');
    button(host, 'Stop and transcribe').click();
    await until(() => r.draft.includes('halo dunia'), 'the transcript never reached the draft');
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/transcriptions');
    assert.ok(post, 'the recording was never submitted for transcription');
    assert.ok(post.body instanceof FormData, 'the transcription body is not multipart');
    assert.ok(post.body.get('audio'), 'the multipart body carries no audio part');
    assert.equal(r.draft, 'hello halo dunia');
  } finally { unmount(host); }
});

test('an empty cloud role with offline not ready keeps the model toast and never opens the mic', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: { transcription: { provider: '', model: '' } } },
    'GET /api/media/offline': { stt: { ready: false } },
  });
  const r = chatRoom('c_dict_offline_off');
  const host = await mount(r);
  try {
    button(host, 'Dictate').click();
    await until(() => toastWith('Voice input needs a speech-to-text model.'), 'the model toast never showed');
    const t = toastWith('Voice input needs a speech-to-text model.');
    assert.equal(t.kind, 'info');
    assert.equal(t.action?.label, 'Choose one');
    assert.equal(offlineCalls().length, 1, 'the offline status was never read');
    await sleep(30);
    assert.equal(micCalls, 0, 'the microphone opened without a speech model');
    assert.equal(FakeMediaRecorder.instances.length, 0, 'a recorder started without a speech model');
    assert.ok(button(host, 'Dictate'), 'the dictate control did not return to idle');
  } finally { unmount(host); }
});

test('a failed offline status read is an error, not an unset model', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: { transcription: { provider: '', model: '' } } },
    'GET /api/media/offline': [500, { code: 'offline_failed', detail: 'the offline index is corrupt' }],
  });
  const r = chatRoom('c_dict_offline_err');
  const host = await mount(r);
  try {
    button(host, 'Dictate').click();
    await until(() => state.toasts.some((t) => t.kind === 'error' && t.message.startsWith('Could not check voice input:')), 'the check-failure toast never showed');
    const t = state.toasts.find((x) => x.kind === 'error');
    assert.equal(t.message, 'Could not check voice input: the offline index is corrupt');
    await sleep(30);
    assert.equal(micCalls, 0, 'the microphone opened after a failed status read');
    assert.equal(FakeMediaRecorder.instances.length, 0, 'a recorder started after a failed status read');
  } finally { unmount(host); }
});

test('a failed settings read keeps the check error and never reaches offline status', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/settings': [500, { code: 'settings_failed', detail: 'settings are unreadable' }],
    'GET /api/media/offline': { stt: { ready: true } },
  });
  const r = chatRoom('c_dict_settings_err');
  const host = await mount(r);
  try {
    button(host, 'Dictate').click();
    await until(() => state.toasts.some((t) => t.kind === 'error' && t.message.startsWith('Could not check voice input:')), 'the check-failure toast never showed');
    const t = state.toasts.find((x) => x.kind === 'error');
    assert.equal(t.message, 'Could not check voice input: settings are unreadable');
    assert.equal(offlineCalls().length, 0, 'offline status was read after the settings read failed');
    await sleep(30);
    assert.equal(micCalls, 0, 'the microphone opened after a failed settings read');
    assert.equal(FakeMediaRecorder.instances.length, 0, 'a recorder started after a failed settings read');
  } finally { unmount(host); }
});
