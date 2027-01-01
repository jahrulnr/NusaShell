// Settings → Models → Audio: the offline speech-to-text tile. The tests
// hold the page to the wire — the status document's own fields decide the
// state, the offline.install frames drive the progress line, and the
// picker's writes are the settings leaves the server allowlists.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { OfflineSpeech, OfflineVoice } = await import('../components/offline.js');
const { ConfirmHost } = await import('../components/ui.js');
const offline = await import('../lib/offline.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const MODELS = [
  { id: 'ggml-tiny', label: 'Whisper tiny — fastest, rough accuracy', sizeBytes: 77_691_713, installed: false },
  { id: 'ggml-base', label: 'Whisper base — light', sizeBytes: 147_951_465, installed: false },
  { id: 'ggml-small-q5_1', label: 'Whisper small (q5_1) — compact, close to full small', sizeBytes: 190_085_487, installed: false },
  { id: 'ggml-small', label: 'Whisper small — recommended default (id + en)', sizeBytes: 487_601_967, installed: false },
  { id: 'ggml-large-v3-turbo-q5_0', label: 'Whisper large-v3-turbo (q5_0) — very accurate, compact', sizeBytes: 574_041_195, installed: false },
  { id: 'ggml-large-v3-turbo', label: 'Whisper large-v3-turbo — most accurate', sizeBytes: 1_624_555_275, installed: false },
];

const status = (stt = {}, tts = {}) => ({
  platform: 'linux/amd64',
  stt: {
    supported: true, engineInstalled: false, engineUsable: false, enginePath: '', engineReason: '', models: MODELS, selectedModel: 'ggml-small',
    language: 'auto', ready: false, installing: false, ...stt,
  },
  tts: {
    supported: true, engineInstalled: false, engineUsable: false, engineReason: '', pythonFound: true, pythonVersion: '3.12.8',
    voices: [], selectedVoice: '', ready: false, installing: false, ...tts,
  },
});

const mount = async (table) => {
  offline.resetOffline();
  mockApi(table);
  calls.length = 0;
  doc.body.textContent = '';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${OfflineSpeech} onSaved=${() => {}} /><${OfflineVoice} /><${ConfirmHost} />`, host);
  await until(() => offline.offlineSnapshot().status === 'ready', 'the offline status never loaded');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const button = (label) => [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label
  || el.textContent.trim() === label);
const text = () => doc.body.textContent;

test('the speed observer resets per phase and the progress line reads phase, bytes, speed', async () => {
  const probe = { phase: '', fetched: 0, at: 0, speedEma: 0 };
  assert.equal(offline.observeInstallSpeed(probe, 'engine', 100, 0), 0, 'a new phase starts the EMA over');
  // 40 MB in one second is a 40 MB/s instant reading.
  const speed = offline.observeInstallSpeed(probe, 'engine', 40 * 1024 * 1024, 1000);
  assert.ok(speed > 30 * 1024 * 1024, `expected a MB-scale speed, got ${speed}`);
  const line = offline.installProgressText({ phase: 'engine', fetched: 45 * 1024 * 1024, total: 120 * 1024 * 1024, speed: 3.2 * 1024 * 1024, message: '' });
  assert.equal(line, 'Downloading engine · 45 MB of 120 MB · 3.2 MB/s');
  assert.equal(offline.installProgressText({ phase: 'verify', fetched: 1, total: 1, speed: 0, message: '' }), 'Verifying · 1 B of 1 B');
});

test('nothing installed reads Not installed with an Install button that posts the selected model', async () => {
  const host = await mount({ 'GET /api/media/offline': status() });
  await until(() => text().includes('Not installed'), 'the Not installed detail never rendered');
  assert.ok(!text().includes('Ready'), 'an empty install must not claim ready');
  const install = button('Install offline speech-to-text');
  assert.ok(install, 'the tile Install button is missing');
  install.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/media/offline/stt/install'), 'the install POST never fired');
  assert.deepEqual(calls.find((c) => c.url.endsWith('/stt/install')).body, { model: 'ggml-small' },
    'the tile installs the model the status selected');
  unmount(host);
});

test('an unsupported platform says so and offers no buttons', async () => {
  const host = await mount({ 'GET /api/media/offline': status({ supported: false }) });
  await until(() => text().includes('Not available on this system.'), 'the unavailable detail never rendered');
  assert.equal(button('Install offline speech-to-text'), undefined);
  assert.equal(button('Remove offline speech-to-text'), undefined);
  unmount(host);
});

test('an engine that cannot start says why and offers Reinstall, not Installed', async () => {
  const models = MODELS.map((m) => ({ ...m, installed: m.id === 'ggml-small' }));
  const host = await mount({
    'GET /api/media/offline': status({
      engineInstalled: true, enginePath: '/data/whisper/linux-amd64/whisper-cli',
      engineReason: 'missing system libraries: libgomp.so.1', models,
    }),
    'POST /api/media/offline/stt/install': [202, { kind: 'stt' }],
  });
  await until(() => text().includes('The speech engine at /data/whisper/linux-amd64/whisper-cli cannot run: missing system libraries: libgomp.so.1.'),
    'the reason never rendered');
  assert.ok(button('Remove offline speech-to-text'), 'a broken install can still be removed');
  button('Reinstall offline speech-to-text').click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/media/offline/stt/install'), 'Reinstall never posted');
  unmount(host);
});

test('without a one-click engine the owner’s own engine decides', async () => {
  // It works: only a model is missing, and that can be installed.
  let host = await mount({ 'GET /api/media/offline': status({ supported: false, engineUsable: true, enginePath: '/opt/homebrew/bin/whisper-cli' }) });
  await until(() => text().includes('Using the speech engine at /opt/homebrew/bin/whisper-cli. Install a model to finish.'), 'the manual engine was not named');
  assert.ok(button('Install offline speech-to-text'), 'the model install is missing');
  unmount(host);
  // It works and the model is there: installed, not "not available".
  const models = MODELS.map((m) => ({ ...m, installed: m.id === 'ggml-small' }));
  host = await mount({ 'GET /api/media/offline': status({ supported: false, engineUsable: true, enginePath: '/opt/homebrew/bin/whisper-cli', models, ready: true }) });
  await until(() => text().includes('Installed'), 'a ready manual engine never read Installed');
  assert.ok(!text().includes('Not available on this system.'), 'a ready engine was called unavailable');
  unmount(host);
  // It does not start: the reason, and nothing NusaShell could install.
  host = await mount({ 'GET /api/media/offline': status({ supported: false, enginePath: '/opt/homebrew/bin/whisper-cli', engineReason: 'a library it needs did not load: @rpath/libwhisper.1.dylib' }) });
  await until(() => text().includes('cannot run: a library it needs did not load: @rpath/libwhisper.1.dylib.'), 'the reason never rendered');
  assert.equal(button('Reinstall offline speech-to-text'), undefined, 'there is no engine to reinstall here');
  assert.equal(button('Install Whisper base — light'), undefined, 'a model install would be refused');
  unmount(host);
});

test('voice tile: an engine that cannot start says why; an unpicked voice still reads Installed', async () => {
  const voices = VOICES.map((v) => ({ ...v, installed: v.licence === null }));
  let host = await mount({ 'GET /api/media/offline': status({}, { engineInstalled: true, engineReason: 'needs /data/piper/venv/bin/python, which is no longer there', voices }) });
  await until(() => ttsTile()?.textContent.includes('The installed voice engine cannot run: needs /data/piper/venv/bin/python, which is no longer there.'),
    'the reason never rendered');
  assert.ok(button('Reinstall offline text-to-speech'), 'Reinstall is missing');
  assert.ok(button('Remove offline text-to-speech'), 'Remove is missing');
  unmount(host);
  host = await mount({ 'GET /api/media/offline': status({}, { engineInstalled: true, engineUsable: true, voices }) });
  const detail = () => [...(ttsTile()?.querySelectorAll('p') || [])].find((p) => p.className.includes('mt-0.5'));
  await until(() => detail()?.textContent.trim() === 'Installed', 'an installed voice nobody picked reads as not installed');
  unmount(host);
});

test('a running install shows Installing…, the progress line, and Cancel', async () => {
  const host = await mount({
    'GET /api/media/offline': status({ installing: true }),
    'POST /api/media/offline/stt/cancel': [204, null],
  });
  await until(() => text().includes('Installing…'), 'the Installing detail never rendered');
  // Frames arrive on the roomless broadcast; the tile's lib consumes them.
  offline.offlineInstallFrame({ kind: 'stt', phase: 'engine', bytesFetched: 47_185_920, bytesTotal: 125_829_120, message: 'Downloading whisper.cpp engine' });
  offline.offlineInstallFrame({ kind: 'stt', phase: 'engine', bytesFetched: 48_234_496, bytesTotal: 125_829_120, message: 'Downloading whisper.cpp engine' });
  await sleep(300); // the speed EMA needs a >250 ms span between frames
  offline.offlineInstallFrame({ kind: 'stt', phase: 'engine', bytesFetched: 52_428_800, bytesTotal: 125_829_120, message: 'Downloading whisper.cpp engine' });
  await until(() => {
    const el = [...doc.querySelectorAll('[role="status"]')].find((n) => n.textContent.includes('Downloading engine'));
    return el && el.textContent.includes('of') && el.getAttribute('title') === el.textContent;
  }, 'the progress line never rendered');
  const line = [...doc.querySelectorAll('[role="status"]')].find((n) => n.textContent.includes('Downloading engine'));
  assert.match(line.textContent, /Downloading engine · \d+(\.\d+)? MB of 120 MB · \d+(\.\d+)? MB\/s/, 'phase, bytes and speed in one line');
  assert.equal(line.className.includes('truncate'), true, 'the line truncates at narrow widths');
  const cancel = button('Cancel offline speech-to-text install');
  assert.ok(cancel, 'the Cancel button is missing');
  cancel.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/media/offline/stt/cancel'), 'the cancel POST never fired');
  unmount(host);
});

test('a failed install reports the server’s error and Retry posts again', async () => {
  const host = await mount({
    'GET /api/media/offline': status(),
    'POST /api/media/offline/stt/install': [202, { kind: 'stt' }],
  });
  await until(() => text().includes('Not installed'), 'the tile never rendered');
  offline.offlineInstallFrame({ kind: 'stt', phase: 'failed', error: 'model download failed: sha256 mismatch' });
  await until(() => text().includes('Install failed: model download failed: sha256 mismatch.'), 'the failure detail never rendered');
  const retry = button('Retry offline speech-to-text install');
  assert.ok(retry, 'the Retry button is missing');
  retry.click();
  await until(() => calls.filter((c) => c.url === '/api/media/offline/stt/install').length === 1, 'Retry never posted the install');
  unmount(host);
});

test('installed but not ready reads Installed; rows offer Install or Installed, never a selection', async () => {
  const models = MODELS.map((m) => ({ ...m, installed: m.id === 'ggml-tiny' }));
  const host = await mount({ 'GET /api/media/offline': status({ engineInstalled: true, models, selectedModel: 'ggml-small' }) });
  await until(() => text().includes('Installed'), 'the Installed detail never rendered');
  assert.ok(!text().includes('Ready'), 'engine plus the wrong model is not ready');
  // No row is selectable: the tile installs, the role picker selects.
  const tile = [...doc.querySelectorAll('section')].find((el) => el.textContent.includes('Offline speech-to-text'));
  assert.equal(tile.querySelector('[role="radiogroup"]'), null, 'the model list lost its radiogroup');
  assert.equal(tile.querySelector('[role="radio"]'), null, 'a model row still claims to be a radio');
  const row = (text) => [...tile.querySelectorAll('div.rounded-lg')].find((el) => el.textContent.includes(text));
  const tinyRow = row('Whisper tiny');
  const smallRow = row('recommended default');
  assert.ok(tinyRow.textContent.includes('Installed'), 'the installed model row lost its Installed mark');
  assert.equal(tinyRow.querySelector('button'), null, 'an installed model still offers Install');
  assert.ok(tile.textContent.includes('Choose an installed model in Speech to text above.'),
    'the tile lost the pointer to the role picker');
  const rowInstall = [...smallRow.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === 'Install Whisper small — recommended default (id + en)');
  assert.ok(rowInstall, 'the uninstalled model row lost its Install action');
  unmount(host);
});

test('a row Install posts that model and never writes the selection', async () => {
  const models = MODELS.map((m) => ({ ...m, installed: m.id === 'ggml-small' }));
  const host = await mount({
    'GET /api/media/offline': status({ engineInstalled: true, models, selectedModel: 'ggml-small', ready: true }),
    'POST /api/media/offline/stt/install': [202, { kind: 'stt' }],
  });
  await until(() => text().includes('Installed'), 'the tile never rendered');
  const rowInstall = [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === 'Install Whisper tiny — fastest, rough accuracy');
  assert.ok(rowInstall, 'the uninstalled model row lost its Install action');
  rowInstall.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/media/offline/stt/install'), 'the row install never posted');
  assert.deepEqual(calls.find((c) => c.url.endsWith('/stt/install')).body, { model: 'ggml-tiny' },
    'the row installs its own model');
  assert.equal(calls.some((c) => c.method === 'PATCH'), false, 'installing must not write media.stt_offline_model');
  unmount(host);
});

test('Remove asks the ticket’s confirmation and DELETEs only on confirm', async () => {
  const models = MODELS.map((m) => ({ ...m, installed: m.id === 'ggml-small' }));
  const host = await mount({
    'GET /api/media/offline': status({ engineInstalled: true, models, selectedModel: 'ggml-small', ready: true }),
    'DELETE /api/media/offline/stt': [204, null],
  });
  await until(() => text().includes('Installed'), 'the tile never rendered');
  button('Remove offline speech-to-text').click();
  await until(() => text().includes('Downloaded models will be deleted.'), 'the confirmation never opened');
  assert.equal(calls.some((c) => c.method === 'DELETE'), false, 'nothing is deleted before the owner confirms');
  const dialog = doc.querySelector('dialog');
  assert.ok(dialog, 'the confirmation is not a dialog');
  assert.ok([...dialog.querySelectorAll('button')].some((el) => el.textContent.trim() === 'Cancel'), 'the confirmation lost its Cancel button');
  const removeBtn = [...dialog.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Remove');
  assert.ok(removeBtn, 'the confirmation lost its Remove button');
  removeBtn.click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/media/offline/stt'), 'the DELETE never fired');
  unmount(host);
});

// ---- Offline text-to-speech tile ----

const VOICES = [
  {
    id: 'id_ID-news_tts-medium', label: 'Indonesian news voice (medium)', language: 'id_ID',
    sizeBytes: 63_219_593, installed: false,
    licence: { name: 'CC BY-NC-SA 4.0', url: 'https://creativecommons.org/licenses/by-nc-sa/4.0/' },
  },
  {
    id: 'en_US-libritts_r-medium', label: 'English librivox voice (medium)', language: 'en_US',
    sizeBytes: 61_000_000, installed: false, licence: null,
  },
];

const tile = (name) => [...doc.querySelectorAll('section')].find((el) => el.textContent.includes(name));
const ttsTile = () => tile('Offline text-to-speech');
const ttsStatusLine = () => ttsTile()?.querySelector('[role="status"]');
const sttStatusLine = () => tile('Offline speech-to-text')?.querySelector('[role="status"]');
const ttsInstallCalls = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/media/offline/tts/install');
const dialog = () => doc.querySelector('dialog');
const dialogButton = (label) => [...(dialog()?.querySelectorAll('button') || [])].find((el) => el.textContent.trim() === label);

test('voice tile: no Python says the fixed sentence and disables Install', async () => {
  const host = await mount({ 'GET /api/media/offline': status({}, { pythonFound: false, pythonVersion: '' }) });
  await until(() => text().includes('Offline voice needs Python 3.11 to 3.13, which was not found. Install one and try again.'),
    'the Python detail never rendered');
  const install = button('Install offline text-to-speech');
  assert.ok(install, 'the Install button is missing');
  assert.notEqual(install.disabled, false, 'Install must be disabled without Python');
  install.click();
  await sleep(30);
  assert.equal(ttsInstallCalls().length, 0, 'a disabled install still posted');
  unmount(host);
});

test('voice tile: unsupported platform offers no buttons', async () => {
  const host = await mount({ 'GET /api/media/offline': status({}, { supported: false }) });
  await until(() => ttsTile()?.textContent.includes('Not available on this system.'), 'the unavailable detail never rendered');
  assert.equal(button('Install offline text-to-speech'), undefined);
  assert.equal(button('Remove offline text-to-speech'), undefined);
  unmount(host);
});

test('voice tile: rows offer Install or Installed, never a selection', async () => {
  const installed = VOICES.map((v) => ({ ...v, installed: v.id === 'id_ID-news_tts-medium' }));
  const host = await mount({ 'GET /api/media/offline': status({}, { engineInstalled: true, voices: installed, selectedVoice: 'id_ID-news_tts-medium', ready: true }) });
  await until(() => ttsTile()?.textContent.includes('Installed'), 'the voice tile never rendered');
  const tile = ttsTile();
  assert.equal(tile.querySelector('[role="radiogroup"]'), null, 'the voice list lost its radiogroup');
  assert.equal(tile.querySelector('[role="radio"]'), null, 'a voice row still claims to be a radio');
  const row = (text) => [...tile.querySelectorAll('div.rounded-lg')].find((el) => el.textContent.includes(text));
  const licensed = row('Indonesian news voice');
  const unlicensed = row('English librivox');
  assert.ok(licensed.textContent.includes('Installed'), 'the installed voice row lost its Installed mark');
  assert.equal(licensed.querySelector('button'), null, 'an installed voice still offers Install');
  assert.ok([...unlicensed.querySelectorAll('button')].some((el) => el.getAttribute('aria-label') === 'Install English librivox voice (medium)'),
    'the uninstalled voice row lost its Install action');
  unmount(host);
});

test('voice tile: an unlicensed voice installs with consent false', async () => {
  const host = await mount({
    'GET /api/media/offline': status({}, { voices: VOICES }),
    'POST /api/media/offline/tts/install': [202, { kind: 'tts' }],
  });
  await until(() => ttsTile()?.textContent.includes('Not installed'), 'the voice tile never rendered');
  const rowInstall = [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === 'Install English librivox voice (medium)');
  assert.ok(rowInstall, 'the unlicensed voice row lost its Install action');
  rowInstall.click();
  await until(() => ttsInstallCalls().length === 1, 'the install POST never fired');
  assert.deepEqual(ttsInstallCalls()[0].body, { voice: 'en_US-libritts_r-medium', consent: false },
    'an unlicensed voice posts consent false');
  assert.equal(dialog(), null, 'an unlicensed voice opened the consent step');
  unmount(host);
});

test('voice tile: a licensed voice asks consent first, then posts consent true', async () => {
  const host = await mount({
    'GET /api/media/offline': status({}, { voices: VOICES }),
    'POST /api/media/offline/tts/install': [202, { kind: 'tts' }],
  });
  await until(() => ttsTile()?.textContent.includes('Not installed'), 'the voice tile never rendered');
  button('Install offline text-to-speech').click();
  await until(() => dialog()?.textContent.includes('Install a voice with a non-commercial licence?'), 'the consent step never opened');
  assert.equal(ttsInstallCalls().length, 0, 'the install posted before consent');
  const d = dialog();
  assert.ok(d.textContent.includes("This voice's training data is licensed CC BY-NC-SA 4.0."), 'the body lost the licence name');
  const link = d.querySelector('a');
  assert.equal(link?.getAttribute('href'), 'https://creativecommons.org/licenses/by-nc-sa/4.0/', 'the licence link lost the server URL');
  assert.equal(link?.getAttribute('target'), '_blank');
  assert.equal(link?.getAttribute('rel'), 'noopener noreferrer');
  assert.equal(link?.textContent.trim(), 'Read the licence');
  // Cancel closes the step and sends nothing.
  dialogButton('Cancel').click();
  await until(() => dialog() === null, 'Cancel did not close the consent step');
  assert.equal(ttsInstallCalls().length, 0, 'Cancel still posted the install');
  // Accept posts consent true for the licensed voice.
  button('Install offline text-to-speech').click();
  await until(() => dialog() !== null, 'the consent step did not reopen');
  dialogButton('Accept and install').click();
  await until(() => ttsInstallCalls().length === 1, 'Accept never posted the install');
  assert.deepEqual(ttsInstallCalls()[0].body, { voice: 'id_ID-news_tts-medium', consent: true },
    'a licensed voice posts consent true');
  unmount(host);
});

test('voice tile: tts frames drive its progress and done; stt frames stay on the STT tile', async () => {
  const installed = VOICES.map((v) => ({ ...v, installed: true }));
  let current = status(
    { installing: true },
    { installing: true, engineInstalled: true, voices: installed, selectedVoice: 'id_ID-news_tts-medium', ready: false },
  );
  const host = await mount({ 'GET /api/media/offline': () => current });
  await until(() => ttsTile()?.textContent.includes('Installing…'), 'the voice tile never showed Installing');
  await until(() => tile('Offline speech-to-text')?.textContent.includes('Installing…'), 'the STT tile never showed Installing');
  // An stt frame paints only the STT tile's progress line.
  offline.offlineInstallFrame({ kind: 'stt', phase: 'engine', bytesFetched: 12 * 1024 * 1024, bytesTotal: 24 * 1024 * 1024, message: 'Downloading whisper.cpp engine' });
  await until(() => sttStatusLine()?.textContent.includes('Downloading engine'), 'the STT progress line never rendered');
  assert.equal(ttsStatusLine(), null, 'an stt frame painted the voice tile');
  // A tts frame paints the voice tile's progress line.
  offline.offlineInstallFrame({ kind: 'tts', phase: 'engine', bytesFetched: 10 * 1024 * 1024, bytesTotal: 20 * 1024 * 1024, message: 'Downloading piper 1.9.1' });
  await until(() => ttsStatusLine()?.textContent.includes('Downloading engine'), 'the voice progress line never rendered');
  assert.ok(ttsStatusLine().textContent.includes('10 MB of 20 MB'), 'the voice progress lost its bytes');
  assert.ok(sttStatusLine().textContent.includes('12 MB of 24 MB'), 'the STT progress line moved');
  // Done reloads the status; the tile reads Installed without naming a voice.
  current = status(
    { installing: false, ready: true },
    { installing: false, engineInstalled: true, voices: installed, selectedVoice: 'id_ID-news_tts-medium', ready: true },
  );
  offline.offlineInstallFrame({ kind: 'tts', phase: 'done' });
  // Rows already read Installed for installed voices, so the wait is on the
  // header detail line — the p that carries the tile's state word.
  const detail = () => [...ttsTile().querySelectorAll('p')]
    .find((p) => p.className.includes('mt-0.5'));
  await until(() => detail()?.textContent.trim() === 'Installed', 'the voice tile never read installed');
  assert.equal(detail()?.textContent.trim(), 'Installed', 'the header still names the selected voice');
  assert.equal(ttsStatusLine(), null, 'the progress line outlived done');
  unmount(host);
});

test('voice tile: Remove asks confirm, DELETEs, and keeps Ready until the 204', async () => {
  const installed = VOICES.map((v) => ({ ...v, installed: v.id === 'id_ID-news_tts-medium' }));
  let current = status({}, { engineInstalled: true, voices: installed, selectedVoice: 'id_ID-news_tts-medium', ready: true });
  let release;
  const host = await mount({
    'GET /api/media/offline': () => current,
    'DELETE /api/media/offline/tts': () => new Promise((res) => {
      release = () => { current = status({}, { voices: VOICES }); res([204, null]); };
    }),
  });
  await until(() => ttsTile()?.textContent.includes('Installed'), 'the voice tile never read installed');
  button('Remove offline text-to-speech').click();
  await until(() => dialog()?.textContent.includes('Downloaded voices will be deleted.'), 'the confirmation never opened');
  assert.equal(calls.some((c) => c.method === 'DELETE'), false, 'nothing is deleted before the owner confirms');
  dialogButton('Remove').click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/media/offline/tts'), 'the DELETE never fired');
  await sleep(30);
  assert.ok(ttsTile()?.textContent.includes('Installed'), 'the tile cleared its state before the 204');
  release();
  await until(() => ttsTile()?.textContent.includes('Not installed'), 'the tile never returned to the install state');
  unmount(host);
});
