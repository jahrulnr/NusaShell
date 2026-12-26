// BL-31: the server owns the safe check catalog. The dialog never invents a
// command choice, and a migrated command record can only be deleted.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { api } from '../lib/api.js';
import { resourceChanged, revalidateResources } from '../lib/freshness.js';
import { Watchers } from '../components/watchers.js';

const CATALOG = { data: [
  { id: 'tcp', label: 'TCP port', description: 'Connect directly to a host and port. No command is run.', targetLabel: 'Host and port', targetPlaceholder: '127.0.0.1:5432' },
  { id: 'url', label: 'URL health', description: 'GET a URL without following redirects; 2xx and 3xx pass.', targetLabel: 'URL', targetPlaceholder: 'https://example.com/health' },
] };
const LEGACY_DETAIL = 'Command watchers are disabled. Recreate this check from the TCP or URL catalog.';
const watcher = (over = {}) => ({
  id: 'wa_1', name: 'database', check: 'tcp', target: '127.0.0.1:5432', every: '5m0s', fireOn: 'fail',
  wake: 'heartbeat', note: '', enabled: true, status: 'ok', running: false, ...over,
});

const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
const byAttr = (root, tag, name, value) => [...root.querySelectorAll(tag)].find((el) => el.getAttribute(name) === value);
const byPlaceholder = (root, prefix) => [...root.querySelectorAll('input')].find((el) => el.getAttribute('placeholder')?.startsWith(prefix));
const disabled = (el) => el.hasAttribute('disabled');
const click = async (el) => {
  assert.ok(el, 'the control is present');
  el.click();
  await sleep(20);
};
const input = async (el, value) => {
  assert.ok(el, 'the input is present');
  el.value = value;
  el.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(0);
};
const mount = async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Watchers} />`, host);
  await sleep(30);
  return host;
};
const openAdd = async (host) => {
  await click(byText(host, 'button', 'Add watcher'));
  return doc.querySelector('dialog[open]');
};
const unmount = (host) => {
  render(null, host);
  host.remove();
};

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  mockApi({
    'GET /api/boss/watchers/catalog': CATALOG,
    'GET /api/boss/watchers': { data: [] },
    'POST /api/boss/watchers': (call) => ({ id: 'wa_new', ...call.body, enabled: true, status: 'new' }),
    'PATCH /api/boss/watchers/': (call) => ({ ...watcher(), ...call.body }),
    'DELETE /api/boss/watchers/': [204, null],
    'POST /api/boss/watchers/': (call) => ({ ...watcher(), ...call.body, status: 'ok', detail: 'connected' }),
  });
});

test('the watcher catalog is read from its own GET endpoint', async () => {
  const result = await api.watcherCatalog();
  assert.equal(calls[0].method, 'GET');
  assert.equal(calls[0].url, '/api/boss/watchers/catalog');
  assert.deepEqual(result, CATALOG);
});

test('the add dialog renders only server-declared checks and clears the target when the check changes', async () => {
  const host = await mount();
  try {
    const dialog = await openAdd(host);
    assert.ok(dialog, 'the add dialog opened');
    assert.equal(calls.filter((c) => c.url === '/api/boss/watchers/catalog').length, 1);
    assert.deepEqual([...dialog.querySelectorAll('[role="radio"]')].map((b) => b.textContent.trim()), ['TCP port', 'URL health']);
    assert.deepEqual([...dialog.querySelectorAll('[role="radio"]')].map((b) => b.getAttribute('data-check')), ['tcp', 'url']);
    assert.equal(dialog.querySelector('[data-check="command"]'), null, 'no local command choice');
    assert.equal(dialog.textContent.includes('A command'), false);
    assert.equal(dialog.textContent.includes('/bin/sh'), false);
    assert.equal(dialog.textContent.includes('systemctl'), false);

    const tcp = byAttr(dialog, 'button', 'data-check', 'tcp');
    assert.equal(tcp.getAttribute('aria-checked'), 'true', 'the first catalog row is the default');
    let target = byAttr(dialog, 'input', 'aria-label', 'Host and port');
    assert.equal(target.getAttribute('placeholder'), '127.0.0.1:5432');
    assert.match(dialog.textContent, /Connect directly to a host and port/);
    assert.equal(tcp.getAttribute('tabIndex'), '0');
    assert.equal(byAttr(dialog, 'button', 'data-check', 'url').getAttribute('tabIndex'), '-1');

    await input(target, 'db.internal:5432');
    await click(byAttr(dialog, 'button', 'data-check', 'url'));
    target = byAttr(dialog, 'input', 'aria-label', 'URL');
    assert.equal(target.value, '', 'changing check discards the old target grammar');
    assert.equal(target.getAttribute('placeholder'), 'https://example.com/health');
    assert.match(dialog.textContent, /GET a URL without following redirects/);
    assert.equal(byPlaceholder(dialog, 'HTTP 5'), undefined, 'pattern is hidden for fail');
    const url = byAttr(dialog, 'button', 'data-check', 'url');
    url.dispatchEvent(Object.assign(new Ev('keydown', { bubbles: true }), { key: 'ArrowLeft' }));
    await sleep(0);
    assert.equal(byAttr(dialog, 'button', 'data-check', 'tcp').getAttribute('aria-checked'), 'true', 'arrow keys move the radio selection');
    assert.equal(byAttr(dialog, 'input', 'aria-label', 'Host and port').value, '', 'keyboard check changes also clear the target');
    await click(byAttr(dialog, 'button', 'data-check', 'url'));

    await input(dialog.querySelector('input[placeholder="site-up"]'), 'site-up');
    await input(target, 'https://example.com/health');
    await click(byText(dialog, 'button', 'Add'));
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/boss/watchers');
    assert.ok(write, 'the dialog created a watcher');
    assert.equal(write.body.check, 'url');
    assert.equal(write.body.target, 'https://example.com/health');
    assert.equal(write.body.pattern, '');
  } finally {
    unmount(host);
  }
});

test('a slow catalog keeps choices unavailable instead of fabricating them', async () => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/boss/watchers/catalog': async () => { await held; return CATALOG; },
    'GET /api/boss/watchers': { data: [] },
  });
  const host = await mount();
  try {
    const dialog = await openAdd(host);
    assert.match(dialog.textContent, /Loading check catalog/);
    assert.equal(dialog.querySelectorAll('[role="radio"]').length, 0);
    assert.equal(dialog.querySelector('input[aria-label="URL"]'), null);
    assert.equal(disabled(byText(dialog, 'button', 'Add')), true);
    release();
    await sleep(30);
    assert.equal(dialog.querySelectorAll('[role="radio"]').length, 2);
    assert.equal(dialog.querySelector('[data-check="tcp"]').getAttribute('aria-checked'), 'true');
  } finally {
    release();
    unmount(host);
  }
});

test('a catalog error offers Retry and recovers without a command fallback', async () => {
  let attempts = 0;
  mockApi({
    'GET /api/boss/watchers/catalog': () => ++attempts === 1
      ? [503, { code: 'unavailable', detail: 'catalog offline' }] : CATALOG,
    'GET /api/boss/watchers': { data: [] },
  });
  const host = await mount();
  try {
    const dialog = await openAdd(host);
    const error = dialog.querySelector('[role="alert"]');
    assert.match(error.textContent, /Could not load the check catalog/);
    assert.match(error.textContent, /catalog offline/);
    assert.equal(dialog.querySelectorAll('[role="radio"]').length, 0);
    assert.equal(disabled(byText(dialog, 'button', 'Add')), true);
    await click(byText(error, 'button', 'Retry'));
    assert.equal(attempts, 2);
    assert.equal(dialog.querySelector('[role="alert"]'), null);
    assert.deepEqual([...dialog.querySelectorAll('[role="radio"]')].map((b) => b.getAttribute('data-check')), ['tcp', 'url']);
  } finally {
    unmount(host);
  }
});

test('an empty catalog stays empty and cannot submit a made-up check', async () => {
  mockApi({
    'GET /api/boss/watchers/catalog': { data: [] },
    'GET /api/boss/watchers': { data: [] },
  });
  const host = await mount();
  try {
    const dialog = await openAdd(host);
    assert.match(dialog.textContent, /No watcher checks are available/);
    assert.equal(dialog.querySelectorAll('[role="radio"]').length, 0);
    assert.equal(disabled(byText(dialog, 'button', 'Add')), true);
  } finally {
    unmount(host);
  }
});

test('supported cards keep run, toggle, edit, output, and status behavior', async () => {
  let current = watcher({ name: 'database', check: 'tcp', status: 'ok' });
  mockApi({
    'GET /api/boss/watchers/catalog': CATALOG,
    'GET /api/boss/watchers': () => ({ data: [current] }),
    'POST /api/boss/watchers/': () => { current = { ...current, status: 'ok', detail: 'connected' }; return current; },
    'PATCH /api/boss/watchers/': (call) => {
      current = { ...current, ...call.body, status: call.body.enabled === false ? 'off' : current.status };
      return current;
    },
    'DELETE /api/boss/watchers/': [204, null],
  });
  const host = await mount();
  try {
    let card = host.querySelector('[data-watcher="database"]');
    assert.match(card.textContent, /OK/);
    assert.match(card.textContent, /127\.0\.0\.1:5432/);
    assert.equal(card.textContent.includes('$ '), false, 'TCP targets have no shell prefix');
    assert.equal(card.textContent.includes('GET '), false);
    assert.ok(byText(card, 'button', 'Run now'));
    assert.equal(card.querySelector('[role="switch"]').getAttribute('aria-checked'), 'true');
    assert.ok(byAttr(card, 'button', 'title', 'Edit this watcher'));

    await click(byText(card, 'button', 'Run now'));
    assert.ok(calls.some((c) => c.method === 'POST' && c.url === '/api/boss/watchers/wa_1/run'));
    card = host.querySelector('[data-watcher="database"]');
    assert.ok(byText(card, 'button', 'Output'), 'a successful run output can be disclosed');
    await click(byText(card, 'button', 'Output'));
    assert.match(card.textContent, /connected/);

    await click(card.querySelector('[role="switch"]'));
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { enabled: false });
    card = host.querySelector('[data-watcher="database"]');
    assert.match(card.textContent, /Off/);

    await click(byAttr(card, 'button', 'title', 'Edit this watcher'));
    const dialog = doc.querySelector('dialog[open]');
    assert.equal(byAttr(dialog, 'button', 'data-check', 'tcp').getAttribute('aria-checked'), 'true');
    assert.equal(byAttr(dialog, 'input', 'aria-label', 'Host and port').getAttribute('value'), '127.0.0.1:5432');
    assert.ok(byText(dialog, 'button', 'Save'), 'supported edit keeps Save');
    assert.ok(byText(dialog, 'button', 'Delete'), 'supported edit keeps Delete');
    assert.equal(dialog.querySelector('[data-check="command"]'), null);
    await input(byAttr(dialog, 'input', 'aria-label', 'Host and port'), '127.0.0.1:6432');
    await click(byText(dialog, 'button', 'Save'));
    const patch = calls.filter((c) => c.method === 'PATCH').at(-1);
    assert.equal(patch.body.check, 'tcp');
    assert.equal(patch.body.target, '127.0.0.1:6432');
  } finally {
    unmount(host);
  }
});

test('firing, broken, off, new, and running labels keep their existing meaning', async () => {
  const items = [
    watcher({ id: 'wa_new', name: 'new-check', status: 'new' }),
    watcher({ id: 'wa_fire', name: 'fire-check', check: 'url', target: 'https://example.com', status: 'firing', detail: 'HTTP 503' }),
    watcher({ id: 'wa_broken', name: 'broken-check', status: 'broken', detail: 'timeout' }),
    watcher({ id: 'wa_off', name: 'off-check', status: 'off', enabled: false }),
    watcher({ id: 'wa_run', name: 'run-check', status: 'new', running: true }),
  ];
  mockApi({ 'GET /api/boss/watchers/catalog': CATALOG, 'GET /api/boss/watchers': { data: items } });
  const host = await mount();
  try {
    assert.match(host.querySelector('[data-watcher="new-check"]').textContent, /Not run yet/);
    const firing = host.querySelector('[data-watcher="fire-check"]');
    assert.match(firing.textContent, /Firing/);
    assert.match(firing.textContent, /GET https:\/\/example\.com/);
    assert.match(firing.textContent, /HTTP 503/);
    const broken = host.querySelector('[data-watcher="broken-check"]');
    assert.match(broken.textContent, /Cannot run/);
    assert.match(broken.textContent, /Why it cannot run/);
    assert.match(broken.textContent, /timeout/);
    assert.match(host.querySelector('[data-watcher="off-check"]').textContent, /Off/);
    const running = host.querySelector('[data-watcher="run-check"]');
    assert.match(running.textContent, /Checking…/);
    assert.equal(disabled(byText(running, 'button', 'Run now')), true);
  } finally {
    unmount(host);
  }
});

test('a legacy command card is Unsupported and read-only except Delete', async () => {
  let items = [watcher({
    id: 'wa_old', name: 'old-check', check: 'command', target: 'printf old > proof.txt', enabled: false,
    status: 'unsupported', detail: LEGACY_DETAIL,
  })];
  mockApi({
    'GET /api/boss/watchers/catalog': CATALOG,
    'GET /api/boss/watchers': () => ({ data: items }),
    'DELETE /api/boss/watchers/': () => { items = []; return [204, null]; },
  });
  const host = await mount();
  try {
    const card = host.querySelector('[data-watcher="old-check"]');
    assert.match(card.textContent, /Unsupported/);
    assert.match(card.textContent, /command · printf old > proof\.txt/);
    assert.match(card.textContent, /Why it is unavailable/);
    assert.match(card.textContent, /Command watchers are disabled/);
    assert.equal(byText(card, 'button', 'Run now'), undefined);
    assert.equal(byText(card, 'button', 'Output'), undefined);
    assert.equal(byText(card, 'button', 'Hide output'), undefined);
    assert.equal(card.querySelector('[role="switch"]'), null);
    assert.equal(byAttr(card, 'button', 'title', 'Edit this watcher'), undefined);
    assert.deepEqual([...card.querySelectorAll('button')].map((b) => b.textContent.trim()), ['Delete'], 'Delete is the legacy card\'s only action');
    assert.ok(byText(card, 'button', 'Delete'));

    await click(byText(card, 'button', 'Delete'));
    const dialog = doc.querySelector('dialog[open]');
    assert.match(dialog.textContent, /Legacy watcher old-check/);
    assert.match(dialog.textContent, /printf old > proof\.txt/);
    assert.match(dialog.textContent, /Command watchers are disabled/);
    assert.equal(dialog.querySelector('form'), null);
    const legacyFields = [...dialog.querySelectorAll('input')];
    assert.equal(legacyFields.length, 2);
    assert.ok(legacyFields.every((el) => el.readOnly === true || el.hasAttribute('readonly')), 'the legacy dialog fields are read-only');
    assert.equal(dialog.querySelector('[role="switch"]'), null);
    assert.equal(byText(dialog, 'button', 'Save'), undefined);
    assert.equal(byText(dialog, 'button', 'Run now'), undefined);
    assert.equal(calls.some((c) => c.url === '/api/boss/watchers/catalog'), false, 'legacy delete does not need a catalog');

    await click(byText(dialog, 'button', 'Delete'));
    assert.match(dialog.textContent, /Delete it\?/);
    await click(byText(dialog, 'button', 'Delete'));
    assert.ok(calls.some((c) => c.method === 'DELETE' && c.url === '/api/boss/watchers/wa_old'));
    assert.equal(calls.some((c) => c.method === 'PATCH' || c.url.endsWith('/run')), false);
    assert.equal(doc.querySelector('dialog[open]'), null);
    assert.match(host.textContent, /No watchers yet/);
  } finally {
    unmount(host);
  }
});

test('match editing keeps the pattern field while the default fail form omits it', async () => {
  mockApi({
    'GET /api/boss/watchers/catalog': CATALOG,
    'GET /api/boss/watchers': { data: [watcher({ fireOn: 'match', pattern: 'ERROR' })] },
  });
  const host = await mount();
  try {
    await click(byAttr(host, 'button', 'title', 'Edit this watcher'));
    const dialog = doc.querySelector('dialog[open]');
    const pattern = byPlaceholder(dialog, 'HTTP 5');
    assert.equal(pattern.getAttribute('value'), 'ERROR');
    assert.match(dialog.textContent, /matched against the check output/);
  } finally {
    unmount(host);
  }
});

test('the list keeps its loading, error/retry, and command-free empty states', async () => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  mockApi({ 'GET /api/boss/watchers': async () => { await held; return { data: [] }; } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Watchers} />`, host);
  try {
    await sleep(10);
    assert.ok(host.querySelector('.skeleton'), 'the first list read has a skeleton');
    release();
    await sleep(30);
    assert.match(host.textContent, /No watchers yet/);
    assert.match(host.textContent, /service port that must answer or a URL/);
    assert.equal(host.textContent.includes('file that should not change'), false);
  } finally {
    release();
    unmount(host);
  }

  let attempts = 0;
  mockApi({ 'GET /api/boss/watchers': () => ++attempts === 1
    ? [503, { code: 'unavailable', detail: 'watchers offline' }] : { data: [] } });
  const retryHost = doc.createElement('div');
  doc.body.appendChild(retryHost);
  render(html`<${Watchers} />`, retryHost);
  try {
    await sleep(30);
    const error = retryHost.querySelector('[role="alert"]');
    assert.match(error.textContent, /Could not load watchers/);
    assert.match(error.textContent, /watchers offline/);
    await click(byText(error, 'button', 'Retry'));
    assert.match(retryHost.textContent, /No watchers yet/);
  } finally {
    unmount(retryHost);
  }
});

// ---- resource.changed freshness ----
// The list subscribes to the registry: a notice or a reconnect re-reads
// quietly; the interval that used to poll is gone.

const until = async (ok, message, ms = 2500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

test('a resource notice and a wake re-read the list; nothing polls', async () => {
  mockApi({
    'GET /api/boss/watchers/catalog': CATALOG,
    'GET /api/boss/watchers': { data: [watcher()] },
  });
  const host = await mount();
  try {
    await until(() => doc.body.textContent.includes('database'), 'the watcher row did not render');
    const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/boss/watchers').length;
    const before = reads();
    resourceChanged({ kind: 'watcher', id: 'wa_1' });
    await until(() => reads() === before + 1, 'the notice did not re-read the list', 3000);
    revalidateResources();
    await until(() => reads() === before + 2, 'the wake did not re-read the list', 3000);
    await sleep(400);
    assert.equal(reads(), before + 2, 'the list kept polling without a notice');
  } finally {
    unmount(host);
  }
});
