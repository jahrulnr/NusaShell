// #399 chapter B: the program-aware plugin page — the recommended card's
// download line, the setup dialog's progress/check/preset/conditional
// states, the review step's resolved launch, the installed row's program
// line, and the row-level check error. API stubs only.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev, Element } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Plugins } from '../components/plugins.js';

installDOM();

const until = async (ok, message, ms = 4000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
beforeEach(() => { doc.body.textContent = ''; state.toasts = []; });
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  mockApi();
});

const PROGRAM = {
  name: 'himalaya', title: 'Himalaya', version: '3.0.0', license: 'MIT OR Apache-2.0',
  homepage: 'https://github.com/pimalaya/himalaya', size: 10142043,
};

const programView = (over = {}) => ({
  ...PROGRAM, state: 'ready', checks: true,
  servers: [{ name: 'email', command: '/data/plugins/programs/email/3.0.0/himalaya',
    args: ['mcp', '--config', '/data/plugins/email/himalaya.toml', '--allow-send'] }],
  ...over,
});

const emailConfig = (over = {}) => ([
  { key: 'address', title: 'Email address', type: 'string', required: true, missing: true, ...over.address },
  { key: 'password', title: 'App password', type: 'string', sensitive: true, required: true, missing: true, ...over.password },
  { key: 'imap_server', title: 'Server for reading mail (IMAP)', type: 'string', required: true, missing: true, ...over.imap_server },
  { key: 'username', title: 'Sign-in name', type: 'string', ...over.username },
  { key: 'allow_write', title: 'Allow changing mail', type: 'boolean', default: 'false', ...over.allow_write },
  { key: 'allow_send', title: 'Allow sending mail', type: 'boolean', default: 'false', ...over.allow_send },
  { key: 'smtp_server', title: 'Server for sending mail (SMTP)', type: 'string', ...over.smtp_server },
]);

const emailPlugin = (over = {}) => ({
  id: 'email@nusashell-recommended', name: 'email', marketplace: 'nusashell-recommended',
  title: 'Email', version: '1.0.0', format: 'claude', description: 'Read and send mail.',
  problem: '', enabled: false,
  source: { kind: 'builtin' },
  components: {
    skills: [], commands: [], agents: [], hooks: [],
    mcpServers: [{ name: 'email', runtimeName: 'email_email', type: 'stdio',
      command: '${NUSASHELL_PROGRAM}', args: ['mcp', '--config', '${CLAUDE_PLUGIN_DATA}/himalaya.toml'] }],
    userConfig: ['address', 'password', 'imap_server', 'username', 'allow_write', 'allow_send', 'smtp_server'],
    unsupported: [], missing: [],
  },
  config: emailConfig(),
  program: programView(),
  presets: {
    setting: 'address',
    options: [
      { title: 'Gmail', domains: ['gmail.com', 'googlemail.com'],
        values: { imap_server: 'imap.gmail.com', smtp_server: 'smtp.gmail.com' },
        help: 'https://myaccount.google.com/apppasswords' },
      { title: 'Yahoo Mail', domains: ['yahoo.com'],
        values: { imap_server: 'imap.mail.yahoo.com', smtp_server: 'smtp.mail.yahoo.com' } },
      { title: 'Outlook', domains: ['outlook.com'], blocked: 'Outlook mail needs a different sign-in NusaShell cannot do yet.' },
    ],
  },
  requiredWhen: [{ setting: 'allow_send', requires: 'smtp_server' }],
  review: "The mail a thread reads is sent to that thread's model.",
  installedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const emailEntry = (over = {}) => ({
  name: 'email', title: 'Email', description: 'Read and send mail.', version: '1.0.0',
  category: 'mail', publisher: 'NusaShell', homepage: 'https://example.com/email',
  source: { kind: 'builtin', path: 'assets/plugins/email' },
  needs: [], systems: [], installable: true, reason: '',
  missing: [], installed: false, installedVersion: '', enabled: false,
  updateAvailable: false, otherInstalls: [],
  program: { title: 'Himalaya', version: '3.0.0', license: 'MIT', homepage: PROGRAM.homepage, size: 10142043 },
  ...over,
});

const mount = async ({ plugins = [], markets = [], suggested = [], pluginDetails = {}, extra = {} } = {}) => {
  // Extra routes register first: mockApi answers the first startsWith match,
  // so a specific /api/plugins/<id> stub must precede the generic handler.
  mockApi({
    'GET /api/git/install': { installed: true, canInstall: false },
    ...extra,
    'GET /api/plugin-marketplaces': { data: markets, suggested },
    'GET /api/plugins': (call) => {
      if (call.url === '/api/plugins') return { data: plugins };
      const pid = decodeURIComponent(call.url.slice('/api/plugins/'.length));
      const one = pluginDetails[pid] || plugins.find((p) => p.id === pid);
      return one || [404, { code: 'not_found', detail: 'no such plugin' }];
    },
    'GET /api/skills': { data: [] },
    'GET /api/mcp-runtime': { data: {} },
  });
  if (host) { render(null, host); host.remove(); host = null; }
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Plugins} />`, host);
  await until(() => !doc.querySelector('.skeleton') && doc.body.textContent.includes('Plugins'), 'the plugins page never loaded');
};

const buttonByText = (text, root = doc) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const dialogOpen = () => !!doc.querySelector('dialog')?.open;
const switchFor = (name) => [...doc.querySelectorAll('button[role="switch"]')].find((b) => b.getAttribute('aria-label') === name);
const setInput = (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};
// inputValue reads the live value: the .value property once anything set
// it (a typed draft), else the rendered value attribute.
const inputValue = (input) => (input ? (input.value !== undefined ? input.value : input.getAttribute('value')) : undefined);
const fieldInput = (labelText) => {
  const label = [...doc.querySelectorAll('label')].find((l) => l.textContent.includes(labelText));
  return label ? label.querySelector('input') : null;
};
const rowWith = (text) => [...doc.querySelectorAll('div.px-4.py-3')]
  .filter((el) => el.textContent.includes(text))
  .sort((a, b) => a.textContent.length - b.textContent.length)[0];
const postsTo = (path) => calls.filter((c) => c.method === 'POST' && c.url === path);

// openEmailSetup mounts the page with the email plugin installed-but-never-
// configured and opens its setup dialog through the row toggle.
// openSetupFor clicks whatever the row offers — Finish setup while config
// is missing, the enable switch once it is not — and waits for the dialog.
const openSetupFor = async (name = 'Email') => {
  const finish = [...doc.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Finish setup');
  if (finish) { finish.click(); }
  else {
    const toggle = [...doc.querySelectorAll('button[role="switch"]')].find((b) => b.getAttribute('aria-label') === 'Enable ' + name);
    toggle.click();
  }
  await until(() => dialogOpen(), 'the setup dialog never opened');
};

const openEmailSetup = async (pluginOver = {}, extra = {}) => {
  const p = emailPlugin(pluginOver);
  await mount({ plugins: [p], pluginDetails: { [p.id]: p }, extra });
  await openSetupFor();
  return p;
};

test('the recommended card shows the program download line under its needs', async () => {
  await mount({
    markets: [{ name: 'nusashell-recommended', title: 'Recommended', builtin: true, entries: [emailEntry()] }],
  });
  const card = [...doc.querySelectorAll('div.rounded-xl')].find((el) => el.textContent.includes('Email'));
  assert.ok(card.textContent.includes('Downloads Himalaya 3.0.0, 10 MB.'), 'the download line is missing');
});

test('an entry with no build for this machine shows the server reason and no Install', async () => {
  await mount({
    markets: [{ name: 'nusashell-recommended', title: 'Recommended', builtin: true,
      entries: [emailEntry({ installable: false, reason: 'No build of Himalaya for Windows.', program: { title: 'Himalaya', version: '3.0.0', size: 0 } })] }],
  });
  const card = [...doc.querySelectorAll('div.rounded-xl')].find((el) => el.textContent.includes('Email'));
  assert.ok(card.textContent.includes('No build of Himalaya for Windows.'), 'the reason never rendered');
  assert.ok(!buttonByText('Install', card), 'Install rendered for an unsupported machine');
});

test('install lands on settings with the download progress, then the line disappears at ready', async () => {
  const installing = emailPlugin({
    enabled: false,
    config: emailConfig(),
    program: programView({ state: 'installing', phase: 'download', received: 4194304, total: 10142043 }),
  });
  const ready = emailPlugin({ program: programView({ state: 'ready' }) });
  let polls = 0;
  await mount({
    markets: [{ name: 'nusashell-recommended', title: 'Recommended', builtin: true, entries: [emailEntry()] }],
    pluginDetails: { [ready.id]: ready },
    extra: {
      'POST /api/plugins': installing,
      'GET /api/plugins/email%40nusashell-recommended': () => (++polls === 1
        ? emailPlugin({ program: programView({ state: 'installing', phase: 'verify' }) })
        : ready),
    },
  });
  buttonByText('Install').click();
  await until(() => dialogOpen() && doc.body.textContent.includes('Settings for Email'), 'settings step never opened');
  await until(() => doc.body.textContent.includes('Downloading Himalaya'), 'the download line never rendered');
  assert.ok(doc.body.textContent.includes('of 10 MB'), 'the size pair never rendered');
  await until(() => doc.body.textContent.includes('Checking the download'), 'the verify phase never rendered', 6000);
  await until(() => !doc.body.textContent.includes('Checking the download') && !doc.body.textContent.includes('Downloading Himalaya'), 'the progress line never cleared', 6000);
});

test('a failed download shows its reason with Try again and keeps typed settings', async () => {
  const failed = emailPlugin({
    program: programView({ state: 'missing', error: 'checksum mismatch' }),
  });
  const retrying = emailPlugin({ program: programView({ state: 'installing', phase: 'download', received: 1, total: 10142043 }) });
  await openEmailSetup({ program: failed.program }, {
    'GET /api/plugins/email%40nusashell-recommended': failed,
    'POST /api/plugins/email%40nusashell-recommended/program': retrying,
  });
  await until(() => doc.body.textContent.includes('Could not download Himalaya.'), 'the failure block never rendered');
  assert.ok(doc.body.textContent.includes('checksum mismatch'), 'the reason is missing');
  setInput(fieldInput('Email address'), 'alex@example.com');
  buttonByText('Try again').click();
  await until(() => postsTo('/api/plugins/email%40nusashell-recommended/program').length === 1, 'Try again never posted');
  await until(() => doc.body.textContent.includes('Downloading Himalaya'), 'the retry progress never rendered');
  assert.equal(inputValue(fieldInput('Email address')), 'alex@example.com', 'typed settings were lost');
});

test('Check and continue gates on the program, signs in busy, and a refused check keeps every value', async () => {
  await openEmailSetup({}, {
    'PATCH /api/plugins/email%40nusashell-recommended/config': async () => {
      await sleep(200);
      return [422, {
        code: 'plugin_check_failed',
        detail: 'The server refused the address or password. Check that you used an app password.',
        output: 'imap LOGIN failed for alex@example.com •••',
      }];
    },
  });
  const continueBtn = () => [...doc.querySelectorAll('button')].find((b) => /Check and continue|Continue|Signing in/.test(b.textContent));
  await until(() => continueBtn()?.textContent.trim() === 'Check and continue', 'the check button never appeared');
  assert.notEqual(continueBtn().getAttribute('disabled'), null, 'the button was live before the form was complete');
  setInput(fieldInput('Email address'), 'alex@example.com');
  setInput(fieldInput('App password'), 'app-pass-1');
  setInput(fieldInput('Server for reading mail'), 'imap.example.com');
  await until(() => continueBtn().getAttribute('disabled') === null, 'the button stayed disabled on a complete form');
  // The refusal must scroll itself into view after focus returns to the
  // form — on a phone it renders below the dialog's fold otherwise.
  const order = [];
  const origFocus = Element.prototype.focus;
  const origSIV = Element.prototype.scrollIntoView;
  Element.prototype.focus = function () { order.push(['focus', this]); return origFocus.call(this); };
  Element.prototype.scrollIntoView = function () { order.push(['scroll', this]); };
  try {
    continueBtn().click();
    await until(() => doc.body.textContent.includes('Signing in'), 'the busy label never rendered');
    await until(() => doc.body.textContent.includes('The server refused the address or password'), 'the refusal never rendered', 6000);
    const alert = doc.querySelector('[role="alert"]');
    assert.ok(alert, 'the refusal alert never rendered');
    assert.ok(doc.body.textContent.includes('imap LOGIN failed'), 'the Details output never rendered');
    const details = [...doc.querySelectorAll('details')].find((d) => d.textContent.includes('imap LOGIN failed'));
    assert.ok(details && !details.open, 'Details should start closed');
    assert.equal(inputValue(fieldInput('Email address')), 'alex@example.com', 'the address draft was lost');
    assert.equal(inputValue(fieldInput('App password')), 'app-pass-1', 'the password draft was lost');
    assert.equal(doc.activeElement, fieldInput('Email address'), 'focus did not return to the form');
    // The scroll is an effect, so it lands a frame after the text.
    const scrolled = () => order.findIndex(([k, el]) => k === 'scroll' && el === alert);
    await until(() => scrolled() >= 0, 'scrollIntoView never ran on the refusal alert');
    const sivIdx = scrolled();
    const lastFocusIdx = order.map(([k]) => k).lastIndexOf('focus');
    assert.ok(sivIdx > lastFocusIdx, 'scrollIntoView ran before focus returned to the form');
  } finally {
    Element.prototype.focus = origFocus;
    Element.prototype.scrollIntoView = origSIV;
  }
});

test('a gmail address fills the provider fields, shows the note and app-password link', async () => {
  await openEmailSetup();
  setInput(fieldInput('Email address'), 'alex@gmail.com');
  await until(() => fieldInput('Server for reading mail') && inputValue(fieldInput('Server for reading mail')) === 'imap.gmail.com', 'imap preset never filled');
  assert.equal(fieldInput('Server for sending mail'), null, 'smtp field should stay hidden while sending is off');
  // allow_send on reveals the conditional server field, preset-filled too
  switchFor('Allow sending mail').click();
  await sleep(30);
  await until(() => fieldInput('Server for sending mail') && inputValue(fieldInput('Server for sending mail')) === 'smtp.gmail.com', 'smtp preset never filled');
  assert.ok(doc.body.textContent.includes('Gmail settings filled in.'), 'the preset note never rendered');
  const link = [...doc.querySelectorAll('a')].find((a) => a.textContent.includes('Get an app password'));
  assert.ok(link && link.getAttribute('rel').includes('noopener'), 'the app-password link is missing or unsafe');
});

test('a preset never overwrites what the owner typed, and an unknown domain fills nothing', async () => {
  await openEmailSetup();
  setInput(fieldInput('Server for reading mail'), 'imap.typed.example.com');
  setInput(fieldInput('Email address'), 'alex@gmail.com');
  await sleep(50);
  assert.equal(inputValue(fieldInput('Server for reading mail')), 'imap.typed.example.com', 'the preset overwrote an owner-typed field');
  setInput(fieldInput('Email address'), 'alex@fastmail.com');
  await sleep(50);
  assert.equal(inputValue(fieldInput('Server for reading mail')), 'imap.typed.example.com', 'an unmatched domain cleared a field');
  // fresh dialog state: unknown domain leaves the required server empty
  const p2 = emailPlugin();
  await mount({ plugins: [p2], pluginDetails: { [p2.id]: p2 } });
  await openSetupFor();
  setInput(fieldInput('Email address'), 'alex@fastmail.com');
  await sleep(50);
  assert.ok(!inputValue(fieldInput('Server for reading mail')), 'an unknown domain filled the server field');
});

test('a blocked provider shows its text and disables the main button', async () => {
  await openEmailSetup();
  setInput(fieldInput('Email address'), 'alex@outlook.com');
  await until(() => doc.body.textContent.includes('Outlook mail needs a different sign-in'), 'the blocked text never rendered');
  const btn = [...doc.querySelectorAll('button')].find((b) => /Check and continue|Continue/.test(b.textContent));
  assert.notEqual(btn.getAttribute('disabled'), null, 'the main button stayed live for a blocked provider');
});

test('the sending server field appears only while Allow sending mail is on and is then required', async () => {
  await openEmailSetup();
  assert.equal(fieldInput('Server for sending mail'), null, 'smtp field rendered with sending off');
  switchFor('Allow sending mail').click();
  await until(() => !!fieldInput('Server for sending mail'), 'smtp field never appeared');
  const label = [...doc.querySelectorAll('label')].find((l) => l.textContent.includes('Server for sending mail'));
  assert.ok(label.textContent.includes('Required'), 'the conditional field is not marked required');
});

test('the review step shows resolved args, program meta, homepage, and the review sentence', async () => {
  const configured = emailPlugin({
    enabled: false,
    config: emailConfig({
      address: { value: 'alex@example.com', set: true, missing: false },
      password: { set: true, missing: false },
      imap_server: { value: 'imap.example.com', set: true, missing: false },
      allow_send: { value: 'true', set: true },
      smtp_server: { value: 'smtp.example.com', set: true },
    }),
  });
  await openEmailSetup({}, {
    'PATCH /api/plugins/email%40nusashell-recommended/config': configured,
  });
  setInput(fieldInput('Email address'), 'alex@example.com');
  setInput(fieldInput('App password'), 'app-pass-1');
  setInput(fieldInput('Server for reading mail'), 'imap.example.com');
  switchFor('Allow sending mail').click();
  await sleep(30);
  setInput(fieldInput('Server for sending mail'), 'smtp.example.com');
  await until(() => {
    const b = [...doc.querySelectorAll('button')].find((x) => x.textContent.trim() === 'Check and continue');
    return b && !b.disabled;
  }, 'the form never became submittable');
  buttonByText('Check and continue').click();
  await until(() => doc.body.textContent.includes('What Email will do'), 'the review step never opened', 6000);
  assert.ok(doc.body.textContent.includes('/data/plugins/programs/email/3.0.0/himalaya'), 'resolved command missing');
  assert.ok(doc.body.textContent.includes('--allow-send'), 'resolved args missing');
  assert.ok(doc.body.textContent.includes('Himalaya · 3.0.0'), 'program meta missing');
  assert.ok(doc.body.textContent.includes('MIT OR Apache-2.0'), 'license missing');
  const home = [...doc.querySelectorAll('a')].find((a) => a.textContent === 'homepage');
  assert.ok(home && home.getAttribute('href') === PROGRAM.homepage, 'homepage link missing');
  assert.ok(doc.body.textContent.includes("The mail a thread reads is sent to that thread's model."), 'the review sentence missing');
});

test('the expanded installed row shows the program line and Download restarts it', async () => {
  const missing = emailPlugin({
    enabled: true,
    config: emailConfig({
      address: { value: 'alex@example.com', set: true, missing: false },
      password: { set: true, missing: false },
      imap_server: { value: 'imap.example.com', set: true, missing: false },
    }),
    program: programView({ state: 'missing' }),
  });
  const installing = emailPlugin({ program: programView({ state: 'installing', phase: 'download', received: 5, total: 10142043 }) });
  const ready = emailPlugin({ program: programView({ state: 'ready' }) });
  await mount({
    plugins: [missing],
    pluginDetails: { [missing.id]: missing },
    extra: {
      'POST /api/plugins/email%40nusashell-recommended/program': installing,
      'GET /api/plugins/email%40nusashell-recommended': () => ready,
    },
  });
  rowWith('Email').querySelector('button.text-left').click();
  await until(() => doc.body.textContent.includes('Himalaya 3.0.0 · not downloaded'), 'the missing program line never rendered');
  buttonByText('Download').click();
  await until(() => postsTo('/api/plugins/email%40nusashell-recommended/program').length === 1, 'Download never posted');
  await until(() => doc.body.textContent.includes('downloading'), 'the installing state never rendered', 6000);
  await until(() => doc.body.textContent.includes('Himalaya 3.0.0 · ready'), 'the ready state never rendered', 6000);
});

test('a refused check from the installed row shows the same block with Details', async () => {
  const p = emailPlugin({
    enabled: true,
    config: emailConfig({
      address: { value: 'alex@example.com', set: true, missing: false },
      password: { set: true, missing: false },
      imap_server: { value: 'imap.example.com', set: true, missing: false },
    }),
  });
  await mount({
    plugins: [p],
    pluginDetails: { [p.id]: p },
    extra: {
      'PATCH /api/plugins/email%40nusashell-recommended/config': [422, {
        code: 'plugin_check_failed',
        detail: 'The server refused the address or password.',
        output: 'imap LOGIN failed •••',
      }],
    },
  });
  rowWith('Email').querySelector('button.text-left').click();
  await until(() => !!buttonByText('Save settings'), 'the row config never rendered');
  setInput(fieldInput('Server for reading mail'), 'imap.other.example.com');
  await sleep(30);
  buttonByText('Save settings').click();
  await until(() => doc.body.textContent.includes('The server refused the address or password'), 'the row refusal never rendered', 6000);
  assert.ok(doc.body.textContent.includes('imap LOGIN failed'), 'the row Details output never rendered');
  assert.equal(inputValue(fieldInput('Server for reading mail')), 'imap.other.example.com', 'the row draft was lost');
});
