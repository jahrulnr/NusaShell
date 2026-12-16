// The Short tab in Settings → Memory: the "Seen on" line and the empty
// state's copy as pure functions, and the forget flow against the
// documented routes — dialog, DELETE, row removal, refetch, and the
// 404/other-error branches.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
installDOM();
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { Memory } from '../components/memory.js';
import { shortSeenLine, shortEmptyText } from '../lib/memory.js';
import { dismissToast, state } from '../lib/store.js';

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const TOPICS = [
  { id: 'stt_aaa', label: 'NusaShell Debian packaging', summary: 'Menyiapkan rilis NusaShell untuk paket Debian', weight: 1.8, daysSeen: 2, lastSeen: '2026-12-16' },
  { id: 'stt_bbb', label: 'WhatsApp support channel', summary: 'Setup channel WhatsApp untuk tim support', weight: 0.8, daysSeen: 1, lastSeen: '2026-12-16' },
];

const memoryApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/memories/reset-summary': { memories: 0, suggestions: 0, projects: [] },
  'GET /api/memories': { data: [], page: { total: 0, hasMore: false } },
  'GET /api/memory-suggestions': { data: [], pending: 0 },
  'GET /api/memory/maintenance': { at: '03:00', lastRunAt: 0, lastRunStatus: 'never', lastRunError: '', nextRunAt: 0 },
  'GET /api/memory/short': { topics: TOPICS },
  ...table,
});
const shortGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/memory/short').length;
const shortDeletes = () => calls.filter((c) => c.method === 'DELETE' && c.url.startsWith('/api/memory/short/topics/'));
const byText = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const dialogWith = (title) => [...doc.querySelectorAll('dialog')].find((d) => d.textContent.includes(title));

let host;
function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} />`, host);
  return host;
}
const openShortTab = async () => {
  mount();
  const tab = await until(() => byText(host, 'Short'), 'the Short tab is missing');
  tab.click();
  return host;
};

beforeEach(() => {
  doc.body.textContent = '';
  state.projects = { items: [{ id: 'p1', name: 'Alpha', folders: ['/w/a'] }], status: 'ready', error: null };
  state.convs = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

test('the Seen-on line is singular for one day and plural otherwise', () => {
  assert.equal(shortSeenLine(1), 'Seen on 1 day');
  assert.equal(shortSeenLine(2), 'Seen on 2 days');
  assert.equal(shortSeenLine(0), 'Seen on 0 days');
});

test('the empty-state copy names the schedule, or the off state', () => {
  assert.equal(shortEmptyText('03:00'), 'Nothing yet. Short memory is built from your messages each night at 03:00.');
  assert.equal(shortEmptyText('off'), 'Nothing yet. Short memory is built from your messages once the nightly run is on.');
});

test('the tab lists topics in order with their Seen-on lines', async () => {
  memoryApi();
  const h = await openShortTab();
  await until(() => h.textContent.includes('NusaShell Debian packaging'), 'the topics did not render');
  assert.ok(h.textContent.includes('Seen on 2 days'), 'the plural Seen-on line is missing');
  assert.ok(h.textContent.includes('Seen on 1 day'), 'the singular Seen-on line is missing');
  assert.ok(h.textContent.indexOf('NusaShell Debian packaging') < h.textContent.indexOf('WhatsApp support channel'), 'topics are not in the received order');
  assert.equal((h.textContent.match(/Forget topic/g) || []).length, 2, 'each row carries Forget topic');
});

test('the empty state reads the maintenance schedule', async () => {
  memoryApi({ 'GET /api/memory/short': { topics: [] } });
  const h = await openShortTab();
  await until(() => h.textContent.includes('Nothing yet.'), 'the empty state did not render');
  assert.ok(h.textContent.includes('each night at 03:00.'), 'the at time is missing');
});

test('the empty state on an off schedule says the run is off', async () => {
  memoryApi({
    'GET /api/memory/short': { topics: [] },
    'GET /api/memory/maintenance': { at: 'off', lastRunAt: 0, lastRunStatus: 'never', lastRunError: '', nextRunAt: 0 },
  });
  const h = await openShortTab();
  await until(() => h.textContent.includes('once the nightly run is on.'), 'the off empty state did not render');
});

test('Forget topic asks, deletes, drops the row, and refetches', async () => {
  let topics = TOPICS.map((t) => ({ ...t }));
  memoryApi({
    'GET /api/memory/short': () => ({ topics }),
    'DELETE /api/memory/short/topics/': (call) => {
      const id = call.url.split('/').pop();
      topics = topics.filter((t) => t.id !== id);
      return [204, null];
    },
  });
  const h = await openShortTab();
  await until(() => h.textContent.includes('NusaShell Debian packaging'), 'the topics did not render');
  byText(h, 'Forget topic').click();
  const dlg = await until(() => dialogWith('Forget this topic?'), 'the forget dialog did not open');
  assert.ok(dlg.textContent.includes('It returns if you keep talking about it.'), 'the dialog body is missing');
  assert.ok(byText(dlg, 'Forget') && byText(dlg, 'Cancel'), 'the dialog buttons are missing');
  byText(dlg, 'Forget').click();
  await until(() => shortDeletes().length === 1, 'the DELETE was not sent');
  assert.equal(shortDeletes()[0].url, '/api/memory/short/topics/stt_aaa', 'the wrong topic was deleted');
  await until(() => !h.textContent.includes('NusaShell Debian packaging'), 'the row was not removed');
  assert.ok(h.textContent.includes('WhatsApp support channel'), 'the other row is gone too');
  await until(() => shortGets() === 2, 'the list was not refetched after the delete');
});

test('a 404 on forget closes the dialog quietly and refetches', async () => {
  memoryApi({ 'DELETE /api/memory/short/topics/': [404, { code: 'not_found', detail: 'no such short-memory topic' }] });
  const h = await openShortTab();
  await until(() => h.textContent.includes('NusaShell Debian packaging'), 'the topics did not render');
  const before = shortGets();
  byText(h, 'Forget topic').click();
  const dlg = await until(() => dialogWith('Forget this topic?'), 'the forget dialog did not open');
  byText(dlg, 'Forget').click();
  await until(() => shortDeletes().length === 1, 'the DELETE was not sent');
  await until(() => !dialogWith('Forget this topic?'), 'the dialog stayed open on a 404');
  await until(() => shortGets() > before, 'the list was not refetched after the 404');
  assert.ok(!h.textContent.includes('Could not forget this topic'), 'a 404 shows no error');
  assert.ok(h.textContent.includes('NusaShell Debian packaging'), 'the row is still listed');
});

test('another failure keeps the dialog open with its error line', async () => {
  memoryApi({ 'DELETE /api/memory/short/topics/': [500, { code: 'http_500', detail: 'boom' }] });
  const h = await openShortTab();
  await until(() => h.textContent.includes('NusaShell Debian packaging'), 'the topics did not render');
  const before = shortGets();
  byText(h, 'Forget topic').click();
  const dlg = await until(() => dialogWith('Forget this topic?'), 'the forget dialog did not open');
  byText(dlg, 'Forget').click();
  await until(() => shortDeletes().length === 1, 'the DELETE was not sent');
  await until(() => doc.body.textContent.includes('Could not forget this topic. Try again.'), 'the error line did not render');
  assert.ok(dialogWith('Forget this topic?'), 'the dialog closed on a failure');
  assert.equal(shortGets(), before, 'a failed forget does not refetch');
  assert.ok(h.textContent.includes('NusaShell Debian packaging'), 'the row is still listed');
});
