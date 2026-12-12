// Usage rings: the socket upsert, ring-window naming and colours, kind badges,
// detail-window lines, and the empty/stale/error render states.
import { mockApi, sockets, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { UsageRings, usageDescription, usageRingTone, usageWindowName } = await import('../components/usage-rings.js');

let ws;
const reading = (over = {}) => ({
  kind: 'agent', id: 'claude', name: 'Claude Agent', provider: 'claude', plan: 'pro',
  primary: { label: '', usedPercent: 16, windowMinutes: 300, resetsAt: null },
  secondary: null, others: [], readAt: new Date().toISOString(), error: '', stale: false,
  ...over,
});

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.usage = [];
});

test('plan.usage frames append new readings and replace existing ones in place', () => {
  ws.serve({ type: 'plan.usage', payload: reading({ id: 'claude' }) });
  ws.serve({ type: 'plan.usage', payload: reading({ id: 'codex', name: 'Codex', provider: 'codex' }) });
  assert.deepEqual(state.usage.map((x) => x.id), ['claude', 'codex']);
  const replacement = reading({ id: 'claude', plan: 'max' });
  ws.serve({ type: 'plan.usage', payload: replacement });
  assert.deepEqual(state.usage.map((x) => x.id), ['claude', 'codex']);
  assert.equal(state.usage[0].plan, 'max');
});


test('a refresh 404 removes the stale reading instead of keeping the ring', async () => {
  state.usage = [reading({ id: 'claude' })];
  await chat.refreshUsage('agent', 'claude');
  assert.deepEqual(state.usage, []);
});

test('an agent and a provider with the same id upsert separately', () => {
  ws.serve({ type: 'plan.usage', payload: reading({ kind: 'agent', id: 'opencode', name: 'OpenCode', provider: 'opencode' }) });
  ws.serve({ type: 'plan.usage', payload: reading({ kind: 'provider', id: 'opencode', name: 'OpenCodeGo', provider: 'opencode', plan: '' }) });
  assert.deepEqual(state.usage.map((x) => `${x.kind}:${x.id}`), ['agent:opencode', 'provider:opencode']);
  ws.serve({ type: 'plan.usage', payload: reading({ kind: 'provider', id: 'opencode', name: 'OpenCodeGo', provider: 'opencode', error: 'offline' }) });
  assert.equal(state.usage.length, 2);
  assert.equal(state.usage[1].error, 'offline');
  assert.equal(state.usage[0].error, '');
});

test('window names follow labels and known durations', () => {
  assert.equal(usageWindowName({ label: 'Auto' }), 'Auto');
  assert.equal(usageWindowName({ windowMinutes: 300 }), '5-hour');
  assert.equal(usageWindowName({ windowMinutes: 1440 }), 'Daily');
  assert.equal(usageWindowName({ windowMinutes: 10080 }), 'Weekly');
  assert.equal(usageWindowName({ windowMinutes: 43200 }), 'Monthly');
  assert.equal(usageWindowName({ windowMinutes: 600 }), '10h');
  assert.equal(usageWindowName({ windowMinutes: null }), 'Usage');
});

test('reset text uses two-digit local time without an AM or PM suffix', () => {
  const soon = new Date(Date.now() + 2 * 3600_000).toISOString();
  const weekly = new Date(Date.now() + 3 * 24 * 3600_000).toISOString();
  const soonText = usageDescription(reading({ primary: { label: '', usedPercent: 1, windowMinutes: 300, resetsAt: soon }, secondary: null }));
  const weeklyText = usageDescription(reading({ primary: { label: '', usedPercent: 1, windowMinutes: 10080, resetsAt: weekly }, secondary: null }));
  assert.match(soonText, /resets \d{2}:\d{2}/);
  assert.match(weeklyText, /resets [A-Z][a-z]{2} \d{2}:\d{2}/);
  assert.doesNotMatch(soonText + weeklyText, /[AP]M/);
});

test('description carries the kind, plan, and other windows', () => {
  const text = usageDescription(reading({
    kind: 'provider', id: 'opencodego', name: 'OpenCodeGo', provider: 'opencode', plan: '',
    primary: { label: '', usedPercent: 1, windowMinutes: 300, resetsAt: null },
    secondary: { label: '', usedPercent: 89, windowMinutes: 43200, resetsAt: null },
    others: [{ label: '', usedPercent: 71, windowMinutes: 10080, resetsAt: null }],
  }));
  const lines = text.split('\n');
  assert.equal(lines[0], 'OpenCodeGo · API');
  assert.ok(lines.includes('5-hour: 1% used'));
  assert.ok(lines.includes('Monthly: 89% used'));
  assert.ok(lines.includes('Weekly: 71% used'));
});

test('agent descriptions use the ACP kind label', () => {
  assert.equal(usageDescription(reading()).split('\n')[0], 'Claude Agent · ACP · pro');
});

test('ring colours cross the warning and danger thresholds', () => {
  assert.equal(usageRingTone(69.9), 'accent');
  assert.equal(usageRingTone(70), 'warn');
  assert.equal(usageRingTone(89.9), 'warn');
  assert.equal(usageRingTone(90), 'bad');
});

async function draw(readings) {
  state.usage = readings;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${UsageRings} />`, host);
  await sleep(20);
  return host;
}

test('an empty usage list renders nothing', async () => {
  const host = await draw([]);
  try { assert.equal(host.querySelector('[data-usage-rings]'), null); }
  finally { render(null, host); host.remove(); }
});

test('kind badges distinguish ACP agents and API providers', async () => {
  const host = await draw([
    reading({ kind: 'agent', id: 'opencode', provider: 'opencode' }),
    reading({ kind: 'provider', id: 'opencodego', provider: 'opencode' }),
  ]);
  try {
    const badges = [...host.querySelectorAll('[data-usage-kind]')].map((x) => x.textContent);
    assert.deepEqual(badges, ['ACP', 'API']);
  } finally { render(null, host); host.remove(); }
});

test('stale rings are dimmed and error without data has tracks, no progress, and a danger dot', async () => {
  const staleHost = await draw([reading({ stale: true, error: 'offline' })]);
  try { assert.ok(staleHost.querySelector('svg').classList.contains('opacity-45')); }
  finally { render(null, staleHost); staleHost.remove(); }

  const failed = reading({ readAt: null, error: 'sign-in expired or refused' });
  const host = await draw([failed]);
  try {
    assert.ok(host.querySelector('[data-error-dot]'), 'danger dot missing');
    assert.equal(host.querySelectorAll('circle').length, 2, 'only the two track circles should render');
    assert.equal(host.querySelector('[data-ring-tone]'), null);
    assert.ok(host.querySelector('button').getAttribute('data-tip').includes('sign-in expired or refused'));
  } finally { render(null, host); host.remove(); }
});

test('a Devin reading uses the Devin brand logo', async () => {
  const host = await draw([reading({ id: 'devin', name: 'Devin', provider: 'devin' })]);
  try {
    const svg = host.querySelector('button span svg');
    assert.ok(svg, 'brand svg missing');
    assert.equal(host.querySelector('img'), null);
    assert.ok(svg.querySelector('path').getAttribute('d').startsWith('M2.033 9.867'));
  } finally { render(null, host); host.remove(); }
});

test('an Antigravity reading uses the Antigravity brand logo', async () => {
  const host = await draw([reading({ id: 'agy', name: 'Antigravity CLI', provider: 'antigravity' })]);
  try {
    const svg = host.querySelector('button span svg');
    assert.ok(svg, 'brand svg missing');
    assert.equal(host.querySelector('img'), null);
    assert.ok(svg.querySelector('path').getAttribute('d').startsWith('M21.751 22.607'));
  } finally { render(null, host); host.remove(); }
});

test('an unknown API host uses the provider icon route', async () => {
  const host = await draw([reading({ kind: 'provider', id: 'together', name: 'Together', provider: '' })]);
  try {
    const img = host.querySelector('img');
    assert.ok(img, 'provider icon img missing');
    assert.equal(img.getAttribute('src'), '/api/usage/provider/together/icon');
    assert.equal(img.getAttribute('class'), 'size-3.5 rounded-sm grayscale');
  } finally { render(null, host); host.remove(); }
});

test('a provider icon image error falls back to the robot', async () => {
  const host = await draw([reading({ kind: 'provider', id: 'together', name: 'Together', provider: '' })]);
  try {
    const img = host.querySelector('img');
    assert.ok(img, 'provider icon img missing');
    img.dispatchEvent(new Ev('Error', { bubbles: true }));
    await sleep(20);
    assert.equal(host.querySelector('img'), null);
    const svg = host.querySelector('button span svg');
    assert.ok(svg, 'fallback robot svg missing');
    assert.equal(svg.querySelector('path').getAttribute('d'), 'M6 8h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM12 4v4M9 13h.01M15 13h.01M9.5 16h5');
  } finally { render(null, host); host.remove(); }
});

test('an unknown ACP agent stays the robot', async () => {
  const host = await draw([reading({ kind: 'agent', id: 'mystery', name: 'Mystery', provider: '' })]);
  try {
    assert.equal(host.querySelector('img'), null);
    const svg = host.querySelector('button span svg');
    assert.ok(svg, 'robot svg missing');
    assert.equal(svg.querySelector('path').getAttribute('d'), 'M6 8h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM12 4v4M9 13h.01M15 13h.01M9.5 16h5');
  } finally { render(null, host); host.remove(); }
});
