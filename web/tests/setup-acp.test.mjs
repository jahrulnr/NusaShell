// The ACP setup step's catalog cards: they show on an empty detect, a card's
// Use probes the candidate before anything is saved, the auth-needed and
// probe-failure answers never save, polling is bounded, and See all
// discloses the cards once something is already detected.
import { mockApi, sleep, calls } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { AcpStep } = await import('../components/setup.js');
const { POLL, POLL_DONE, STILL_LOOKING, LOOK_AGAIN, installFor } = await import('../lib/setup.js');

const step = (kind, text) => ({ kind, text });
const CATALOG = { hostPlatform: 'linux', data: [
  {
    id: 'agy', label: 'Antigravity CLI (Google)', binaries: ['agy'],
    install: {
      darwin: step('download', 'https://antigravity.google/download'),
      linux: step('download', 'https://antigravity.google/download'),
      windows: step('download', 'https://antigravity.google/download'),
    },
    login: 'agy acp --login', acpArgs: ['acp'], freeLabel: 'Free tier',
    quotaNote: 'agy quota note', termsNote: 'agy terms note',
    docsUrl: 'https://antigravity.google/docs/cli/acp', verifiedAt: '2026-12-11',
  },
  {
    id: 'opencode', label: 'OpenCode', binaries: ['opencode'],
    install: {
      darwin: step('command', 'curl -fsSL https://opencode.ai/v2/install | bash'),
      linux: step('command', 'curl -fsSL https://opencode.ai/v2/install | bash'),
      windows: step('download', 'https://opencode.ai/update/api/latest/cli/opencode/opencode-windows-x64.zip'),
    },
    login: 'opencode auth login', acpArgs: ['acp'], freeLabel: 'Open source',
    quotaNote: 'oc quota note', termsNote: 'oc terms note',
    docsUrl: 'https://opencode.ai/docs/cli/acp/', verifiedAt: '2026-12-11',
  },
  {
    id: 'kiro', label: 'Kiro CLI (AWS)', binaries: ['kiro-cli'],
    install: {
      darwin: step('command', 'curl -fsSL https://cli.kiro.dev/install | bash'),
      linux: step('command', 'curl -fsSL https://cli.kiro.dev/install | bash'),
      windows: step('command', "irm 'https://cli.kiro.dev/install.ps1' | iex"),
    },
    login: 'kiro-cli', acpArgs: ['acp', '--agent-engine=v3'], freeLabel: 'Free tier',
    quotaNote: 'kiro quota note', termsNote: 'kiro terms note',
    docsUrl: 'https://kiro.dev/docs/cli/acp/', verifiedAt: '2026-12-11',
  },
] };
const OC_DETECT = { data: [{ id: 'opencode', name: 'OpenCode', command: '/usr/local/bin/opencode', args: ['acp'] }] };
const OTHER_DETECT = { data: [{ id: 'other', name: 'Other Agent', command: '/usr/bin/other', args: ['--acp'] }] };

const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const saved = [];
  render(html`<${AcpStep} onBack=${() => {}} onSaved=${(a) => saved.push(a)} />`, host);
  return { host, saved };
};
const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const text = (root) => root.textContent;
const buttons = (root, label) => [...root.querySelectorAll('button')].filter((b) => b.textContent.trim() === label);
// The catalog card is the rounded panel holding the entry's install step.
// (The DOM shim has no comma selectors — query each tag on its own.)
const cardOf = (root, marker) => [...root.querySelectorAll('code'), ...root.querySelectorAll('a')]
  .find((el) => text(el).includes(marker))?.closest('div.rounded-xl') || null;
const detects = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/agents/detect');
const puts = () => calls.filter((c) => c.method === 'PUT' && c.url.startsWith('/api/agents/'));
const probes = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/agents/probe');

const baseRoutes = (detect, extra = {}) => ({
  'GET /api/agents/detect': detect,
  'GET /api/agents/catalog': CATALOG,
  'GET /api/agents': { data: [] },
  'GET /api/usage': { readings: [] },
  'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
  ...extra,
});

beforeEach(() => {
  doc.body.innerHTML = '';
});

test('catalog cards show on an empty detect, with the typed install steps', async () => {
  mockApi(baseRoutes({ data: [] }));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'the catalog cards never showed');
  assert.ok(text(host).includes('Install an agent'));
  assert.ok(text(host).includes('Antigravity CLI (Google)'));
  assert.ok(text(host).includes('OpenCode'));
  // opencode's install is a copyable command; agy's is a download page link,
  // never a copyable line.
  const ocInstall = [...host.querySelectorAll('code')].find((c) => text(c).includes('opencode.ai/v2/install'));
  assert.ok(ocInstall, 'opencode install command not rendered as code');
  const agyLink = host.querySelector('a[href="https://antigravity.google/download"]');
  assert.ok(agyLink, 'agy download page not rendered as a link');
  const agyCard = agyLink.closest('div.rounded-xl');
  assert.equal(agyCard.querySelector('code'), null, 'agy card must not offer a copyable command');
  assert.equal(buttons(agyCard, 'Copy').length, 0, 'agy card must not offer Copy');
  // Manual entry stays available below the cards.
  assert.ok(text(host).includes('Enter a command by hand'));
  render(null, host);
});

test('Use probes first, then saves — probe before PUT, with the detected argv', async () => {
  mockApi(baseRoutes(OC_DETECT, {
    'POST /api/agents/probe': { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' },
  }));
  const { host, saved } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
  const card = cardOf(host, 'opencode.ai/v2/install');
  buttons(card, 'Use')[0].click();
  await until(() => saved.length === 1, 'onSaved never fired');
  const pi = calls.findIndex((c) => c.method === 'POST' && c.url === '/api/agents/probe');
  const si = calls.findIndex((c) => c.method === 'PUT' && c.url === '/api/agents/opencode');
  assert.ok(pi !== -1 && si !== -1 && pi < si, `request order wrong: ${JSON.stringify(calls.map((c) => c.method + ' ' + c.url))}`);
  assert.deepEqual(calls[pi].body, { command: '/usr/local/bin/opencode', args: ['acp'] });
  assert.deepEqual(calls[si].body, { name: 'OpenCode', command: '/usr/local/bin/opencode', args: ['acp'], env: {}, policy: 'ask' });
  render(null, host);
});

test('authNeeded shows the login command and Check again — no save until a clean probe', async () => {
  let n = 0;
  mockApi(baseRoutes(OC_DETECT, {
    'POST /api/agents/probe': () => (++n === 1
      ? { ok: false, authNeeded: true, authMethods: [{ id: 'x' }], models: [], error: '' }
      : { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' }),
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
  const card = cardOf(host, 'opencode.ai/v2/install');
  buttons(card, 'Use')[0].click();
  await until(() => text(host).includes('opencode auth login'), 'login hint never showed');
  assert.equal(puts().length, 0, 'an auth-needed probe must not save');
  // The detected row shares the agent's probe state, so scope to the card.
  const cardChecks = buttons(card, 'Check again');
  assert.equal(cardChecks.length, 1, 'Check again missing on the card');
  cardChecks[0].click();
  await until(() => puts().length === 1, 'second probe never saved');
  assert.equal(probes().length, 2);
  render(null, host);
});

test('a failed probe shows the error, keeps the install line, and never saves', async () => {
  mockApi(baseRoutes(OC_DETECT, {
    'POST /api/agents/probe': { ok: false, authNeeded: false, authMethods: [], models: [], error: 'boom' },
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
  const card = cardOf(host, 'opencode.ai/v2/install');
  buttons(card, 'Use')[0].click();
  await until(() => text(host).includes('boom'), 'probe error never showed');
  assert.equal(puts().length, 0, 'a failed probe must not save');
  assert.ok(text(host).includes('The agent did not start. The install line stays below.'));
  assert.ok(cardOf(host, 'opencode.ai/v2/install'), 'install line disappeared after the failed probe');
  render(null, host);
});

test('polling is bounded: POLL.max looks, then POLL_DONE, and unmount leaves no timer', async () => {
  assert.equal(POLL.everyMs, 3000, 'the shipped poll interval changed — update this test knowingly');
  assert.equal(POLL.max, 20, 'the shipped poll bound changed — update this test knowingly');
  const keep = { everyMs: POLL.everyMs, max: POLL.max };
  POLL.everyMs = 1;
  POLL.max = 4;
  try {
    mockApi(baseRoutes({ data: [] }));
    const { host } = mount();
    await until(() => text(host).includes('Install an agent'), 'catalog never showed');
    await until(() => text(host).includes(POLL_DONE), 'POLL_DONE never showed', 3000);
    // One initial detect plus exactly POLL.max poll ticks.
    assert.equal(detects().length, 1 + POLL.max, `detect calls = ${detects().length}`);
    render(null, host);
    await sleep(30);
    assert.equal(detects().length, 1 + POLL.max, 'a timer outlived the unmounted step');
  } finally {
    POLL.everyMs = keep.everyMs;
    POLL.max = keep.max;
  }
});

test('the look-again poll runs while agents are detected too', async () => {
  const keep = { everyMs: POLL.everyMs, max: POLL.max };
  POLL.everyMs = 20;
  POLL.max = 3;
  try {
    mockApi(baseRoutes(OC_DETECT));
    const { host } = mount();
    await until(() => text(host).includes(STILL_LOOKING), 'STILL_LOOKING never showed with a detection');
    await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
    await until(() => text(host).includes(POLL_DONE), 'POLL_DONE never showed', 3000);
    assert.equal(detects().length, 1 + POLL.max, `detect calls = ${detects().length}`);
    render(null, host);
  } finally {
    POLL.everyMs = keep.everyMs;
    POLL.max = keep.max;
  }
});

test('Look again opens a new bounded window of looks', async () => {
  const keep = { everyMs: POLL.everyMs, max: POLL.max };
  POLL.everyMs = 1;
  POLL.max = 2;
  try {
    mockApi(baseRoutes({ data: [] }));
    const { host } = mount();
    await until(() => text(host).includes(POLL_DONE), 'POLL_DONE never showed', 3000);
    assert.equal(detects().length, 1 + POLL.max, `detect calls = ${detects().length}`);
    const again = buttons(host, LOOK_AGAIN);
    assert.equal(again.length, 1, 'Look again missing after the window ended');
    // A wider second window keeps STILL_LOOKING on screen long enough to see.
    POLL.everyMs = 20;
    POLL.max = 4;
    again[0].click();
    await until(() => text(host).includes(STILL_LOOKING), 'STILL_LOOKING never came back', 2000);
    await until(() => text(host).includes(POLL_DONE), 'the second window never ended', 3000);
    assert.equal(detects().length, 1 + 2 + POLL.max, `detect calls = ${detects().length}`);
    render(null, host);
  } finally {
    POLL.everyMs = keep.everyMs;
    POLL.max = keep.max;
  }
});

test('a probe in flight pauses the look-again poll', async () => {
  const keep = { everyMs: POLL.everyMs, max: POLL.max };
  POLL.everyMs = 1;
  POLL.max = 50;
  let release;
  const gate = new Promise((r) => { release = r; });
  try {
    mockApi(baseRoutes(OC_DETECT, {
      'POST /api/agents/probe': () => gate.then(() => ({ ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' })),
      'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    }));
    const { host, saved } = mount();
    await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
    // Let a few poll ticks land before the probe starts.
    await until(() => detects().length >= 3, 'the poll never ticked');
    buttons(cardOf(host, 'opencode.ai/v2/install'), 'Use')[0].click();
    await until(() => probes().length === 1, 'the probe never fired');
    await sleep(40);
    const frozen = detects().length;
    await sleep(60);
    assert.equal(detects().length, frozen, `detect calls kept coming during the probe: ${frozen} -> ${detects().length}`);
    release();
    await until(() => saved.length === 1, 'onSaved never fired');
    const after = detects().length;
    await until(() => detects().length > after, 'the poll never resumed after the probe', 2000);
    render(null, host);
  } finally {
    release?.();
    POLL.everyMs = keep.everyMs;
    POLL.max = keep.max;
  }
});

test('a detect failure shows its error with retry and keeps the cards', async () => {
  const keep = { everyMs: POLL.everyMs, max: POLL.max };
  POLL.everyMs = 60000;
  POLL.max = 50;
  let n = 0;
  try {
    mockApi(baseRoutes({ data: [] }, {
      'GET /api/agents/detect': () => (++n === 1 ? [500, { code: 'boom', detail: 'detect broke' }] : OC_DETECT),
    }));
    const { host } = mount();
    await until(() => text(host).includes('Could not look for agent CLIs'), 'the detect error never showed');
    assert.ok(text(host).includes('detect broke'), 'the detect error message missing');
    // The catalog does not depend on the detect answer — the cards stay.
    assert.ok(cardOf(host, 'opencode.ai/v2/install') !== null, 'the cards vanished with the detect error');
    buttons(host, 'Retry')[0].click();
    await until(() => cardOf(host, 'opencode.ai/v2/install') !== null && !text(host).includes('Could not look for agent CLIs'), 'retry never recovered the detect');
    assert.equal(detects().length, 2, `detect calls = ${detects().length}`);
    render(null, host);
  } finally {
    POLL.everyMs = keep.everyMs;
    POLL.max = keep.max;
  }
});

test('the cards show over detections with no found list or toggle', async () => {
  mockApi(baseRoutes(OTHER_DETECT));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'the catalog cards never showed');
  assert.equal(buttons(host, 'See all options').length, 0, 'See all came back');
  assert.equal(buttons(host, 'Hide options').length, 0, 'Hide options came back');
  assert.ok(!text(host).includes('Other Agent'), 'the found-agents list is back inside the install step');
  render(null, host);
});

test('the manual form probes before it saves, and a failure keeps the values', async () => {
  const fire = (el, type) => el.dispatchEvent(new Ev(type, { bubbles: true }));
  // The shim splits selectors on whitespace, so a placeholder with a space
  // ('My agent') is unreachable — the form's three inputs are taken by order.
  // Each fill needs a tick: the inputs' onInput closes over the last render's
  // form state, so back-to-back fires would overwrite each other.
  const inputs = () => [...host.querySelectorAll('form input')];
  const fill = async (i, value) => {
    const el = inputs()[i];
    el.value = value;
    fire(el, 'input');
    await sleep(15);
  };
  // Clean probe: the save is gated behind it, in order.
  mockApi(baseRoutes({ data: [] }, {
    'PUT /api/agents/my-agent': { id: 'my-agent', name: 'My agent' },
    'POST /api/agents/probe': { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' },
  }));
  let { host, saved } = mount();
  await until(() => buttons(host, 'Enter a command by hand').length === 1, 'manual toggle never showed');
  buttons(host, 'Enter a command by hand')[0].click();
  await until(() => host.querySelector('form'), 'manual form never opened');
  await fill(0, 'my-agent-cli');
  await fill(1, '--acp --verbose');
  await fill(2, 'My agent');
  // Preact re-renders on a microtask — let the state land before the click,
  // or the handler's closure still holds the empty form.
  await sleep(20);
  // The shim cannot dispatch 'submit' (Preact keys onSubmit differently
  // there), so the click path — preventDefault + the same gate — is used.
  buttons(host, 'Add agent')[0].click();
  await until(() => saved.length === 1, 'manual save never completed');
  const pi = calls.findIndex((c) => c.method === 'POST' && c.url === '/api/agents/probe');
  const si = calls.findIndex((c) => c.method === 'PUT' && c.url === '/api/agents/my-agent');
  assert.ok(pi !== -1 && si !== -1 && pi < si, `request order wrong: ${JSON.stringify(calls.map((c) => c.method + ' ' + c.url))}`);
  assert.deepEqual(calls[pi].body, { command: 'my-agent-cli', args: ['--acp', '--verbose'] });
  render(null, host);

  // Failed probe: nothing saves and the form keeps what the owner typed.
  mockApi(baseRoutes({ data: [] }, {
    'POST /api/agents/probe': { ok: false, authNeeded: false, authMethods: [], models: [], error: 'nope' },
  }));
  ({ host } = mount());
  await until(() => buttons(host, 'Enter a command by hand').length === 1, 'manual toggle never showed');
  buttons(host, 'Enter a command by hand')[0].click();
  await until(() => host.querySelector('form'), 'manual form never opened');
  await fill(0, 'my-agent-cli');
  await fill(2, 'My agent');
  await sleep(20);
  buttons(host, 'Add agent')[0].click();
  await until(() => text(host).includes('nope'), 'probe error never showed');
  assert.equal(puts().length, 0, 'a failed probe must not save');
  assert.equal(inputs()[0].value, 'my-agent-cli', 'the command field was cleared');
  assert.equal(inputs()[2].value, 'My agent', 'the name field was cleared');
  render(null, host);
});

test('installFor answers the platform step — Windows gets PowerShell or a download, never bash', () => {
  const oc = CATALOG.data.find((e) => e.id === 'opencode');
  const kiro = CATALOG.data.find((e) => e.id === 'kiro');
  assert.deepEqual(installFor(oc, 'darwin'), { kind: 'command', text: 'curl -fsSL https://opencode.ai/v2/install | bash' });
  assert.deepEqual(installFor(oc, 'linux'), { kind: 'command', text: 'curl -fsSL https://opencode.ai/v2/install | bash' });
  assert.deepEqual(installFor(oc, 'windows'), { kind: 'download', text: 'https://opencode.ai/update/api/latest/cli/opencode/opencode-windows-x64.zip' });
  assert.deepEqual(installFor(kiro, 'darwin'), { kind: 'command', text: 'curl -fsSL https://cli.kiro.dev/install | bash' });
  assert.deepEqual(installFor(kiro, 'linux'), { kind: 'command', text: 'curl -fsSL https://cli.kiro.dev/install | bash' });
  assert.deepEqual(installFor(kiro, 'windows'), { kind: 'command', text: "irm 'https://cli.kiro.dev/install.ps1' | iex" });
  // A platform the vendor did not cover answers empty — never another
  // platform's line — and so does an unknown/empty platform key.
  const winOnly = { install: { darwin: {}, linux: {}, windows: step('command', "irm 'https://example.test/install.ps1' | iex") } };
  assert.deepEqual(installFor(winOnly, 'linux'), { kind: '', text: '' });
  assert.deepEqual(installFor(winOnly, 'darwin'), { kind: '', text: '' });
  assert.deepEqual(installFor(oc, ''), { kind: '', text: '' });
});

test('the cards follow the server\'s hostPlatform, not the browser', async () => {
  const zipHref = 'https://opencode.ai/update/api/latest/cli/opencode/opencode-windows-x64.zip';
  const noTruncate = (el) => {
    assert.ok(el, 'install element missing');
    assert.ok(!el.className.includes('truncate'), `install element still truncates: ${el.className}`);
    assert.ok(el.className.includes('break-all'), `install element does not wrap: ${el.className}`);
  };

  // hostPlatform windows while the browser still looks like Linux.
  mockApi(baseRoutes({ data: [] }, { 'GET /api/agents/catalog': { ...CATALOG, hostPlatform: 'windows' } }));
  let { host } = mount();
  await until(() => host.querySelector(`a[href="${zipHref}"]`) !== null, 'windows download never showed');
  assert.ok(cardOf(host, "irm 'https://cli.kiro.dev/install.ps1'"), 'kiro PowerShell line missing');
  assert.equal(cardOf(host, 'opencode.ai/v2/install'), null, 'the POSIX line showed on a Windows host');
  noTruncate(host.querySelector(`a[href="${zipHref}"]`));
  noTruncate(cardOf(host, "irm 'https://cli.kiro.dev/install.ps1'").querySelector('code'));
  render(null, host);

  // hostPlatform linux while the browser claims to be Windows — the
  // browser's answer must not pick the install line.
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'navigator', { value: { platform: 'Win32', userAgent: 'Mozilla/5.0 (Windows NT 10.0)' }, configurable: true });
  try {
    mockApi(baseRoutes({ data: [] }));
    ({ host } = mount());
    await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'linux install line never showed');
    noTruncate(cardOf(host, 'opencode.ai/v2/install').querySelector('code'));
    noTruncate(cardOf(host, 'cli.kiro.dev/install').querySelector('code'));
    assert.equal(host.querySelector(`a[href="${zipHref}"]`), null, 'windows download showed on a linux host');
    assert.equal(cardOf(host, "irm 'https://cli.kiro.dev/install.ps1'"), null, 'powershell line showed on a linux host');
    render(null, host);
  } finally {
    if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc);
  }
});

test('a platform the vendor did not cover shows no install line', async () => {
  const winOnly = {
    id: 'winonly', label: 'WinOnly Agent', binaries: ['winonly'],
    install: {
      darwin: {}, linux: {},
      windows: step('command', "irm 'https://ps.example.test/install.ps1' | iex"),
    },
    login: 'winonly login', acpArgs: ['acp'], freeLabel: 'Free tier',
    quotaNote: 'winonly quota note', termsNote: 'winonly terms note',
    docsUrl: 'https://docs.example.test/agent', verifiedAt: '2026-12-11',
  };
  mockApi(baseRoutes({ data: [] }, {
    'GET /api/agents/catalog': { ...CATALOG, data: [...CATALOG.data, winOnly] },
  }));
  const { host } = mount();
  // cardOf only searches code/a text; this card has neither for its label,
  // so find the panel by its rounded-xl class and label text instead.
  await until(() => [...host.querySelectorAll('div.rounded-xl')].some((d) => text(d).includes('WinOnly Agent')), 'the fourth card never showed');
  const card = [...host.querySelectorAll('div.rounded-xl')].find((d) => text(d).includes('WinOnly Agent'));
  assert.ok(text(card).includes('No install step published for this platform — see the docs.'), 'INSTALL_MISSING never showed');
  assert.ok(!text(host).includes("irm 'https://ps.example.test/install.ps1'"), 'another platform\'s line leaked into the tree');
  assert.ok(card.querySelector('a[href="https://docs.example.test/agent"]'), 'Documentation link missing');
  // The covered entries still render their own linux steps.
  assert.ok(cardOf(host, 'opencode.ai/v2/install'), 'opencode linux step missing');
  assert.ok(cardOf(host, 'cli.kiro.dev/install'), 'kiro linux step missing');
  assert.ok(host.querySelector('a[href="https://antigravity.google/download"]'), 'agy download link missing');
  render(null, host);
});

test('a timed-out probe shows the timeout line, keeps the install handoff, and never saves', async () => {
  mockApi(baseRoutes(OC_DETECT, {
    'POST /api/agents/probe': { ok: false, timedOut: true, error: 'the agent did not answer within 1m30s' },
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'opencode card never showed');
  const card = cardOf(host, 'opencode.ai/v2/install');
  buttons(card, 'Use')[0].click();
  await until(() => text(host).includes('did not answer in time'), 'timeout line never showed');
  assert.equal(puts().length, 0, 'a timed-out probe must not save');
  assert.ok(cardOf(host, 'opencode.ai/v2/install'), 'the install line did not survive the timeout');
  assert.ok(text(host).includes('the agent did not answer within 1m30s'), 'the deadline detail missing');
  assert.equal(probes().length, 1);
  // The timeout state offers Check again — the copy promises it — and it
  // re-probes, never saves.
  await until(() => buttons(card, 'Check again').length === 1, 'Check again never showed');
  assert.equal(buttons(card, 'Use').length, 0, 'Use should be replaced by Check again');
  buttons(card, 'Check again')[0].click();
  await until(() => probes().length === 2, 'retry never probed again');
  assert.equal(puts().length, 0, 'the retry saved anyway');
  render(null, host);
});

// every catalog id with a FILLED glyph shows it on its card.
test('every catalog card gets its filled glyph', async () => {
  mockApi(baseRoutes({ data: [] }));
  const { host } = mount();
  await until(() => cardOf(host, 'opencode.ai/v2/install') !== null, 'the catalog cards never showed');
  for (const marker of ['antigravity.google/download', 'opencode.ai/v2/install', 'cli.kiro.dev/install']) {
    const card = cardOf(host, marker);
    assert.equal(card?.querySelector('svg')?.getAttribute('fill'), 'currentColor', `${marker} card lost its glyph`);
  }
  render(null, host);
});
