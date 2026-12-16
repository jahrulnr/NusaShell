// Settings → Profile → "Learned about you": the card the nightly pass's
// learned lines surface on. The tests hold the page to the wire — the
// learned routes, the memory.learn setting write, and the persona save —
// not to its own copy of the rules.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

// The persona editor's instructions box measures the viewport; the shim
// has no layout, so give it one.
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;

installDOM();

const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const LINE_ABOUT = { id: 'll_a1', kind: 'about', text: 'Writes in casual Indonesian.', evidence: 'tulisan saya santai', updatedAt: '2026-12-16T03:00:00Z' };
const LINE_STYLE = { id: 'll_s1', kind: 'style', text: 'Keep answers short.', evidence: 'jawab singkat saja', updatedAt: '2026-12-16T03:00:00Z' };

const settingsDoc = (memory = {}) => ({
  memory: { enabled: 'on', learn: 'on', consolidation: 'suggest', rerank: false, maintain: { at: '03:00' }, ...memory },
  models: {},
});

function baseMocks(learned, { memory, extra = {} } = {}) {
  return {
    'GET /api/profile': { user: 'I am J.', soul: 'Be brief.', dir: '/tmp/prof', maxBytes: 8192, clipped: [] },
    'GET /api/memory/learned': learned,
    'GET /api/settings': settingsDoc(memory),
    'GET /api/memory/maintenance': { at: '03:00', lastRunStatus: 'ok', lastRunAt: null, nextRunAt: null },
    ...extra,
  };
}

function resetState(section, arg) {
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.personas = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section, arg };
}

async function renderSettings(section = 'profile', arg) {
  resetState(section, arg);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  return host;
}

const unmount = (host) => { render(null, host); host.remove(); };
const text = () => doc.body.textContent;
// rowOf is the tightest element holding the line — its buttons are the
// line's own actions, not a parent's.
const rowOf = (t) => [...doc.querySelectorAll('div')]
  .filter((d) => d.textContent.includes(t))
  .sort((a, b) => a.textContent.length - b.textContent.length)[0];
const isDisabled = (el) => el.getAttribute('disabled') !== null;
const buttons = (label) => [...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === label);
const switchFor = (label) => [...doc.querySelectorAll('button[role="switch"]')].find((b) => b.getAttribute('aria-label') === label);

test('the card lists about and style lines with per-kind promote actions', async () => {
  mockApi(baseMocks({ enabled: true, about: [LINE_ABOUT], style: [LINE_STYLE] }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('Writes in casual Indonesian.') && text().includes('Learned about you'), 'the card did not render its lines');
    assert.ok(text().includes('Writes in casual Indonesian.'), 'the about line is missing');
    assert.ok(text().includes('Keep answers short.'), 'the style line is missing');
    assert.ok(text().includes('About you') && text().includes('Style'), 'the kind headings are missing');
    // Evidence and timestamps stay server-side; the owner acts on text.
    assert.ok(!text().includes('tulisan saya santai'), 'evidence leaked onto the card');
    assert.ok(!text().includes('2026-12-16'), 'updatedAt leaked onto the card');
    // Each kind offers only its own promote target.
    const aboutRow = rowOf('Writes in casual Indonesian.');
    assert.ok(aboutRow.textContent.includes('Move to user.md'), 'about line lacks its promote');
    assert.ok(!aboutRow.textContent.includes('Move to soul.md'), 'about line offers the wrong promote');
    const styleRow = rowOf('Keep answers short.');
    assert.ok(styleRow.textContent.includes('Move to soul.md'), 'style line lacks its promote');
    assert.ok(!styleRow.textContent.includes('Move to user.md'), 'style line offers the wrong promote');
    assert.equal(buttons('Forget').length, 2, 'each line gets a Forget');
  } finally { unmount(host); }
});

test('the empty state names the nightly time the maintenance route sends', async () => {
  mockApi(baseMocks({ enabled: true, about: [], style: [] }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('Nothing learned yet'), 'the empty state did not render');
    assert.ok(text().includes('each night at 03:00'), `empty text = ${text().match(/Nothing learned yet[^<]*/)}`);
  } finally { unmount(host); }
});

test('the empty state points at Memory when the nightly pass is off', async () => {
  mockApi(baseMocks({ enabled: true, about: [], style: [] }, {
    extra: { 'GET /api/memory/maintenance': { at: 'off', lastRunStatus: 'ok', lastRunAt: null, nextRunAt: null } },
  }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('nightly pass is off'), 'the off empty state did not render');
    assert.ok(text().includes('Nothing learned yet. The nightly pass is off in Settings → Memory.'));
    const link = [...doc.querySelectorAll('a')].find((a) => a.getAttribute('href') === '#/settings/memory');
    assert.ok(link, 'the off-state pointer lost its Settings → Memory link');
  } finally { unmount(host); }
});

test('learning off dims the lists and says nothing is sent', async () => {
  mockApi(baseMocks({ enabled: false, about: [LINE_ABOUT], style: [LINE_STYLE] }, { memory: { learn: 'off' } }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('Learning is off'), 'the learning-off note did not render');
    assert.ok(text().includes('Nothing new is learned, and nothing here is sent to the model.'));
    assert.ok(text().includes('Writes in casual Indonesian.'), 'the stored lines stay visible');
    const sw = switchFor('Let NusaShell learn from my messages');
    assert.equal(sw.getAttribute('aria-checked'), 'false', 'the checkbox reads memory.learn off');
  } finally { unmount(host); }
});

test('memory off disables the card and links to Settings → Memory', async () => {
  mockApi(baseMocks({ enabled: false, about: [LINE_ABOUT], style: [] }, { memory: { enabled: 'off' } }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('Memory is off'), 'the memory-off pointer did not render');
    const link = [...doc.querySelectorAll('a')].find((a) => a.getAttribute('href') === '#/settings/memory');
    assert.ok(link, 'the Settings → Memory link is missing');
    assert.ok(link.textContent.includes('Settings → Memory'), `link text = ${link.textContent}`);
    assert.ok(isDisabled(switchFor('Let NusaShell learn from my messages')), 'the toggle must be disabled');
    assert.ok(buttons('Forget').every(isDisabled), 'line actions must be disabled');
  } finally { unmount(host); }
});

test('a load error shows the ErrorBlock with retry', async () => {
  mockApi(baseMocks(null, { extra: { 'GET /api/memory/learned': [500, { detail: 'db gone' }] } }));
  const host = await renderSettings('profile');
  try {
    await until(() => text().includes('Could not load learned lines'), 'the error block did not render');
    assert.ok(doc.querySelector('[role="alert"]'), 'no alert rendered');
  } finally { unmount(host); }
});

test('Forget deletes the line and it leaves the list', async () => {
  mockApi(baseMocks({ enabled: true, about: [LINE_ABOUT, { ...LINE_ABOUT, id: 'll_a2', text: 'Second fact.' }], style: [] }, {
    extra: { 'DELETE /api/memory/learned/ll_a1': 204 },
  }));
  const host = await renderSettings('profile');
  try {
    await until(() => buttons('Forget').length === 2, 'the lines did not render');
    // Forget sits on the row that holds the line's text.
    const row = rowOf('Writes in casual Indonesian.');
    [...row.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Forget').click();
    await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/memory/learned/ll_a1'), 'no DELETE was sent');
    await until(() => !text().includes('Writes in casual Indonesian.'), 'the forgotten line stayed');
    assert.ok(text().includes('Second fact.'), 'the other line was touched');
  } finally { unmount(host); }
});

test('promote posts to the kind’s endpoint and adopts the profile view', async () => {
  const profileView = { user: 'I am J.\n\nWrites in casual Indonesian.', soul: 'Be brief.', dir: '/tmp/prof', maxBytes: 8192, clipped: [] };
  mockApi(baseMocks({ enabled: true, about: [LINE_ABOUT], style: [LINE_STYLE] }, {
    extra: {
      'POST /api/memory/learned/ll_a1/promote': profileView,
      'POST /api/memory/learned/ll_s1/promote': { user: 'I am J.', soul: 'Be brief.\n\nKeep answers short.', dir: '/tmp/prof', maxBytes: 8192, clipped: [] },
    },
  }));
  const host = await renderSettings('profile');
  try {
    await until(() => buttons('Move to user.md').length === 1, 'the about promote did not render');
    buttons('Move to user.md')[0].click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/memory/learned/ll_a1/promote'), 'no promote POST was sent');
    await until(() => !text().includes('Writes in casual Indonesian.'), 'the promoted line stayed');
    // The profile editors adopt the answer: user.md now holds the line.
    await until(() => doc.querySelector('textarea[aria-label="user.md"]')?.getAttribute('value')?.includes('Writes in casual Indonesian.'), 'user.md did not take the promoted line');

    buttons('Move to soul.md')[0].click();
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/memory/learned/ll_s1/promote'), 'no style promote POST was sent');
    await until(() => !text().includes('Keep answers short.'), 'the promoted style line stayed');
    await until(() => doc.querySelector('textarea[aria-label="soul.md"]')?.getAttribute('value')?.includes('Keep answers short.'), 'soul.md did not take the promoted line');
  } finally { unmount(host); }
});

test('a refused promote keeps the line and toasts the server’s text', async () => {
  mockApi(baseMocks({ enabled: true, about: [LINE_ABOUT], style: [] }, {
    extra: { 'POST /api/memory/learned/ll_a1/promote': [413, { detail: 'user.md is full. Shorten it, then move the line again.' }] },
  }));
  const host = await renderSettings('profile');
  try {
    await until(() => buttons('Move to user.md').length === 1, 'the promote did not render');
    buttons('Move to user.md')[0].click();
    await until(() => state.toasts.some((t) => t.kind === 'error' && t.message.includes('user.md is full. Shorten it, then move the line again.')), 'the server text never toasted');
    assert.ok(text().includes('Writes in casual Indonesian.'), 'a refused promote removed the line');
  } finally { unmount(host); }
});

test('the checkbox writes memory.learn through the settings path', async () => {
  mockApi(baseMocks({ enabled: true, about: [], style: [] }, {
    extra: { 'PATCH /api/settings': (call) => [200, settingsDoc({ learn: call.body.values['memory.learn'] === 'off' ? 'off' : 'on' })] },
  }));
  const host = await renderSettings('profile');
  try {
    await until(() => switchFor('Let NusaShell learn from my messages'), 'the toggle did not render');
    const sw = switchFor('Let NusaShell learn from my messages');
    assert.equal(sw.getAttribute('aria-checked'), 'true');
    sw.click();
    await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'), 'no settings write was sent');
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'memory.learn': 'off' } });
    await until(() => switchFor('Let NusaShell learn from my messages').getAttribute('aria-checked') === 'false', 'the switch did not follow the write');
  } finally { unmount(host); }
});

test('the persona toggle writes learnedStyle through the persona save', async () => {
  const persona = { id: 'p1', name: 'Scribe', icon: 'pencil', description: '', instructions: 'Be kind.', builtin: false, modified: false, learnedStyle: false, updatedAt: '2026-01-01T00:00:00Z' };
  mockApi({
    'GET /api/personas': [200, { items: [persona] }],
    'GET /api/agents': [200, { items: [] }],
    'PUT /api/personas/p1': (call) => [200, { ...persona, ...call.body, learnedStyle: call.body.learnedStyle }],
  });
  resetState('personas', 'p1');
  state.personas = { items: [persona], status: 'ready', error: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${SettingsView} />`, host);
    await until(() => switchFor('Use learned style'), 'the persona toggle did not render');
    const sw = switchFor('Use learned style');
    assert.equal(sw.getAttribute('aria-checked'), 'false');
    assert.ok(text().includes("Lets this persona match the owner's learned style. Its own instructions still win."), 'the help text is missing');
    sw.click();
    // Save is the form's submit; the dirty flag must have flipped. The
    // shim has no implicit submission, so the test submits the form.
    await until(() => {
      const b = [...doc.querySelectorAll('button')].find((x) => x.textContent.trim() === 'Save');
      return b && !isDisabled(b);
    }, 'toggling learnedStyle did not dirty the form');
    doc.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true, cancelable: true }));
    await until(() => calls.some((c) => c.method === 'PUT' && c.url === '/api/personas/p1'), 'no persona PUT was sent');
    assert.equal(calls.find((c) => c.method === 'PUT').body.learnedStyle, true, 'learnedStyle did not reach the save body');
  } finally { unmount(host); }
});
