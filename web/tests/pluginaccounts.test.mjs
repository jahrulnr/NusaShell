// #432: the account-scoped plugin's accounts step — server-paged list with
// bounded DOM, add/edit/remove against the accounts endpoints, preset and
// requiredWhen reuse, the refused-check draft, and the setup dialog's
// accounts → review → connecting routing that never touches the singleton
// config endpoint. API stubs only.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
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

const PID = 'email%40nusashell-recommended';
const APIPID = '/api/plugins/' + PID;

// scopedConfig is the field-definition projection the plugin view carries
// for an account-scoped plugin: titles, types, required flags — never
// values, never missing markers (those live on the accounts).
const scopedConfig = () => ([
  { key: 'address', title: 'Email address', type: 'string', required: true },
  { key: 'password', title: 'App password', type: 'string', sensitive: true, required: true },
  { key: 'imap_server', title: 'Server for reading mail (IMAP)', type: 'string', required: true },
  { key: 'username', title: 'Sign-in name', type: 'string' },
  { key: 'allow_write', title: 'Allow changing mail', type: 'boolean', default: 'false' },
  { key: 'allow_send', title: 'Allow sending mail', type: 'boolean', default: 'false' },
  { key: 'smtp_server', title: 'Server for sending mail (SMTP)', type: 'string' },
]);

const scopedPlugin = (over = {}) => ({
  id: 'email@nusashell-recommended', name: 'email', marketplace: 'nusashell-recommended',
  title: 'Email', version: '1.1.0', format: 'claude', description: 'Read and send mail.',
  problem: '', enabled: false, accountScoped: true, hasReadyAccount: false,
  source: { kind: 'builtin' },
  components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: [] },
  config: scopedConfig(),
  program: { name: 'himalaya', title: 'Himalaya', version: '3.0.0', license: 'MIT', state: 'ready', checks: true, servers: [] },
  presets: {
    setting: 'address',
    options: [
      { title: 'Gmail', domains: ['gmail.com', 'googlemail.com'],
        values: { imap_server: 'imap.gmail.com', smtp_server: 'smtp.gmail.com' },
        help: 'https://myaccount.google.com/apppasswords' },
      { title: 'Outlook', domains: ['outlook.com'], blocked: 'Outlook mail needs a different sign-in NusaShell cannot do yet.' },
    ],
  },
  requiredWhen: [{ setting: 'allow_send', requires: 'smtp_server' }],
  review: 'The mail a thread reads is sent to that thread\u2019s model.',
  installedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const accountConfig = (pairs) => Object.entries(pairs).map(([key, value]) => ({ key, value, type: 'string' }));
const account = (id, state = 'needs_password', pairs = {}) => ({
  id, state,
  ...(state === 'ready' ? { runtimeName: 'email_' + id } : {}),
  config: accountConfig({ address: id + '@example.com', imap_server: 'imap.' + id + '.example.com', ...pairs }),
});

// accountsRoute is the server's paging contract in miniature: q filters
// alias or address, limit/offset slice, nextOffset marks another page.
const accountsRoute = (rows) => (call) => {
  const url = new URL(call.url, 'http://test');
  const offset = Number(url.searchParams.get('offset') || 0);
  const limit = Number(url.searchParams.get('limit') || 25);
  const q = (url.searchParams.get('q') || '').toLowerCase();
  const filtered = q
    ? rows.filter((r) => r.id.toLowerCase().includes(q)
      || r.config.some((c) => String(c.value).toLowerCase().includes(q)))
    : rows;
  const data = filtered.slice(offset, offset + limit);
  const next = offset + limit < filtered.length ? offset + limit : null;
  return next === null ? { data } : { data, nextOffset: next };
};

const mountScoped = async ({ plugin, extra = {}, rows = [], pluginView, accounts } = {}) => {
  const p = plugin || scopedPlugin();
  // pluginView may be a function so a flow test can move the server's answer;
  // accounts may be a function to script the list endpoint itself.
  const viewOf = () => (typeof pluginView === 'function' ? pluginView() : pluginView) || p;
  mockApi({
    ...extra,
    [`GET ${APIPID}/accounts`]: accounts || accountsRoute(rows),
    'GET /api/git/install': { installed: true, canInstall: false },
    'GET /api/plugin-marketplaces': { data: [], suggested: [] },
    'GET /api/plugins': (call) => {
      if (call.url === '/api/plugins') return { data: [viewOf()] };
      if (call.url === APIPID || call.url.startsWith(APIPID + '?')) return viewOf();
      return [404, { code: 'not_found', detail: 'no such plugin' }];
    },
    'GET /api/skills': { data: [] },
    'GET /api/mcp-runtime': { data: {} },
  });
  if (host) { render(null, host); host.remove(); host = null; }
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Plugins} />`, host);
  await until(() => !doc.querySelector('.skeleton') && doc.body.textContent.includes('Plugins'), 'the plugins page never loaded');
  return p;
};

const buttonByText = (text, root = doc) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const dialogOpen = () => !!doc.querySelector('dialog')?.open;
const dialog = () => doc.querySelector('dialog');
const dialogHeading = () => dialog()?.querySelector('h3')?.textContent || '';
const setInput = (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};
const inputValue = (input) => (input ? (input.value !== undefined ? input.value : input.getAttribute('value')) : undefined);
const fieldInput = (labelText) => {
  const label = [...doc.querySelectorAll('label')].find((l) => l.textContent.includes(labelText));
  return label ? label.querySelector('input') : null;
};
// The DOM shim's selector splitter does not honor quoted spaces, so lookups
// use single-word attributes: the alias box is the only patterned input, the
// account search the dialog's only search input.
const aliasInput = () => doc.querySelector('input[pattern]');
const searchInput = () => dialog()?.querySelector('input[type="search"]') || null;
const accountGets = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith(APIPID + '/accounts'));
const configWrites = () => calls.filter((c) => c.url.includes('/config'));

// submitForm waits for the form's own verdict — preact flushes the draft a
// tick after the last input, and a submit fired inside that tick reads the
// stale draft and refuses.
const submitForm = async () => {
  const form = dialog().querySelector('form');
  assert.ok(form, 'no form is open');
  await until(() => {
    const b = form.querySelector('button[type="submit"]');
    return b && b.getAttribute('disabled') === null;
  }, 'the form never became submittable', 6000);
  form.dispatchEvent(new Ev('submit', { bubbles: true }));
};

// openAccountsDialog reaches the accounts step the two ways the page offers
// it: the enable toggle while the plugin is off, Manage accounts while on.
const openAccountsDialog = async (p) => {
  if (!p.enabled) {
    const toggle = [...doc.querySelectorAll('button[role="switch"]')].find((b) => b.getAttribute('aria-label') === 'Enable ' + (p.title || p.name));
    assert.ok(toggle, 'the enable toggle never rendered');
    toggle.click();
  } else {
    const row = [...doc.querySelectorAll('div.px-4.py-3')].find((el) => el.textContent.includes(p.title || p.name));
    row.querySelector('button.text-left').click();
    await until(() => !!buttonByText('Manage accounts'), 'Manage accounts never rendered');
    buttonByText('Manage accounts').click();
  }
  await until(() => dialogOpen() && dialogHeading() === 'Accounts', 'the accounts step never opened');
};

const badgeCount = (text) => [...doc.querySelectorAll('dialog span')].filter((s) => s.textContent === text).length;

test('the accounts list pages at 25 with bounded DOM and fetch-once navigation', async () => {
  // 5,000 synthetic accounts server-side; the client only ever holds a page.
  const rows = Array.from({ length: 5000 }, (_, i) => account('a' + String(i).padStart(4, '0')));
  const p = scopedPlugin({ enabled: true, hasReadyAccount: true });
  await mountScoped({ plugin: p, rows });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 25, 'the first page never rendered 25 rows');
  assert.ok(dialog().textContent.includes('a0000@example.com'), 'the first account is missing');
  assert.ok(!dialog().textContent.includes('a0025@example.com'), 'page two leaked into the DOM');

  buttonByText('Next').click();
  await until(() => badgeCount('Needs password') === 25 && dialog().textContent.includes('a0025@example.com'), 'page two never rendered');
  assert.equal(accountGets().filter((c) => c.url.includes('offset=25')).length, 1, 'offset 25 fetched more than once');
  assert.ok(!dialog().textContent.includes('a0000@example.com'), 'page one rows stayed mounted');

  buttonByText('Previous').click();
  await sleep(30);
  assert.ok(dialog().textContent.includes('a0000@example.com'), 'the cached first page never came back');
  assert.equal(accountGets().filter((c) => c.url.includes('offset=0')).length, 1, 'going back refetched page one');
  assert.equal(badgeCount('Needs password'), 25, 'the DOM outgrew one page');
});

test('search sends the query to the server and an empty result says so', async () => {
  const rows = [account('work'), account('private')];
  const p = scopedPlugin({ enabled: true });
  await mountScoped({ plugin: p, rows });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 2, 'the accounts never rendered');
  const search = searchInput();
  assert.ok(search, 'the account search never rendered');
  setInput(search, 'priv');
  await until(() => accountGets().some((c) => c.url.includes('q=priv')), 'the search never reached the server', 6000);
  await until(() => badgeCount('Needs password') === 1 && dialog().textContent.includes('private@example.com'), 'the filtered row never rendered');
  assert.ok(!dialog().textContent.includes('work@example.com'), 'an unmatched account stayed on screen');
});

test('add account posts id, set and password; a gmail address fills the preset', async () => {
  const created = account('home', 'ready', { address: 'me@home.example', imap_server: 'imap.home.example' });
  const rows = [];
  let posted = null;
  const p = scopedPlugin();
  await mountScoped({
    plugin: p,
    rows,
    extra: {
      [`POST ${APIPID}/accounts`]: (call) => { posted = call.body; rows.push(created); return [201, created]; },
    },
  });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 0 && dialog().textContent.includes('No accounts yet'), 'the empty state never rendered');

  buttonByText('Add account').click();
  await until(() => !!aliasInput(), 'the add form never opened');
  setInput(aliasInput(), 'home');
  setInput(fieldInput('Email address'), 'me@gmail.com');
  await until(() => inputValue(fieldInput('Server for reading mail')) === 'imap.gmail.com', 'the gmail preset never filled');
  setInput(fieldInput('Server for reading mail'), 'imap.work.example');
  setInput(fieldInput('Password'), 'app-pass-1');
  await submitForm();
  await until(() => !!posted, 'the account was never posted', 6000);
  assert.equal(posted.id, 'home');
  assert.equal(posted.set.address, 'me@gmail.com');
  assert.equal(posted.set.imap_server, 'imap.work.example', 'the owner-typed server must win over the preset');
  assert.equal(posted.set.smtp_server, 'smtp.gmail.com', 'the preset smtp should still fill');
  assert.equal(posted.password, 'app-pass-1');
  assert.equal(posted.set.password, undefined, 'the password must never ride inside set');
  await until(() => dialog().textContent.includes('Account home saved'), 'the save notice never rendered');
  await until(() => badgeCount('Ready') === 1, 'the ready badge never rendered after save');
});

test('editing a pending account PATCHes only the password when nothing else changed', async () => {
  const rows = [account('work')];
  let patched = null;
  const p = scopedPlugin({ enabled: true });
  await mountScoped({
    plugin: p,
    rows,
    extra: {
      [`PATCH ${APIPID}/accounts/work`]: (call) => {
        patched = call.body;
        return account('work', 'ready', { address: 'work@example.com', imap_server: 'imap.work.example' });
      },
    },
  });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 1, 'the account never rendered');
  buttonByText('Finish setup').click();
  await until(() => !!dialog().querySelector('form'), 'the edit form never opened');
  assert.equal(aliasInput(), null, 'the edit form must not offer a new alias');
  setInput(fieldInput('Password'), 's3cret-app-pass');
  await submitForm();
  await until(() => !!patched, 'the account was never patched', 6000);
  assert.deepEqual(patched.set, {}, 'unchanged settings must not be resent');
  assert.equal(patched.password, 's3cret-app-pass');
  await until(() => !dialog().querySelector('form'), 'the editor stayed open after a save');
});

test('a refused check keeps the editor open with every draft intact', async () => {
  const rows = [account('work')];
  const p = scopedPlugin({ enabled: true });
  await mountScoped({
    plugin: p,
    rows,
    extra: {
      [`PATCH ${APIPID}/accounts/work`]: [422, {
        code: 'plugin_check_failed',
        detail: 'The server refused the address or password. Check that you used an app password.',
        output: 'imap LOGIN failed for work@example.com •••',
      }],
    },
  });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 1, 'the account never rendered');
  buttonByText('Finish setup').click();
  await until(() => !!dialog().querySelector('form'), 'the edit form never opened');
  setInput(fieldInput('Email address'), 'new@work.example');
  setInput(fieldInput('Password'), 'wrong-pass');
  await submitForm();
  await until(() => dialog().textContent.includes('The server refused the address or password'), 'the refusal never rendered', 6000);
  assert.ok(dialog().querySelector('form'), 'the editor closed on a refused check');
  assert.equal(inputValue(fieldInput('Email address')), 'new@work.example', 'the address draft was lost');
  assert.equal(inputValue(fieldInput('Password')), 'wrong-pass', 'the password draft was lost');
  assert.ok(dialog().textContent.includes('imap LOGIN failed'), 'the masked output never rendered');
  assert.ok(dialog().querySelector('[role="alert"]'), 'the refusal is not an alert');
});

test('remove asks inline and deletes only that account', async () => {
  const rows = [account('work'), account('private')];
  let deleted = null;
  const p = scopedPlugin({ enabled: true });
  await mountScoped({
    plugin: p,
    rows,
    extra: {
      [`DELETE ${APIPID}/accounts/work`]: () => { deleted = 'work'; return [204, null]; },
      [`DELETE ${APIPID}/accounts/private`]: () => { deleted = 'private'; return [204, null]; },
    },
  });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 2, 'the accounts never rendered');
  // The work row's Remove — account rows are the only rounded-xl px-4 py-3
  // cards inside the dialog.
  const workRow = [...dialog().querySelectorAll('div.rounded-xl.px-4.py-3')].find((el) => el.textContent.includes('work@example.com'));
  assert.ok(workRow, 'the work row never rendered');
  const removeButtons = [...workRow.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Remove');
  assert.equal(removeButtons.length, 1, 'the row did not offer one Remove');
  removeButtons[0].click();
  await until(() => dialog().textContent.includes('Remove work?'), 'the confirm never rendered');
  assert.ok(dialog().textContent.includes('provider inbox is unchanged'), 'the inbox reassurance is missing');
  [...workRow.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Remove').click();
  await until(() => deleted === 'work', 'the delete never fired', 6000);
  assert.equal(calls.filter((c) => c.method === 'DELETE' && c.url.includes('/accounts/private')).length, 0, 'the sibling account was touched');
  await until(() => dialog().textContent.includes('Removed work'), 'the removal notice never rendered');
});

test('the setup flow routes accounts → review → connecting and never writes singleton config', async () => {
  let current = scopedPlugin({ enabled: false, hasReadyAccount: false });
  const enabledView = scopedPlugin({ enabled: true, hasReadyAccount: true });
  const created = account('work', 'ready', { address: 'me@work.example', imap_server: 'imap.work.example' });
  const rows = [];
  const p = scopedPlugin();
  await mountScoped({
    plugin: p,
    rows,
    pluginView: () => current,
    extra: {
      [`POST ${APIPID}/accounts`]: () => {
        rows.push(created);
        current = scopedPlugin({ hasReadyAccount: true });
        return [201, created];
      },
      [`POST ${APIPID}/enable`]: { view: enabledView },
    },
  });
  await openAccountsDialog(scopedPlugin());
  await until(() => dialog().textContent.includes('No accounts yet'), 'the empty state never rendered');
  const continueBtn = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Continue');
  assert.ok(continueBtn(), 'Continue never rendered');
  assert.notEqual(continueBtn().getAttribute('disabled'), null, 'Continue was live with no ready account');

  // Add a ready account through the form; the plugin refresh then unlocks Continue.
  buttonByText('Add account').click();
  await until(() => !!aliasInput(), 'the add form never opened');
  setInput(aliasInput(), 'work');
  setInput(fieldInput('Email address'), 'me@work.example');
  setInput(fieldInput('Server for reading mail'), 'imap.work.example');
  setInput(fieldInput('Password'), 'app-pass-1');
  await submitForm();
  await until(() => dialog().textContent.includes('Account work saved'), 'the save never completed', 6000);
  await until(() => continueBtn() && continueBtn().getAttribute('disabled') === null, 'Continue stayed disabled after a ready account', 6000);

  continueBtn().click();
  await until(() => dialogHeading() === 'What Email will do', 'the review step never opened');
  assert.ok(dialog().textContent.includes('The mail a thread reads is sent to that thread'), 'the review sentence is missing');
  assert.ok(!dialog().textContent.includes('himalaya mcp'), 'a singleton launch preview leaked into the scoped review');

  // Back returns to Accounts — never to a singleton Settings form.
  buttonByText('Back').click();
  await until(() => dialogHeading() === 'Accounts', 'Back did not return to accounts');
  assert.ok(!doc.body.textContent.includes('Settings for Email'), 'the singleton settings heading leaked in');

  continueBtn().click();
  await until(() => dialogHeading() === 'What Email will do', 'the review step never reopened');
  buttonByText('Turn on').click();
  await until(() => dialog().textContent.includes('Email is on'), 'the connecting step never finished', 8000);
  assert.equal(calls.filter((c) => c.method === 'POST' && c.url === APIPID + '/enable').length, 1, 'enable never posted once');
  assert.equal(configWrites().length, 0, 'the scoped flow wrote singleton config');
});

test('an enabled scoped plugin opens Manage accounts with a Done footer', async () => {
  const rows = [account('work', 'ready')];
  const p = scopedPlugin({ enabled: true, hasReadyAccount: true });
  await mountScoped({ plugin: p, rows });
  await openAccountsDialog(p);
  await until(() => badgeCount('Ready') === 1, 'the ready account never rendered');
  assert.ok(dialog().textContent.includes('work@example.com'), 'the account address never rendered');
  assert.ok(buttonByText('Done'), 'Done never rendered for an enabled plugin');
  assert.ok(!buttonByText('Continue'), 'Continue must not offer a second Turn on');
  assert.equal(buttonByText('Turn on'), undefined, 'Turn on must not appear while already on');
});

test('a needs_setup account gets its own badge and still offers Finish setup', async () => {
  // A migrated partial install: the vault password exists but settings are
  // incomplete, so the account is neither ready nor waiting on a password.
  const rows = [account('legacy', 'needs_setup', { address: 'old@example.com' })];
  const p = scopedPlugin({ enabled: true });
  await mountScoped({ plugin: p, rows });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs setup') === 1, 'the needs_setup badge never rendered');
  assert.equal(badgeCount('Needs password'), 0, 'needs_setup was mislabeled as needs_password');
  assert.ok(buttonByText('Finish setup'), 'Finish setup never rendered for needs_setup');
  assert.ok(!dialog().textContent.includes('runtimeName'), 'a non-ready account leaked a runtime name');
});

test('search and paging freeze while an account editor is open', async () => {
  // 30 rows puts a Next button on page one; opening the editor must disable
  // every control that would reload the list and drop the draft.
  const rows = Array.from({ length: 30 }, (_, i) => account('a' + String(i).padStart(2, '0')));
  const p = scopedPlugin({ enabled: true });
  await mountScoped({ plugin: p, rows });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 25, 'page one never rendered');
  const next = buttonByText('Next');
  assert.ok(next, 'Next never rendered with 30 accounts');

  buttonByText('Finish setup').click();
  await until(() => !!dialog().querySelector('form'), 'the editor never opened');
  const search = searchInput();
  assert.ok(search, 'the search input vanished while editing');
  assert.notEqual(search.getAttribute('disabled'), null, 'search stayed live during an edit');
  assert.notEqual(buttonByText('Next').getAttribute('disabled'), null, 'Next stayed live during an edit');
  const add = [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Add account' && b.closest('form') == null);
  assert.ok(add, 'the toolbar Add account vanished while editing');
  assert.notEqual(add.getAttribute('disabled'), null, 'Add account stayed live during an edit');

  buttonByText('Cancel').click();
  await until(() => !dialog().querySelector('form'), 'the editor never closed');
  await until(() => searchInput()?.getAttribute('disabled') === null, 'search stayed disabled after the edit');
  assert.equal(buttonByText('Next').getAttribute('disabled'), null, 'Next stayed disabled after the edit');
});

test('a slow answer for an old query never lands over the newer search', async () => {
  const rows = [account('work'), account('home')];
  let releaseFirst;
  const firstGate = new Promise((resolve) => { releaseFirst = resolve; });
  const seen = [];
  const handler = async (call) => {
    const q = new URL(call.url, 'http://test').searchParams.get('q') || '';
    seen.push(q);
    if (q === 'w') await firstGate; // the stale answer hangs until released
    return accountsRoute(rows)(call);
  };
  const p = scopedPlugin({ enabled: true });
  await mountScoped({ plugin: p, rows, accounts: handler });
  await openAccountsDialog(p);
  await until(() => badgeCount('Needs password') === 2, 'the accounts never rendered');

  const search = searchInput();
  setInput(search, 'w');
  await until(() => seen.includes('w'), 'the first search never reached the server', 6000);
  setInput(search, 'h');
  await until(() => seen.includes('h'), 'the second search never reached the server', 6000);
  await until(() => dialog().textContent.includes('home@example.com'), 'the newer answer never rendered', 6000);

  // The stale 'w' page arrives last; the sequence guard must drop it.
  releaseFirst();
  await sleep(80);
  assert.ok(dialog().textContent.includes('home@example.com'), 'the stale answer overwrote the newer search');
  assert.ok(!dialog().textContent.includes('work@example.com'), 'the stale answer leaked its rows');
});

test('a failed plugin refresh after a save keeps the notice and never reads as a check failure', async () => {
  const rows = [];
  const created = account('work', 'ready', { address: 'me@work.example', imap_server: 'imap.work.example' });
  let pluginFails = false;
  const p = scopedPlugin();
  await mountScoped({
    plugin: p,
    rows,
    pluginView: () => (pluginFails ? [503, { code: 'unavailable', detail: 'plugin read failed' }] : p),
    extra: {
      [`POST ${APIPID}/accounts`]: () => { pluginFails = true; rows.push(created); return [201, created]; },
    },
  });
  await openAccountsDialog(p);
  await until(() => dialog().textContent.includes('No accounts yet'), 'the empty state never rendered');
  buttonByText('Add account').click();
  await until(() => !!aliasInput(), 'the add form never opened');
  setInput(aliasInput(), 'work');
  setInput(fieldInput('Email address'), 'me@work.example');
  setInput(fieldInput('Server for reading mail'), 'imap.work.example');
  setInput(fieldInput('Password'), 'app-pass-1');
  await submitForm();
  await until(() => dialog().textContent.includes('Account work saved'), 'the save notice never rendered', 6000);
  await sleep(80);
  assert.ok(!dialog().querySelector('[role="alert"]'), 'a post-save refresh failure surfaced as a form alert');
  assert.ok(!dialog().textContent.includes('plugin_check_failed'), 'the refresh failure read as a refused check');
});
