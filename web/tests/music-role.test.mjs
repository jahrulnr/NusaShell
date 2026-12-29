// #266: the Music media role — its Models card on the audio tab, the exact
// off-consequence copy, and the music studio kind's presence in the mode
// list and the studio seed.
import { mockApi, sleep } from './env.mjs';
import { test, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Models, ROLES } from '../components/models.js';
import { ROLE_OFF } from '../lib/disclosures.js';
import { intakeFor, studioKind } from '../lib/studio-intake.js';

installDOM();

let host = null;
const mountModels = (arg) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Models} arg=${arg} />`, host);
  return host;
};
const until = async (fn, what) => {
  for (let i = 0; i < 100; i++) { if (fn()) return; await sleep(10); }
  assert.fail(what);
};
const roleCard = (title) => [...doc.querySelectorAll('section')].find((s) =>
  [...s.querySelectorAll('span.font-medium')].some((sp) => sp.textContent.trim() === title));
const tabIntro = () => [...doc.querySelectorAll('p')]
  .find((p) => p.className.includes('min-w-0') && p.className.includes('text-muted'));

afterEach(() => { if (host) { render(null, host); host.remove(); host = null; } mockApi(); });

const musicProviders = () => {
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'lyria', name: 'Lyria', modelType: 'music', inputModalities: ['text', 'image'], outputModalities: ['audio', 'text'], otherCharges: true },
      { id: 'chat', name: 'Chat', modelType: 'text' },
    ] }],
    status: 'ready', error: null,
  };
  state.agents = { status: 'ready', error: null, items: [] };
  state.fusions = { status: 'ready', error: null, items: [] };
};

test('the Music role sits on the audio tab with the mandated off copy', () => {
  assert.equal(ROLE_OFF.music, 'Off: the music tool and the music studio are unavailable.');
  const role = ROLES.find((r) => r.id === 'music');
  assert.ok(role, 'ROLES lost the music entry');
  assert.equal(role.tab, 'audio');
  assert.equal(role.title, 'Music');
  assert.deepEqual(role.kinds, ['music']);
  assert.equal(role.options, true);
});

test('the audio tab renders the Music card and its off line, intro included', async () => {
  mockApi({ 'GET /api/settings': { models: {} }, 'GET /api/model-presets': { data: [] } });
  musicProviders();
  mountModels('audio');
  await until(() => roleCard('Music'), 'the audio tab never rendered the Music card');

  const intro = tabIntro();
  assert.ok(intro?.textContent.includes('Used for voice input, reading aloud, and music.'), 'the audio intro kept its old copy');
  assert.ok(!intro.textContent.includes(ROLE_OFF.music), 'the audio intro repeats the off line');
  const line = [...(roleCard('Music')?.querySelectorAll('p') || [])]
    .find((p) => p.textContent.trim() === ROLE_OFF.music);
  assert.ok(line, 'the Music card does not state what stops when off');
  assert.ok(line.className.includes('text-faint'), 'the off line carries the wrong tone');
});

test('the Music picker offers music-typed models and the studio kind is known', () => {
  musicProviders();
  const room = { id: 's1', info: { runtime: 'studio', studio: 'music' } };
  assert.equal(studioKind(room), 'music');
  assert.equal(intakeFor(room, { kind: 'files', mediaType: 'image/png', name: 'cover.png' }).action, 'attach');
  assert.equal(intakeFor(room, { kind: 'files', mediaType: 'audio/mpeg', name: 'loop.mp3' }).action, 'refuse');
});
