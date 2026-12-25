// Settings → Desktop pet: it exists only where the desktop shell's bridge
// does, renders what the bridge lists, and stays bounded with thousands of
// pets.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { fixtureRows, mountedRowCount } from './growth.mjs';

installDOM();
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} };
mockApi({});

const { DesktopPet } = await import('../components/pet.js');
const { ConfirmHost } = await import('../components/ui.js');
const { SettingsNav } = await import('../components/settings.js');

const robot = { key: 'nusashell', folder: 'robot', name: 'NusaShell robot', description: 'A robot.', builtin: true };
const until = async (ok, message) => {
  for (let i = 0; i < 100; i += 1) { if (ok()) return; await sleep(10); }
  assert.fail(message);
};
let host = null;
let sent = [];
let changed = null;

async function mount(list, answer = () => undefined) {
  sent = [];
  window.nusashellDesktop = {
    pet: async (action, arg) => {
      if (action === 'list') return typeof list === 'function' ? list() : list;
      if (action === 'sheet') return null;
      sent.push([action, arg]);
      return answer(action, arg);
    },
    onPetChanged: (fn) => { changed = fn; return () => { changed = null; }; },
  };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<div><${DesktopPet} /><${ConfirmHost} /></div>`, host);
  await until(() => !host.querySelector('[aria-busy]'), 'the page never loaded');
}
const labelled = (label) => [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);

afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  delete window.nusashellDesktop;
});

test('the settings nav names the pet only inside the desktop shell', () => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsNav} />`, host);
  assert.doesNotMatch(host.textContent, /Desktop pet/);
  render(null, host);
  window.nusashellDesktop = { pet: async () => null };
  render(html`<${SettingsNav} />`, host);
  assert.match(host.textContent, /Desktop pet/);
});

test('the page toggles, picks, and imports through the bridge, and follows a change made elsewhere', async () => {
  let enabled = false;
  await mount(() => ({
    enabled, pet: 'nusashell',
    pets: [robot, { key: 'custom:fox', folder: 'fox', name: 'Fox', description: '', builtin: false }],
    importable: [
      { folder: 'owl', name: 'Owl', description: '', installed: false },
      { folder: 'duck', name: 'Duck', description: '', error: 'Sprite version 1 is not supported', installed: false },
    ],
  }));
  labelled('Show the pet').click();
  await until(() => sent.length === 1 && !labelled('Use Fox').disabled, 'the toggle was not sent');
  labelled('Use Fox').click();
  await until(() => sent.length === 2 && !labelled('Import Owl').disabled, 'the choice was not sent');
  labelled('Import Owl').click();
  await until(() => sent.length === 3, 'the import was not sent');
  assert.deepEqual(sent, [
    ['enable', { enabled: true }],
    ['choose', { key: 'custom:fox' }],
    ['import', { folder: 'owl', replace: false }],
  ]);
  assert.match(host.textContent, /Sprite version 1 is not supported/);
  assert.equal(labelled('Import Duck'), undefined);
  assert.equal(labelled('Remove NusaShell robot'), undefined);

  enabled = true;
  changed();
  await until(() => labelled('Show the pet').getAttribute('aria-checked') === 'true', 'the tray change did not show');
});

test('a display that cannot host the pet says so instead of offering controls', async () => {
  await mount(null);
  assert.match(host.textContent, /needs the latest NusaShell Desktop on Windows, macOS, or Linux with an X11 session/);
  assert.equal(labelled('Show the pet'), undefined);
});

test('5,000 pets mount a bounded list with a search', async () => {
  const pets = [robot, ...fixtureRows(5000, (i) => ({ key: `custom:p${i}`, folder: `p${i}`, name: `Pet ${i}`, description: '', builtin: false }))];
  await mount({ enabled: true, pet: 'nusashell', pets, importable: [] });
  const rows = mountedRowCount(host);
  assert.ok(rows > 0 && rows < 40, `${rows} rows mounted`);
  assert.ok([...host.querySelectorAll('input')].some((el) => el.getAttribute('aria-label') === 'Search Pets'));
});
