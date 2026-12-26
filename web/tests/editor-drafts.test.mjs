// #439: a remote write must not cost an open editor its draft. The page
// freezes the row it opened with, keys the editor by the arg alone, and
// keeps the form up even when the row disappears underneath it — the
// frozen updatedAt still rides the save, so the server answers 409.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { resourceChanged } from '../lib/freshness.js';
import { state } from '../lib/store.js';
import { Personas } from '../components/personas.js';
import { Fusions } from '../components/fusions.js';

installDOM();
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  doc.body.textContent = '';
  doc.hidden = false;
});

beforeEach(() => {
  calls.length = 0;
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.agentModels = {};
  state.toasts = [];
});

// The shim has no value property until a test sets one; preact then writes
// the draft to the property instead of the attribute. Read whichever holds it.
const draft = (input) => input.value ?? input.getAttribute('value');
const setDraft = async (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(20);
};
const mount = async (Comp, arg) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Comp} arg=${arg} />`, host);
  await sleep(50);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

// ---- personas ----

const PERSONA = {
  id: 'per_1', name: 'Helper', icon: 'spark', description: 'Helps out',
  instructions: 'Be kind.', agentId: '', providerId: '', modelId: '',
  effort: '', upstream: '', agentOptions: [], learnedStyle: false,
  builtin: false, modified: false, updatedAt: '2026-01-01T00:00:00Z',
};

const nameInput = (h) => h.querySelector('input[id="persona-name"]');
const personaGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/personas').length;

test('a remote persona update leaves the open editor’s draft alone', async () => {
  let items = [PERSONA];
  mockApi({
    'GET /api/personas': () => ({ items }),
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
  });
  state.personas = { items: [PERSONA], status: 'ready', error: null };
  const h = await mount(Personas, 'per_1');
  try {
    await until(() => nameInput(h), 'the persona editor never opened');
    await setDraft(nameInput(h), 'My draft name');
    const before = personaGets();
    // Only the API answer moves: the quiet re-read is what delivers the
    // remote row into the store — pre-seeding state would make the read a
    // same() no-op and the test vacuous.
    items = [{ ...PERSONA, name: 'Renamed elsewhere', updatedAt: '2026-01-02T00:00:00Z' }];
    resourceChanged({ kind: 'persona', id: 'per_1' });
    await until(() => personaGets() > before, 'the persona notice never re-read the list', 3500);
    await sleep(40);
    assert.ok(nameInput(h), 'the editor closed on a remote update');
    assert.equal(draft(nameInput(h)), 'My draft name', 'the remote update wiped the draft');
    assert.ok(!h.textContent.includes('Persona not found'));
  } finally { unmount(); }
});

test('a remote persona delete keeps the editor open on its frozen row', async () => {
  let items = [PERSONA];
  mockApi({
    'GET /api/personas': () => ({ items }),
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
  });
  state.personas = { items: [PERSONA], status: 'ready', error: null };
  const h = await mount(Personas, 'per_1');
  try {
    await until(() => nameInput(h), 'the persona editor never opened');
    await setDraft(nameInput(h), 'Still typing');
    const before = personaGets();
    items = [];
    resourceChanged({ kind: 'persona', id: 'per_1' });
    await until(() => personaGets() > before, 'the persona notice never re-read the list', 3500);
    await sleep(40);
    assert.ok(nameInput(h), 'the editor closed when the row was deleted remotely');
    assert.equal(draft(nameInput(h)), 'Still typing', 'the delete wiped the draft');
    assert.ok(!h.textContent.includes('Persona not found'), 'the page reported the row gone while the editor stayed');
  } finally { unmount(); }
});

// ---- fusions ----

const FUSION = {
  id: 'fus_1', name: 'Lead pair', description: '',
  lead: { providerId: 'prov', modelId: 'lead-m', effort: 'high' },
  sidekick: { providerId: 'prov', modelId: 'side-m' },
  waitTargetMinutes: 30, waitUnlimitedWithProgress: false,
  updatedAt: '2026-01-01T00:00:00Z',
};

const fusionName = (h) => h.querySelector('input[maxLength="40"]');
const fusionGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/fusions').length;
// fusionItems is the server's answer, deliberately separate from
// state.fusions: the notice-driven quiet read is what must deliver the
// remote row — seeding the store first would make the read a same() no-op.
let fusionItems = [FUSION];
const seedFusions = () => {
  state.fusions = { items: [FUSION], status: 'ready', error: null };
  state.providers = {
    items: [{ id: 'prov', name: 'Prov', models: [{ id: 'lead-m', name: 'Lead' }, { id: 'side-m', name: 'Side' }] }],
    status: 'ready', error: null,
  };
  mockApi({
    'GET /api/fusions': () => ({ items: fusionItems }),
    'GET /api/providers': { data: state.providers.items },
    'GET /api/agents': { data: [] },
  });
};

test('a remote fusion update leaves the open editor’s draft alone', async () => {
  fusionItems = [FUSION];
  seedFusions();
  const h = await mount(Fusions, 'fus_1');
  try {
    await until(() => fusionName(h), 'the fusion editor never opened');
    await setDraft(fusionName(h), 'Draft fusion name');
    const before = fusionGets();
    fusionItems = [{ ...FUSION, name: 'Renamed elsewhere', updatedAt: '2026-01-02T00:00:00Z' }];
    resourceChanged({ kind: 'fusion', id: 'fus_1' });
    await until(() => fusionGets() > before, 'the fusion notice never re-read the list', 3500);
    await sleep(40);
    assert.ok(fusionName(h), 'the editor closed on a remote update');
    assert.equal(draft(fusionName(h)), 'Draft fusion name', 'the remote update wiped the draft');
    assert.ok(!h.textContent.includes('Fusion not found'));
  } finally { unmount(); }
});

test('a remote fusion delete keeps the editor open on its frozen row', async () => {
  fusionItems = [FUSION];
  seedFusions();
  const h = await mount(Fusions, 'fus_1');
  try {
    await until(() => fusionName(h), 'the fusion editor never opened');
    await setDraft(fusionName(h), 'Still typing');
    const before = fusionGets();
    fusionItems = [];
    resourceChanged({ kind: 'fusion', id: 'fus_1' });
    await until(() => fusionGets() > before, 'the fusion notice never re-read the list', 3500);
    await sleep(40);
    assert.ok(fusionName(h), 'the editor closed when the row was deleted remotely');
    assert.equal(draft(fusionName(h)), 'Still typing', 'the delete wiped the draft');
    assert.ok(!h.textContent.includes('Fusion not found'), 'the page reported the row gone while the editor stayed');
  } finally { unmount(); }
});
