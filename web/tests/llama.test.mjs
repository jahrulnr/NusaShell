// Settings → Runtimes → llama.cpp and the setup step for local models: what
// is suggested for this computer, how a download moves and ends, and that a
// model too large for the computer is the owner's to install all the same.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import {
  jobText, llamaFrame, llamaSnapshot, loadLlama, machineText, resetLlama, roleHolder, serverState, suggestions, tokensText,
} from '../lib/llama.js';

installDOM();
const { Llama } = await import('../components/llama.js');
const { LocalStep } = await import('../components/setup-local.js');
const { needsSetup } = await import('../components/setup.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const good = { level: 'good', reason: 'Needs about 1 GB of this computer\'s 16 GB of memory.' };
const pick = (x) => ({ quant: 'Q8_0', sizeBytes: 60 << 20, licence: 'MIT', languages: '100+ languages', speaks: '', page: 'a/page', limit: '', fit: good, recommended: false, installedId: '', ...x });
const PICKS = [
  pick({ kind: 'embedding', repo: 'a/bekko', label: 'Bekko', recommended: true }),
  pick({ kind: 'embedding', repo: 'a/akal', label: 'Akal', speaks: 'id', languages: 'Indonesian, English' }),
  pick({ kind: 'llm', repo: 'a/frog', quant: 'Q4_K_M', label: 'Frog 4B', sizeBytes: 3 * 2 ** 30, recommended: true }),
  pick({ kind: 'llm', repo: 'a/giant', label: 'Giant 70B', sizeBytes: 40 * 2 ** 30, fit: { level: 'too_big', reason: 'Needs about 42 GB of memory.' } }),
];
const model = (x) => ({ id: 'bekko-q8_0', kind: 'embedding', label: 'Bekko', repo: 'a/bekko', path: '', licence: 'MIT', sizeBytes: 100, haveBytes: 100, state: 'ready', problem: '', load: '', roles: [], context: 2048, contextSet: 0, contextLimit: 8192, contextBytes: 0, dimensions: 384, images: false, ...x });
const status = (x = {}) => ({
  providerId: 'nusashell-llama',
  machine: { os: 'linux', arch: 'amd64', cpu: 'i5', cores: 10, memoryBytes: 15.7 * 2 ** 30, diskFreeBytes: 100 * 2 ** 30, gpus: [], graphics: false, ...x.machine },
  runtime: {
    installed: true, versions: [{ id: 'v', build: 'cpu', buildLabel: 'Processor (CPU)', version: '1.3.0', tag: 'b13865', commit: '', active: true, usable: true, reason: '', installedAt: null }],
    builds: [{ id: 'cpu', label: 'Processor (CPU)', recommended: true }], buildReason: 'No card.', latest: null, updateAvailable: false,
    server: { state: 'running', port: 9947, reason: '' }, enabled: true, idleMinutes: 5, maxLoaded: 0, maxLoadedAuto: 6, ...x.runtime,
  },
  models: x.models || [], picks: x.picks || PICKS, jobs: x.jobs || [],
});

let host = null;
const mount = (view, routes = {}) => {
  mockApi({
    'GET /api/llama/latest': { version: '1.3.0', tag: 'b13865' }, 'GET /api/llama/neighbours': { items: [] },
    'GET /api/llama/catalog': { items: [], next: '' }, 'GET /api/llama': status(), 'GET /api/settings': { models: {} },
    'GET /api/media/offline': { stt: {}, tts: {} }, ...routes,
  });
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(view, host);
};
const text = () => host.textContent;
const button = (name) => [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || b.textContent).trim() === name);

beforeEach(() => {
  resetLlama();
  calls.length = 0;
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
});
afterEach(() => { if (host) { render(null, host); host.remove(); host = null; } mockApi(); });

test('a model too large for this computer is not among the suggestions', () => {
  assert.deepEqual(suggestions(status(), 'llm', 'en-US').map((p) => p.label), ['Frog 4B']);
});

test('a model made for the browser’s language goes first and says why', () => {
  const [first, second] = suggestions(status(), 'embedding', 'id-ID');
  assert.equal(first.label, 'Akal');
  assert.ok(first.recommended && !second.recommended);
  assert.match(first.why, /Indonesian/);
  assert.equal(suggestions(status(), 'embedding', 'en')[0].label, 'Bekko');
});

test('memory reads as it is sold, and a context as its maker writes it', () => {
  assert.equal(machineText(status().machine), '16 GB memory · 10 cores · no separate graphics card');
  assert.equal(tokensText(32768), '32K');
});

test('a download’s line carries its size, its speed, and nothing it does not know', () => {
  assert.equal(jobText({ phase: 'download', done: 45 << 20, total: 120 << 20 }, 3 << 20), 'Downloading · 45 MB of 120 MB · 3.0 MB/s');
  assert.equal(jobText({ phase: 'check', message: 'Waiting for llama.cpp' }), 'Waiting for llama.cpp');
  assert.equal(jobText({ phase: 'queued' }), 'Waiting');
});

test('a job’s frames move it, a failure stays, and a finished one goes', async () => {
  mockApi({ 'GET /api/llama': status() });
  await loadLlama();
  llamaFrame({ job: { id: 'j1', kind: 'model', target: 'x', label: 'X', phase: 'download', done: 1, total: 2 } });
  assert.equal(llamaSnapshot().data.jobs[0].done, 1);
  llamaFrame({ job: { id: 'j1', kind: 'model', target: 'x', label: 'X', phase: 'failed', error: 'no' } });
  assert.equal(llamaSnapshot().data.jobs[0].error, 'no');
  llamaFrame({ job: { id: 'j1', kind: 'model', target: 'x', label: 'X', phase: 'done', message: 'X is ready.' } });
  assert.equal(llamaSnapshot().data.jobs.length, 0);
});

test('a later answer is never replaced by an earlier question’s', async () => {
  let release;
  const slow = new Promise((r) => { release = r; });
  let n = 0;
  mockApi({ 'GET /api/llama': async () => { n++; if (n === 1) { await slow; return status(); } return status({ models: [model()] }); } });
  const first = loadLlama();
  await loadLlama();
  release();
  await first;
  assert.equal(llamaSnapshot().data.models.length, 1);
});

test('the server’s word covers off, failed, and not installed', () => {
  assert.equal(serverState(status()).text, 'Running · v1.3.0');
  assert.equal(serverState(status({ runtime: { enabled: false } })).text, 'Off · v1.3.0');
  assert.equal(serverState(status({ runtime: { server: { state: 'failed', port: 0, reason: 'x' } } })).tone, 'bad');
  assert.equal(serverState(status({ runtime: { installed: false, versions: [] } })).text, 'Not installed');
});

test('who speaks now is named, the offline engine included', () => {
  const offline = { tts: { ready: true, selectedVoice: 'v', voices: [{ id: 'v', label: 'Indonesian news voice' }] } };
  assert.deepEqual(roleHolder('tts', { models: {} }, [], offline), { text: 'Indonesian news voice', via: 'Piper, offline', local: false });
  assert.equal(roleHolder('tts', { models: { speech: { provider: 'here', model: 'kokoro' } } }, [{ id: 'here', managed: true, models: [] }], offline).local, true);
  assert.equal(roleHolder('embedding', { models: {} }), null);
});

test('the tab installs a suggestion and shows its progress', async () => {
  mount(html`<${Llama} arg="embedding" />`, {
    'POST /api/llama/models': [202, { id: 'j1', kind: 'model', target: 'bekko-q8_0', label: 'Bekko', phase: 'queued', done: 0, total: 100 }],
  });
  await until(() => button('Install Bekko'), 'the suggestion never showed');
  mockApi({
    'POST /api/llama/models': [202, { id: 'j1', kind: 'model', target: 'bekko-q8_0', label: 'Bekko', phase: 'queued', done: 0, total: 100 }],
    'GET /api/llama/catalog': { items: [], next: '' }, 'GET /api/settings': { models: {} },
    'GET /api/llama': status({ models: [model({ state: 'partial', haveBytes: 0 })], jobs: [{ id: 'j1', kind: 'model', target: 'bekko-q8_0', label: 'Bekko', phase: 'download', done: 50, total: 100 }] }),
  });
  button('Install Bekko').click();
  await until(() => button('Stop Bekko'), 'the download never showed');
  const sent = calls.find((c) => c.method === 'POST' && c.url === '/api/llama/models');
  assert.deepEqual(sent.body, { repo: 'a/bekko', quant: 'Q8_0', kind: 'embedding', use: true });
});

test('a model that does not load says why and can be checked again', async () => {
  mount(html`<${Llama} arg="embedding" />`, { 'GET /api/llama': status({ models: [model({ state: 'problem', problem: 'llama.cpp could not load it: bad.' })] }) });
  await until(() => text().includes('could not load it: bad.'), 'the reason never showed');
  assert.ok(button('Check again'));
  assert.ok(!button('Use'));
});

test('a server that cannot be read shows the error with a retry', async () => {
  mount(html`<${Llama} arg="embedding" />`, { 'GET /api/llama': [500, { code: 'x', detail: 'broken pipe' }] });
  await until(() => text().includes('Could not load the local models'), 'no error');
  assert.ok(button('Retry'));
});

test('too large is a question, not a refusal', async () => {
  let asked = 0;
  const big = status({ picks: PICKS.map((p) => ({ ...p, fit: good })) });
  mount(html`<${Llama} arg="llm" />`, {
    'GET /api/llama': big,
    'POST /api/llama/models': (req) => { asked++; return req.body.force
      ? [202, { id: 'j1', kind: 'model', target: 'g', label: 'Giant', phase: 'queued', done: 0, total: 1 }]
      : [409, { code: 'model_too_big', detail: 'Needs about 42 GB of memory.' }]; },
  });
  await until(() => button('Install Giant 70B'), 'the model never showed');
  button('Install Giant 70B').click();
  await until(() => state.confirm, 'nobody asked');
  assert.match(state.confirm.body, /42 GB/);
  state.confirm.resolve(true);
  state.confirm = null;
  await until(() => asked === 2, 'the yes sent nothing');
});

const installButton = () => [...host.querySelectorAll('button')].find((b) => b.textContent.startsWith('Install'));
const mountStep = (machine) => mount(html`<${LocalStep} back=${() => null} head=${() => null} onHello=${() => {}} onHelpers=${() => {}} />`, {
  'GET /api/llama': status({ machine }),
  'POST /api/llama/models': [202, { id: 'j1', kind: 'model', target: 'x', label: 'x', phase: 'queued', done: 0, total: 1 }],
});

test('the setup step installs what is ticked in one press, small ones first', async () => {
  mountStep({ graphics: true });
  await until(installButton, 'no Install button');
  assert.ok(!text().includes('Giant 70B'));
  assert.match(installButton().textContent, /3\.1 GB/);
  installButton().click();
  await until(() => calls.filter((c) => c.method === 'POST').length === 2, 'not both were sent');
  assert.deepEqual(calls.filter((c) => c.method === 'POST').map((c) => c.body.repo), ['a/bekko', 'a/frog']);
});

test('without a graphics card no chat model is chosen beforehand, and the size follows', async () => {
  mountStep({ graphics: false });
  await until(installButton, 'no Install button');
  assert.match(installButton().textContent, /60 MB/);
  assert.ok(text().includes('Frog 4B'), 'the model is still there to choose');
  const none = [...host.querySelectorAll('[role="radio"]')].find((b) => b.textContent.includes('No local chat model'));
  assert.equal(none.getAttribute('aria-checked'), 'true');
});

test('every suggestion links to the model’s own page', async () => {
  mount(html`<${Llama} arg="llm" />`);
  await until(() => button('Install Frog 4B'), 'the suggestion never showed');
  assert.ok([...host.querySelectorAll('a')].some((a) => a.getAttribute('href') === 'https://huggingface.co/a/page'));
});

test('a computer with only a search helper still has nobody to talk to', () => {
  const s = (models) => ({ providers: { status: 'ready', items: [{ id: 'here', managed: true, models }] }, agents: { status: 'ready', items: [] } });
  assert.equal(needsSetup(s([{ id: 'e', modelType: 'embedding', listed: false }])), true);
  assert.equal(needsSetup(s([{ id: 'c', modelType: 'text', listed: true }])), false);
});
