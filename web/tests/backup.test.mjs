// Settings → Backup & restore: the nav registration, the preflight-driven
// category picker, the confirm popup's warnings, the password rules, the
// 409 copy, the progress poll, and the download anchor. The client renders
// the server's answers — these tests hold it to the wire, not to a second
// copy of the rules.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { BACKUP_CATEGORIES } from '../lib/backup.js';

installDOM();

const { BackupPage } = await import('../components/backup.js');
const { SECTION_GROUPS, SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const IDLE = { id: '', state: 'idle', phase: '', unitsDone: 0, unitsTotal: 0, bytesDone: 0, bytesTotal: 0, current: '', sealed: false, fileName: '', fileSize: 0, expiresAt: null, skipped: 0, error: '' };
const prog = (patch) => ({ ...IDLE, ...patch });

// preflightAnswer sizes every requested category (5 MB steps so each row's
// text is unique) and derives includesCredentials from the request, the
// way the server does.
const preflightAnswer = (call, { busyThreads = [] } = {}) => {
  const cats = new URLSearchParams(call.url.split('?')[1] || '').get('categories').split(',');
  return {
    categories: cats.map((category, i) => ({ category, size: (i + 1) * 5 * 1048576, units: i + 2 })),
    whole: cats.length === BACKUP_CATEGORIES.length,
    includesCredentials: cats.includes('credentials'),
    busyThreads,
  };
};

const byText = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const hasText = (root, text) => root.textContent.includes(text);
const checkboxes = () => [...doc.querySelectorAll('button')].filter((b) => b.getAttribute('role') === 'checkbox');
const catBox = (label) => checkboxes().find((b) => b.textContent.includes(label));
const catChecked = (label) => catBox(label)?.getAttribute('aria-checked') === 'true';
const pwInputs = () => [...doc.querySelectorAll('input')].filter((i) => i.type === 'password' || i.getAttribute('type') === 'password');
const fullToggle = () => [...doc.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Full backup');
const setInput = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const preflightCalls = () => calls.filter((c) => c.url.startsWith('/api/backup/preflight'));

const setup = async ({ api = {}, renderView = BackupPage } = {}) => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'backup' };
  mockApi({
    'GET /api/backup/preflight': (call) => [200, preflightAnswer(call)],
    'GET /api/backup/download': [200, null],
    'GET /api/backup': [200, IDLE],
    'POST /api/backup': [202, prog({ state: 'running', phase: 'prepare' })],
    'DELETE /api/backup': [204, null],
    ...api,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${renderView} />`, host);
  return host;
};

const teardown = (host) => { render(null, host); host.remove(); };
const openPopup = async () => {
  byText(doc, 'Create backup…').click();
  await until(() => hasText(doc.body, 'Create this backup?'), 'the confirm popup did not open');
};

test('the nav registers Backup & restore in the App group between General and About, and the route renders the page', async () => {
  const app = SECTION_GROUPS.find((g) => g.label === 'App');
  const ids = app.items.map((i) => i.id);
  assert.equal(ids.indexOf('backup'), ids.indexOf('general') + 1, 'backup must sit right after General');
  assert.equal(ids.indexOf('about'), ids.indexOf('backup') + 1, 'About must follow backup');
  const item = app.items.find((i) => i.id === 'backup');
  assert.equal(item.label, 'Backup & restore');
  assert.equal(item.desc, 'Save this install to a file, or restore one');
  assert.ok(item.icon, 'the nav item carries an icon name');

  const host = await setup({
    renderView: SettingsView,
    api: { 'GET /api/skills': [404, { code: 'not_found', detail: 'no such route' }] },
  });
  try {
    await until(() => hasText(host, 'Backup & restore') && hasText(host, 'Create a backup'), 'the backup page did not render at #/settings/backup');
    assert.ok(hasText(host, 'Save this install to a file, or restore one.'));
  } finally { teardown(host); }
});

test('the Full backup toggle asks the preflight for all six categories and the sizes render', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, '5.0 MB · 2 units'), 'the category sizes did not render');
    assert.ok(hasText(doc.body, '30.0 MB · 7 units'), 'the last category size did not render');
    // Default is the full selection; toggling off clears it — no preflight
    // for an empty selection — and toggling on asks for every category.
    const before = preflightCalls().length;
    fullToggle().click();
    await sleep(40);
    assert.equal(preflightCalls().length, before, 'clearing the selection still hit the preflight');
    assert.equal(catChecked('Threads'), false);
    fullToggle().click();
    await until(() => preflightCalls().at(-1)?.url.includes('categories=chats,uploads,logs,settings,memory,credentials'), 'Full backup did not preflight all six categories');
    await until(() => hasText(doc.body, '30.0 MB · 7 units'), 'the sizes did not come back after re-selecting');
  } finally { teardown(host); }
});

test('the popup warns about running threads only when the preflight reports running === true', async () => {
  const host = await setup({
    api: {
      'GET /api/backup/preflight': (call) => [200, preflightAnswer(call, {
        busyThreads: [
          { conversationId: 'c_busy', title: 'Busy Room', running: true, queued: false },
          { conversationId: 'c_idle', title: 'Idle Room', running: false, queued: true },
        ],
      })],
    },
  });
  try {
    await until(() => hasText(doc.body, 'Threads'), 'the category list did not render');
    await openPopup();
    assert.ok(hasText(doc.body, 'These threads are running. Anything they write after the backup starts is not in the archive.'));
    assert.ok(hasText(doc.body, 'Busy Room'), 'the running thread title is missing');
    assert.equal(hasText(doc.body, 'Idle Room'), false, 'a queued-but-not-running thread was listed');
    byText(doc, 'Cancel').click();
    await until(() => !hasText(doc.body, 'Create this backup?'), 'the popup did not close');

    // A fresh preflight with nothing running drops the warning entirely.
    mockApi({
      'GET /api/backup/preflight': (call) => [200, preflightAnswer(call, {
        busyThreads: [{ conversationId: 'c_idle', title: 'Idle Room', running: false, queued: true }],
      })],
      'GET /api/backup/download': [200, null],
      'GET /api/backup': [200, IDLE],
      'POST /api/backup': [202, prog({ state: 'running' })],
      'DELETE /api/backup': [204, null],
    });
    await openPopup();
    assert.equal(hasText(doc.body, 'These threads are running.'), false, 'the warning showed with nothing running');
    assert.equal(hasText(doc.body, 'Idle Room'), false);
  } finally { teardown(host); }
});

test('the credentials warning shows only when the selection carries credentials', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, 'Credentials and sessions'), 'the category list did not render');
    await openPopup();
    assert.ok(hasText(doc.body, 'This file will hold every API key and session. Anyone with the file can use them unless you set a password.'));
    byText(doc, 'Cancel').click();
    await until(() => !hasText(doc.body, 'Create this backup?'), 'the popup did not close');

    catBox('Credentials and sessions').click();
    await until(() => !catChecked('Credentials and sessions'), 'the credentials category stayed selected');
    await openPopup();
    assert.equal(hasText(doc.body, 'This file will hold every API key and session'), false, 'the warning showed without credentials selected');
  } finally { teardown(host); }
});

test('mismatched passwords block the start and say so', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, 'Create a backup'), 'the panel did not render');
    await openPopup();
    const inputs = pwInputs();
    assert.equal(inputs.length, 2, 'the popup should hold exactly two password fields');
    setInput(inputs[0], 'one'); setInput(inputs[1], 'two');
    await sleep(30);
    byText(doc, 'Continue').click();
    await until(() => hasText(doc.body, 'The passwords do not match.'), 'the mismatch error did not appear');
    assert.equal(calls.filter((c) => c.method === 'POST').length, 0, 'a mismatched pair still started a backup');
  } finally { teardown(host); }
});

test('a 409 backup_busy answers with the waiting-archive copy verbatim', async () => {
  const host = await setup({
    api: { 'POST /api/backup': [409, { code: 'backup_busy', detail: 'a backup is already running or waiting' }] },
  });
  try {
    await until(() => hasText(doc.body, 'Create a backup'), 'the panel did not render');
    await openPopup();
    byText(doc, 'Continue').click();
    await until(() => hasText(doc.body, 'A backup is already waiting for download. Download it or discard it first.'), 'the busy copy did not render');
    assert.ok(hasText(doc.body, 'Create this backup?'), 'the popup closed on the refusal');
  } finally { teardown(host); }
});

test('polling stops on succeeded and the download anchor never carries the password', async () => {
  let started = false;
  const jobSeq = [
    prog({ state: 'running', phase: 'archive', unitsDone: 1, unitsTotal: 4 }),
    prog({ state: 'running', phase: 'archive', unitsDone: 3, unitsTotal: 4 }),
    prog({ state: 'succeeded', phase: 'ready', unitsDone: 4, unitsTotal: 4, fileName: 'nusashell-backup-20261215.zip', fileSize: 2048, sealed: true }),
  ];
  const last = jobSeq[jobSeq.length - 1];
  const jobReads = [];
  const host = await setup({
    api: {
      'GET /api/backup': (call) => {
        if (call.url !== '/api/backup') return [404, { code: 'not_found' }];
        jobReads.push(call);
        if (!started) return [200, IDLE];
        return [200, jobSeq.length ? jobSeq.shift() : last];
      },
      'POST /api/backup': (_call) => { started = true; return [202, prog({ state: 'running', phase: 'prepare', unitsDone: 0, unitsTotal: 4 })]; },
    },
  });
  try {
    await until(() => hasText(doc.body, 'Create a backup'), 'the panel did not render');
    await openPopup();
    const inputs = pwInputs();
    setInput(inputs[0], 's3cret'); setInput(inputs[1], 's3cret');
    await sleep(30);
    byText(doc, 'Continue').click();
    await until(() => hasText(doc.body, 'Backing up…'), 'the running state did not render', 2500);
    await until(() => hasText(doc.body, 'Download backup'), 'the succeeded state did not render', 5000);
    const anchor = [...doc.querySelectorAll('a')].find((a) => a.getAttribute('href') === '/api/backup/download');
    assert.ok(anchor, 'the download anchor is missing');
    assert.equal(anchor.getAttribute('download'), 'nusashell-backup-20261215.zip');
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/backup');
    assert.equal(post.body.password, 's3cret', 'the password must reach the server in the POST body');
    for (const c of calls) assert.equal(c.url.includes('s3cret'), false, `the password leaked into a URL: ${c.url}`);
    const readsAtSuccess = jobReads.length;
    await sleep(1300);
    assert.equal(jobReads.length, readsAtSuccess, 'polling did not stop after succeeded');
  } finally { teardown(host); }
});

test('an empty selection disables Continue and says why', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, 'Create a backup'), 'the panel did not render');
    fullToggle().click(); // Full backup off → nothing selected
    await until(() => catChecked('Threads') === false, 'the selection did not clear');
    const before = preflightCalls().length;
    await openPopup();
    assert.ok(hasText(doc.body, 'Choose at least one category.'));
    assert.notEqual(byText(doc, 'Continue').getAttribute('disabled'), null, 'Continue stayed enabled with nothing selected');
    assert.equal(preflightCalls().length, before, 'an empty selection still hit the preflight');
  } finally { teardown(host); }
});

test('cancel sends DELETE /api/backup and returns the panel to idle', async () => {
  let deleted = false;
  const host = await setup({
    api: {
      'GET /api/backup': (call) => [200, call.url === '/api/backup' && !deleted ? prog({ state: 'running', phase: 'archive', unitsDone: 1, unitsTotal: 4 }) : IDLE],
      'DELETE /api/backup': () => { deleted = true; return [204, null]; },
    },
  });
  try {
    await until(() => hasText(doc.body, 'Backing up…'), 'the running state did not render', 2500);
    byText(doc, 'Cancel').click();
    await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/backup'), 'cancel did not DELETE the job');
    await until(() => hasText(doc.body, 'Create a backup'), 'the panel did not return to idle', 2500);
  } finally { teardown(host); }
});

test('a failed backup shows the server error text, never a stack', async () => {
  const host = await setup({
    api: { 'GET /api/backup': [200, prog({ state: 'failed', error: 'disk full while sealing the archive' })] },
  });
  try {
    await until(() => hasText(doc.body, 'disk full while sealing the archive'), 'the server reason did not render', 2500);
    assert.ok(hasText(doc.body, 'Backup again'), 'the retry path is missing');
    assert.equal(hasText(doc.body, 'The backup did not finish. Try again.'), false, 'the fallback showed over a real server reason');
  } finally { teardown(host); }
});
