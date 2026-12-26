// #439 chapter D: the settings family's draft rules — a field keeps what the
// owner is typing while untouched controls adopt the fresh document, a
// save in flight is never reverted by a notice carrying the old value, and
// the profile page re-reads quietly with the open draft kept. The shared
// document's own notice tests live in settings-doc-freshness.test.mjs,
// which stays free of the chat.js import this file pulls in through
// components/settings.js.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render, useState } from '/vendor/preact/htm-preact.mjs';
import { state, dismissToast } from '../lib/store.js';

installDOM();

const { SettingField, SettingsView } = await import('../components/settings.js');
const { resourceChanged } = await import('../lib/freshness.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const fieldInput = (label) => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === label);
// The shim keeps an untouched value in the attribute, as markup does.
const shown = (el) => el?.value ?? el?.getAttribute?.('value');
const toggleFor = (label) => [...doc.querySelectorAll('button[role="switch"]')].find((el) => el.getAttribute('aria-label') === label);

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

beforeEach(() => {
  unmount();
  doc.body.textContent = '';
  calls.length = 0;
  state.toasts = [];
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});
afterEach(unmount);

// ---- SettingField draft adoption ----

// Fields hosts two SettingFields behind one value prop each, the way a
// settings card re-renders when the document moves.
function Fields({ a, c }) {
  return html`<div>
    <${SettingField} field=${{ key: 'a.b', label: 'Field A', type: 'text' }} value=${a} onSaved=${() => {}} />
    <${SettingField} field=${{ key: 'c.d', label: 'Field C', type: 'text' }} value=${c} onSaved=${() => {}} />
  </div>`;
}

test('an edited field keeps its draft; an unedited one adopts the new value', async () => {
  mount(html`<${Fields} a="old-a" c="old-c" />`);
  await sleep(20);
  type(fieldInput('Field A'), 'typed draft');

  render(html`<${Fields} a="new-a" c="new-c" />`, host);
  await sleep(20);
  assert.equal(shown(fieldInput('Field A')), 'typed draft', 'the notice wiped the draft being typed');
  assert.equal(shown(fieldInput('Field C')), 'new-c', 'the untouched field did not adopt the fresh value');
});

test('a focused-but-unedited field still adopts', async () => {
  mount(html`<${Fields} a="old-a" c="old-c" />`);
  await sleep(20);
  fieldInput('Field A').focus?.();
  render(html`<${Fields} a="new-a" c="old-c" />`, host);
  await sleep(20);
  assert.equal(shown(fieldInput('Field A')), 'new-a', 'focus alone froze the field');
});

// ToggleHost is a bool SettingField whose value the test drives, the way
// the settings document would after a notice re-read.
function ToggleHost({ v }) {
  const [val, setVal] = useState(v);
  return html`<${SettingField} field=${{ key: 'x.y', label: 'Toggle Y', type: 'bool' }} value=${val}
    onSaved=${(d) => setVal(d?.x?.y === true)} />`;
}

test('a toggle save in flight is not reverted by the old document', async () => {
  let release;
  const gate = new Promise((r) => { release = r; });
  mockApi({
    'PATCH /api/settings': async (call) => { await gate; return { x: { y: call.body.values['x.y'] } }; },
  });
  mount(html`<${ToggleHost} v=${false} />`);
  await sleep(20);
  const t = toggleFor('Toggle Y');
  assert.ok(t, 'the toggle never rendered');
  t.click(); // flips on; the PATCH parks on the gate
  await until(() => calls.some((c) => c.method === 'PATCH'), 'the write never left', 2000);

  // The notice re-read answers the pre-write document: value=false again.
  render(html`<${ToggleHost} v=${false} />`, host);
  await sleep(20);
  assert.equal(toggleFor('Toggle Y')?.getAttribute('aria-checked'), 'true',
    'the in-flight save was reverted by the old document');

  release();
  await until(() => toggleFor('Toggle Y')?.getAttribute('aria-checked') === 'true', 'the answered document never landed', 2000);
});

// ---- Profile ----

const profileDoc = (user) => ({ user, soul: 'Be brief.', dir: '/tmp/prof', maxBytes: 8192, clipped: [] });

test('a profile notice re-reads quietly and the open draft stays', async () => {
  state.route = { view: 'settings', section: 'profile' };
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.personas = { items: [], status: 'ready', error: null };
  let prof = profileDoc('I am J.');
  mockApi({
    'GET /api/profile': () => prof,
    'GET /api/memory/learned': { enabled: true, about: [], style: [] },
    'GET /api/settings': { memory: { enabled: 'on', learn: 'on' }, models: {} },
    'GET /api/memory/maintenance': { at: '03:00', lastRunStatus: 'ok', lastRunAt: null, nextRunAt: null },
  });
  mount(html`<${SettingsView} />`);
  const area = await (async () => {
    await until(() => doc.querySelector('textarea[aria-label="user.md"]'), 'the profile editor never opened', 4000);
    return doc.querySelector('textarea[aria-label="user.md"]');
  })();
  type(area, 'my unsent draft');

  prof = profileDoc('Changed elsewhere.');
  const before = calls.filter((c) => c.url === '/api/profile').length;
  resourceChanged({ kind: 'profile' });
  await until(() => calls.filter((c) => c.url === '/api/profile').length > before, 'the notice never re-read the profile', 4000);
  await sleep(50);
  assert.equal(area.value, 'my unsent draft', 'the notice wiped the draft being typed');
});
