// Settings → Backup & restore, chapter 2: the restore panel's intake
// states, the server-driven preview (login outcome, modes, threads,
// collisions), the explicit confirm, the restart settle, the rolled-back
// result, and the chat import's preview/If-Match flow. The client renders
// the server's fields — these tests hold it to the wire.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

installDOM();

const { BackupPage, RestoreSection } = await import('../components/backup.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const IDLE = { id: '', state: 'idle', phase: '', unitsDone: 0, unitsTotal: 0, bytesDone: 0, bytesTotal: 0, current: '', sealed: false, fileName: '', fileSize: 0, expiresAt: null, skipped: 0, error: '' };
const RESTORE_EMPTY = { intake: null, preview: null, lastResult: null, confirm: { state: 'idle' } };
const READY_INTAKE = { state: 'ready', name: 'a.zip', size: 10, bytesReceived: 10, sealed: false, reason: null };
const LOCKED_INTAKE = { state: 'locked', name: 'a.nsbak', size: 10, bytesReceived: 10, sealed: true, reason: null };
const RUNNING_CONFIRM = { state: 'running', phase: 'stage', filesDone: 0, filesTotal: 1, bytesDone: 0, bytesTotal: 1, restart: '', error: '' };

const preflightAnswer = (call) => {
  const cats = new URLSearchParams(call.url.split('?')[1] || '').get('categories').split(',');
  return { categories: cats.map((category, i) => ({ category, size: (i + 1) * 1048576, units: i + 1 })), whole: true, includesCredentials: false, busyThreads: [] };
};

const mkPreview = (o = {}) => ({
  archive: {
    name: 'a.zip', size: 1048576, sealed: false, createdAt: '2026-01-01T00:00:00Z',
    appVersion: '0.9.0', migrationNumber: 3, whole: true,
    categories: [{ category: 'chats', files: 2, bytes: 100 }, { category: 'settings', files: 1, bytes: 50 }],
    includesCredentials: false, hasOwnerPassword: false,
  },
  modes: ['replace'],
  threads: { inArchive: 5, current: 4, overwritten: [{ id: 'c1', title: 'Old Room' }], removed: [{ id: 'c2', title: 'Gone Room' }], added: 2 },
  missingPaths: [], interrupted: [], login: { outcome: 'none', message: '' }, collisions: [], stagingPath: '/stage',
  ...o,
});

const IMPORT_PREVIEW = {
  id: 'c_new', title: 'Old Chat', projectId: null, agentId: 'a1', providerId: 'p1', modelId: 'm1',
  runtime: {}, messageCount: 4, existing: true, willOverwrite: true, noOp: false,
  renames: [{ from: 'proj-old', to: 'proj-new' }],
  fallbacks: [{ field: 'projectId', from: 'gone', to: 'Inbox' }],
  warnings: ['The export was made by an older version.'], missingUploads: 2, exportedAt: '', state: 'tok.en123',
};
const IMPORT_RESULT = { ...IMPORT_PREVIEW, overwritten: true };

// Specific restore routes must precede the bare GET/DELETE /api/restore —
// the mock matches by prefix.
const baseApi = (over = {}) => ({
  'GET /api/backup/preflight': (call) => [200, preflightAnswer(call)],
  'GET /api/backup': [200, IDLE],
  'POST /api/backup': [202, IDLE],
  'DELETE /api/backup': [204, null],
  'GET /api/restore/confirm': [200, RUNNING_CONFIRM],
  'POST /api/restore/confirm': [202, RUNNING_CONFIRM],
  'DELETE /api/restore/result': [204, null],
  'POST /api/restore/upload': [200, READY_INTAKE],
  'POST /api/restore/unlock': [200, READY_INTAKE],
  'DELETE /api/restore': [204, null],
  'GET /api/restore': [200, RESTORE_EMPTY],
  'POST /api/conversations/import/preview': [200, IMPORT_PREVIEW],
  'POST /api/conversations/import': [200, IMPORT_RESULT],
  ...over,
});

const byText = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const hasText = (root, text) => root.textContent.includes(text);
const setInput = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const pwInputs = () => [...doc.querySelectorAll('input')].filter((i) => i.type === 'password' || i.getAttribute('type') === 'password');
const fileInputs = () => [...doc.querySelectorAll('input')].filter((i) => i.getAttribute('type') === 'file');
const dialogWith = (title) => [...doc.querySelectorAll('dialog')].find((d) => d.textContent.includes(title));

const pickFile = async (name, bytes = new ArrayBuffer(8)) => {
  const input = fileInputs().at(-1);
  assert.ok(input, 'no file input rendered');
  input.files = [{ name, size: bytes.byteLength ?? 8, arrayBuffer: async () => bytes }];
  input.dispatchEvent(new Ev('change', { bubbles: true }));
};

const resetState = () => {
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'backup' };
};

const setup = async ({ api = {}, view = BackupPage, probe } = {}) => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  resetState();
  mockApi(baseApi(api));
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(view === BackupPage ? html`<${BackupPage} />` : html`<${RestoreSection} probe=${probe || undefined} />`, host);
  return host;
};

const teardown = (host) => { render(null, host); host.remove(); };

// Drive a restore panel to its ready preview through the real pick path:
// the mount read answers an empty state, the file pick uploads, and the
// post-upload read answers the staged intake plus preview.
const setupReady = async ({ preview = mkPreview(), probe, api = {}, intake = READY_INTAKE } = {}) => {
  let reads = 0;
  const host = await setup({
    view: 'section', probe,
    api: {
      'GET /api/restore': () => [200, ++reads === 1 ? RESTORE_EMPTY : { intake, preview, lastResult: null, confirm: { state: 'idle' } }],
      'POST /api/restore/upload': [200, intake],
      ...api,
    },
  });
  await until(() => fileInputs().length > 0, 'the restore picker did not render');
  await pickFile('a.zip');
  await until(() => hasText(doc.body, 'Restore and restart'), 'the ready preview did not render', 2500);
  return host;
};

const confirmDialog = async () => {
  byText(doc, 'Restore and restart').click();
  await until(() => dialogWith('Restore this backup?'), 'the restore confirm dialog did not open');
  return dialogWith('Restore this backup?');
};

test('a fresh page offers both pickers and nothing else', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, 'Choose backup file…'), 'the restore picker is missing');
    assert.ok(hasText(doc.body, 'Choose exported chat…'), 'the chat import picker is missing');
    assert.equal(hasText(doc.body, 'Import & restart'), true);
    assert.equal(hasText(doc.body, 'Import a chat'), true);
  } finally { teardown(host); }
});

test('login ask shows the checkbox and line; confirm sends restoreOwnerPassword true', async () => {
  const host = await setupReady({ probe: async () => ({ outcome: 'timeout' }), preview: mkPreview({ login: { outcome: 'ask', message: '' } }) });
  try {
    assert.ok(hasText(doc.body, 'Restore the NusaShell password from this backup'), 'the ask checkbox is missing');
    assert.ok(hasText(doc.body, 'You must know that password to log in after the restart.'));
    const box = [...doc.querySelectorAll('button')].find((b) => b.getAttribute('role') === 'checkbox' && b.textContent.includes('Restore the NusaShell password'));
    box.click();
    await sleep(20);
    const dlg = await confirmDialog();
    byText(dlg, 'Restore and restart').click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/restore/confirm'), 'the confirm was not sent');
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/restore/confirm');
    assert.equal(post.body.mode, 'replace');
    assert.equal(post.body.restoreOwnerPassword, true);
  } finally { teardown(host); }
});

test('login kept shows the statement with no checkbox; none shows neither', async () => {
  let host = await setupReady({ preview: mkPreview({ login: { outcome: 'kept', message: '' } }) });
  try {
    assert.ok(hasText(doc.body, 'Your current password and login stay as they are.'));
    assert.equal(hasText(doc.body, 'Restore the NusaShell password from this backup'), false, 'a checkbox appeared for kept');
    assert.equal(hasText(doc.body, 'You must know that password'), false);
  } finally { teardown(host); }

  host = await setupReady({ preview: mkPreview({ login: { outcome: 'none', message: '' } }) });
  try {
    assert.equal(hasText(doc.body, 'Restore the NusaShell password from this backup'), false);
    assert.equal(hasText(doc.body, 'Your current password and login stay as they are.'), false);
    assert.equal(hasText(doc.body, 'You must know that password'), false);
  } finally { teardown(host); }
});

test('replace shows its consequence; extend gates confirm on a category pick', async () => {
  let host = await setupReady();
  try {
    assert.ok(hasText(doc.body, 'The current data moves to a pre-restore folder, then NusaShell restarts.'));
    assert.equal(hasText(doc.body, 'Categories to add'), false, 'replace offered extend categories');
  } finally { teardown(host); }

  host = await setupReady({ preview: mkPreview({ modes: ['extend'] }) });
  try {
    assert.ok(hasText(doc.body, 'Adds the selected categories to this install, then NusaShell restarts.'));
    assert.ok(hasText(doc.body, 'Categories to add'));
    // Both declared categories start checked; clearing them blocks confirm.
    const boxes = [...doc.querySelectorAll('button')].filter((b) => b.getAttribute('role') === 'checkbox');
    for (const b of boxes) b.click();
    await sleep(30);
    assert.ok(hasText(doc.body, 'Choose at least one category.'));
    assert.notEqual(byText(doc, 'Restore and restart').getAttribute('disabled'), null, 'confirm stayed enabled with no category');
    // One pick re-enables it.
    [...doc.querySelectorAll('button')].filter((b) => b.getAttribute('role') === 'checkbox')[0].click();
    await sleep(30);
    assert.equal(byText(doc, 'Restore and restart').getAttribute('disabled'), null);
    const dlg = await confirmDialog();
    assert.ok(hasText(dlg, 'Adds the selected categories to this install, then NusaShell restarts.'));
  } finally { teardown(host); }
});

test('a wrong unlock password shows the server message and keeps the field; the password reaches no URL', async () => {
  const host = await setup({
    view: 'section',
    api: {
      'GET /api/restore': [200, { intake: LOCKED_INTAKE, preview: null, lastResult: null, confirm: { state: 'idle' } }],
      'POST /api/restore/unlock': [400, { code: 'restore_wrong_password', detail: 'wrong password or damaged file' }],
    },
  });
  try {
    await until(() => hasText(doc.body, 'This backup is encrypted.'), 'the locked state did not render', 2500);
    const input = pwInputs()[0];
    setInput(input, 's3cr3t');
    await sleep(30);
    byText(doc, 'Unlock').click();
    await until(() => hasText(doc.body, 'wrong password or damaged file'), 'the server message did not render');
    assert.equal(pwInputs()[0].value, 's3cr3t', 'the password field was cleared on a wrong password');
    for (const c of calls) assert.equal(c.url.includes('s3cr3t'), false, `the password leaked into a URL: ${c.url}`);
    const unlock = calls.find((c) => c.method === 'POST' && c.url === '/api/restore/unlock');
    assert.equal(unlock.body.password, 's3cr3t', 'the password must reach the server in the body');
  } finally { teardown(host); }
});

test('the confirm dialog gates the POST; cancel sends nothing', async () => {
  const host = await setupReady({ probe: async () => ({ outcome: 'timeout' }) });
  try {
    const up = calls.find((c) => c.url.startsWith('/api/restore/upload'));
    assert.ok(up.url.includes('name=a.zip'), `the upload lost the file name: ${up.url}`);
    assert.equal(up.headers['Content-Type'], 'application/octet-stream');
    const dlg = await confirmDialog();
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/restore/confirm').length, 0, 'confirm fired before the dialog');
    byText(dlg, 'Cancel').click();
    await sleep(30);
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/restore/confirm').length, 0, 'cancel still sent the confirm');
    const again = await confirmDialog();
    byText(again, 'Restore and restart').click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/restore/confirm'), 'the confirmed POST was not sent');
  } finally { teardown(host); }
});

test('the settle shows Restarting… then the not-back copy with Reload page', async () => {
  // Probe one: restart phase in flight, never settles.
  let host = await setupReady({
    probe: async ({ onProgress }) => { onProgress({ state: 'running', phase: 'restart', restart: 'process' }); return new Promise(() => {}); },
  });
  try {
    const dlg = await confirmDialog();
    byText(dlg, 'Restore and restart').click();
    await until(() => hasText(doc.body, 'Restarting NusaShell…'), 'the restarting state did not render', 2500);
  } finally { teardown(host); }

  // Probe two: the server never answers again.
  host = await setupReady({ probe: async () => ({ outcome: 'timeout' }) });
  try {
    const dlg = await confirmDialog();
    byText(dlg, 'Restore and restart').click();
    await until(() => hasText(doc.body, 'NusaShell has not come back yet.'), 'the not-back state did not render', 2500);
    assert.ok(byText(doc, 'Reload page'), 'the Reload page button is missing');
  } finally { teardown(host); }
});

test('the result view renders Restore complete with the server counts and login line', async () => {
  const result = { state: 'succeeded', at: '2026-01-01T00:00:00Z', mode: 'extend', categories: ['chats'], files: 3, threads: { before: 4, after: 5 }, login: 'kept', preRestorePath: '/pre', error: '', rolledBack: false, counts: { chats: 3, projects: 1 } };
  let host = await setup({
    view: 'section',
    api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, lastResult: result }] },
  });
  try {
    await until(() => hasText(doc.body, 'Restore complete.'), 'the success heading did not render');
    assert.ok(hasText(doc.body, 'chats: 3'), 'the server counts did not render');
    assert.ok(hasText(doc.body, 'Your current password and login were kept.'));
  } finally { teardown(host); }

  host = await setup({
    view: 'section',
    api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, lastResult: { ...result, login: 'restored' } }] },
  });
  try {
    await until(() => hasText(doc.body, 'Restore complete.'), 'the success heading did not render');
    assert.ok(hasText(doc.body, 'The password from this backup is now in use.'));
    assert.equal(hasText(doc.body, 'Your current password and login were kept.'), false);
  } finally { teardown(host); }
});

test('a rolled-back restore shows the sentence with the server error', async () => {
  const host = await setup({
    view: 'section',
    api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, lastResult: { state: 'failed', at: '', mode: 'replace', categories: null, files: 0, threads: null, login: 'none', preRestorePath: '', error: 'checksum mismatch', rolledBack: true } }] },
  });
  try {
    await until(() => hasText(doc.body, 'The restore did not complete and was rolled back. checksum mismatch'), 'the rolled-back sentence did not render');
    assert.equal(hasText(doc.body, 'Restore complete.'), false);
  } finally { teardown(host); }
});

test('chat import overwrite previews the replace line and confirm sends If-Match with the state', async () => {
  const host = await setup();
  try {
    await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
    await pickFile('chat.json', new TextEncoder().encode('{"v":1}').buffer);
    await until(() => hasText(doc.body, "This replaces the thread 'Old Chat'."), 'the overwrite preview did not render', 2500);
    assert.ok(hasText(doc.body, 'The export was made by an older version.'));
    assert.ok(hasText(doc.body, 'Renamed: proj-old → proj-new'));
    assert.ok(hasText(doc.body, 'projectId is set to Inbox because gone is not available.'));
    assert.ok(hasText(doc.body, '2 uploads are missing on this install and will show as unavailable.'));
    const prev = calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/import/preview');
    assert.equal(prev.headers['Content-Type'], 'application/json');
    assert.ok(prev.body instanceof ArrayBuffer, 'the preview did not send the raw file bytes');
    // willOverwrite goes through the dialog first.
    byText(doc, 'Import chat').click();
    const dlg = await until(() => dialogWith('Replace this thread?'), 'the replace dialog did not open').then(() => dialogWith('Replace this thread?'));
    byText(dlg, 'Import chat').click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/conversations/import'), 'the import was not sent');
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/conversations/import');
    assert.equal(post.headers['If-Match'], '"tok.en123"', 'If-Match must carry the quoted preview state');
    assert.ok(post.body instanceof ArrayBuffer, 'the import did not resend the raw bytes');
    await until(() => hasText(doc.body, "Imported 'Old Chat'."), 'the result did not render', 2500);
    assert.ok(hasText(doc.body, 'The stored content was replaced.'));
  } finally { teardown(host); }
});

test('chat import noOp disables the import and shows its line', async () => {
  const host = await setup({
    api: { 'POST /api/conversations/import/preview': [200, { ...IMPORT_PREVIEW, willOverwrite: false, noOp: true }] },
  });
  try {
    await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
    await pickFile('chat.json', new TextEncoder().encode('{"v":1}').buffer);
    await until(() => hasText(doc.body, 'This thread is already identical. Nothing to import.'), 'the noOp line did not render', 2500);
    assert.notEqual(byText(doc, 'Import chat').getAttribute('disabled'), null, 'a noOp import stayed enabled');
  } finally { teardown(host); }
});

test('chat import refusals render their contract copy verbatim', async () => {
  const variants = [
    [409, { code: 'conversation_import_busy', detail: 'x' }, 'This thread is running. Try again when it is idle.'],
    [409, { code: 'conversation_import_stale', detail: 'x' }, 'The thread changed after the preview. Preview the file again.'],
    [409, { code: 'conversation_import_protected', detail: 'x' }, 'This thread belongs to a live role and cannot be replaced.'],
    [428, { code: 'conversation_import_bad_state', detail: 'x' }, 'Preview the file again before importing.'],
    [400, { code: 'conversation_import_bad_state', detail: 'x' }, 'Preview the file again before importing.'],
  ];
  for (const [status, body, copy] of variants) {
    const host = await setup({
      api: {
        'POST /api/conversations/import/preview': [200, { ...IMPORT_PREVIEW, willOverwrite: false }],
        'POST /api/conversations/import': [status, body],
      },
    });
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', new TextEncoder().encode('{"v":1}').buffer);
      await until(() => byText(doc, 'Import chat'), 'the import button did not render', 2500);
      byText(doc, 'Import chat').click();
      await until(() => hasText(doc.body, copy), `the ${status} ${body.code} copy did not render`);
    } finally { teardown(host); }
  }
});

// A stray `}` inside a component close tag (`</${Button}}`) once made htm
// emit the tag name as a literal text node and drop the element. These
// walks fail on any rendered text node that is exactly an HTML tag name.
const TAG_WORDS = new Set([
  'article', 'aside', 'audio', 'button', 'canvas', 'caption', 'colgroup', 'dd', 'details', 'dialog',
  'div', 'dl', 'dt', 'fieldset', 'figcaption', 'figure', 'footer', 'form', 'h1', 'h2', 'h3', 'h4',
  'h5', 'h6', 'header', 'hgroup', 'iframe', 'input', 'label', 'legend', 'li', 'main', 'map', 'menu',
  'nav', 'object', 'ol', 'optgroup', 'option', 'picture', 'section', 'select', 'slot', 'summary',
  'table', 'tbody', 'td', 'template', 'textarea', 'tfoot', 'th', 'thead', 'tr', 'ul', 'video',
]);

const strayTagText = () => {
  const hits = [];
  const w = doc.createTreeWalker(doc.body, 4);
  let n;
  while ((n = w.nextNode())) {
    if (typeof n.nodeValue !== 'string') continue;
    const t = n.nodeValue.trim().toLowerCase();
    if (TAG_WORDS.has(t)) hits.push(JSON.stringify(n.nodeValue.trim()));
  }
  return hits;
};

const assertNoTagText = (label) => assert.deepEqual(strayTagText(), [], `${label} rendered a tag name as text`);

test('restore panel states never render a tag name as text', async () => {
  // loading: the state read is still in flight.
  {
    let release;
    const gate = new Promise((r) => { release = r; });
    const host = await setup({
      view: 'section',
      api: { 'GET /api/restore': () => gate.then(() => [200, RESTORE_EMPTY]) },
    });
    try {
      await until(() => hasText(doc.body, 'Loading…'), 'the loading state did not render');
      assertNoTagText('loading');
      release();
      await until(() => hasText(doc.body, 'Choose backup file…'), 'choose did not follow loading');
      assertNoTagText('choose');
    } finally { teardown(host); }
  }
  // choose on a fresh read.
  {
    const host = await setup({ view: 'section' });
    try {
      await until(() => hasText(doc.body, 'Choose backup file…'), 'the choose state did not render', 2500);
      assertNoTagText('choose');
    } finally { teardown(host); }
  }
  // uploading.
  {
    const host = await setup({
      view: 'section',
      api: { 'GET /api/restore': [200, { intake: { ...READY_INTAKE, state: 'uploading', size: 100, bytesReceived: 40 }, preview: null, lastResult: null, confirm: { state: 'idle' } }] },
    });
    try {
      await until(() => hasText(doc.body, 'Uploading a.zip'), 'the uploading state did not render', 2500);
      assertNoTagText('uploading');
    } finally { teardown(host); }
  }
  // locked.
  {
    const host = await setup({
      view: 'section',
      api: { 'GET /api/restore': [200, { intake: LOCKED_INTAKE, preview: null, lastResult: null, confirm: { state: 'idle' } }] },
    });
    try {
      await until(() => hasText(doc.body, 'This backup is encrypted.'), 'the locked state did not render', 2500);
      assertNoTagText('locked');
    } finally { teardown(host); }
  }
  // invalid, with the server's reason detail.
  {
    const host = await setup({
      view: 'section',
      api: { 'GET /api/restore': [200, { intake: { ...READY_INTAKE, state: 'invalid', reason: { detail: 'end of central directory not found' } }, preview: null, lastResult: null, confirm: { state: 'idle' } }] },
    });
    try {
      await until(() => hasText(doc.body, 'end of central directory not found'), 'the invalid state did not render', 2500);
      assertNoTagText('invalid');
    } finally { teardown(host); }
  }
  // ready, login ask, both modes offered; extend shows its categories.
  {
    const host = await setupReady({ preview: mkPreview({ modes: ['replace', 'extend'], login: { outcome: 'ask', message: '' } }) });
    try {
      assertNoTagText('ready-ask');
      byText(doc, 'Add to this install').click();
      await until(() => hasText(doc.body, 'Categories to add'), 'the extend categories did not render', 2500);
      assertNoTagText('ready-extend');
      // The open confirm dialog is part of the rendered page too.
      const dlg = await confirmDialog();
      assertNoTagText('restore-confirm-dialog');
      byText(dlg, 'Cancel').click();
      await sleep(20);
    } finally { teardown(host); }
  }
  // ready, login kept.
  {
    const host = await setupReady({ preview: mkPreview({ login: { outcome: 'kept', message: '' } }) });
    try {
      await until(() => hasText(doc.body, 'Your current password and login stay as they are.'), 'the kept line did not render', 2500);
      assertNoTagText('ready-kept');
    } finally { teardown(host); }
  }
  // applying: the confirm is running server-side.
  {
    const host = await setup({
      view: 'section',
      api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, confirm: { ...RUNNING_CONFIRM } }] },
    });
    try {
      await until(() => hasText(doc.body, 'Applying the restore…'), 'the applying state did not render', 2500);
      assertNoTagText('applying');
    } finally { teardown(host); }
  }
  // restarting and stuck come from the settle probe after a confirm.
  {
    const host = await setupReady({ probe: async ({ onProgress }) => { onProgress({ state: 'running', phase: 'restart', restart: 'process' }); return new Promise(() => {}); } });
    try {
      const dlg = await confirmDialog();
      byText(dlg, 'Restore and restart').click();
      await until(() => hasText(doc.body, 'Restarting NusaShell…'), 'the restarting state did not render', 2500);
      assertNoTagText('restarting');
    } finally { teardown(host); }
  }
  {
    const host = await setupReady({ probe: async () => ({ outcome: 'timeout' }) });
    try {
      const dlg = await confirmDialog();
      byText(dlg, 'Restore and restart').click();
      await until(() => hasText(doc.body, 'NusaShell has not come back yet.'), 'the stuck state did not render', 2500);
      assertNoTagText('stuck');
    } finally { teardown(host); }
  }
  // result, succeeded and rolled back.
  {
    const result = { state: 'succeeded', at: '2026-01-01T00:00:00Z', mode: 'replace', categories: ['chats'], files: 3, threads: { before: 1, after: 2 }, login: 'kept', preRestorePath: '/pre', error: '', rolledBack: false, counts: { chats: 3 } };
    const host = await setup({ view: 'section', api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, lastResult: result }] } });
    try {
      await until(() => hasText(doc.body, 'Restore complete.'), 'the result state did not render', 2500);
      assertNoTagText('result-ok');
    } finally { teardown(host); }
  }
  {
    const host = await setup({ view: 'section', api: { 'GET /api/restore': [200, { ...RESTORE_EMPTY, lastResult: { state: 'failed', at: '', mode: 'replace', categories: null, files: 0, threads: null, login: 'none', preRestorePath: '', error: 'checksum mismatch', rolledBack: true } }] } });
    try {
      await until(() => hasText(doc.body, 'The restore did not complete and was rolled back.'), 'the rolled-back state did not render', 2500);
      assertNoTagText('result-rolled-back');
    } finally { teardown(host); }
  }
  // The confirm-refusal error line.
  {
    const host = await setupReady({ api: { 'POST /api/restore/confirm': [409, { code: 'restore_busy', detail: 'x' }] } });
    try {
      const dlg = await confirmDialog();
      byText(dlg, 'Restore and restart').click();
      await until(() => hasText(doc.body, 'Another upload or restore is running. Wait for it to finish.'), 'the busy error did not render', 2500);
      assertNoTagText('confirm-busy-error');
    } finally { teardown(host); }
  }
});

test('chat import states never render a tag name as text', async () => {
  const bytes = new TextEncoder().encode('{"v":1}').buffer;
  // choose, plus the backup popup dialog open.
  {
    const host = await setup();
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      assertNoTagText('import-choose');
      await until(() => byText(doc, 'Create backup…'), 'the backup button did not render', 2500);
      byText(doc, 'Create backup…').click();
      await until(() => dialogWith('Create this backup?'), 'the backup popup did not open', 2500);
      assertNoTagText('backup-popup');
      byText(dialogWith('Create this backup?'), 'Cancel').click();
      await sleep(20);
    } finally { teardown(host); }
  }
  // reading the export: the preview request is still in flight.
  {
    let release;
    const gate = new Promise((r) => { release = r; });
    const host = await setup({ api: { 'POST /api/conversations/import/preview': () => gate.then(() => [200, IMPORT_PREVIEW]) } });
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', bytes);
      await until(() => hasText(doc.body, 'Reading the export…'), 'the reading state did not render', 2500);
      assertNoTagText('import-reading');
      release();
      await until(() => hasText(doc.body, "This replaces the thread 'Old Chat'."), 'the preview did not follow', 2500);
      assertNoTagText('import-preview');
    } finally { teardown(host); }
  }
  // noOp preview.
  {
    const host = await setup({ api: { 'POST /api/conversations/import/preview': [200, { ...IMPORT_PREVIEW, willOverwrite: false, noOp: true }] } });
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', bytes);
      await until(() => hasText(doc.body, 'This thread is already identical. Nothing to import.'), 'the noOp preview did not render', 2500);
      assertNoTagText('import-noop');
    } finally { teardown(host); }
  }
  // importing: the confirm request is still in flight.
  {
    let release;
    const gate = new Promise((r) => { release = r; });
    const host = await setup({
      api: {
        'POST /api/conversations/import/preview': [200, { ...IMPORT_PREVIEW, willOverwrite: false, noOp: false }],
        'POST /api/conversations/import': () => gate.then(() => [200, { ...IMPORT_RESULT, overwritten: false }]),
      },
    });
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', bytes);
      await until(() => byText(doc, 'Import chat'), 'the import button did not render', 2500);
      byText(doc, 'Import chat').click();
      // The confirm is in flight; whatever the pending UI renders must be
      // clean too. ('importing' is never set — doImport goes straight to
      // done or the error line.)
      await sleep(50);
      assertNoTagText('import-pending');
      release();
      await until(() => hasText(doc.body, "Imported 'Old Chat'."), 'the result did not follow', 2500);
      assertNoTagText('import-done-clean');
      assert.ok(hasText(doc.body, 'Nothing was replaced.'));
    } finally { teardown(host); }
  }
  // done, overwritten, with the replace dialog opened first.
  {
    const host = await setup();
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', bytes);
      await until(() => byText(doc, 'Import chat'), 'the import button did not render', 2500);
      byText(doc, 'Import chat').click();
      const dlg = await until(() => dialogWith('Replace this thread?'), 'the replace dialog did not open').then(() => dialogWith('Replace this thread?'));
      assertNoTagText('import-replace-dialog');
      byText(dlg, 'Import chat').click();
      await until(() => hasText(doc.body, 'The stored content was replaced.'), 'the overwritten result did not render', 2500);
      assertNoTagText('import-done-overwritten');
    } finally { teardown(host); }
  }
  // a refusal renders its contract copy.
  {
    const host = await setup({
      api: {
        'POST /api/conversations/import/preview': [200, { ...IMPORT_PREVIEW, willOverwrite: false }],
        'POST /api/conversations/import': [409, { code: 'conversation_import_stale', detail: 'x' }],
      },
    });
    try {
      await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
      await pickFile('chat.json', bytes);
      await until(() => byText(doc, 'Import chat'), 'the import button did not render', 2500);
      byText(doc, 'Import chat').click();
      await until(() => hasText(doc.body, 'The thread changed after the preview. Preview the file again.'), 'the stale copy did not render', 2500);
      assertNoTagText('import-error');
    } finally { teardown(host); }
  }
});

test('picking a new chat file clears the previous preview', async () => {
  let n = 0;
  const host = await setup({
    api: {
      'POST /api/conversations/import/preview': () => [200, { ...IMPORT_PREVIEW, title: `Chat ${++n}`, willOverwrite: false, noOp: false }],
    },
  });
  try {
    await until(() => hasText(doc.body, 'Choose exported chat…'), 'the import picker did not render', 2500);
    await pickFile('one.json', new TextEncoder().encode('{"v":1}').buffer);
    await until(() => hasText(doc.body, "Chat 1"), 'the first preview did not render', 2500);
    await pickFile('two.json', new TextEncoder().encode('{"v":2}').buffer);
    await until(() => hasText(doc.body, "Chat 2"), 'the second preview did not render', 2500);
    assert.equal(hasText(doc.body, 'Chat 1'), false, 'the old preview title survived the new pick');
  } finally { teardown(host); }
});
