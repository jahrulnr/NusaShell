// The browser-profile form: what the settings page saves and reads back.
import { mockApi } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { UA_PRESETS, settingsToForm, formToSettings, slugProfileName, validProfileName, sourceLine, bytesText, emptyHeader } from '../lib/browserprofiles.js';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { BrowserProfiles } = await import('../components/browserprofiles.js');
const { BROWSER_IDENTITY } = await import('../lib/disclosures.js');

test('a stored profile reads back into the form and saves unchanged', () => {
  const stored = {
    userAgent: UA_PRESETS[1].value, locale: 'id-ID', timezone: 'Asia/Jakarta', window: true,
    extensions: ['/opt/ext/adblock'], args: ['--mute-audio', '--autoplay-policy=no-user-gesture-required'],
    headers: [
      { op: 'set', name: 'X-Nusa', value: 'one', pattern: 'https://api.example/**' },
      { op: 'set', name: 'Access-Control-Allow-Origin', value: '*', response: true, disabled: true },
    ],
    exec: '/usr/bin/chromium', proxy: 'socks5://127.0.0.1:1080',
  };
  const form = settingsToForm(stored);
  assert.equal(form.userAgentPreset, 'win');
  assert.equal(form.headers[1].where, 'response');
  assert.equal(form.headers[1].on, false);
  assert.deepEqual(formToSettings(form), stored);
});

test('an empty profile is the default: no overrides, nothing sent', () => {
  const form = settingsToForm({});
  assert.equal(form.userAgentPreset, 'default');
  assert.deepEqual(formToSettings(form), {});
});

test('a user agent that is no preset is custom, and keeps its text', () => {
  const form = settingsToForm({ userAgent: 'NusaTest/1.0' });
  assert.equal(form.userAgentPreset, 'custom');
  assert.equal(formToSettings(form).userAgent, 'NusaTest/1.0');
  const edited = { ...form, userAgent: '  NusaTest/2.0  ' };
  assert.equal(formToSettings(edited).userAgent, 'NusaTest/2.0');
});

test('blank lines and header rows without a name are dropped; trimming applies', () => {
  const f = {
    ...settingsToForm({}),
    extensions: '  /opt/a \n\n   \n/opt/b\n',
    args: '--x=1\n  \n',
    locale: ' id-ID ',
    headers: [
      { ...emptyHeader(), name: '  X-Keep ', value: 'v' },
      { ...emptyHeader(), name: '   ' },
      { ...emptyHeader(), action: 'remove', name: 'X-Gone', value: 'ignored' },
    ],
  };
  const out = formToSettings(f);
  assert.deepEqual(out.extensions, ['/opt/a', '/opt/b']);
  assert.deepEqual(out.args, ['--x=1']);
  assert.equal(out.locale, 'id-ID');
  assert.deepEqual(out.headers, [{ op: 'set', name: 'X-Keep', value: 'v' }, { op: 'remove', name: 'X-Gone' }]);
});

test('a remove row sends no value, and a paused row says disabled', () => {
  const out = formToSettings({ ...settingsToForm({}), headers: [{ ...emptyHeader(), action: 'remove', name: 'Cookie', value: 'x', on: false }] });
  assert.deepEqual(out.headers, [{ op: 'remove', name: 'Cookie', disabled: true }]);
});

test('profile names: lowercase, with the browser and the profile name, numbered when taken', () => {
  assert.equal(slugProfileName('brave', 'Brave — Work (a@b.c)'), 'brave-work');
  assert.equal(slugProfileName('chrome', 'Chrome — Profile 1'), 'chrome-profile-1');
  assert.equal(slugProfileName('brave', 'Brave — Work', ['brave-work']), 'brave-work-2');
  assert.equal(slugProfileName('brave', 'Brave — Work', ['brave-work', 'brave-work-2']), 'brave-work-3');
  assert.equal(slugProfileName('custom', ''), 'imported');
  assert.equal(slugProfileName('firefox', 'Firefox — default-release'), 'firefox-default-release');
});

test('a suggested name is valid, at most 32 characters, and never has odd characters', () => {
  const longName = slugProfileName('chrome-beta', 'Chrome Beta — ' + 'Wörk & Ünïcode!! '.repeat(6));
  assert.ok(longName.length <= 32, longName);
  assert.ok(validProfileName(longName), longName);
  assert.equal(longName.endsWith('-'), false);
  assert.ok(validProfileName(slugProfileName('edge', 'Edge — ___ ---')), 'punctuation-only names fall back');
  const many = Array.from({ length: 3 }, () => 'a'.repeat(32));
  const taken = [];
  for (let i = 0; i < 4; i++) taken.push(slugProfileName('chrome', 'Chrome — ' + 'a'.repeat(40), taken));
  assert.equal(new Set(taken).size, 4, 'duplicates must be numbered apart');
  assert.ok(taken.every((n) => n.length <= 32 && validProfileName(n)), taken.join(', '));
  assert.ok(many.length === 3);
});

test('validProfileName mirrors the server rule', () => {
  for (const [name, ok] of [['work', true], ['a-1_b', true], ['', false], ['Work', false], ['-x', false], ['x y', false], ['../x', false], ['a'.repeat(32), true], ['a'.repeat(33), false]]) {
    assert.equal(validProfileName(name), ok, name);
  }
});

test('sourceLine names the browser, the profile, and the day it was imported', () => {
  assert.equal(sourceLine({ kind: 'chromium', browser: 'brave', profile: 'Profile 1', importedAt: '2026-12-03T04:00:00Z' }), 'From Brave · Profile 1 · imported 3 Dec 2026');
  assert.equal(sourceLine({ kind: 'firefox', browser: 'firefox', importedAt: '2026-12-03T04:00:00Z' }), 'Cookies from Firefox · imported 3 Dec 2026');
  assert.equal(sourceLine(undefined), '');
});

test('bytesText reads a copied size in words', () => {
  assert.equal(bytesText(312 * 1024 * 1024), '312 MB');
  assert.equal(bytesText(3.2 * 1024 ** 3), '3.2 GB');
  assert.equal(bytesText(900), '1 KB');
  assert.equal(bytesText(0), '0 KB');
});

test('the profiles page subtitle carries the shared identity sentence', () => {
  mockApi({ 'GET /api/browser/profiles': { data: [] } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BrowserProfiles} />`, host);
  try {
    assert.ok(host.textContent.includes('Each profile keeps its own logins, cookies, and identity.'));
    assert.ok(host.textContent.includes(BROWSER_IDENTITY));
  } finally { render(null, host); host.remove(); }
});
