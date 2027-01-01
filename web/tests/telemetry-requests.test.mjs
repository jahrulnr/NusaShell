// Telemetry → Requests: the speed column names what an agent row measured,
// and the expanded row carries the provenance the number cannot.
import { mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { TelemetryView } = await import('../components/telemetry.js');
const { setFilters } = await import('../lib/telemetry.js');

const AT = new Date(Date.UTC(2026, 11, 9, 10, 0, 0)).toISOString();
const callRow = (patch = {}) => ({
  id: 0, at: AT, conversationId: 'c_1', title: 'Measured thread', deleted: false,
  runtime: 'harness', runtimeId: 'fake', model: 'fake-fast', purpose: 'turn',
  stream: true, failed: false, statusCode: 0, errorKind: '', error: '', finishReason: 'end_turn',
  input: 0, cacheRead: 0, cacheWrite: 0, output: 0, costUsd: null,
  durationMs: 0, ttftMs: 0, outputEstimated: false, modelMs: 0,
  requestBytes: 0, messages: 0, tools: 0, toolSchemaBytes: 0,
  ...patch,
});
const rows = [
  callRow({ id: 1, runtime: 'agent', runtimeId: 'claude', model: 'opus', output: 100, outputEstimated: true, modelMs: 2500, ttftMs: 1200, durationMs: 90000 }),
  callRow({ id: 2, runtime: 'agent', runtimeId: 'claude', model: 'opus', output: 20, outputEstimated: true, modelMs: 0, durationMs: 30000 }),
  callRow({ id: 3, runtime: 'harness', runtimeId: 'provider', model: 'fast', output: 100, modelMs: 2000, ttftMs: 1000, durationMs: 2000, service: 'chatgpt_plan',
    rawUsage: { input: 10281, cacheRead: null, cacheWrite: 0, cacheCreationInput: null, output: null, total: null } }),
  // No count and no estimate: the zero is an absence, not a measurement.
  callRow({ id: 4, runtime: 'agent', runtimeId: 'claude', model: 'opus', output: 0, outputEstimated: false, modelMs: 0, durationMs: 20000 }),
];

const routes = () => ({
  'GET /api/telemetry/usage': { range: '7d', from: '', to: '', zone: 'UTC', totals: {}, previous: {}, buckets: [], models: [] },
  'GET /api/telemetry/calls': { calls: rows, next: null },
});

const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const mount = async () => {
  setFilters({
    range: '7d', runtime: '', runtimeId: '', model: '', service: '', purpose: '', status: '',
    conversation: '', conversationTitle: '', guardContact: '', guardCheckpoint: '', guardVerdict: '',
  });
  mockApi(routes());
  chat.navigate('#/telemetry/requests');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  return host;
};
const mainRows = (host) => [...host.querySelectorAll('tbody tr')].filter((tr) => tr.querySelectorAll('td').length === 12);
const speedCell = (tr) => tr.querySelectorAll('td')[10].textContent.trim();

chat.start();

test('a call billed by something other than tokens shows what it counted', async () => {
  const noUsage = { input: null, cacheRead: null, cacheWrite: null, cacheCreationInput: null, output: null, total: null };
  const unitRows = [
    callRow({ id: 11, purpose: 'speech', model: 'tts-1', characters: 1200, seconds: 62, costUsd: 0.018, costEstimated: true, rawUsage: noUsage }),
    callRow({ id: 12, purpose: 'image', model: 'gpt-image-2', images: 2, input: 50, output: 2100, mediaInput: 40, resolution: '2k', costUsd: 0.06, costEstimated: true, service: 'chatgpt_plan' }),
    callRow({ id: 13, purpose: 'embedding', model: 'bge-m3', input: 500, modelMs: 100, costUsd: 0.000005, costEstimated: true }),
  ];
  const host = await mount();
  mockApi({ ...routes(), 'GET /api/telemetry/calls': { calls: unitRows, next: null } });
  setFilters({ purpose: 'image' });
  chat.navigate('#/telemetry/overview');
  await sleep(10);
  chat.navigate('#/telemetry/requests');
  try {
    await settle(() => host.textContent.includes('tts-1'), 'unit rows never rendered');
    const [speech, image, embedding] = mainRows(host);
    const cells = (tr) => [...tr.querySelectorAll('td')].map((td) => td.textContent.trim());
    assert.deepEqual(cells(speech).slice(3, 8), ['Speech', '—', '—', '1.2K characters · 1m 02s', '~$0.02'], 'no token count is shown where none was reported');
    assert.match(cells(image)[6], /^2K.*2 images$/);
    assert.equal(cells(embedding)[3], 'Embedding');
    assert.equal(speedCell(embedding), '5000 tok/s');

    image.click();
    await settle(() => host.textContent.includes('Cost basis'), 'the detail never opened');
    const text = host.textContent;
    assert.ok(text.includes('Your ChatGPT plan does not bill it'), 'a plan estimate must say it is not a bill');
    assert.match(text, /Resolution2k/);
    assert.match(text, /Image and audio input40 tokens/);
    embedding.click();
    await settle(() => host.textContent.includes('$0.000005'), 'the exact price of a tiny call is missing');
  } finally {
    render(null, host);
  }
});

test('the speed cell marks an agent estimate and leaves an unmeasured one empty', async () => {
  const host = await mount();
  try {
    await settle(() => mainRows(host).length === 4, 'request rows never rendered');
    const [agent, batch, harness, absent] = mainRows(host);
    assert.equal(speedCell(agent), '~40 tok/s');
    assert.equal(speedCell(batch), '—');
    assert.equal(speedCell(harness), '50 tok/s');
    assert.equal(speedCell(absent), '—');
  } finally {
    render(null, host);
  }
});

test('the expanded row explains TTFT, output, and speed provenance per runtime', async () => {
  const host = await mount();
  try {
    await settle(() => mainRows(host).length === 4, 'request rows never rendered');
    const [agent, , harness, absent] = mainRows(host);
    agent.click();
    await settle(() => host.textContent.includes('Estimated — about four characters per token'), 'agent detail never opened');
    let text = host.textContent;
    assert.ok(text.includes('Prompt write to the agent\'s first activity — a tool call counts, not only text'), 'agent TTFT scope missing');
    assert.ok(text.includes('The model worked for 2.5 s — the turn without its tool runs and owner waits'), `agent speed basis missing: ${text}`);
    assert.match(text, /ServiceUnknown/, 'a row without service must read Unknown, not a guessed plan');

    harness.click();
    await settle(() => host.textContent.includes('The whole provider request, first-token wait included'), 'harness detail never opened');
    text = host.textContent;
    assert.ok(text.includes('Provider-reported'), 'harness output provenance missing');
    assert.match(text, /ServiceChatGPT plan/, 'the captured service label missing from the detail');
    assert.ok(text.includes('Request sent to the first provider stream payload (a unary request records none)'), 'harness TTFT scope missing');
    assert.match(text, /Raw input10281/, 'a diagnostic raw count must render exactly, not rounded');
    assert.match(text, /Raw cache write0/, 'a reported raw zero must render as 0');
    assert.match(text, /Raw cache readNot reported/, 'an omitted raw counter must render as Not reported');
    assert.ok(!text.includes('The model worked for 2.5 s'), 'the agent detail stayed open');

    absent.click();
    await settle(() => host.textContent.includes('Not reported — the turn carried no output count'), 'the empty agent row claims a report');
    assert.ok(host.textContent.includes('Unmeasured — the model time is unknown'), 'the empty agent row lost its speed copy');
  } finally {
    render(null, host);
  }
});
