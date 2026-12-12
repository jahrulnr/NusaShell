// Settings → Contacts is the unified directory (ADR-0015 §1): the list scans,
// a page decides, and nothing in the list changes a security rule. These tests
// hold the parts the owner would otherwise have to infer: the effect a draft
// would have, that a status and a health badge are never the same thing, that
// an unnamed entry never reads as its address, that a draft survives leaving
// the page and saves as one request against the record it opened, and that a
// conflict keeps the work.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Contacts, effectSentence, statusOf, fallbackName, entryName, healthChips, primaryID, personBody, groupBody, resetDrafts } = await import('../components/contacts.js');
const { loadAgents, loadProviders } = await import('../lib/chat.js');

const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
const contains = (root, text) => root.textContent.includes(text);
// The DOM shim's elements have no `value` property of their own, so Preact
// writes a controlled field's value as the attribute on a fresh element and as
// the property once a test has touched it. A real browser keeps both in step.
const fieldValue = (el) => el?.value ?? el?.getAttribute?.('value');

const person = (over = {}) => ({
  key: 'contact:c_ana', kind: 'person', channels: ['telegram'], name: 'Ana', nameSource: 'contact',
  sources: ['record'], status: 'trusted', statusReason: 'contact', recorded: true, configured: true, enabled: true,
  contactId: 'c_ana', policy: 'trusted', health: [], identities: [{ channel: 'telegram', externalId: '42' }],
  updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const group = (over = {}) => ({
  key: 'group:whatsapp:120363@g.us', kind: 'group', channels: ['whatsapp'], name: 'Kopi Pagi', nameSource: 'joined',
  sources: ['record'], status: 'contacts_only', statusReason: 'contact', recorded: true, configured: true, enabled: true,
  chatId: '120363@g.us', ceiling: 'trusted', memberDefault: 'refuse', health: [], participants: 9,
  updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const record = (over = {}) => ({
  id: 'c_ana', name: 'Ana', notes: 'manager', brief: 'formal', model: {}, policy: 'trusted', enabled: true,
  accessOverride: {}, identities: [{ channel: 'telegram', externalId: '42' }],
  createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const groupRecord = (over = {}) => ({
  channel: 'whatsapp', chatId: '120363@g.us', name: 'Kopi Pagi', brief: '', model: {}, guard: { input: true, tool: true, reply: true },
  ceiling: 'trusted', enabled: true, memberDefault: 'refuse', createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const coverage = (over = {}) => [
  { channel: 'telegram', connected: false, people: 'seen_only', groups: 'seen_only', strangerRule: 'refuse', ...(over.telegram || {}) },
  { channel: 'whatsapp', connected: true, people: 'address_book', groups: 'joined', strangerRule: 'refuse', ...(over.whatsapp || {}) },
];
const policies = () => ({ items: [
  { id: 'owner', builtIn: true, rules: { folders: ['*'], runtimes: ['harness', 'agent', 'studio'] } },
  { id: 'trusted', builtIn: true, rules: { runtimes: ['harness', 'agent'], guard: { input: true, tool: true, reply: true } } },
  { id: 'guest', builtIn: true, rules: { runtimes: ['harness'] } },
  { id: 'blocked', builtIn: true, rules: {} },
  { id: 'family', builtIn: false, rules: { runtimes: ['harness'], folders: ['@room'] } },
] });

// directoryMock is the server's side of the directory contract: one page per
// kind, q and filter honored, entries found by key for the detail page. The
// route keys are prefixes matched in order, so the entry path must precede
// the page path, and both precede the records path.
const directoryMock = (dir) => {
  const all = () => [...(dir.people || []), ...(dir.groups || [])];
  const needles = (q) => {
    const n = (q || '').trim().toLowerCase();
    if (!n) return [];
    return n.startsWith('+') ? [n, n.slice(1)] : [n];
  };
  const hit = (e, ns) => ns.length === 0 || [e.name, ...(e.channels || []), ...(e.identities || []).map((i) => i.externalId), e.externalId, e.chatId]
    .filter(Boolean).some((v) => ns.some((n) => String(v).toLowerCase().includes(n)));
  const filterOk = (e, kind, filter) => {
    if (!filter || filter === 'all') return true;
    const st = e.status;
    if (kind === 'group') {
      if (filter === 'answering') return st === 'contacts_only' || st === 'guests_allowed';
      if (filter === 'off') return st === 'off';
      if (filter === 'attention') return (e.health || []).length > 0;
      return true;
    }
    if (filter === 'allowed') return ['owner', 'trusted', 'guest', 'custom'].includes(st);
    if (filter === 'off') return st === 'off';
    if (filter === 'blocked') return st === 'blocked';
    if (filter === 'attention') return (e.health || []).length > 0;
    return true;
  };
  const counts = () => ({ people: (dir.people || []).length, groups: (dir.groups || []).length });
  return {
    'GET /api/contacts/directory/entry': (call) => {
      const key = new URL(call.url, 'http://localhost').searchParams.get('key');
      const entry = all().find((e) => e.key === key);
      if (!entry) return [404, { code: 'not_found', detail: 'no such entry' }];
      const duplicates = (entry.duplicates || []).map((k) => all().find((e) => e.key === k)).filter(Boolean);
      return { entry, duplicates, coverage: dir.coverage || [] };
    },
    'GET /api/contacts/directory': (call) => {
      const url = new URL(call.url, 'http://localhost');
      const kind = url.searchParams.get('kind') || 'person';
      const src = (kind === 'group' ? dir.groups : dir.people) || [];
      const items = src.filter((e) => hit(e, needles(url.searchParams.get('q'))) && filterOk(e, kind, url.searchParams.get('filter')));
      return { items, next: '', matched: items.length, counts: counts(), coverage: dir.coverage || [] };
    },
  };
};

// pageRoutes is the whole page's API for one directory.
const pageRoutes = (dir, records = [], groups = []) => ({
  ...directoryMock(dir),
  'GET /api/contacts': { items: records },
  'GET /api/contact-groups': { items: groups },
  'GET /api/access-policies': policies(),
  'GET /api/settings': { models: { guard: { provider: 'or', model: 'guard' } } },
  'GET /api/contact-rules/whatsapp': { channel: 'whatsapp', unknownSender: 'refuse', intake: 'queue' },
  'GET /api/contact-rules/telegram': { channel: 'telegram', unknownSender: 'refuse', intake: 'queue' },
  'GET /api/agents': { data: [] },
  'GET /api/providers': { data: [] },
});

const mount = async (routes) => {
  mockApi(routes);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Contacts} />`, host);
  await sleep(30);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

beforeEach(() => {
  // Drafts live in a module map; each test starts from a fresh page load.
  resetDrafts();
  calls.length = 0;
  try { globalThis.navigator = { clipboard: { writeText: async () => {} } }; } catch { /* the shim owns navigator */ }
  Object.assign(globalThis.navigator || {}, { clipboard: { writeText: async () => {} } });
});

// ── the effect sentence, every branch ──────────────────────────────────

test('the effect sentence says what a draft would do, in the owner’s words', () => {
  const ana = person();
  const off = { channel: 'telegram', connected: false, people: 'seen_only', groups: 'seen_only', strangerRule: 'refuse' };
  assert.equal(effectSentence('person', ana, { ...person(), policy: 'owner', recorded: true }),
    'This is you. You can use everything here, and this can’t be turned off.');
  assert.equal(effectSentence('person', ana, { ...ana, policy: 'trusted', enabled: true }),
    'This person can write direct messages as **Trusted**. In groups, the group’s ceiling still applies.');
  assert.equal(effectSentence('person', ana, { ...ana, policy: 'family', enabled: true }),
    'This person can write direct messages as **family**. In groups, the group’s ceiling still applies.');
  assert.equal(effectSentence('person', ana, { ...ana, policy: 'trusted', enabled: false }),
    'Turned off. Their direct messages aren’t answered. In a group that allows guests they speak as a guest, like anyone who isn’t a contact. Their settings are kept for when you turn them back on.');
  assert.equal(effectSentence('person', ana, { ...ana, policy: 'blocked', enabled: true }),
    'Blocked. Never answered — not in direct messages, not in any group.');
  // Not a contact: the channel's stranger rule is the decision.
  const stranger = person({ key: 'person:telegram:99', recorded: false, enabled: false, status: 'guest', statusReason: 'stranger_rule', contactId: undefined });
  assert.equal(effectSentence('person', stranger, null, [{ ...off, strangerRule: 'guest' }]),
    'Not a contact. Telegram’s stranger rule answers their direct messages as a **Guest**.');
  assert.equal(effectSentence('person', stranger, null, [{ ...off, strangerRule: 'refuse' }]),
    'Not a contact. Their direct messages aren’t answered (Telegram’s stranger rule: Refuse).');
  assert.equal(effectSentence('person', stranger, null, [{ ...off, strangerRule: 'ask' }]),
    'Not a contact. Their direct messages aren’t answered (Telegram’s stranger rule: Refuse and tell me).');
});

test('the group effect sentence names the ceiling and the member rule', () => {
  const kopi = group();
  assert.equal(effectSentence('group', kopi, { ...kopi, record: true, recorded: true, enabled: true, memberDefault: 'refuse', ceiling: 'trusted' }),
    'Only members who are your contacts are answered — each with their own rights, capped by this group’s ceiling (**Trusted**). Unknown members are **refused**.');
  assert.equal(effectSentence('group', kopi, { ...kopi, recorded: true, enabled: true, memberDefault: 'ask', ceiling: 'guest' }),
    'Only members who are your contacts are answered — each with their own rights, capped by this group’s ceiling (**Guest**). Unknown members are **refused**. You’re told when one writes.');
  assert.equal(effectSentence('group', kopi, { ...kopi, recorded: true, enabled: true, memberDefault: 'guest', ceiling: 'family' }),
    'Members who are your contacts are answered with their own rights, capped by **family**. Unknown members are answered as **Guests**.');
  assert.equal(effectSentence('group', kopi, { ...kopi, recorded: true, enabled: false }),
    'Turned off. Nobody in this group is answered. Its settings are kept for when you turn it back on.');
  assert.equal(effectSentence('group', kopi, { ...kopi, recorded: false, enabled: true }),
    'Not added. Nobody in this group is answered. Adding it never lets anyone in by itself — each member still needs rights of their own or the group’s guest setting.');
});

// ── status, names, health ──────────────────────────────────────────────

test('a status is a permission word with its own tone — never a health badge', () => {
  const owner = statusOf(person({ status: 'owner', policy: 'owner', contactId: 'c_owner' }), null, []);
  assert.deepEqual([owner.label, owner.tone], ['Owner', 'accent']);
  assert.deepEqual([statusOf(person(), null, []).label, statusOf(person(), null, []).tone], ['Trusted', 'ok']);
  assert.deepEqual([statusOf(person({ status: 'guest', policy: 'guest' }), null, []).label, statusOf(person({ status: 'guest', policy: 'guest' }), null, []).tone], ['Guest', 'warn']);
  assert.deepEqual([statusOf(person({ status: 'blocked', policy: 'blocked' }), null, []).label, statusOf(person({ status: 'blocked', policy: 'blocked' }), null, []).tone], ['Blocked', 'bad']);
  assert.deepEqual([statusOf(person({ status: 'custom', policy: 'family' }), null, [{ value: 'family', text: 'Family' }]).label,
    statusOf(person({ status: 'custom', policy: 'family' }), null, [{ value: 'family', text: 'Family' }]).tone], ['Family', 'muted']);
  // Off is faint whichever way it is reached, and a draft reaches it.
  assert.deepEqual([statusOf(person({ status: 'off', enabled: false }), null, []).label, statusOf(person({ status: 'off', enabled: false }), null, []).tone], ['Off', 'faint']);
  assert.equal(statusOf(person(), { ...person(), enabled: false }, []).label, 'Off');
  // A health fact never becomes the status word.
  const stale = person({ health: ['stale'] });
  assert.equal(statusOf(stale, null, []).label, 'Trusted');
  assert.equal(healthChips(stale)[0].label, 'May be outdated');
  // The reason a stranger reads Off names the stranger rule.
  const stranger = statusOf(person({ recorded: false, enabled: false, status: 'off', contactId: undefined }), null, []);
  assert.equal(stranger.key, 'off');
  assert.match(stranger.reason, /stranger rule/);
});

test('an unnamed entry is named by its channel and kind, never by its address', () => {
  assert.equal(fallbackName(person({ name: '', contactId: undefined, identities: [{ channel: 'whatsapp', externalId: '62811@s.whatsapp.net' }] })), 'Unnamed WhatsApp contact');
  assert.equal(fallbackName(person({ name: '', channels: ['telegram'] })), 'Unnamed Telegram contact');
  assert.equal(fallbackName(group({ name: '' })), 'Unnamed WhatsApp group');
  assert.equal(fallbackName(group({ name: '', channels: ['telegram'] })), 'Unnamed Telegram group');
  const unnamed = person({ name: '', contactId: undefined, identities: [{ channel: 'whatsapp', externalId: '6281234567890@s.whatsapp.net' }] });
  assert.equal(entryName(unnamed), 'Unnamed WhatsApp contact');
  assert.doesNotMatch(entryName(unnamed), /6281/);
  // The address is the secondary line, readable: a WhatsApp number as +62….
  assert.equal(primaryID(unnamed), '+6281234567890');
  assert.equal(primaryID(group()), '120363@g.us');
});

// ── the list ───────────────────────────────────────────────────────────

test('the list draws every entry with its decision, and the tabs count them', async () => {
  const dir = {
    people: [person({ key: 'contact:c_owner', name: 'Jahrul', status: 'owner', policy: 'owner', contactId: 'c_owner', channels: ['telegram'] }), person()],
    groups: [group()],
    coverage: coverage(),
  };
  const host = await mount(pageRoutes(dir, [record()], [groupRecord()]));
  try {
    assert.match(host.textContent, /Everyone NusaShell can see on WhatsApp and Telegram/);
    assert.ok(byText(host, 'button', 'People (2)'), 'the People tab counts the directory');
    assert.ok(byText(host, 'button', 'Groups (1)'));
    assert.ok(contains(host, 'Jahrul') && contains(host, 'Ana'), 'both people are listed');
    assert.ok(contains(host, 'address book and joined groups'), 'coverage states what WhatsApp can list');
    assert.ok(contains(host, 'Telegram can’t list contacts'), 'coverage is honest about Telegram');
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(30);
    assert.ok(contains(host, 'Kopi Pagi') && contains(host, 'Contacts only'), 'the group row carries its decision');
  } finally { unmount(host); }
});

test('the directory is asked one kind at a time, people first at the default page size', async () => {
  const dir = { people: [person()], groups: [group()], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record()], [groupRecord()]));
  try {
    const pages = calls.filter((c) => c.url.startsWith('/api/contacts/directory?'));
    assert.equal(pages.length, 1, 'mount reads the people page only');
    const url = new URL(pages[0].url, 'http://localhost');
    assert.equal(url.searchParams.get('kind'), 'person');
    assert.equal(url.searchParams.get('limit'), '50');
    assert.ok(!calls.some((c) => c.url.includes('kind=group')), 'groups wait for their tab');
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(30);
    const groupPages = calls.filter((c) => c.url.includes('kind=group'));
    assert.equal(groupPages.length, 1, 'the Groups tab fetches its own page');
  } finally { unmount(host); }
});

test('a filter and a search go to the server, and the answer narrows the list', async () => {
  const dir = {
    people: [person(), person({ key: 'person:telegram:99', name: '', status: 'off', recorded: false, enabled: false, contactId: undefined, identities: [{ channel: 'telegram', externalId: '99' }] })],
    groups: [],
    coverage: coverage(),
  };
  const host = await mount(pageRoutes(dir));
  try {
    fire(byText(host, 'button', 'Allowed'), 'click');
    await sleep(30);
    assert.ok(calls.some((c) => c.url.includes('filter=allowed')), 'the chip asks the server');
    assert.ok(contains(host, 'Ana'));
    assert.ok(!contains(host, 'Unnamed Telegram contact'), 'an unrecorded stranger is not an allowed person');
    fire(byText(host, 'button', 'Off'), 'click');
    await sleep(30);
    assert.ok(contains(host, 'Unnamed Telegram contact'));
    assert.ok(!contains(host, 'Ana'));
    fire(byText(host, 'button', 'All'), 'click');
    await sleep(30);
    // The DOM shim splits selectors on whitespace, so an attribute value with a
    // space cannot be selected — match it by hand.
    const search = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search people');
    search.value = 'A';
    fire(search, 'input');
    await sleep(60);
    search.value = 'An';
    fire(search, 'input');
    await sleep(60);
    search.value = '99';
    fire(search, 'input');
    await sleep(320); // the 250 ms debounce fires once, with the last text
    const searches = calls.filter((c) => c.url.startsWith('/api/contacts/directory?') && c.url.includes('q='));
    assert.equal(searches.length, 1, 'typing is one debounced request');
    assert.ok(searches[0].url.includes('q=99'), 'the request carries the trimmed needle');
    assert.ok(contains(host, 'Unnamed Telegram contact'));
    assert.ok(!contains(host, 'Ana'), 'the search narrows to the address match');
    search.value = 'nobody';
    fire(search, 'input');
    await sleep(320);
    assert.ok(contains(host, 'No one matches.'), 'a search with no hit says so');
  } finally { unmount(host); }
});

test('an empty directory says why it is empty, and a failed read offers Retry', async () => {
  const empty = await mount(pageRoutes({ people: [], groups: [], coverage: coverage() }));
  try {
    assert.ok(contains(empty, 'No one yet. People appear here when they’re in your WhatsApp address book or write to NusaShell.'));
    fire(byText(empty, 'button', 'Groups (0)'), 'click');
    await sleep(30);
    assert.ok(contains(empty, 'No groups yet. Groups appear when WhatsApp is connected or a group writes to NusaShell.'));
  } finally { unmount(empty); }

  const failed = await mount({ 'GET /api/contacts/directory': [500, { code: 'internal', detail: 'boom' }] });
  try {
    assert.ok(failed.querySelector('[role="alert"]'), 'the failure is an alert');
    assert.ok(contains(failed, 'Could not load contacts'));
    const retry = [...failed.querySelectorAll('button')].find((b) => /Retry/.test(b.textContent));
    assert.ok(retry, 'Retry is offered');
    mockApi(pageRoutes({ people: [person()], groups: [], coverage: coverage() }));
    retry.click();
    await sleep(60);
    assert.ok(contains(failed, 'Ana'), 'Retry reads the directory again');
  } finally { unmount(failed); }
});

// ── the detail and its drafts ──────────────────────────────────────────

const openPerson = async (host, name = 'Ana') => {
  const row = [...host.querySelectorAll('button')].find((b) => b.getAttribute('class')?.includes('w-full text-left') && b.textContent.includes(name));
  row.click();
  await sleep(30);
};

test('a draft survives leaving the page, and the row says one exists', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record()]));
  try {
    await openPerson(host);
    assert.ok(contains(host, 'This person can write direct messages as'), 'the effect panel opens on the draft');
    const name = host.querySelector('input[aria-label="Name"]');
    name.value = 'Ana Renamed';
    fire(name, 'input');
    await sleep(10);
    assert.ok(contains(host, 'Unsaved changes'), 'the save bar appears');
    fire(byText(host, 'button', 'People'), 'click');
    await sleep(10);
    assert.ok(contains(host, 'Draft'), 'the row marks the unsaved draft');
    await openPerson(host, 'Ana');
    assert.equal(fieldValue(host.querySelector('input[aria-label="Name"]')), 'Ana Renamed', 'the draft kept the typed name');
  } finally { unmount(host); }
});

test('a save is one PATCH with only what changed and the record it opened', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record()]);
  routes['PATCH /api/contacts/c_ana'] = (call) => [200, record({ name: call.body.name, updatedAt: '2026-12-02T09:00:00Z' })];
  const host = await mount(routes);
  try {
    await openPerson(host);
    const name = host.querySelector('input[aria-label="Name"]');
    name.value = 'Ana Renamed';
    fire(name, 'input');
    await sleep(10);
    calls.length = 0;
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    const patches = calls.filter((c) => c.method === 'PATCH');
    assert.equal(patches.length, 1, 'one request saves the page');
    assert.deepEqual(patches[0].body, { name: 'Ana Renamed', expectUpdatedAt: '2026-12-01T09:00:00Z' });
    assert.ok(contains(host, 'This person can write direct messages as'), 'the page stays on the saved contact');
  } finally { unmount(host); }
});

test('a save conflict keeps the draft and says what to do', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record()]);
  routes['PATCH /api/contacts/c_ana'] = [409, { code: 'save_conflict', detail: 'this contact changed since you opened it' }];
  const host = await mount(routes);
  try {
    await openPerson(host);
    const notes = host.querySelector('textarea[aria-label="Notes"]');
    notes.value = 'new note';
    fire(notes, 'input');
    await sleep(10);
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    assert.ok(contains(host, 'This contact changed somewhere else. Your edits are still here'), 'the conflict banner explains it');
    assert.ok(contains(host, 'Reload latest'));
    assert.equal(fieldValue(host.querySelector('textarea[aria-label="Notes"]')), 'new note', 'the draft is untouched');
    assert.ok(contains(host, 'Unsaved changes'), 'the save bar stays');
  } finally { unmount(host); }
});

test('a discovered person is added with the Guest default the page shows', async () => {
  const discovered = person({
    key: 'person:whatsapp:62812@s.whatsapp.net', contactId: undefined, recorded: false, enabled: false, policy: undefined,
    status: 'off', statusReason: 'stranger_rule', name: '', channels: ['whatsapp'],
    identities: [{ channel: 'whatsapp', externalId: '62812@s.whatsapp.net' }],
  });
  const dir = { people: [discovered], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['POST /api/contacts'] = (call) => {
    // The new record joins the projection, so the entry page finds it.
    dir.people.push(person({ key: 'contact:c_new', contactId: 'c_new', name: call.body.name || '', recorded: true, status: 'guest', policy: 'guest', channels: ['whatsapp'], identities: call.body.identities }));
    return [201, record({ id: 'c_new', name: call.body.name, policy: call.body.policy })];
  };
  const host = await mount(routes);
  try {
    await openPerson(host, 'Unnamed WhatsApp contact');
    // The default is visible before anything is typed: the effect panel says
    // Guest, and the save sends exactly that.
    assert.match(host.textContent, /This person can write direct messages as Guest/, 'the unrecorded draft defaults to Guest');
    fire(byText(host, 'button', 'Add as contact'), 'click');
    await sleep(30);
    const posts = calls.filter((c) => c.method === 'POST' && c.url === '/api/contacts');
    assert.equal(posts.length, 1, 'one request adds the contact');
    assert.equal(posts[0].body.policy, 'guest');
    assert.equal(posts[0].body.enabled, true);
    assert.deepEqual(posts[0].body.identities, [{ channel: 'whatsapp', externalId: '62812@s.whatsapp.net' }]);
  } finally { unmount(host); }
});

test('a joined-but-not-added group is added with the safe defaults the page shows', async () => {
  const notAdded = group({ contactId: undefined, recorded: false, enabled: false, status: 'off', statusReason: 'not_added', name: 'Bandung Mendadak', memberDefault: undefined, ceiling: undefined });
  const dir = { people: [], groups: [notAdded], coverage: coverage() };
  const routes = pageRoutes(dir, [], []);
  routes['PUT /api/contact-groups'] = (call) => [200, { ...call.body, createdAt: '2026-12-02T09:00:00Z', updatedAt: '2026-12-02T09:00:00Z' }];
  const host = await mount(routes);
  try {
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(10);
    await openPerson(host, 'Bandung Mendadak');
    assert.match(host.textContent, /Not added\. Nobody in this group is answered/, 'the effect sentence states what not adding means');
    fire(byText(host, 'button', 'Add group'), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/contact-groups');
    assert.equal(puts.length, 1, 'one request adds the group');
    assert.equal(puts[0].body.ceiling, 'guest');
    assert.equal(puts[0].body.memberDefault, 'refuse');
    assert.equal(puts[0].body.enabled, true);
    assert.deepEqual(puts[0].body.guard, { input: true, tool: true, reply: true }, 'a new group guards everything');
    assert.equal(puts[0].body.chatId, '120363@g.us');
  } finally { unmount(host); }
});

test('an off contact keeps its settings, and turning it back on saves enabled alone', async () => {
  const off = person({ status: 'off', enabled: false, policy: 'trusted' });
  const dir = { people: [off], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record({ enabled: false })]);
  routes['PATCH /api/contacts/c_ana'] = (call) => [200, record({ enabled: call.body.enabled })];
  const host = await mount(routes);
  try {
    await openPerson(host);
    assert.match(host.textContent, /Turned off\. Their direct messages aren’t answered/, 'the effect panel says what Off means');
    fire(byText(host, 'button', 'On'), 'click');
    await sleep(10);
    calls.length = 0;
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    const patches = calls.filter((c) => c.method === 'PATCH');
    assert.equal(patches.length, 1);
    // Only the switch moved: policy, brief, and model are the record's already.
    assert.deepEqual(patches[0].body, { enabled: true, expectUpdatedAt: '2026-12-01T09:00:00Z' });
  } finally { unmount(host); }
});

test('the person body builder keeps untouched fields out of the save', () => {
  const entry = person();
  const rec = record();
  const base = { kind: 'person', recorded: true, contactId: 'c_ana', name: 'Ana', policy: 'trusted', enabled: true,
    notes: 'manager', brief: 'formal', model: {}, identities: [{ channel: 'telegram', externalId: '42' }],
    override: {}, guardOn: false, guard: { input: false, tool: false, reply: false, prompt: '', sensitiveMcp: [] } };
  assert.deepEqual(personBody(entry, rec, base).body, { expectUpdatedAt: '2026-12-01T09:00:00Z' }, 'nothing changed, nothing sent');
  assert.deepEqual(personBody(entry, rec, { ...base, policy: 'family', enabled: true }).body,
    { policy: 'family', expectUpdatedAt: '2026-12-01T09:00:00Z' });
  assert.deepEqual(personBody(entry, rec, { ...base, guardOn: true, guard: { input: true, tool: true, reply: true, prompt: 'x', sensitiveMcp: [] } }).body,
    { accessOverride: { guard: { input: true, tool: true, reply: true, prompt: 'x', sensitiveMcp: [] } }, expectUpdatedAt: '2026-12-01T09:00:00Z' });
  // An unrecorded person is a create, never a patch.
  const add = personBody(person({ recorded: false, contactId: undefined }), undefined,
    { ...base, recorded: false, contactId: undefined, policy: 'guest', name: 'Rina' });
  assert.equal(add.create, true);
  assert.equal(add.body.policy, 'guest');
  assert.equal(add.body.expectUpdatedAt, undefined);
  // A group save is the whole record, stamped when one is stored.
  const g = groupBody(groupRecord(), { ...base, kind: 'group', channel: 'whatsapp', chatId: '120363@g.us', name: 'Kopi Pagi', brief: '', model: {},
    ceiling: 'trusted', memberDefault: 'refuse', guard: { input: true, tool: true, reply: true }, enabled: false });
  assert.deepEqual(g, { channel: 'whatsapp', chatId: '120363@g.us', name: 'Kopi Pagi', brief: '', model: {},
    ceiling: 'trusted', memberDefault: 'refuse', guard: { input: true, tool: true, reply: true }, enabled: false, expectUpdatedAt: '2026-12-01T09:00:00Z' });
});

// ── paging and the entry page ──────────────────────────────────────────

test('Load more asks for the cursor’s page and appends it; the last page has no button', async () => {
  const dir = {
    people: [person(), person({ key: 'contact:c_zed', contactId: 'c_zed', name: 'Zed', identities: [{ channel: 'telegram', externalId: '77' }] })],
    groups: [], coverage: coverage(),
  };
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/contacts/directory'] = (call) => {
    const url = new URL(call.url, 'http://localhost');
    if ((url.searchParams.get('kind') || 'person') !== 'person') {
      return { items: [], next: '', matched: 0, counts: { people: 2, groups: 0 }, coverage: dir.coverage };
    }
    return url.searchParams.get('cursor')
      ? { items: dir.people.slice(1), next: '', matched: 2, counts: { people: 2, groups: 0 }, coverage: dir.coverage }
      : { items: dir.people.slice(0, 1), next: 'page2', matched: 2, counts: { people: 2, groups: 0 }, coverage: dir.coverage };
  };
  const host = await mount(routes);
  try {
    assert.ok(contains(host, 'Ana'));
    assert.ok(!contains(host, 'Zed'), 'the first page holds one row');
    assert.ok(contains(host, 'Showing 1 of 2'), 'the list says how much is loaded');
    fire(byText(host, 'button', 'Load more'), 'click');
    await sleep(30);
    const more = calls.filter((c) => c.url.includes('cursor='));
    assert.equal(more.length, 1, 'one request carried the cursor');
    assert.ok(more[0].url.includes('cursor=page2'));
    assert.ok(contains(host, 'Zed') && contains(host, 'Ana'), 'the second page appended');
    assert.ok(!byText(host, 'button', 'Load more'), 'the last page offers no more');
  } finally { unmount(host); }
});

test('a sentinel still in view when a page lands keeps loading; one that left does not', async () => {
  // A fake IntersectionObserver: the test fires the callback by hand and
  // observe/disconnect do nothing.
  let ioCallback = null;
  const RealIO = globalThis.IntersectionObserver;
  globalThis.IntersectionObserver = class {
    constructor(cb) { ioCallback = cb; }
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  const dir = {
    people: [person(), person({ key: 'contact:c_zed', contactId: 'c_zed', name: 'Zed', identities: [{ channel: 'telegram', externalId: '77' }] })],
    groups: [], coverage: coverage(),
  };
  const pagedRoutes = () => {
    const routes = pageRoutes(dir, [record()]);
    routes['GET /api/contacts/directory'] = (call) => {
      const url = new URL(call.url, 'http://localhost');
      const body = url.searchParams.get('cursor')
        ? { items: dir.people.slice(1), next: '', matched: 2, counts: { people: 2, groups: 0 }, coverage: dir.coverage }
        : { items: dir.people.slice(0, 1), next: 'page2', matched: 2, counts: { people: 2, groups: 0 }, coverage: dir.coverage };
      // The first page answers late, so the sentinel can be reported while
      // the list is still loading — the stall this guards against.
      return url.searchParams.get('cursor') ? body : sleep(200).then(() => body);
    };
    return routes;
  };
  try {
    let host = await mount(pagedRoutes());
    try {
      assert.ok(ioCallback, 'the observer was installed');
      ioCallback([{ isIntersecting: true }]); // reported while the first page is in flight
      await sleep(0);
      assert.ok(!calls.some((c) => c.url.includes('cursor=')), 'a loading list asks for nothing');
      await sleep(300); // the first page lands; the still-seen sentinel continues by itself
      assert.ok(calls.some((c) => c.url.includes('cursor=page2')), 'the landed page pulled the next one');
      assert.ok(contains(host, 'Zed'), 'the cursor page appended');
    } finally { unmount(host); }

    host = await mount(pagedRoutes());
    try {
      ioCallback([{ isIntersecting: false }]); // the sentinel left before the page landed
      await sleep(300);
      assert.ok(!calls.some((c) => c.url.includes('cursor=')), 'a gone sentinel pulls nothing');
      assert.ok(byText(host, 'button', 'Load more'), 'the button is still the way');
    } finally { unmount(host); }
  } finally {
    if (RealIO === undefined) delete globalThis.IntersectionObserver;
    else globalThis.IntersectionObserver = RealIO;
  }
});

test('a slower stale search never overwrites the newer answer', async () => {
  const dir = {
    people: [person({ name: 'Alpha' }), person({ key: 'contact:c_beta', contactId: 'c_beta', name: 'Beta', identities: [{ channel: 'telegram', externalId: '77' }] })],
    groups: [], coverage: coverage(),
  };
  const routes = pageRoutes(dir);
  routes['GET /api/contacts/directory'] = (call) => {
    const url = new URL(call.url, 'http://localhost');
    const q = (url.searchParams.get('q') || '').toLowerCase();
    const items = dir.people.filter((e) => !q || (e.name || '').toLowerCase().includes(q));
    const body = { items, next: '', matched: items.length, counts: { people: 2, groups: 0 }, coverage: dir.coverage };
    // The Alpha answer is slow; Beta's is immediate.
    return q === 'alpha' ? sleep(500).then(() => body) : body;
  };
  const host = await mount(routes);
  try {
    const search = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search people');
    search.value = 'Alpha';
    fire(search, 'input');
    await sleep(320); // the Alpha request is now in flight and slow
    search.value = 'Beta';
    fire(search, 'input');
    await sleep(320); // Beta's debounced request lands first
    assert.ok(contains(host, 'Beta'), 'the newer answer is on screen');
    await sleep(400); // the stale Alpha answer arrives and must be dropped
    assert.ok(contains(host, 'Beta'));
    assert.ok(!contains(host, 'Alpha'), 'the stale page never overwrote the new one');
  } finally { unmount(host); }
});

test('opening a row fetches its entry page, and the duplicate candidate comes from it', async () => {
  const other = person({ key: 'contact:c_b', contactId: 'c_b', name: 'Ana Be', identities: [{ channel: 'telegram', externalId: '43' }] });
  const ana = person({ duplicates: ['contact:c_b'] });
  const dir = { people: [ana, other], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record(), record({ id: 'c_b', name: 'Ana Be', identities: [{ channel: 'telegram', externalId: '43' }] })]));
  try {
    await openPerson(host);
    assert.ok(calls.some((c) => c.url.startsWith('/api/contacts/directory/entry?key=contact%3Ac_ana')), 'the detail asked for its entry');
    assert.ok(contains(host, 'Looks like the same person as Ana Be.'), 'the resolved duplicate offers a merge');
    assert.ok(byText(host, 'button', 'Merge into this contact'), 'a recorded duplicate can merge');
  } finally { unmount(host); }
});

// An imported record the owner never saved (configured false) says on its own
// page that unlinking its channel forgets it; a saved record does not.
test('an imported, never-configured record says unlinking its channel forgets it — a configured one does not', async () => {
  const imported = person({ configured: false });
  const dir = { people: [imported], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record()]));
  try {
    await openPerson(host);
    assert.ok(contains(host, 'Imported and never configured — unlinking Telegram forgets this record.'), 'the imported line names the entry’s channel');
  } finally { unmount(host); }

  const savedHost = await mount(pageRoutes({ people: [person()], groups: [], coverage: coverage() }, [record()]));
  try {
    await openPerson(savedHost);
    assert.ok(!contains(savedHost, 'Imported and never configured'), 'a configured record is not called imported');
  } finally { unmount(savedHost); }
});

test('the serving model picker offers only listed models and keeps a vanished pick visible', async () => {
  const rec = record({ model: { provider: 'or', model: 'small-hidden' } });
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [rec]);
  routes['GET /api/agents'] = { data: [{ id: 'devin', name: 'Devin' }] };
  routes['GET /api/providers'] = { data: [
    { id: 'or', name: 'OpenRouter', broken: false, models: [
      { id: 'large', name: 'Large Chat', listed: true },
      { id: 'plain', name: 'Plain' },
      { id: 'small-hidden', name: 'Small Hidden', listed: false },
    ] },
    { id: 'broken', name: 'Broken', broken: true, models: [{ id: 'broken-model', name: 'Broken Model', listed: true }] },
  ] };
  const host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    const picker = host.querySelector('select[aria-label="Model"]');
    assert.ok(picker?._slim, 'the model picker mounted');
    const values = picker._slim.data.map((o) => o.value);
    assert.deepEqual(values, ['', 'agent:devin', 'or/large', 'or/plain', 'or/small-hidden']);
    assert.equal(picker._slim.data.find((o) => o.value === 'or/small-hidden')?.text, 'or/small-hidden',
      'the bound model stays visible as the current key rather than disappearing');
    assert.ok(!values.includes('or/broken-model'), 'a broken provider offers nothing');
  } finally { unmount(host); }
});

// ── the missing guard model, beside the guard controls ─────────────────

test('the group guard editor warns when the guard is on with no model assigned, and not when one is', async () => {
  const dir = { people: [], groups: [group()], coverage: coverage() };
  const warning = 'Assign one in Settings → Models or turn this group\'s guard off.';
  const openGroup = async (host) => {
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(10);
    await openPerson(host, 'Kopi Pagi');
    const toggle = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Guard checks in this group'));
    assert.ok(toggle, 'the guard section toggle is offered');
    fire(toggle, 'click');
    await sleep(10);
  };

  // No guard model assigned: the page banner alone would not carry the
  // remedy beside the toggles — the editor must repeat it there.
  const unassigned = pageRoutes(dir, [], [groupRecord()]);
  unassigned['GET /api/settings'] = { models: { guard: {} } };
  let host = await mount(unassigned);
  try {
    await openGroup(host);
    assert.ok(contains(host, warning), 'the group editor warns beside its guard toggles');
  } finally { unmount(host); }

  // A model is assigned (the pageRoutes default): no warning anywhere.
  host = await mount(pageRoutes(dir, [], [groupRecord()]));
  try {
    await openGroup(host);
    assert.ok(!contains(host, warning), 'no editor warning when a guard model is assigned');
    assert.ok(!contains(host, 'No guard model is assigned'), 'no missing-model warning at all');
  } finally { unmount(host); }
});
