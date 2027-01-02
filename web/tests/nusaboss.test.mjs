// NusaBoss: system events are drawn from their typed record, the quiet
// all-clear is never a message, the sidebar line leads with what needs
// the owner, and a failed /api/boss read is an ErrorBlock — not a skeleton
// forever.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { historyItems, isPrompt, isQuietReply, newTurn, applyFrame, turnEnds, group, foldHeartbeats } from '../lib/turn.js';
import { state } from '../lib/store.js';
import { loadBoss, room as chatRoom, selection } from '../lib/chat.js';
import { bossLine } from '../components/sidebar.js';
import { BossStrip, intervalLabel } from '../components/boss.js';
import { SettingsView } from '../components/settings.js';

const event = { key: 'disk.data', source: 'disk', severity: 'urgent', title: 'Disk full' };

const sampleBoss = {
  conversationId: 'c_boss',
  workspace: '/tmp/ws',
  heartbeat: { on: true, interval: '30m0s' },
  incidents: [],
  deliveries: [],
  sources: [],
};

beforeEach(() => {
  state.boss = null;
  state.bossLoad = { status: 'loading', error: null };
  state.toasts = [];
});

test('an event line becomes an event item carrying its record, not a prompt', () => {
  const m = { id: 'm1', role: 'user', userType: 'event', event, content: 'detail', inputId: 'm1' };
  assert.equal(isPrompt(m), false);
  const [it] = historyItems([m]);
  assert.equal(it.kind, 'event');
  assert.deepEqual(it.event, event);
});

test('an event-typed line without its record falls back to a note', () => {
  const [it] = historyItems([{ id: 'm1', role: 'user', userType: 'event', content: 'x' }]);
  assert.equal(it.kind, 'note');
});

// A harness line — the runtime's own nudge or resume prompt — is never the
// owner's prompt: isPrompt says no and the transcript draws it as a note.
test('a harness line is not a prompt and draws as a note', () => {
  const m = { id: 'm1', role: 'user', userType: 'harness', content: 'Continue where you left off.' };
  assert.equal(isPrompt(m), false);
  const [it] = historyItems([m]);
  assert.equal(it.kind, 'note');
});

test('a steered event frame keeps its record on the live segment', () => {
  const t = newTurn('t1');
  applyFrame(t, { type: 'turn.steer', payload: { text: 'detail', inputId: 'm1', final: true, userType: 'event', event } });
  const seg = t.segments.at(-1);
  assert.equal(seg.userType, 'event');
  assert.deepEqual(seg.event, event);
});

test('consecutive all-clear heartbeats fold into one item; one that spoke breaks the fold', () => {
  const beat = { key: 'heartbeat', source: 'heartbeat', severity: 'routine', title: 'Scheduled heartbeat check' };
  const quiet = (n, at) => [
    { id: `e${n}`, role: 'user', userType: 'event', event: beat, content: 'snapshot', createdAt: at },
    { id: `a${n}`, role: 'assistant', content: 'HEARTBEAT_OK', toolCalls: [{ id: `t${n}`, name: 'exec', input: '{}', output: 'ok', status: 'completed' }],
      parts: [{ kind: 'tool_call', toolCallId: `t${n}` }, { kind: 'text', text: 'HEARTBEAT_OK' }] },
  ];
  const messages = [
    ...quiet(1, '2026-11-29T09:48:00Z'), ...quiet(2, '2026-11-29T10:18:00Z'), ...quiet(3, '2026-11-29T10:48:00Z'),
    { id: 'e4', role: 'user', userType: 'event', event: beat, content: 'snapshot', createdAt: '2026-11-29T11:48:00Z' },
    { id: 'a4', role: 'assistant', content: 'Disk is at 95%.' },
    ...quiet(5, '2026-11-29T12:48:00Z'),
    { id: 'u6', role: 'user', content: 'hi' },
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['heartbeats', 'event', 'text', 'heartbeats', 'user']);
  const [fold] = items;
  assert.equal(fold.runs.length, 3);
  assert.deepEqual(fold.runs.map((r) => r.at), ['2026-11-29T09:48:00Z', '2026-11-29T10:18:00Z', '2026-11-29T10:48:00Z']);
  assert.deepEqual(fold.runs[0].items.map((x) => x.kind), ['activity']);
  assert.equal(items[3].runs.length, 1);
  // The heartbeat that spoke is still a turn of its own to copy.
  assert.deepEqual([...turnEnds(items).values()], ['Disk is at 95%.']);
});

test('the quiet reply is recognised and not offered for copy', () => {
  assert.equal(isQuietReply('  HEARTBEAT_OK\n'), true);
  assert.equal(isQuietReply('HEARTBEAT_OK — but disk is low'), false);
  const ends = turnEnds([{ kind: 'event' }, { kind: 'text', text: 'HEARTBEAT_OK' }]);
  assert.equal(ends.size, 0);
});

test('the sidebar line puts an urgent incident before work and schedule', () => {
  const boss = { incidents: [{ severity: 'urgent' }], heartbeat: { on: true, interval: '30m0s' } };
  assert.deepEqual(bossLine(boss, null), { tone: 'bad', text: '1 urgent incident' });
  assert.equal(bossLine({ incidents: [], heartbeat: { on: false } }, null).text, 'Heartbeat off');
  const next = new Date(Date.now() + 10 * 60_000).toISOString();
  assert.match(bossLine({ incidents: [], heartbeat: { on: true, nextAt: next } }, null).text, /^Next check /);
});

test('the interval label reads like a person wrote it', () => {
  assert.equal(intervalLabel('30m0s'), '30m');
  assert.equal(intervalLabel('1h0m0s'), '1h');
  assert.equal(intervalLabel('1h30m0s'), '1h 30m');
});

test('a failed first /api/boss read is an error with a message, not a kept-null silence', async () => {
  mockApi({ 'GET /api/boss': [500, { code: 'internal', detail: 'boss status unavailable' }] });
  await loadBoss();
  assert.equal(state.boss, null);
  assert.equal(state.bossLoad.status, 'error');
  assert.match(state.bossLoad.error, /boss status unavailable/);
});

test('Retry after a failed /api/boss read recovers when the next answer succeeds', async () => {
  mockApi({ 'GET /api/boss': [500, { code: 'internal', detail: 'boss status unavailable' }] });
  await loadBoss();
  assert.equal(state.bossLoad.status, 'error');

  mockApi({ 'GET /api/boss': sampleBoss });
  await loadBoss();
  assert.equal(state.bossLoad.status, 'ready');
  assert.equal(state.bossLoad.error, null);
  assert.equal(state.boss.conversationId, 'c_boss');
});

test('a failed refresh keeps the last good status (no error wipe)', async () => {
  state.boss = sampleBoss;
  state.bossLoad = { status: 'ready', error: null };
  mockApi({ 'GET /api/boss': [500, { code: 'internal', detail: 'temporary' }] });
  await loadBoss();
  assert.equal(state.boss.conversationId, 'c_boss');
  assert.equal(state.bossLoad.status, 'ready');
  assert.equal(state.bossLoad.error, null);
});

test('loading is its own state before /api/boss answers', async () => {
  let release;
  const held = new Promise((r) => { release = r; });
  mockApi({
    'GET /api/boss': async () => {
      await held;
      return sampleBoss;
    },
  });
  const pending = loadBoss();
  await sleep(10);
  assert.equal(state.boss, null);
  assert.equal(state.bossLoad.status, 'loading');
  assert.equal(state.bossLoad.error, null);
  release();
  await pending;
  assert.equal(state.bossLoad.status, 'ready');
  assert.equal(state.boss.conversationId, 'c_boss');
});

test('BossStrip shows ErrorBlock with Retry on a failed load, not a skeleton', async () => {
  state.boss = null;
  state.bossLoad = { status: 'error', error: 'boss status unavailable' };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss' }} />`, host);
  await sleep(0);
  assert.ok(host.querySelector('[role="alert"]'), 'ErrorBlock is role=alert');
  assert.match(host.textContent, /Could not load NusaBoss/);
  assert.match(host.textContent, /boss status unavailable/);
  assert.ok([...host.querySelectorAll('button')].some((b) => /Retry/i.test(b.textContent)), 'Retry button');
  assert.equal(host.querySelector('.skeleton'), null, 'no skeleton while errored');
  render(null, host);
  host.remove();
});

test('BossStrip shows a loading skeleton while the first read is in flight', async () => {
  state.boss = null;
  state.bossLoad = { status: 'loading', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss' }} />`, host);
  await sleep(0);
  assert.ok(host.querySelector('.skeleton'), 'skeleton while loading');
  assert.equal(host.querySelector('[role="alert"]'), null, 'no ErrorBlock while loading');
  render(null, host);
  host.remove();
});

test('BossStrip Retry calls loadBoss and paints the strip when it succeeds', async () => {
  state.boss = null;
  state.bossLoad = { status: 'error', error: 'boss status unavailable' };
  mockApi({ 'GET /api/boss': sampleBoss });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, host);
  await sleep(0);
  const retry = [...host.querySelectorAll('button')].find((b) => /Retry/i.test(b.textContent));
  assert.ok(retry);
  retry.click();
  await sleep(40);
  assert.equal(state.bossLoad.status, 'ready');
  assert.equal(state.boss?.conversationId, 'c_boss');
  assert.match(host.textContent, /Heartbeat/);
  assert.equal(host.querySelector('[role="alert"]'), null);
  render(null, host);
  host.remove();
});


test('the sidebar and strip show only the off state while NusaBoss is off', async () => {
  const offBoss = { ...sampleBoss, enabled: false, incidents: [{ severity: 'urgent' }] };
  assert.deepEqual(bossLine(offBoss, null), { tone: 'faint', text: 'Off' });
  state.boss = offBoss;
  state.bossLoad = { status: 'ready', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss' }} />`, host);
  await sleep(0);
  assert.match(host.textContent, /NusaBoss is off/);
  const link = [...host.querySelectorAll('a')].find((a) => a.textContent.includes('Turn on in Settings'));
  assert.equal(link?.getAttribute('href'), '#/settings/boss');
  assert.equal(host.textContent.includes('Check now'), false);
  assert.equal(host.textContent.includes('urgent'), false);
  render(null, host);
  host.remove();
});

test('incident and delivery chip dismiss buttons call their routes', async () => {
  state.boss = {
    ...sampleBoss,
    incidents: [{ key: 'disk.data', severity: 'urgent', title: 'Disk full', since: '2026-11-29T10:00:00Z', count: 1 }],
    deliveries: [{ id: 'd1', messageId: 'm1', chat: 'Owner', channel: 'telegram', state: 'failed', attempts: 4, createdAt: '2026-11-29T10:00:00Z' }],
  };
  state.bossLoad = { status: 'ready', error: null };
  mockApi({
    'POST /api/boss/events': { delivery: 'resolved' },
    'POST /api/boss/deliveries/d1/dismiss': [204, null],
    'GET /api/boss': sampleBoss,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss' }} />`, host);
  await sleep(0);
  const buttons = [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Dismiss');
  assert.equal(buttons.length, 2);
  buttons[0].click();
  await sleep(10);
  assert.ok(calls.some((c) => c.method === 'POST' && c.url === '/api/boss/events' && c.body.key === 'disk.data' && c.body.resolved === true));
  buttons[1].click();
  await sleep(10);
  assert.ok(calls.some((c) => c.method === 'POST' && c.url === '/api/boss/deliveries/d1/dismiss'));
  render(null, host);
  host.remove();
});


test('the NusaBoss master switch writes boss.enabled and disables the rest while off', async () => {
  state.route = { view: 'settings', section: 'boss' };
  const settings = { boss: { enabled: 'off', workspace: '~/nusashell/workspace', heartbeat: 'on', heartbeat_interval: '30m' } };
  mockApi({
    'GET /api/settings': settings,
    'PATCH /api/settings': { ...settings, boss: { ...settings.boss, enabled: 'on' } },
    'GET /api/boss/watchers/catalog': { data: [] },
    'GET /api/boss/watchers': { data: [] },
    'GET /api/boss': { ...sampleBoss, enabled: false },
    'GET /api/skills': { data: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  const end = Date.now() + 1000;
  let master;
  while (!(master = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'NusaBoss'))) {
    if (Date.now() > end) assert.fail('master switch did not render');
    await sleep(10);
  }
  assert.equal(master.getAttribute('aria-checked'), 'false');
  assert.ok(host.querySelector('fieldset[disabled]'), 'dependent settings are disabled while off');
  master.click();
  await sleep(10);
  const write = calls.find((c) => c.method === 'PATCH' && c.url === '/api/settings');
  assert.deepEqual(write?.body, { values: { 'boss.enabled': 'on' } });
  render(null, host);
  host.remove();
  state.route = { view: 'home' };
});

// --- heartbeatCut: a heartbeat that never replied --------------------------

const beat = { key: 'heartbeat', source: 'heartbeat', severity: 'routine', title: 'Scheduled heartbeat check' };
const hbEvent = (n, at) => ({ id: `e${n}`, role: 'user', userType: 'event', event: beat, content: 'snapshot', createdAt: at });
const hbTools = (n, output) => ({ id: `a${n}`, role: 'assistant', content: '',
  toolCalls: [{ id: `t${n}`, name: 'exec', input: '{}', output, status: 'completed' }],
  parts: [{ kind: 'tool_call', toolCallId: `t${n}` }] });
const hbQuiet = (n, at) => [hbEvent(n, at), { id: `a${n}`, role: 'assistant', content: 'HEARTBEAT_OK',
  toolCalls: [{ id: `t${n}`, name: 'exec', input: '{}', output: 'ok', status: 'completed' }],
  parts: [{ kind: 'tool_call', toolCallId: `t${n}` }, { kind: 'text', text: 'HEARTBEAT_OK' }] }];
const RESTART_OUT = 'reading disk\n(nusashell restarted after 0.2s — partial output above)';

test('a heartbeat cut off by a restart is one heartbeatCut row with reason restart', () => {
  const messages = [
    hbEvent(1, '2026-11-29T09:48:00Z'), hbTools(1, RESTART_OUT),
    ...hbQuiet(2, '2026-11-29T10:18:00Z'),
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['heartbeatCut', 'heartbeats']);
  assert.equal(items[0].reason, 'restart');
  assert.equal(items[0].id, 'hbcut:e1');
  assert.equal(items[0].run.items.length, 1);
});

test('a heartbeat cut by the server dying is a heartbeatCut row with reason died', () => {
  const messages = [
    hbEvent(1, '2026-11-29T09:48:00Z'), hbTools(1, 'interrupted — nusashell died before this tool finished'),
    ...hbQuiet(2, '2026-11-29T10:18:00Z'),
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['heartbeatCut', 'heartbeats']);
  assert.equal(items[0].reason, 'died');
});

test('a heartbeat with tools and no reply before an owner prompt is a noreply cut', () => {
  const messages = [
    hbEvent(1, '2026-11-29T09:48:00Z'), hbTools(1, 'ok\n(exit 0, 1.2s)'),
    { id: 'u9', role: 'user', content: 'hi' },
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['heartbeatCut', 'user']);
  assert.equal(items[0].reason, 'noreply');
});

test('a cut between two all-clear runs keeps the folds separate: fold, cut, fold', () => {
  const messages = [
    ...hbQuiet(1, '2026-11-29T09:48:00Z'), ...hbQuiet(2, '2026-11-29T10:18:00Z'),
    hbEvent(3, '2026-11-29T10:48:00Z'), hbTools(3, RESTART_OUT),
    ...hbQuiet(4, '2026-11-29T11:18:00Z'), ...hbQuiet(5, '2026-11-29T11:48:00Z'),
    { id: 'u9', role: 'user', content: 'hi' },
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['heartbeats', 'heartbeatCut', 'heartbeats', 'user']);
  assert.equal(items[0].runs.length, 2);
  assert.equal(items[2].runs.length, 2);
});

test('an unanswered heartbeat at the end waits for the turn to end before cutting', () => {
  const messages = [hbEvent(1, '2026-11-29T09:48:00Z'), hbTools(1, 'ok\n(exit 0, 1.2s)')];
  const liveItems = foldHeartbeats(group(historyItems(messages)), { running: true });
  assert.deepEqual(liveItems.map((x) => x.kind), ['event', 'activity']);
  const doneItems = foldHeartbeats(group(historyItems(messages)), { running: false });
  assert.deepEqual(doneItems.map((x) => x.kind), ['heartbeatCut']);
  assert.equal(doneItems[0].reason, 'noreply');
});

test('a heartbeat with a real reply is untouched, not cut', () => {
  const messages = [
    hbEvent(1, '2026-11-29T09:48:00Z'),
    { id: 'a1', role: 'assistant', content: 'Disk is at 95%.' },
    { id: 'u9', role: 'user', content: 'hi' },
  ];
  const items = foldHeartbeats(group(historyItems(messages)));
  assert.deepEqual(items.map((x) => x.kind), ['event', 'text', 'user']);
});

test('BossStrip links to the heartbeat watch room when the status names it', async () => {
  state.boss = { ...sampleBoss, watchRoomId: 'c_watch' };
  state.bossLoad = { status: 'ready', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, host);
  await sleep(0);
  const link = host.querySelector('[data-watch-room-link]');
  assert.ok(link, 'the watch-room entry is in the strip');
  assert.equal(link.getAttribute('href'), '#/c/c_watch');
  render(null, host);
  host.remove();
});

test('BossStrip has no watch-room entry before the status names one', async () => {
  state.boss = { ...sampleBoss };
  state.bossLoad = { status: 'ready', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, host);
  await sleep(0);
  assert.equal(host.querySelector('[data-watch-room-link]'), null);
  render(null, host);
  host.remove();
});

test('BossStrip labels a quiet-hours skip', async () => {
  state.boss = { ...sampleBoss, heartbeat: { on: true, interval: '30m0s', lastAt: new Date().toISOString(), lastOutcome: 'skipped_quiet' } };
  state.bossLoad = { status: 'ready', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, host);
  await sleep(0);
  assert.match(host.textContent, /quiet hours/);
  render(null, host);
  host.remove();
});

test('a heartbeat report text item carries its run reference', () => {
  const items = historyItems([
    { id: 'm1', role: 'assistant', content: 'the disk is almost full', heartbeat: { room: 'c_watch', run: 'm0' } },
  ]);
  assert.equal(items.length, 1);
  assert.equal(items[0].kind, 'text');
  assert.deepEqual(items[0].heartbeat, { room: 'c_watch', run: 'm0' });
});

test('an ordinary assistant text carries no heartbeat reference', () => {
  const items = historyItems([{ id: 'm1', role: 'assistant', content: 'hello' }]);
  assert.equal(items[0].heartbeat, undefined);
});

// --- routine heartbeat copies: the resident thread's quiet acks ----------

const routineCopy = (n, text = 'HEARTBEAT_OK') => ({
  id: `r${n}`, role: 'assistant', content: text,
  heartbeat: { room: 'c_watch', run: `run${n}`, routine: true },
});
const findingCopy = (id, text, run = 'runf') => ({
  id, role: 'assistant', content: text, heartbeat: { room: 'c_watch', run },
});

test('consecutive routine copies fold into one counted row and keep no prose', () => {
  const items = foldHeartbeats(group(historyItems([
    routineCopy(1), routineCopy(2, 'the run closed with its own words'),
  ])));
  assert.deepEqual(items.map((x) => x.kind), ['routineHeartbeats']);
  assert.equal(items[0].count, 2);
  assert.equal(items[0].id, 'routine-heartbeats:r1:0');
  // The fold is a count, not a container: no run list, no text, no refs.
  assert.deepEqual(Object.keys(items[0]).sort(), ['count', 'id', 'kind']);
});

test('the routine flag decides the fold — never the text, never a guess', () => {
  // Missing and explicit-false flags stay ordinary heartbeat texts even
  // when the words are exactly the quiet token.
  const items = foldHeartbeats(group(historyItems([
    { id: 'u1', role: 'assistant', content: 'HEARTBEAT_OK', heartbeat: { room: 'c_watch', run: 'x1' } },
    { id: 'u2', role: 'assistant', content: 'HEARTBEAT_OK', heartbeat: { room: 'c_watch', run: 'x2', routine: false } },
  ])));
  assert.deepEqual(items.map((x) => x.kind), ['text', 'text']);
  assert.equal(items[0].heartbeat.routine, undefined);
  assert.equal(items[1].heartbeat.routine, false);
});

test('routine, routine, finding, routine, owner, routine fold 2/1/1 in order', () => {
  const report = 'Disk /data is at 91%.\n\nFull check: [heartbeat report](reports/2026-11-29.md)';
  const items = foldHeartbeats(group(historyItems([
    routineCopy(1), routineCopy(2),
    findingCopy('f1', report),
    routineCopy(3),
    { id: 'u1', role: 'user', content: 'hi' },
    routineCopy(4),
  ])));
  assert.deepEqual(items.map((x) => x.kind), ['routineHeartbeats', 'text', 'routineHeartbeats', 'user', 'routineHeartbeats']);
  assert.deepEqual(items.map((x) => (x.kind === 'routineHeartbeats' ? x.count : '-')), [2, '-', 1, '-', 1]);
  // The finding is one ordinary heartbeat text, link and all.
  const findings = items.filter((x) => x.kind === 'text' && x.heartbeat);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].text, report);
  assert.equal(findings[0].heartbeat.routine, undefined);
});

test('turnEnds: a routine copy has no copy payload; a finding keeps its own', () => {
  const items = foldHeartbeats(group(historyItems([
    { id: 'u1', role: 'user', content: 'go' },
    { id: 'm1', role: 'assistant', content: 'the reply' },
    routineCopy(1), routineCopy(2),
    findingCopy('f1', 'Disk at 91%.'),
    routineCopy(3),
    { id: 'm2', role: 'assistant', content: 'later words' },
  ])));
  const ends = [...turnEnds(items)];
  assert.deepEqual(ends.map(([, text]) => text), ['the reply', 'Disk at 91%.', 'later words']);
  // Each payload lands on its own text item — never on the routine row.
  assert.deepEqual(ends.map(([i]) => items[i].kind), ['text', 'text', 'text']);

  // The same verdict holds before the fold: a routine-flagged text is not
  // an answer, and an unmarked ref is a finding whatever its words say.
  const raw = [...turnEnds([
    { kind: 'text', text: 'answer' },
    { kind: 'text', text: 'HEARTBEAT_OK', heartbeat: { room: 'w', run: 'r', routine: true } },
    { kind: 'text', text: 'HEARTBEAT_OK', heartbeat: { room: 'w', run: 'f' } },
  ]).values()];
  assert.deepEqual(raw, ['answer', 'HEARTBEAT_OK']);
});

test('five thousand routine copies fold to one row in linear time', () => {
  const messages = Array.from({ length: 5000 }, (_, i) => routineCopy(i));
  const started = performance.now();
  const items = foldHeartbeats(group(historyItems(messages)));
  const elapsed = performance.now() - started;
  assert.deepEqual(items.map((x) => x.kind), ['routineHeartbeats']);
  assert.equal(items[0].count, 5000);
  assert.equal(items[0].runs, undefined);
  assert.ok(elapsed < 2000, `fold took ${elapsed.toFixed(0)}ms`);
});

test('the routine row renders one muted status line; a finding keeps prose and link', async () => {
  // transcript.js pulls the Markdown renderer, which wants a DOM-aware
  // sanitizer — same shim agent-gone.test.mjs installs.
  const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
  if (!purify.addHook) purify.addHook = () => {};
  if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
  const { Transcript } = await import('../components/transcript.js');

  const r = chatRoom('c_render');
  r.id = 'c_render';
  r.info = {}; r.infoStatus = 'ready';
  r.hist = { status: 'ready', error: null, start: 0, total: 5, more: false };
  r.messages = [
    { id: 'u1', role: 'user', content: 'hello' },
    routineCopy(1), routineCopy(2),
    findingCopy('f1', 'Disk /data is at 91%.\n\nFull check: [heartbeat report](reports/2026-11-29.md)'),
    routineCopy(3),
  ];
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`, host);
  await sleep(10);
  try {
    const rows = [...host.querySelectorAll('[data-heartbeat-routine]')];
    assert.equal(rows.length, 2, 'the pair folds to one row, the lone ack to another');
    assert.equal(rows[0].textContent.trim(), 'Heartbeat checked 2×, nothing needed.');
    assert.equal(rows[1].textContent.trim(), 'Heartbeat checked, nothing needed.');
    for (const line of rows) {
      assert.equal(line.querySelector('a,button,input,[tabindex]'), null, 'the status line carries no action');
      assert.equal(line.getAttribute('title'), null, 'no tooltip');
      assert.equal(line.closest('[data-recycled-row]').querySelector('button'), null, 'no copy or fold control on a routine row');
    }

    // The finding is an ordinary heartbeat report: provenance link, prose,
    // Markdown link — and its own copy button.
    const mark = host.querySelector('a[data-heartbeat-report]');
    assert.ok(mark, 'the finding lost its heartbeat provenance link');
    assert.equal(mark.getAttribute('href'), '#/c/c_watch');
    assert.match(host.textContent, /Disk \/data is at 91%/);
    assert.match(host.textContent, /heartbeat report/);
    // Exactly one copy control — the finding's; the routine row has none.
    const copies = [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Copy response');
    assert.equal(copies.length, 1, 'only the finding offers a copy');
  } finally {
    render(null, host);
    host.remove();
    delete state.rooms.c_render;
  }
});

// --- Watching source switches ----------------------------------------------

const watchBoss = {
  ...sampleBoss,
  enabled: true,
  sources: [
    { name: 'Data disk', kind: 'disk', state: 'watching' },
    { name: 'systemd journal', kind: 'crash', state: 'watching' },
    { name: 'Failing turns', kind: 'turns', state: 'watching' },
  ],
};

// renderBossSettings mounts the NusaBoss settings page and waits for the
// watching toggles; the settings doc carries no watch_* leaves, so an absent
// key must read as on.
const renderBossSettings = async (bossFields = {}, boss = watchBoss) => {
  state.route = { view: 'settings', section: 'boss' };
  const settings = { boss: { enabled: 'on', workspace: '/tmp/ws', heartbeat: 'on', heartbeat_interval: '30m', ...bossFields } };
  mockApi({
    'GET /api/settings': settings,
    'PATCH /api/settings': (call) => {
      const [key, value] = Object.entries(call.body.values)[0];
      return { ...settings, boss: { ...settings.boss, [key.split('.').pop()]: value } };
    },
    'GET /api/boss/watchers/catalog': { data: [] },
    'GET /api/boss/watchers': { data: [] },
    'GET /api/boss': boss,
    'GET /api/skills': { data: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  const end = Date.now() + 1000;
  let turns;
  while (!(turns = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Watch failing turns'))) {
    if (Date.now() > end) assert.fail('the watching toggles did not render');
    await sleep(10);
  }
  const byLabel = (label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label);
  return {
    host, turns,
    exit: byLabel('Watch NusaShell itself'),
    disk: byLabel('Watch the data disk'),
    crash: byLabel('Watch the host crash log'),
  };
};

test('the watching rows are switches that write their leaves, absent key on', async () => {
  const { host, turns, exit, disk, crash } = await renderBossSettings();
  assert.ok(exit, 'the NusaShell-itself toggle rendered');
  assert.equal(exit.getAttribute('aria-checked'), 'true', 'absent boss.watch_exit reads on');
  assert.equal(turns.getAttribute('aria-checked'), 'true', 'absent boss.watch_turns reads on');
  assert.ok(disk, 'the data disk toggle rendered');
  assert.ok(crash, 'the crash log toggle rendered');
  assert.equal(disk.getAttribute('aria-checked'), 'true', 'absent boss.watch_disk reads on');
  assert.equal(crash.getAttribute('aria-checked'), 'true', 'absent boss.watch_crashes reads on');
  // A watching source shows no state text beside its toggle.
  const diskRow = [...host.querySelectorAll('div')]
    .filter((d) => d.textContent.includes('Data disk') && d.contains(disk))
    .sort((a, b) => a.textContent.length - b.textContent.length)[0];
  assert.ok(diskRow && !leafTexts(diskRow).includes('Watching'), 'a watching row still shows Watching text');

  turns.click();
  await sleep(20);
  let write = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').at(-1);
  assert.deepEqual(write?.body, { values: { 'boss.watch_turns': 'off' } });
  await sleep(10);
  assert.equal(turns.getAttribute('aria-checked'), 'false', 'the toggle follows the saved doc');

  exit.click();
  await sleep(20);
  write = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').at(-1);
  assert.deepEqual(write?.body, { values: { 'boss.watch_exit': 'off' } });

  disk.click();
  await sleep(20);
  write = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').at(-1);
  assert.deepEqual(write?.body, { values: { 'boss.watch_disk': 'off' } });

  crash.click();
  await sleep(20);
  write = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').at(-1);
  assert.deepEqual(write?.body, { values: { 'boss.watch_crashes': 'off' } });
  render(null, host);
  host.remove();
  state.route = { view: 'home' };
});

test('the watching switches are disabled while NusaBoss is off', async () => {
  const { host, turns, exit, disk, crash } = await renderBossSettings({ enabled: 'off' });
  for (const [name, el] of [['watch_exit', exit], ['watch_turns', turns], ['watch_disk', disk], ['watch_crashes', crash]]) {
    assert.ok(el, `${name} rendered`);
    assert.notEqual(el.getAttribute('disabled'), null, `${name} stays disabled while off`);
  }
  render(null, host);
  host.remove();
  state.route = { view: 'home' };
});

// The Watching card is the smallest element holding every source row.
const watchingCard = (host) => {
  const all = [...host.querySelectorAll('div')];
  const rows = all.filter((d) => d.textContent.includes('Data disk') && d.textContent.includes('Failing turns'));
  return rows.sort((a, b) => a.textContent.length - b.textContent.length)[0];
};

const leafTexts = (el) => {
  const out = [];
  const walk = (n) => {
    for (const c of n.children || []) {
      if ((c.children || []).length === 0) out.push(c.textContent.trim());
      walk(c);
    }
  };
  walk(el);
  return out;
};

test('the watching card lists every row and hides state text while NusaBoss is off', async () => {
  const offBoss = {
    ...watchBoss,
    enabled: false,
    sources: [
      { name: 'Data disk', kind: 'disk', state: 'off' },
      { name: 'systemd journal', kind: 'crash', state: 'off' },
      { name: 'Failing turns', kind: 'turns', state: 'off' },
    ],
  };
  const { host, turns, exit, disk, crash } = await renderBossSettings({ enabled: 'off', watch_turns: 'off' }, offBoss);
  const card = watchingCard(host);
  assert.ok(card, 'the watching card rendered');
  for (const title of ['NusaShell itself', 'Data disk', 'systemd journal', 'Failing turns']) {
    assert.ok(card.textContent.includes(title), `row "${title}" missing`);
  }
  const leaves = leafTexts(card);
  assert.ok(!leaves.includes('Watching'), `a stale "Watching" label showed: ${leaves}`);
  assert.ok(!leaves.includes('Off'), `an "Off" label showed: ${leaves}`);
  // The toggles show their saved values and stay disabled while NusaBoss is off.
  assert.equal(exit.getAttribute('aria-checked'), 'true', 'watch_exit reads on');
  assert.equal(turns.getAttribute('aria-checked'), 'false', 'watch_turns reads its saved off');
  assert.equal(disk.getAttribute('aria-checked'), 'true', 'watch_disk reads on');
  assert.equal(crash.getAttribute('aria-checked'), 'true', 'watch_crashes reads on');
  for (const el of [exit, turns, disk, crash]) {
    assert.notEqual(el.getAttribute('disabled'), null);
  }
  render(null, host);
  host.remove();
});

// limited and unavailable are the only states with text, shown left of the
// toggle; watching and off show none.
test('the watching rows show Partly and Not available beside their toggles', async () => {
  const mixed = {
    ...watchBoss,
    sources: [
      { name: 'Data disk', kind: 'disk', state: 'limited', detail: 'only the last day was read' },
      { name: 'systemd journal', kind: 'crash', state: 'unavailable' },
      { name: 'Failing turns', kind: 'turns', state: 'watching' },
    ],
  };
  const { host, disk, crash } = await renderBossSettings({}, mixed);
  const card = watchingCard(host);
  const leaves = leafTexts(card);
  assert.ok(leaves.includes('Partly'), `the limited disk row lost its text: ${leaves}`);
  assert.ok(leaves.includes('Not available'), `the unavailable crash row lost its text: ${leaves}`);
  assert.ok(!leaves.includes('Watching'), `a watching row still shows text: ${leaves}`);
  // The text sits in the same row control as the toggle.
  const rowOf = (text, toggle) => [...card.querySelectorAll('div')]
    .filter((d) => d.textContent.includes(text) && d.contains(toggle))
    .sort((a, b) => a.textContent.length - b.textContent.length)[0];
  const diskRow = rowOf('Data disk', disk);
  assert.ok(diskRow?.contains(disk), 'the disk toggle left its row');
  assert.ok(diskRow.textContent.includes('Partly'), 'the disk row lost its Partly text');
  const crashRow = rowOf('systemd journal', crash);
  assert.ok(crashRow?.contains(crash), 'the crash toggle left its row');
  assert.ok(crashRow.textContent.includes('Not available'), 'the crash row lost its Not available text');
  render(null, host);
  host.remove();
  state.route = { view: 'home' };
});

// The heartbeat runs on a model of its own, so the screens name it, and say
// what to do while it has none.
const beating = (heartbeat) => ({ ...sampleBoss, enabled: true, watchRoomId: 'c_watch', heartbeat: { on: true, interval: '30m0s', ...heartbeat } });
const mounted = async (node, check) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  await sleep(30);
  try { await check(host); } finally { render(null, host); host.remove(); }
};

test('a heartbeat with no model says so in the sidebar and above the thread', async () => {
  const boss = beating({ needsModel: true });
  assert.deepEqual(bossLine(boss, null), { tone: 'warn', text: 'Heartbeat needs a model' });
  assert.equal(bossLine({ ...boss, heartbeat: { ...boss.heartbeat, on: false } }, null).text, 'Heartbeat off');
  state.boss = boss;
  state.bossLoad = { status: 'ready', error: null };
  await mounted(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, (host) => {
    assert.match(host.querySelector('[data-heartbeat-needs-model]').textContent, /pick one for NusaBoss/);
    assert.equal(host.querySelector('[data-heartbeat-model]'), null);
  });
});

test('the strip and Settings name the heartbeat\'s model, a fusion by its own name', async () => {
  state.providers = { items: [{ id: 'p1', name: 'API', models: [{ id: 'm1', name: 'Model One' }] }], status: 'ready', error: null };
  state.fusions = { ...state.fusions, items: [{ id: 'f1', name: 'Pair' }] };
  state.bossLoad = { status: 'ready', error: null };
  state.boss = beating({ binding: { providerId: 'p1', modelId: 'm1' } });
  mockApi({ 'GET /api/boss/watchers': { data: [] }, 'GET /api/boss': state.boss, 'GET /api/settings': { boss: { enabled: true, heartbeat: 'on' } } });
  await mounted(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, (host) => {
    assert.match(host.querySelector('[data-heartbeat-model]').textContent, /Model One|m1/);
  });
  state.route = { view: 'settings', section: 'boss' };
  await mounted(html`<${SettingsView} />`, (host) => {
    assert.match(host.querySelector('[data-heartbeat-model]').textContent, /Model One|m1/);
  });
  state.boss = beating({ binding: { fusionId: 'f1', providerId: 'p1', modelId: 'm1' } });
  await mounted(html`<${BossStrip} room=${{ id: 'c_boss', info: {} }} />`, (host) => {
    assert.equal(host.querySelector('[data-heartbeat-model]').textContent, 'Pair');
  });
});

test('the heartbeat\'s own thread never shows the model this browser picked last', () => {
  const prefs = state.prefs;
  state.prefs = { ...prefs, lastModel: { runtime: 'harness', providerId: 'p1', modelId: 'm1', effort: 'default' } };
  try {
    const thread = (id, info) => Object.assign(chatRoom(id), { info: { id, ...info } });
    assert.equal(selection(thread('c_plain', {})).modelId, 'm1');
    assert.ok(!selection(thread('c_watch', { watchOf: 'c_boss' })).modelId);
  } finally { state.prefs = prefs; }
});
