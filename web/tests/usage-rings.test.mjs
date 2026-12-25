// Usage rings (#429): the footer holds one Usage button that opens the
// panel; only a reading that needsAttention earns a ring above it. The
// socket upsert, ring-window naming and colours, kind lines, and the
// empty render state are unchanged contracts.
import { calls, mockApi, sockets, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { UsageRings, usageDescription, usageRingTone, usageWindowName, needsAttention } = await import('../components/usage-rings.js');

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

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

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

test('description carries the kind words, plan, and other windows', () => {
  const text = usageDescription(reading({
    kind: 'provider', id: 'opencodego', name: 'OpenCodeGo', provider: 'opencode', plan: '',
    primary: { label: '', usedPercent: 1, windowMinutes: 300, resetsAt: null },
    secondary: { label: '', usedPercent: 89, windowMinutes: 43200, resetsAt: null },
    others: [{ label: '', usedPercent: 71, windowMinutes: 10080, resetsAt: null }],
  }));
  const lines = text.split('\n');
  assert.equal(lines[0], 'OpenCodeGo · API provider');
  assert.ok(lines.includes('5-hour: 1% used'));
  assert.ok(lines.includes('Monthly: 89% used'));
  assert.ok(lines.includes('Weekly: 71% used'));
});

test('agent descriptions use the ACP agent kind label', () => {
  assert.equal(usageDescription(reading()).split('\n')[0], 'Claude Agent · ACP agent · pro');
});

test('ring colours cross the warning and danger thresholds', () => {
  assert.equal(usageRingTone(69.9), 'accent');
  assert.equal(usageRingTone(70), 'warn');
  assert.equal(usageRingTone(89.9), 'warn');
  assert.equal(usageRingTone(90), 'bad');
});

// ---------- the footer button and the panel ----------

async function draw(readings, { compact = false } = {}) {
  state.usage = readings;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${UsageRings} compact=${compact} />`, host);
  await sleep(20);
  return host;
}

const usageButton = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'dialog');
const rings = (host) => [...host.querySelectorAll('button[data-usage-ring]')];
const subjects = (host) => [...host.querySelectorAll('[data-usage-subject]')];
const subject = (host, key) => host.querySelector(`[data-usage-subject="${key}"]`);
const openPanel = async (host) => { usageButton(host).click(); await sleep(20); };
const key = (host, k) => { const e = new Ev('keydown', { bubbles: true }); e.key = k; host.dispatchEvent(e); };

test('an empty usage list renders nothing', async () => {
  const host = await draw([]);
  try { assert.ok(host.querySelector('[data-usage-rings]') === null); }
  finally { render(null, host); host.remove(); }
});

test('with nothing near a limit there is one Usage button and a closed panel', async () => {
  const host = await draw([reading()]);
  try {
    assert.equal(rings(host).length, 0, 'a calm reading earned a ring');
    const labelled = [...host.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Usage');
    assert.equal(labelled.length, 1, 'the footer did not hold exactly one Usage button');
    assert.equal(subjects(host).length, 0, 'the panel rendered while closed');
    assert.ok(host.querySelector('[role="dialog"]') === null, 'the panel dialog rendered while closed');
  } finally { render(null, host); host.remove(); }
});

test('needsAttention follows the window and balance thresholds', async () => {
  const win = (usedPercent) => ({ label: '', usedPercent, windowMinutes: 300, resetsAt: null });
  assert.equal(needsAttention(reading({ primary: win(69.9), secondary: null })), false);
  assert.equal(needsAttention(reading({ primary: win(70), secondary: null })), true);
  assert.equal(needsAttention(reading({ primary: win(16), secondary: null, others: [win(71)] })), true, 'an others window at the threshold did not count');
  assert.equal(needsAttention(reading({ primary: null, secondary: null, balance: { amount: '1', currency: 'USD', tone: 'neutral' } })), false);
  assert.equal(needsAttention(reading({ primary: null, secondary: null, balance: { amount: '1', currency: 'USD', tone: 'warn' } })), true);
  assert.equal(needsAttention(reading({ primary: null, secondary: null, balance: { amount: '1', currency: 'USD', tone: 'bad' } })), true);

  const host = await draw([
    reading({ id: 'calm', primary: win(69.9), secondary: null }),
    reading({ id: 'hot', primary: win(70), secondary: null }),
  ]);
  try {
    assert.equal(rings(host).length, 1, 'only the hot reading earned a ring');
    assert.equal(rings(host)[0].getAttribute('data-usage-ring'), 'agent:hot');
  } finally { render(null, host); host.remove(); }
});

test('six hot readings show four rings, three when compact, and the panel lists all six', async () => {
  const hot = (id) => reading({ id, name: 'Agent ' + id, primary: { label: '', usedPercent: 80, windowMinutes: 300, resetsAt: null } });
  const list = ['a', 'b', 'c', 'd', 'e', 'f'].map(hot);
  const host = await draw(list);
  try {
    assert.equal(rings(host).length, 4, 'the ring row did not cap at four');
    await openPanel(host);
    assert.equal(subjects(host).length, 6, 'the panel did not list every reading');
  } finally { render(null, host); host.remove(); }

  const compactHost = await draw(list, { compact: true });
  try {
    assert.equal(rings(compactHost).length, 3, 'the compact ring row did not cap at three');
    await openPanel(compactHost);
    assert.equal(subjects(compactHost).length, 6, 'the compact panel did not list every reading');
  } finally { render(null, compactHost); compactHost.remove(); }
});

test('the Usage button and a ring both open the panel; aria-expanded and the close paths follow', async () => {
  const host = await draw([
    reading({ id: 'calm', name: 'Calm', primary: { label: '', usedPercent: 10, windowMinutes: 300, resetsAt: null } }),
    reading({ id: 'hot', name: 'Hot', primary: { label: '', usedPercent: 95, windowMinutes: 300, resetsAt: null } }),
  ]);
  try {
    const btn = usageButton(host);
    assert.equal(btn.getAttribute('aria-expanded'), 'false');
    btn.click();
    await sleep(20);
    assert.equal(subjects(host).length, 2, 'the Usage button did not open the panel');
    assert.equal(btn.getAttribute('aria-expanded'), 'true');
    btn.click();
    await sleep(20);
    assert.equal(subjects(host).length, 0, 'the Usage button did not close the panel');
    assert.equal(btn.getAttribute('aria-expanded'), 'false');

    rings(host)[0].click();
    await sleep(20);
    assert.equal(subjects(host).length, 2, 'the ring did not open the panel');
    assert.equal(btn.getAttribute('aria-expanded'), 'true', 'the ring open did not flip aria-expanded');

    key(host, 'Escape');
    await sleep(20);
    assert.equal(subjects(host).length, 0, 'Escape did not close the panel');

    btn.click();
    await sleep(20);
    assert.equal(subjects(host).length, 2, 'the panel did not reopen');
    doc.body.dispatchEvent(new Ev('pointerdown', { bubbles: true }));
    await sleep(20);
    assert.equal(subjects(host).length, 0, 'an outside pointerdown did not close the panel');
  } finally { render(null, host); host.remove(); }
});

test('panel rows carry the same kind words as the description', async () => {
  const host = await draw([
    reading({ kind: 'provider', id: 'opencodego', name: 'OpenCodeGo', provider: 'opencode', plan: '' }),
    reading({ id: 'claude', name: 'Claude Agent', provider: 'claude', plan: 'pro' }),
  ]);
  try {
    await openPanel(host);
    const provider = subject(host, 'provider:opencodego');
    const agent = subject(host, 'agent:claude');
    assert.ok(provider.textContent.includes('API provider'), 'the provider row lost its kind word');
    assert.ok(agent.textContent.includes('ACP agent · pro'), 'the agent row lost its kind words');
    assert.equal(provider.textContent.includes('API provider ·'), false, 'an empty plan added a dangling separator');
  } finally { render(null, host); host.remove(); }
});

test('panel rows show windows, the money line, and the error line', async () => {
  const twoHoursAgo = new Date(Date.now() - 2 * 3600_000).toISOString();
  const host = await draw([
    reading({
      id: 'win', name: 'Win',
      primary: { label: '', usedPercent: 42.24, windowMinutes: 300, resetsAt: null },
      secondary: { label: 'Auto', usedPercent: 5, windowMinutes: 10080, resetsAt: null },
      others: [{ label: '', usedPercent: 71, windowMinutes: 1440, resetsAt: null }],
      balance: { amount: '4.21', currency: 'USD', asOf: new Date().toISOString(), tone: 'neutral' },
      spend: { today: '0.30', month: '12.00', currency: 'USD' },
    }),
    reading({ id: 'never', name: 'Never', readAt: null, error: 'sign-in expired or refused', primary: null, secondary: null }),
    reading({ id: 'stale', name: 'Stale', readAt: twoHoursAgo, error: 'offline', primary: null, secondary: null }),
    reading({ id: 'quiet', name: 'Quiet', primary: null, secondary: null }),
  ]);
  try {
    await openPanel(host);
    const win = subject(host, 'agent:win');
    assert.ok(win.textContent.includes('5-hour: 42.2% used'), `window line: ${win.textContent}`);
    assert.ok(win.textContent.includes('Auto: 5% used'), 'the labelled window lost its name');
    assert.ok(win.textContent.includes('Daily: 71% used'), 'the others window did not render');
    assert.ok(win.textContent.includes('Balance $4.21 · today $0.30 · this month $12.00'), `money line: ${win.textContent}`);

    const never = subject(host, 'agent:never');
    assert.ok(never.textContent.includes('Never read — sign-in expired or refused'), `never-read line: ${never.textContent}`);

    const stale = subject(host, 'agent:stale');
    assert.ok(stale.textContent.includes('Last read 2 h ago — offline'), `stale line: ${stale.textContent}`);

    const quiet = subject(host, 'agent:quiet');
    assert.ok(quiet.textContent.includes('No limits reported'), 'the empty reading did not say so');
  } finally { render(null, host); host.remove(); }
});

test('a row Refresh posts the refresh route and disables while in flight', async () => {
  let release;
  mockApi({
    'POST /api/usage/agent/claude/refresh': () => new Promise((resolve) => {
      release = () => resolve(reading());
    }),
  });
  const host = await draw([reading()]);
  try {
    await openPanel(host);
    const btn = [...subject(host, 'agent:claude').querySelectorAll('button')]
      .find((b) => b.getAttribute('aria-label') === 'Refresh Claude Agent');
    assert.ok(btn, 'no Refresh button on the row');
    btn.click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/usage/agent/claude/refresh'), 'the refresh was not posted');
    const refreshButton = () => [...subject(host, 'agent:claude').querySelectorAll('button')]
      .find((b) => b.getAttribute('aria-label') === 'Refresh Claude Agent');
    await until(() => refreshButton()?.hasAttribute('disabled') === true, 'the Refresh button stayed enabled while refreshing');
    release();
    await until(() => refreshButton() && !refreshButton().hasAttribute('disabled'), 'the Refresh button stayed disabled after the answer', 2000);
  } finally { render(null, host); host.remove(); }
});

test('panel icons: brand logos, the provider icon route, initials on failure', async () => {
  const host = await draw([
    reading({ kind: 'agent', id: 'devin', name: 'Devin', provider: 'devin', plan: '' }),
    reading({ kind: 'agent', id: 'agy', name: 'Antigravity CLI', provider: 'antigravity', plan: '' }),
    reading({ kind: 'provider', id: 'together', name: 'Together', provider: '', plan: '' }),
    reading({ kind: 'agent', id: 'mystery', name: 'Mystery', provider: '', plan: '' }),
  ]);
  try {
    await openPanel(host);
    const devin = subject(host, 'agent:devin');
    assert.ok([...devin.querySelectorAll('svg path')].some((p) => (p.getAttribute('d') || '').startsWith('M2.033 9.867')), 'the Devin brand path is missing');
    assert.ok(devin.querySelector('img') === null);

    const agy = subject(host, 'agent:agy');
    assert.ok([...agy.querySelectorAll('svg path')].some((p) => (p.getAttribute('d') || '').startsWith('M21.751 22.607')), 'the Antigravity brand path is missing');
    assert.ok(agy.querySelector('img') === null);

    const together = subject(host, 'provider:together');
    const img = together.querySelector('img');
    assert.ok(img, 'the provider icon route img is missing');
    assert.equal(img.getAttribute('src'), '/api/usage/provider/together/icon');
    img.dispatchEvent(new Ev('Error', { bubbles: true }));
    await sleep(20);
    assert.ok(together.querySelector('img') === null, 'the failed icon kept rendering');
    assert.equal(together.querySelector('[data-usage-initial]')?.textContent, 'T', 'the icon fallback is not the initial');

    const mystery = subject(host, 'agent:mystery');
    assert.ok(mystery.querySelector('img') === null, 'an unknown ACP agent got an img');
    assert.equal(mystery.querySelector('[data-usage-initial]')?.textContent, 'M', 'the unknown agent lost its initial');
  } finally { render(null, host); host.remove(); }
});

test('meter states: unreadable dashed, quiet none, stale dimmed, no-data tracks', async () => {
  const host = await draw([
    reading({ id: 'dead', name: 'Dead', readAt: null, error: 'sign-in expired or refused', primary: null, secondary: null }),
    reading({ id: 'quiet', name: 'Quiet', readAt: null, error: '', primary: null, secondary: null }),
    reading({ id: 'old', name: 'Old', stale: true, primary: { label: '', usedPercent: 40, windowMinutes: 300, resetsAt: null } }),
    reading({ id: 'nodata', name: 'NoData', readAt: null, primary: { label: '', usedPercent: 40, windowMinutes: 300, resetsAt: null } }),
  ]);
  try {
    await openPanel(host);
    const dead = subject(host, 'agent:dead');
    const deadCircles = [...dead.querySelectorAll('circle')];
    assert.equal(deadCircles.length, 1, 'the unreadable reading is not a single dashed circle');
    assert.equal(deadCircles[0].getAttribute('stroke-dasharray'), '3 3');
    assert.equal(deadCircles[0].getAttribute('stroke'), 'var(--faint)');

    const quiet = subject(host, 'agent:quiet');
    assert.equal(quiet.querySelectorAll('circle').length, 0, 'a quiet reading drew a circle');
    const quietMeter = [...quiet.querySelectorAll('svg')].find((el) => el.getAttribute('viewBox') === '0 0 36 36');
    assert.ok(quietMeter === undefined, 'a quiet reading drew a meter');

    const old = subject(host, 'agent:old');
    const oldSvg = [...old.querySelectorAll('svg')].find((el) => el.getAttribute('viewBox') === '0 0 36 36');
    assert.ok(oldSvg?.classList.contains('opacity-45'), 'the stale meter is not dimmed');

    const nodata = subject(host, 'agent:nodata');
    assert.ok(nodata.querySelectorAll('circle').length > 0, 'a no-data window reading lost its tracks');
    assert.ok(nodata.querySelector('[data-ring-tone]') === null, 'a no-data window reading drew a tone arc');
  } finally { render(null, host); host.remove(); }
});
