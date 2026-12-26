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
const { Contacts, effectSentence, statusOf, fallbackName, entryName, healthChips, primaryID, personBody, groupBody, resetDrafts, resetContactsSnapshot, hostExec, inertGrant, blankOwner } = await import('../components/contacts.js');
const { loadAgents, loadProviders } = await import('../lib/chat.js');
const { ACP_CONTACT_NOTICE, BROWSER_IDENTITY, EXEC_GUARD_ADVICE, GRANT_ABSENT, GRANT_EFFECT, GRANT_INERT, GRANT_MCP_RULE, GRANT_NO_PROMISE, GUARD_MATRIX_ACP, GUARD_MATRIX_PROVIDER, GUARD_OFF, GUARD_OFF_GRANTS } = await import('../lib/disclosures.js');

const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
const contains = (root, text) => root.textContent.includes(text);
// The DOM shim's elements have no `value` property of their own, so Preact
// writes a controlled field's value as the attribute on a fresh element and as
// the property once a test has touched it. A real browser keeps both in step.
const fieldValue = (el) => el?.value ?? el?.getAttribute?.('value');

const person = (over = {}) => ({
  key: 'contact:c_ana', kind: 'person', channels: ['telegram'], name: 'Ana', nameSource: 'contact',
  sources: ['record'], status: 'trusted', statusReason: 'contact', recorded: true, configured: true, enabled: true, offChannels: [],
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
  id: 'c_ana', name: 'Ana', notes: 'manager', brief: 'formal', model: {}, policy: 'trusted', enabled: true, offChannels: [],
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
  { id: 'trusted', builtIn: true, rules: { runtimes: ['harness', 'agent'], guard: { input: false, tool: false, reply: false } } },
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
  const pageOwner = (people) => (people || []).find((e) => e.policy === 'owner') || null;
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
      return {
        items, next: '', matched: items.length, counts: counts(), coverage: dir.coverage || [],
        owner: kind === 'person' ? pageOwner(dir.people) : null,
      };
    },
  };
};

// pageRoutes is the whole page's API for one directory. Contact records are
// read one at a time now: each record gets its own GET /api/contacts/{id}
// route (listed before the bare list path so the prefix match lands on it),
// and the bare list route stays only to prove the page never asks it.
const pageRoutes = (dir, records = [], groups = []) => {
  const routes = {
    ...directoryMock(dir),
    'GET /api/contact-groups': { items: groups },
    'GET /api/access-policies': policies(),
    'GET /api/settings': { models: { guard: { provider: 'or', model: 'guard' } } },
    'GET /api/contact-rules/whatsapp': { channel: 'whatsapp', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/contact-rules/telegram': { channel: 'telegram', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/agents': { data: [] },
    'GET /api/providers': { data: [] },
  };
  for (const r of records) routes[`GET /api/contacts/${r.id}`] = r;
  routes['GET /api/contacts'] = { items: records, page: { offset: 0, limit: 50, total: records.length, hasMore: false } };
  return routes;
};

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
  // Drafts and the page snapshot live in module maps; each test starts from
  // a fresh page load.
  resetDrafts();
  resetContactsSnapshot();
  calls.length = 0;
  try { globalThis.navigator = { clipboard: { writeText: async () => {} } }; } catch { /* the shim owns navigator */ }
  Object.assign(globalThis.navigator || {}, { clipboard: { writeText: async () => {} } });
});

// ── the effect sentence, every branch ──────────────────────────────────

test('the effect sentence says what a draft would do, in the owner’s words', () => {
  const ana = person();
  const off = { channel: 'telegram', connected: false, people: 'seen_only', groups: 'seen_only', strangerRule: 'refuse' };
  assert.equal(effectSentence('person', ana, { ...person(), policy: 'owner', recorded: true }),
    'This is you. You can use everything here.');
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

  const failed = await mount({ ...pageRoutes({ people: [], groups: [], coverage: coverage() }), 'GET /api/contacts/directory': [500, { code: 'internal', detail: 'boom' }] });
  try {
    assert.ok(failed.querySelector('[role="alert"]'), 'the failure is an alert');
    assert.ok(contains(failed, 'Could not load the directory'));
    const retry = [...failed.querySelectorAll('button')].find((b) => /Retry/.test(b.textContent));
    assert.ok(retry, 'Retry is offered');
    const reads = () => calls.filter((c) => c.url.startsWith('/api/contacts/directory')).length;
    mockApi(pageRoutes({ people: [person()], groups: [], coverage: coverage() })); // resets calls
    retry.click();
    await sleep(60);
    assert.equal(reads(), 1, 'Retry reads the directory again');
    // The restored tab is Groups (the empty mount ended there); People is
    // stale and reads on its next showing.
    [...failed.querySelectorAll('[role="tab"]')].find((t) => t.textContent.includes('People')).click();
    await sleep(60);
    assert.ok(contains(failed, 'Ana'), 'the people page lists the contact');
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
    assert.deepEqual(puts[0].body.guard, { input: false, tool: false, reply: false }, 'a new group starts with the guard off (#127)');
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
    offChannels: [], notes: 'manager', brief: 'formal', model: {}, identities: [{ channel: 'telegram', externalId: '42' }],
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

test('a contact body carries the exec override and keeps the stored guard', () => {
  const entry = person();
  const storedGuard = { input: true, tool: true, reply: true, prompt: 'g', sensitiveMcp: [] };
  const rec = record({ accessOverride: { guard: storedGuard } });
  const base = { kind: 'person', recorded: true, contactId: 'c_ana', name: 'Ana', policy: 'trusted', enabled: true,
    offChannels: [], notes: 'manager', brief: 'formal', model: {}, identities: [{ channel: 'telegram', externalId: '42' }],
    override: { guard: storedGuard }, overrideTools: null, guardOn: true, guard: storedGuard };
  // Ticking exec on trusted: the override tools are the policy's plus exec.
  const execTools = ['read_workspace', 'write_workspace', 'network_egress', 'send_files', 'exec'];
  const { body } = personBody(entry, rec, { ...base, overrideTools: execTools });
  assert.deepEqual(body.accessOverride, { guard: storedGuard, tools: execTools },
    'the tools override rides along with the stored guard untouched');
});

test('unticking exec back to the policy tools drops the override tools key', () => {
  const entry = person();
  const storedGuard = { input: true, tool: true, reply: false, prompt: '', sensitiveMcp: [] };
  const rec = record({ accessOverride: { tools: ['read_workspace', 'exec'], guard: storedGuard } });
  const draft = { kind: 'person', recorded: true, contactId: 'c_ana', name: 'Ana', policy: 'trusted', enabled: true,
    offChannels: [], notes: 'manager', brief: 'formal', model: {}, identities: [{ channel: 'telegram', externalId: '42' }],
    override: rec.accessOverride, overrideTools: null, guardOn: true, guard: storedGuard };
  const { body } = personBody(entry, rec, draft);
  assert.ok(body.accessOverride, 'the tools change still sends the override');
  assert.equal('tools' in body.accessOverride, false, 'inheriting again removes the tools key');
  assert.deepEqual(body.accessOverride.guard, storedGuard, 'the stored guard rides along');
});

// ── Off everywhere, or on one channel ──────────────────────────────────

const TG = { channel: 'telegram', externalId: '42' };
const WA = { channel: 'whatsapp', externalId: '62811@s.whatsapp.net' };
const both = { channels: ['telegram', 'whatsapp'], identities: [TG, WA] };
const words = (s) => [s.key, s.label, s.tone, s.reason];

test('the owner’s status says Off, or the channel they are Off on', () => {
  const owner = person({ ...both, status: 'owner', policy: 'owner' });
  const on = ['owner', 'Owner', 'accent', 'This is you.'];
  const off = ['off', 'Owner · Off', 'faint', 'This is you. The assistant isn’t answering your messages.'];
  const partly = ['owner', 'Owner · Off on Telegram', 'accent', 'This is you. Your messages on Telegram aren’t answered.'];
  assert.deepEqual(words(statusOf(owner, null)), on);
  assert.deepEqual(words(statusOf({ ...owner, status: 'off', enabled: false }, null)), off);
  assert.deepEqual(words(statusOf({ ...owner, status: 'off', offChannels: ['telegram', 'whatsapp'] }, null)), off);
  assert.deepEqual(words(statusOf({ ...owner, offChannels: ['telegram'] }, null)), partly);
  // A draft decides over what is stored.
  assert.deepEqual(words(statusOf({ ...owner, status: 'off', enabled: false }, { ...owner })), on);
  assert.deepEqual(words(statusOf(owner, { ...owner, enabled: false })), off);
  assert.deepEqual(words(statusOf(owner, { ...owner, offChannels: ['telegram', 'whatsapp'] })), off);
  assert.deepEqual(words(statusOf(owner, { ...owner, offChannels: ['telegram'] })), partly);
});

test('a contact’s status keeps its policy while Off on only one channel', () => {
  const ana = person(both);
  const off = ['off', 'Off', 'faint', 'Turned off; the record keeps its settings for when you turn it back on.'];
  const partly = ['trusted', 'Trusted · Off on Telegram', 'ok', 'A contact with the Trusted policy. Off on Telegram.'];
  assert.deepEqual(words(statusOf({ ...ana, offChannels: ['telegram'] }, null)), partly);
  assert.deepEqual(words(statusOf(ana, { ...ana, offChannels: ['telegram'] })), partly);
  assert.deepEqual(words(statusOf({ ...ana, status: 'off', offChannels: ['telegram', 'whatsapp'] }, null)), off);
  assert.deepEqual(words(statusOf(ana, { ...ana, offChannels: ['telegram', 'whatsapp'] })), off);
  // A new contact's draft follows the same rule.
  assert.deepEqual(words(statusOf({ ...ana, recorded: false, policy: undefined }, { ...ana, recorded: false, offChannels: ['telegram'] })), partly);
  const family = person({ ...both, status: 'custom', policy: 'family', offChannels: ['whatsapp'] });
  const named = [{ value: 'family', text: 'Family' }];
  const custom = ['custom', 'Family · Off on WhatsApp', 'muted', 'A contact with the Family policy. Off on WhatsApp.'];
  assert.deepEqual(words(statusOf(family, null, named)), custom);
  assert.deepEqual(words(statusOf(family, { ...family }, named)), custom);
  // Blocked wins over any Off channel, and a channel without an address is no news.
  const blocked = person({ ...both, status: 'blocked', policy: 'blocked', offChannels: ['telegram'] });
  assert.equal(statusOf(blocked, null).label, 'Blocked');
  assert.equal(statusOf(blocked, { ...blocked, offChannels: ['telegram', 'whatsapp'] }).label, 'Blocked');
  assert.equal(statusOf(person({ offChannels: ['whatsapp'] }), null).label, 'Trusted');
  assert.equal(statusOf(person(), { ...person(), offChannels: ['whatsapp'] }).label, 'Trusted');
});

test('the effect sentence names the channel somebody is Off on', () => {
  const says = (draft) => effectSentence('person', person(both), draft);
  const owner = person({ ...both, policy: 'owner' });
  assert.equal(says({ ...owner }), 'This is you. You can use everything here.');
  const ownerOff = 'Turned off. The assistant doesn’t answer your messages on any channel. In a group that allows guests you speak as a guest. Your settings are kept for when you turn it back on.';
  assert.equal(says({ ...owner, enabled: false }), ownerOff);
  assert.equal(says({ ...owner, offChannels: ['telegram', 'whatsapp'] }), ownerOff);
  assert.equal(says({ ...owner, offChannels: ['telegram'] }),
    'This is you. You can use everything here, except on **Telegram**, where your messages aren’t answered.');
  const off = 'Turned off. Their direct messages aren’t answered. In a group that allows guests they speak as a guest, like anyone who isn’t a contact. Their settings are kept for when you turn them back on.';
  const partly = 'This person can write direct messages as **Trusted**, but not on **Telegram**, where they’re turned off. In groups, the group’s ceiling still applies.';
  for (const recorded of [true, false]) {
    const draft = { ...person(both), recorded };
    assert.equal(says({ ...draft, enabled: false }), off, `recorded ${recorded}`);
    assert.equal(says({ ...draft, offChannels: ['telegram', 'whatsapp'] }), off, `recorded ${recorded}`);
    assert.equal(says({ ...draft, offChannels: ['telegram'] }), partly, `recorded ${recorded}`);
    assert.equal(says({ ...draft, policy: 'blocked', offChannels: ['telegram'] }),
      'Blocked. Never answered — not in direct messages, not in any group.', `recorded ${recorded}`);
  }
  // Without a draft the entry's own Off settings speak.
  assert.equal(effectSentence('person', person({ ...both, offChannels: ['telegram'] }), null), partly);
  assert.equal(effectSentence('person', person({ ...both, status: 'off', offChannels: ['telegram', 'whatsapp'] }), null), off);
});

// openAna mounts the page on one person's detail, whose saves are answered.
const openAna = async (entry = {}, rec = {}) => {
  const p = person(entry);
  const routes = pageRoutes({ people: [p], groups: [], coverage: coverage() }, [record({ policy: p.policy, identities: p.identities, ...rec })]);
  routes['PATCH /api/contacts/c_ana'] = (call) => [200, record({ ...rec, ...call.body })];
  const host = await mount(routes);
  await openPerson(host);
  return host;
};
const radios = (host) => [...host.querySelectorAll('[role="radio"]')].map((b) => b.textContent.trim());
const pick = async (host, text) => { fire([...host.querySelectorAll('[role="radio"]')].find((b) => b.textContent.trim() === text), 'click'); await sleep(10); };
const switchGroup = (host) => [...host.querySelectorAll('[role="group"]')].find((g) => g.getAttribute('aria-label') === 'Answer on');
const switches = (host) => [...(switchGroup(host)?.querySelectorAll('[role="switch"]') || [])].map((b) => [b.getAttribute('aria-label'), b.getAttribute('aria-checked')]);
const flip = async (host, channel) => { fire(switchGroup(host).querySelector(`[aria-label="${channel}"]`), 'click'); await sleep(10); };
const savedBody = async (host) => {
  calls.length = 0;
  fire(byText(host, 'button', 'Save'), 'click');
  await sleep(30);
  const patches = calls.filter((c) => c.method === 'PATCH');
  assert.equal(patches.length, 1, 'one request saves the page');
  return patches[0].body;
};
const STAMP = '2026-12-01T09:00:00Z';

test('the owner can be turned Off, never Blocked, and Off saves alone', async () => {
  const host = await openAna({ status: 'owner', policy: 'owner' });
  try {
    assert.deepEqual(radios(host), ['On', 'Off']);
    const note = 'Off stops answers to your messages. This app keeps working, and NusaBoss’s reports still arrive there.';
    assert.ok(contains(host, note));
    assert.ok(!contains(host, 'always on'));
    await pick(host, 'Off');
    assert.ok(contains(host, 'Owner · Off'), 'the chip follows the draft');
    assert.ok(contains(host, note), 'the note stays while Off');
    assert.deepEqual(await savedBody(host), { enabled: false, expectUpdatedAt: STAMP });
  } finally { unmount(host); }
});

test('everybody else still has On, Off, and Blocked', async () => {
  const host = await openAna();
  try {
    assert.deepEqual(radios(host), ['On', 'Off', 'Blocked']);
    assert.ok(!contains(host, 'Off stops answers to your messages'));
  } finally { unmount(host); }
});

test('turning one channel off saves the channel alone, and turning it back on is no change', async () => {
  const host = await openAna(both);
  try {
    assert.deepEqual(switches(host), [['WhatsApp', 'true'], ['Telegram', 'true']]);
    await flip(host, 'Telegram');
    assert.deepEqual(switches(host), [['WhatsApp', 'true'], ['Telegram', 'false']]);
    assert.ok(contains(host, 'Trusted · Off on Telegram'));
    assert.ok(contains(host, 'but not on Telegram, where they’re turned off'));
    await flip(host, 'Telegram');
    assert.ok(!contains(host, 'Unsaved changes'), 'off and on again is not a change');
    await flip(host, 'Telegram');
    assert.deepEqual(await savedBody(host), { offChannels: ['telegram'], expectUpdatedAt: STAMP });
  } finally { unmount(host); }
});

test('the order the switches are used in is not a change', async () => {
  const off = { offChannels: ['telegram', 'whatsapp'] };
  const host = await openAna({ ...both, ...off, status: 'off' }, off);
  try {
    // Every channel Off leaves the answer On and the switches in reach.
    assert.deepEqual(switches(host), [['WhatsApp', 'false'], ['Telegram', 'false']]);
    await flip(host, 'Telegram');
    await flip(host, 'WhatsApp');
    await flip(host, 'WhatsApp');
    await flip(host, 'Telegram');
    assert.ok(!contains(host, 'Unsaved changes'));
  } finally { unmount(host); }
});

test('the channel switches show for two channels, or for one that is Off', async () => {
  const one = await openAna();
  try { assert.equal(switchGroup(one), undefined, 'one answered channel needs no switch'); } finally { unmount(one); }
  resetContactsSnapshot();
  const offOne = await openAna({ status: 'off', offChannels: ['telegram'] }, { offChannels: ['telegram'] });
  try { assert.deepEqual(switches(offOne), [['Telegram', 'false']], 'a lone Off channel can be turned back on'); } finally { unmount(offOne); }
  resetContactsSnapshot();
  const blocked = await openAna({ ...both, status: 'blocked', policy: 'blocked', offChannels: ['telegram'] }, { offChannels: ['telegram'] });
  try { assert.equal(switchGroup(blocked), undefined, 'a blocked contact is answered nowhere'); } finally { unmount(blocked); }
});

test('a stored Off channel without an address is neither shown nor lost', async () => {
  const host = await openAna({ offChannels: ['whatsapp'] }, { offChannels: ['whatsapp'] });
  try {
    assert.equal(switchGroup(host), undefined);
    assert.ok(!contains(host, 'Off on WhatsApp'));
    const name = host.querySelector('input[aria-label="Name"]');
    name.value = 'Ana Renamed';
    fire(name, 'input');
    await sleep(10);
    assert.deepEqual(await savedBody(host), { name: 'Ana Renamed', expectUpdatedAt: STAMP }, 'the save leaves the stored channel alone');
  } finally { unmount(host); }
});

test('Off then On keeps the channel choices', async () => {
  const host = await openAna({ ...both, offChannels: ['telegram'] }, { offChannels: ['telegram'] });
  try {
    await pick(host, 'Off');
    assert.equal(switchGroup(host), undefined, 'Off everywhere has no channels to choose');
    assert.ok(contains(host, 'Turned off. Their direct messages aren’t answered.'));
    await pick(host, 'On');
    assert.deepEqual(switches(host), [['WhatsApp', 'true'], ['Telegram', 'false']]);
    assert.ok(!contains(host, 'Unsaved changes'));
  } finally { unmount(host); }
});

test('an address on a second channel shows the switches at once', async () => {
  const host = await openAna();
  try {
    const address = host.querySelector('input[aria-label="Address"]');
    address.value = '+62 811 000';
    fire(address, 'input');
    await sleep(10);
    fire(byText(host, 'button', 'Add'), 'click');
    await sleep(10);
    assert.deepEqual(switches(host), [['WhatsApp', 'true'], ['Telegram', 'true']]);
  } finally { unmount(host); }
});

test('a new contact is created with the channel it is Off on', async () => {
  const entry = person({ ...both, key: 'person:telegram:42', contactId: undefined, recorded: false, enabled: false, policy: undefined, status: 'off', statusReason: 'stranger_rule' });
  const routes = pageRoutes({ people: [entry], groups: [], coverage: coverage() });
  routes['POST /api/contacts'] = (call) => [201, record({ id: 'c_new', ...call.body })];
  const host = await mount(routes);
  try {
    await openPerson(host);
    await flip(host, 'Telegram');
    assert.ok(contains(host, 'Guest · Off on Telegram'));
    fire(byText(host, 'button', 'Add as contact'), 'click');
    await sleep(30);
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/contacts');
    assert.deepEqual(post.body.offChannels, ['telegram']);
    assert.equal(post.body.enabled, true);
  } finally { unmount(host); }
  const draft = { ...entry, recorded: false, policy: 'guest', notes: '', brief: '', model: {}, offChannels: [] };
  assert.equal('offChannels' in personBody(entry, undefined, draft).body, false, 'answered everywhere is the default and stays out');
});

test('the list row carries the channel a contact is Off on', async () => {
  const host = await mount(pageRoutes({ people: [person({ ...both, offChannels: ['telegram'] })], groups: [], coverage: coverage() }));
  try { assert.ok(contains(host, 'Trusted · Off on Telegram')); } finally { unmount(host); }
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

    // The second mount is a fresh visit, not the snapshot restore C4
    // covers: the kept tail and its cursor would rightly leave no
    // Load more button, so the page memory resets here.
    resetContactsSnapshot();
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

// ── the ACP notice on the serving-model pickers (#125) ─────────────────
// The same sentence the chat role card carries warns wherever an agent can
// be bound to a contact or a group — a saved binding on open, a fresh pick
// before save, and the default when it resolves to an agent.

const acpNotice = (root) => [...root.querySelectorAll('p')].find((p) => p.textContent.includes('ACP permissions:'));
const acpText = (root) => {
  const n = acpNotice(root);
  return n && n.textContent.trim().replace(/^ACP permissions:\s*/, '');
};

test('a saved agent binding warns on the person and group pickers, word for word the shared sentence', async () => {
  const dir = { people: [person()], groups: [group()], coverage: coverage() };
  const routes = pageRoutes(dir,
    [record({ model: { agent: 'devin' } })],
    [groupRecord({ model: { agent: 'devin' } })]);
  routes['GET /api/agents'] = { data: [{ id: 'devin', name: 'Devin' }] };
  const host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    let notice = acpNotice(host);
    assert.ok(notice, 'the person picker warns on a saved agent binding');
    assert.equal(acpText(host), ACP_CONTACT_NOTICE, 'the person picker renders the shared sentence word for word');
    assert.equal(notice.querySelector('strong')?.textContent.trim(), 'ACP permissions:', 'the warning keeps its label');

    fire(byText(host, 'button', 'People'), 'click');
    await sleep(10);
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(30);
    await openPerson(host, 'Kopi Pagi');
    notice = acpNotice(host);
    assert.ok(notice, 'the group picker warns on a saved agent binding');
    assert.equal(acpText(host), ACP_CONTACT_NOTICE, 'the group picker renders the shared sentence word for word');
  } finally { unmount(host); }
});

test('the picker warns on a fresh agent pick before save, and a provider-bound default does not', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/settings'] = { models: { guard: { provider: 'or', model: 'guard' }, chat: { provider: 'or', model: 'chat-model' } } };
  routes['GET /api/agents'] = { data: [{ id: 'devin', name: 'Devin' }] };
  routes['GET /api/providers'] = { data: [{ id: 'or', name: 'OpenRouter', broken: false, models: [{ id: 'chat-model', name: 'Chat Model' }] }] };
  const host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    assert.ok(!acpNotice(host), 'a provider-bound Chat channels default inherits no agent warning');
    const picker = host.querySelector('select[aria-label="Model"]');
    assert.ok(picker?._slim, 'the model picker mounted');
    picker._slim.events.afterChange([{ value: 'agent:devin' }]);
    await sleep(10);
    assert.equal(acpText(host), ACP_CONTACT_NOTICE, 'the fresh pick warns before anything is saved');
    picker._slim.events.afterChange([{ value: '' }]);
    await sleep(10);
    assert.ok(!acpNotice(host), 'back on the provider default the warning goes');
  } finally { unmount(host); }
});

test('the untouched picker warns when the Chat channels model is or resolves to an agent — and guesses nothing when settings are unavailable', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const agents = { data: [{ id: 'devin', name: 'Devin' }] };
  const guard = { provider: 'or', model: 'guard' };

  // Explicit: the Chat channels setting names the agent.
  let routes = pageRoutes(dir, [record()]);
  routes['GET /api/settings'] = { models: { guard, chat: { agent: 'devin' } } };
  routes['GET /api/agents'] = agents;
  let host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    assert.equal(acpText(host), ACP_CONTACT_NOTICE, 'an agent-bound Chat channels default warns on the untouched picker');
  } finally { unmount(host); }

  // Automatic: chat is unassigned and an agent exists, so the default is the
  // first agent (ConfiguredCatalog.Default's order).
  routes = pageRoutes(dir, [record()]);
  routes['GET /api/settings'] = { models: { guard, chat: {} } };
  routes['GET /api/agents'] = agents;
  host = await mount(routes);
  try {
    await openPerson(host);
    assert.equal(acpText(host), ACP_CONTACT_NOTICE, 'the automatic default warns when it resolves to an agent');
  } finally { unmount(host); }

  // Automatic with no agent: the default is a provider model — no warning.
  routes = pageRoutes(dir, [record()]);
  routes['GET /api/settings'] = { models: { guard, chat: {} } };
  routes['GET /api/agents'] = { data: [] };
  host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    assert.ok(!acpNotice(host), 'no agent configured, no guessed warning');
  } finally { unmount(host); }

  // The settings read failed: null must not be read as the automatic default.
  routes = pageRoutes(dir, [record()]);
  routes['GET /api/settings'] = [500, { code: 'internal', detail: 'settings down' }];
  routes['GET /api/agents'] = agents;
  host = await mount(routes);
  try {
    await Promise.all([loadProviders(), loadAgents()]);
    await openPerson(host);
    assert.ok(!acpNotice(host), 'unavailable settings show no guessed warning');
  } finally { unmount(host); }
});

test('the ACP sentence lives only in the shared disclosures module', async () => {
  const { readdirSync, readFileSync } = await import('node:fs');
  const { join, dirname } = await import('node:path');
  const { fileURLToPath } = await import('node:url');
  const components = join(dirname(fileURLToPath(import.meta.url)), '../components');
  const needle = ACP_CONTACT_NOTICE.match(/NusaShell cannot control[^.]+/)?.[0];
  assert.ok(needle, 'the shared sentence lost the clause a component must not copy');
  const hits = readdirSync(components).filter((f) => f.endsWith('.js'))
    .filter((f) => readFileSync(join(components, f), 'utf8').includes(needle));
  assert.deepEqual(hits, [], `the sentence is duplicated in ${hits.join(', ')} — it belongs to web/lib/disclosures.js`);
});

// ── the policy grants block (#137) ─────────────────────────────────────
// Expanding a policy shows what its rules hold, present or absent, with the
// consequence of each state — read-only; PolicyForm below it owns the write.

// ownerRules is a rule set that satisfies valueobject.AllowsHostExec: every
// tool category, wildcard MCP/folder/project reach, and owner memory.
const ownerRules = () => ({
  tools: ['read_workspace', 'write_workspace', 'exec', 'network_egress', 'send_files', 'browser', 'memory'],
  mcpServers: ['*'], folders: ['*'], projects: ['*'],
  runtimes: ['harness', 'agent', 'studio'], memoryScope: 'owner', turnsPerDay: 0,
});

const openPolicy = async (host, name) => {
  fire(byText(host, 'button', 'Policies'), 'click');
  await sleep(30);
  const row = [...host.querySelectorAll('button')].find((b) => b.textContent.includes(name) && b.getAttribute('aria-expanded') !== null);
  assert.ok(row, `the ${name} policy row exists`);
  fire(row, 'click');
  await sleep(30);
  return host.querySelector('.policy-grants');
};

test('hostExec mirrors AllowsHostExec: the whole host plus owner memory, nothing less', () => {
  assert.equal(hostExec(ownerRules()), true, 'every category, wildcards, and owner memory');
  assert.equal(hostExec({ ...ownerRules(), memoryScope: 'none' }), false, 'owner memory is required');
  assert.equal(hostExec({ ...ownerRules(), projects: ['proj_1'] }), false, 'a narrowed project list is not the whole host');
  assert.equal(hostExec({ ...ownerRules(), tools: ownerRules().tools.slice(0, 6) }), false, 'every category is required');
  // The fixture's built-in owner rules carry folders and runtimes only.
  assert.equal(hostExec(policies().items.find((p) => p.id === 'owner').rules), false);
  assert.equal(hostExec({}), false, 'empty rules grant nothing');
});

test('the browser inert rule mirrors the server: the grant plus the network grant beside it', () => {
  assert.equal(inertGrant('browser', { tools: ['browser', 'network_egress'] }), false,
    'browser with the network grant is live');
  assert.equal(inertGrant('browser', { tools: ['browser'] }), true, 'browser alone is inert');
  assert.equal(inertGrant('browser', ownerRules()), false, 'the whole host runs the owner browser');
});

test('expanding Guest lists every grant absent, with its consequence and the empty fields', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const block = await openPolicy(host, 'Guest');
    assert.ok(block, 'the grants block rendered');
    for (const key of Object.keys(GRANT_ABSENT)) {
      assert.ok(contains(block, GRANT_ABSENT[key]), `${key} shows its absent sentence`);
    }
    assert.equal([...block.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'not granted').length, 7,
      'all seven categories read not granted');
    assert.ok(contains(block, 'Memory scope'), 'the field rows render');
    assert.ok(contains(block, 'unlimited'), 'no daily cap reads unlimited');
    assert.ok(contains(block, GRANT_MCP_RULE), 'the MCP row carries the attach rule');
    assert.ok(contains(block, GRANT_NO_PROMISE), 'the footer states the grant is not a sandbox');
  } finally { unmount(host); }
});

test('a custom policy granting exec, browser, and memory without owner scope shows exec granted and the rest inert', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'mixed', builtIn: false, rules: {
    tools: ['exec', 'browser', 'memory'], mcpServers: [], folders: [], projects: [],
    runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'mixed');
    assert.ok(block, 'the grants block rendered');
    assert.ok(contains(block, GRANT_EFFECT.exec), 'exec works as soon as it is held');
    for (const key of ['browser', 'memory']) {
      assert.ok(contains(block, GRANT_INERT[key]), `${key} shows its inert sentence`);
      assert.ok(!contains(block, GRANT_EFFECT[key]), `${key} does not claim its effect`);
    }
    assert.equal([...block.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'granted, inert').length, 2,
      'browser and memory are the two inert grants');
    assert.ok(contains(block, GRANT_ABSENT.read_workspace), 'the ungranted categories still read absent');
  } finally { unmount(host); }
});

test('the owner policy shows every grant live, with the whole-host values', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.find((p) => p.id === 'owner').rules = ownerRules();
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'Owner');
    assert.ok(block, 'the grants block rendered');
    for (const key of Object.keys(GRANT_EFFECT)) {
      assert.ok(contains(block, GRANT_EFFECT[key]), `${key} shows its effect sentence`);
    }
    assert.ok(contains(block, BROWSER_IDENTITY), 'the live browser grant carries the identity sentence');
    assert.equal([...block.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'granted').length, 7);
    assert.ok(contains(block, 'all folders') && contains(block, 'all servers') && contains(block, 'all projects'));
    assert.ok(contains(block, 'owner'), 'Memory scope reads owner');
    assert.ok(!contains(block, 'granted, inert'), 'nothing is inert for the owner');
  } finally { unmount(host); }
});

test('a custom policy granting browser and network shows the browser live without the owner identity sentence', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'netbrowser', builtIn: false, rules: {
    tools: ['browser', 'network_egress'], mcpServers: [], folders: [], projects: [],
    runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'netbrowser');
    assert.ok(block, 'the grants block rendered');
    assert.equal([...block.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'granted').length, 2,
      'browser and network are the two live grants');
    assert.ok(contains(block, GRANT_EFFECT.browser), 'the browser row claims its effect');
    assert.ok(!contains(block, GRANT_INERT.browser), 'the browser row is not inert');
    assert.ok(!block.textContent.includes(BROWSER_IDENTITY),
      'a confined chat browser is not the owner identity');
  } finally { unmount(host); }
});

test('the grants block is display only — no form controls inside it', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const block = await openPolicy(host, 'Guest');
    for (const tag of ['input', 'textarea', 'select']) {
      assert.equal(block.querySelectorAll(tag).length, 0, `no ${tag} inside .policy-grants`);
    }
  } finally { unmount(host); }
});

test('the grant sentences live only in the shared disclosures module', async () => {
  const { readdirSync, readFileSync } = await import('node:fs');
  const { join, dirname } = await import('node:path');
  const { fileURLToPath } = await import('node:url');
  const components = join(dirname(fileURLToPath(import.meta.url)), '../components');
  const sentences = [
    ...Object.values(GRANT_EFFECT), ...Object.values(GRANT_ABSENT), ...Object.values(GRANT_INERT),
    GRANT_MCP_RULE, GRANT_NO_PROMISE, BROWSER_IDENTITY, EXEC_GUARD_ADVICE, GUARD_OFF, GUARD_OFF_GRANTS,
  ];
  for (const sentence of sentences) {
    const hits = readdirSync(components).filter((f) => f.endsWith('.js'))
      .filter((f) => readFileSync(join(components, f), 'utf8').includes(sentence));
    assert.deepEqual(hits, [], `"${sentence.slice(0, 40)}…" is duplicated in ${hits.join(', ')} — it belongs to web/lib/disclosures.js`);
  }
});

// ── editable policy grants ────────────────────────────────────────────
// A custom policy's grant list is the editor: the seven categories are
// checkboxes over the draft's tools, the chips and sentences follow the
// draft at once with no request, and Save sends the whole rule set.
// Built-ins keep the read-only block.

const GRANT_ROWS = {
  read_workspace: 'Read files', write_workspace: 'Write files', exec: 'Run commands',
  network_egress: 'Network', send_files: 'Send files', browser: 'Browser', memory: 'Memory',
};
const grantBox = (block, label) => {
  const box = byText(block, 'button', label);
  assert.ok(box, `the ${label} grant checkbox renders`);
  return box;
};
const grantRow = (block, label) => grantBox(block, label).parentNode.parentNode;
const rowChip = (row) => [...row.querySelectorAll('span')]
  .map((s) => s.textContent.trim())
  .find((t) => t === 'granted' || t === 'granted, inert' || t === 'not granted');

test('a custom policy’s grant checkboxes toggle every category and show the state at once', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'grants', builtIn: false, rules: {
    tools: ['read_workspace'], mcpServers: [], folders: [], projects: [],
    runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
    guard: { input: true, tool: true, reply: true },
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'grants');
    assert.equal(block.querySelectorAll('button[role="checkbox"]').length, 7, 'the seven categories are checkboxes');
    assert.equal(rowChip(grantRow(block, 'Read files')), 'granted', 'read starts granted');
    assert.equal(rowChip(grantRow(block, 'Write files')), 'not granted');
    assert.ok(grantRow(block, 'Write files').textContent.includes(GRANT_ABSENT.write_workspace));
    const writes = () => calls.filter((c) => c.method !== 'GET').length;
    assert.equal(writes(), 0, 'opening the editor asked for nothing');
    for (const [key, label] of Object.entries(GRANT_ROWS)) {
      if (key === 'read_workspace') continue;
      fire(grantBox(block, label), 'click');
      await sleep(10);
      // memory is inert on every custom policy and browser is inert at this
      // point because its network grant is off; exec is live because the
      // fixture's guard judges all three checkpoints.
      const inert = key === 'browser' || key === 'memory';
      const want = inert ? 'granted, inert' : 'granted';
      const row = grantRow(block, label);
      assert.equal(grantBox(block, label).getAttribute('aria-checked'), 'true', `${label} ticked`);
      assert.equal(rowChip(row), want, `${label} chip`);
      assert.ok(row.textContent.includes(inert ? GRANT_INERT[key] : GRANT_EFFECT[key]), `${label} sentence`);
      assert.equal(writes(), 0, `${label} toggle sent no request`);
      fire(grantBox(block, label), 'click');
      await sleep(10);
      assert.equal(grantBox(block, label).getAttribute('aria-checked'), 'false', `${label} unticked`);
      assert.equal(rowChip(grantRow(block, label)), 'not granted', `${label} back to absent`);
      assert.ok(grantRow(block, label).textContent.includes(GRANT_ABSENT[key]));
    }
    // Unticking one grant leaves the others alone.
    fire(grantBox(block, 'Network'), 'click');
    await sleep(10);
    fire(grantBox(block, 'Write files'), 'click');
    await sleep(10);
    assert.equal(rowChip(grantRow(block, 'Write files')), 'granted');
    fire(grantBox(block, 'Write files'), 'click');
    await sleep(10);
    assert.equal(rowChip(grantRow(block, 'Write files')), 'not granted', 'write off again');
    assert.equal(rowChip(grantRow(block, 'Network')), 'granted', 'network stayed granted');
    assert.equal(rowChip(grantRow(block, 'Read files')), 'granted', 'read stayed granted');
  } finally { unmount(host); }
});

test('in the editor the browser grant wakes with the network grant beside it and sleeps without it', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'browse', builtIn: false, rules: {
    tools: [], mcpServers: [], folders: [], projects: [],
    runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
    guard: { input: true, tool: true, reply: true },
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'browse');
    const writes = () => calls.filter((c) => c.method !== 'GET').length;
    assert.equal(writes(), 0, 'opening the editor asked for nothing');
    fire(grantBox(block, 'Browser'), 'click');
    await sleep(10);
    let row = grantRow(block, 'Browser');
    assert.equal(rowChip(row), 'granted, inert', 'browser alone is inert');
    assert.ok(row.textContent.includes(GRANT_INERT.browser));
    assert.equal(writes(), 0, 'ticking browser sent no request');
    fire(grantBox(block, 'Network'), 'click');
    await sleep(10);
    row = grantRow(block, 'Browser');
    assert.equal(rowChip(row), 'granted', 'the network grant beside it wakes the browser');
    assert.ok(row.textContent.includes(GRANT_EFFECT.browser));
    assert.equal(writes(), 0, 'ticking network sent no request');
    fire(grantBox(block, 'Network'), 'click');
    await sleep(10);
    row = grantRow(block, 'Browser');
    assert.equal(rowChip(row), 'granted, inert', 'unticking network makes it inert again');
    assert.ok(row.textContent.includes(GRANT_INERT.browser));
    assert.equal(writes(), 0, 'unticking network sent no request');
  } finally { unmount(host); }
});

test('the exec grant stays granted under a partial guard and carries the guard advice', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'execpol', builtIn: false, rules: {
    tools: ['exec'], mcpServers: [], folders: [], projects: [],
    runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
    guard: { input: true, tool: true, reply: false },
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    await openPolicy(host, 'execpol');
    const block = () => host.querySelector('.policy-grants');
    let row = grantRow(block(), 'Run commands');
    assert.equal(rowChip(row), 'granted', 'exec held under a partial guard is granted');
    assert.ok(row.textContent.includes(GRANT_EFFECT.exec));
    assert.ok(row.textContent.includes(EXEC_GUARD_ADVICE), 'the guard advice renders with the grant held');
    await flipSwitch(host, 'Check replies');
    row = grantRow(block(), 'Run commands');
    assert.equal(rowChip(row), 'granted', 'all three checkpoints on: exec stays granted');
    assert.ok(row.textContent.includes(GRANT_EFFECT.exec));
    assert.ok(!row.textContent.includes(EXEC_GUARD_ADVICE), 'the advice is gone');
    await flipSwitch(host, 'Check messages');
    row = grantRow(block(), 'Run commands');
    assert.equal(rowChip(row), 'granted', 'a checkpoint off again: still granted');
    assert.ok(row.textContent.includes(EXEC_GUARD_ADVICE));
  } finally { unmount(host); }
});

test('ticking run commands on a contact whose guard is off shows the guard advice', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record()]));
  try {
    await openPerson(host);
    const box = () => byText(host, 'button', 'Run commands on this computer');
    assert.ok(box(), 'the run-commands box renders');
    assert.equal(box().getAttribute('aria-checked'), 'false', 'exec starts unticked');
    assert.ok(!host.textContent.includes(EXEC_GUARD_ADVICE), 'unticked: no advice');
    fire(box(), 'click');
    await sleep(10);
    assert.equal(box().getAttribute('aria-checked'), 'true', 'exec ticked');
    assert.ok(host.textContent.includes(EXEC_GUARD_ADVICE), 'ticked under an off guard: the advice shows');
    fire(box(), 'click');
    await sleep(10);
    assert.equal(box().getAttribute('aria-checked'), 'false', 'exec unticked again');
    assert.ok(!host.textContent.includes(EXEC_GUARD_ADVICE), 'unticked: the advice is gone');
  } finally { unmount(host); }
});

test('saving a custom policy sends the ticked tools and keeps every untouched field', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['PUT /api/access-policies/full'] = (call) => [200, call.body];
  const pols = policies();
  pols.items.push({ id: 'full', builtIn: false, rules: {
    tools: ['read_workspace', 'telepathy'], mcpServers: ['srv'], folders: ['@room', '/data'],
    projects: ['p1'], runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 5,
    guard: { input: false, tool: false, reply: false, prompt: 'p', sensitiveMcp: ['srv'] },
  } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'full');
    fire(grantBox(block, 'Read files'), 'click');  // tools: ['telepathy'] — the unknown entry stays
    await sleep(10);
    fire(grantBox(block, 'Network'), 'click');     // tools: ['telepathy', 'network_egress']
    await sleep(10);
    assert.equal(rowChip(grantRow(block, 'Network')), 'granted');
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/access-policies/full');
    assert.equal(puts.length, 1, 'one request saves the policy');
    assert.deepEqual(puts[0].body, {
      tools: ['telepathy', 'network_egress'],
      mcpServers: ['srv'], folders: ['@room', '/data'], projects: ['p1'],
      runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 5,
      guard: { input: false, tool: false, reply: false, prompt: 'p', sensitiveMcp: ['srv'] },
    }, 'the save carries the edited tools and every untouched field');
  } finally { unmount(host); }
});

test('cancel discards grant edits without a request', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const block = await openPolicy(host, 'family'); // custom, no tools granted
    fire(grantBox(block, 'Network'), 'click');
    await sleep(10);
    assert.equal(rowChip(grantRow(block, 'Network')), 'granted', 'the draft shows the tick at once');
    fire(byText(host, 'button', 'Cancel'), 'click');
    await sleep(10);
    assert.equal(calls.filter((c) => c.method !== 'GET').length, 0, 'cancel sent nothing');
    const again = await openPolicy(host, 'family');
    assert.equal(rowChip(grantRow(again, 'Network')), 'not granted', 'the reopened editor shows the saved grants');
  } finally { unmount(host); }
});

test('a new policy starts with every grant off and saves the ticked categories', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['PUT /api/access-policies/fresh-team'] = (call) => [200, call.body];
  const host = await mount(routes);
  try {
    const name = await openNewPolicy(host);
    const block = host.querySelector('.policy-grants');
    assert.ok(block, 'the new policy form shows the grants block');
    assert.equal(block.querySelectorAll('button[role="checkbox"]').length, 7);
    assert.equal([...block.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'not granted').length, 7,
      'a new policy grants nothing');
    fire(grantBox(block, 'Read files'), 'click');
    await sleep(10);
    fire(grantBox(block, 'Send files'), 'click');
    await sleep(10);
    assert.equal(rowChip(grantRow(block, 'Send files')), 'granted');
    await typePolicyName(name, 'Fresh Team');
    fire(policySave(host), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/access-policies/fresh-team');
    assert.equal(puts.length, 1, 'one request saves the policy');
    assert.deepEqual(puts[0].body, {
      mcpServers: [], projects: [], runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0,
      tools: ['read_workspace', 'send_files'], folders: [],
      guard: { input: false, tool: false, reply: false, prompt: '', sensitiveMcp: [] },
    }, 'the new policy saves exactly the defaults plus the ticked grants');
  } finally { unmount(host); }
});

test('built-in policies keep the grants read-only — no checkboxes', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    fire(byText(host, 'button', 'Policies'), 'click');
    await sleep(30);
    const toggleRow = async (name) => {
      const row = [...host.querySelectorAll('button')].find((b) => b.textContent.includes(name) && b.getAttribute('aria-expanded') !== null);
      assert.ok(row, `the ${name} policy row exists`);
      fire(row, 'click');
      await sleep(30);
    };
    for (const name of ['Owner', 'Trusted', 'Guest', 'Blocked']) {
      await toggleRow(name);
      const block = host.querySelector('.policy-grants');
      assert.ok(block, `${name} shows its grants`);
      assert.equal(block.querySelectorAll('button[role="checkbox"]').length, 0, `${name} grants are read-only`);
      await toggleRow(name);
    }
  } finally { unmount(host); }
});

// ── the off-guard sentence (#160) ───────────────────────────────────────
// GuardBlock states what an all-off guard costs, under the three
// checkpoints, wherever the block renders — built-in read-only, custom
// PolicyForm, contact override, group. The sentences live in disclosures.js.

const guardPanel = (block) => block.parentNode; // .policy-grants is the panel's first child
const occurrences = (text, needle) => text.split(needle).length - 1;
const checkpointSwitch = (panel, label) => [...panel.querySelectorAll('button')]
  .find((b) => b.getAttribute('role') === 'switch' && b.getAttribute('aria-label') === label);

test('the owner policy, whose rules carry no checkpoints, states the off-guard cost once', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const block = await openPolicy(host, 'Owner');
    const panel = guardPanel(block);
    assert.equal(occurrences(panel.textContent, GUARD_OFF), 1, 'GUARD_OFF renders exactly once');
    assert.ok(panel.textContent.includes(GUARD_OFF_GRANTS), 'GUARD_OFF_GRANTS renders beside it');
  } finally { unmount(host); }
});

test('a policy with every checkpoint on states neither off-guard sentence', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: true, tool: true, reply: true, prompt: 'be kind' } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    // guarded's rules turn all three checkpoints on.
    await openPolicy(host, 'guarded');
    assert.ok(!host.textContent.includes(GUARD_OFF), 'no off-guard sentence while a checkpoint is on');
    assert.ok(!host.textContent.includes(GUARD_OFF_GRANTS));
  } finally { unmount(host); }
});

test('a live draft shows the off-guard sentence only while every checkpoint is off', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const block = await openPolicy(host, 'family'); // custom policy → editable PolicyForm
    const panel = guardPanel(block);
    const CHECKPOINTS = ['Check messages', 'Check sensitive tool calls', 'Check replies'];
    // Re-query before every click: each toggle's onChange closes over its
    // render's value, so a stale node could drop a sibling's update.
    const flip = async (label) => { fire(checkpointSwitch(panel, label), 'click'); await sleep(10); };
    assert.ok(CHECKPOINTS.every((l) => checkpointSwitch(panel, l)), 'the three checkpoint toggles render');
    // family starts with no guard: the sentence is already up. Turn all on.
    for (const label of CHECKPOINTS) await flip(label);
    assert.ok(!panel.textContent.includes(GUARD_OFF), 'all checkpoints on: no off-guard sentence');
    // Turn all back off — the draft, unsaved, carries the warning.
    for (const label of CHECKPOINTS) await flip(label);
    assert.ok(panel.textContent.includes(GUARD_OFF), 'all checkpoints off: the sentence is up before any save');
    assert.ok(panel.textContent.includes(GUARD_OFF_GRANTS));
    // One checkpoint back on and both sentences go.
    await flip('Check messages');
    assert.ok(!panel.textContent.includes(GUARD_OFF), 'one checkpoint on: the sentence is gone');
    assert.ok(!panel.textContent.includes(GUARD_OFF_GRANTS));
  } finally { unmount(host); }
});

test('the no-guard-model warning and the off-guard sentence never claim the same state', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['GET /api/settings'] = { models: { guard: {} } }; // no guard model assigned
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: true, tool: true, reply: true, prompt: 'be kind' } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    // guarded has every checkpoint on: the #70 warning renders, GUARD_OFF does not.
    await openPolicy(host, 'guarded');
    assert.ok(host.textContent.includes('No guard model is assigned'), 'the missing-model warning still renders');
    assert.ok(!host.textContent.includes(GUARD_OFF), 'a guarded state carries no off-guard sentence');
    assert.ok(!host.textContent.includes(GUARD_OFF_GRANTS));
  } finally { unmount(host); }
});

// ── the new-policy default (#127) ──────────────────────────────────────
// A policy that does not exist yet starts with every checkpoint off —
// the guard is opt-in; the form states the off-guard cost and saving
// sends the all-off set unless the owner turns checkpoints on.

test('a new policy starts with every checkpoint off and saves that set', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['PUT /api/access-policies/family'] = (call) => [200, call.body];
  const pols = policies();
  pols.items = pols.items.filter((p) => p.id !== 'family'); // the name must derive an id nobody holds
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    fire(byText(host, 'button', 'Policies'), 'click');
    await sleep(30);
    fire(byText(host, 'button', 'New policy'), 'click');
    await sleep(10);
    const checks = CHECKS.map((label) => [...host.querySelectorAll('button[role="switch"]')]
      .find((b) => b.getAttribute('aria-label') === label));
    assert.ok(checks.every(Boolean), 'the three checkpoint toggles render');
    assert.ok(checks.every((b) => b.getAttribute('aria-checked') === 'false'), 'every checkpoint starts off');
    assert.ok(host.textContent.includes(GUARD_OFF), 'the all-off draft states the off-guard cost (#160)');
    assert.ok(!hasMatrix(host), 'an all-off draft against an all-off baseline warns of nothing');
    const nameLabel = [...host.querySelectorAll('label')].find((l) => l.textContent.includes('Name'));
    const name = nameLabel && nameLabel.querySelector('input');
    assert.ok(name, 'the policy name field renders');
    name.value = 'family';
    fire(name, 'input');
    await sleep(10);
    assert.equal(host.querySelector('[id="policy-name-note"]'), null, 'a name that is already its id shows no line');
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/access-policies/family');
    assert.equal(puts.length, 1, 'one request saves the policy');
    assert.deepEqual(puts[0].body.guard, { input: false, tool: false, reply: false, prompt: '', sensitiveMcp: [] },
      'the saved guard is every checkpoint off');
  } finally { unmount(host); }
});

// ── the new-policy name derives the id ────────────────────────────────
// The owner types a name; the form derives the id, shows it under the
// field, and refuses a name whose id is already held — built-ins included —
// instead of letting the save silently replace that policy.

const openNewPolicy = async (host) => {
  fire(byText(host, 'button', 'Policies'), 'click');
  await sleep(30);
  fire(byText(host, 'button', 'New policy'), 'click');
  await sleep(10);
  const label = [...host.querySelectorAll('label')].find((l) => l.textContent.includes('Name'));
  const input = label && label.querySelector('input');
  assert.ok(input, 'the policy name field renders');
  return input;
};
const typePolicyName = async (input, text) => { input.value = text; fire(input, 'input'); await sleep(10); };
const policySave = (host) => byText(host, 'button', 'Save');

test('a new policy name derives the id it saves under', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['PUT /api/access-policies/guest-researcher'] = (call) => [200, call.body];
  const host = await mount(routes);
  try {
    const name = await openNewPolicy(host);
    await typePolicyName(name, 'Guest - Researcher');
    const note = host.querySelector('[id="policy-name-note"]');
    assert.ok(note, 'the derived id is shown under the field');
    assert.ok(host.textContent.includes('Saved as guest-researcher'));
    assert.ok(note.classList.contains('text-faint'), 'the derived id is a hint, not an error');
    assert.equal(name.getAttribute('aria-invalid'), null, 'a usable id is not an error');
    fire(policySave(host), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/access-policies/guest-researcher');
    assert.equal(puts.length, 1, 'one request saves the policy under the derived id');
  } finally { unmount(host); }
});

test('a name that derives a taken custom id is refused before save', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir); // family is a custom policy in the fixture
  const host = await mount(routes);
  try {
    const name = await openNewPolicy(host);
    await typePolicyName(name, 'Family');
    const note = host.querySelector('[id="policy-name-note"]');
    assert.ok(note, 'the taken-id line renders');
    assert.ok(host.textContent.includes('A policy named family already exists. Choose another name.'));
    assert.ok(note.classList.contains('text-bad'), 'the taken id is an error');
    assert.equal(name.getAttribute('aria-invalid'), 'true');
    assert.equal(name.getAttribute('aria-describedby'), 'policy-name-note');
    assert.notEqual(policySave(host).getAttribute('disabled'), null, 'Save is disabled');
  } finally { unmount(host); }
});

test('a name that derives a built-in id is refused the same way', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const name = await openNewPolicy(host);
    await typePolicyName(name, 'Guest');
    assert.ok(host.textContent.includes('A policy named guest already exists. Choose another name.'));
    assert.equal(name.getAttribute('aria-invalid'), 'true');
    assert.notEqual(policySave(host).getAttribute('disabled'), null, 'Save is disabled');
  } finally { unmount(host); }
});

test('a name with no usable letter cannot save', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const name = await openNewPolicy(host);
    await typePolicyName(name, '123 !');
    assert.ok(host.textContent.includes('Use at least one letter from a to z.'));
    assert.equal(name.getAttribute('aria-invalid'), 'true');
    assert.equal(name.getAttribute('aria-describedby'), 'policy-name-note');
    assert.notEqual(policySave(host).getAttribute('disabled'), null, 'Save is disabled');
  } finally { unmount(host); }
});

test('a name that starts with digits keeps the rest of the id', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    const name = await openNewPolicy(host);
    await typePolicyName(name, '2nd Team');
    assert.ok(host.textContent.includes('Saved as nd-team'));
  } finally { unmount(host); }
});

test('an existing custom policy edits under its own id with no name field', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['PUT /api/access-policies/family'] = (call) => [200, call.body];
  const host = await mount(routes);
  try {
    const block = await openPolicy(host, 'family');
    assert.ok(block, 'the policy editor opened');
    assert.equal(host.querySelector('input[placeholder="e.g. Family"]'), null, 'no name field on an existing policy');
    fire(policySave(host), 'click');
    await sleep(30);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/access-policies/family');
    assert.equal(puts.length, 1, 'one request saves the policy under its own id');
  } finally { unmount(host); }
});

// ── the off-guard matrix (#126) ────────────────────────────────────────
// The runtime-split pair renders while a draft turns the last checkpoint
// off against the guard it would replace — before save, on the policy
// form, the person page (override or inherited), and the group's own
// toggles. The sentences are the shared disclosures exports; a built-in
// read-only block never shows the matrix.

const hasMatrix = (root) => root.textContent.includes(GUARD_MATRIX_PROVIDER) && root.textContent.includes(GUARD_MATRIX_ACP);
const CHECKS = ['Check messages', 'Check sensitive tool calls', 'Check replies'];
const flipSwitch = async (root, label) => {
  const sw = [...root.querySelectorAll('button')].find((b) => b.getAttribute('role') === 'switch' && b.getAttribute('aria-label') === label);
  assert.ok(sw, `the ${label} toggle renders`);
  fire(sw, 'click');
  await sleep(10);
};
const openGuardSection = async (host, label) => {
  const toggle = [...host.querySelectorAll('button')].find((b) => b.textContent.includes(label));
  assert.ok(toggle, `the ${label} section toggle is offered`);
  fire(toggle, 'click');
  await sleep(10);
};

test('a custom policy draft shows the runtime matrix only while its last checkpoint goes off', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: true, tool: true, reply: true, prompt: 'be kind' } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    await openPolicy(host, 'guarded');
    assert.ok(!hasMatrix(host), 'all checkpoints on: no matrix');
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(hasMatrix(host), 'every checkpoint off against an on baseline: the matrix is up before save');
    await flipSwitch(host, 'Check messages');
    assert.ok(!hasMatrix(host), 'one checkpoint back on: the matrix is gone');
    await flipSwitch(host, 'Check messages');
    assert.ok(hasMatrix(host), 'all off again: the matrix returns');
  } finally { unmount(host); }
});

test('a policy whose stored guard is already off never shows the matrix — nothing is being disabled', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: false, tool: false, reply: false } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    await openPolicy(host, 'guarded');
    assert.ok(host.textContent.includes(GUARD_OFF), 'the standing all-off sentence still renders (#160)');
    assert.ok(!hasMatrix(host), 'an off baseline means no checkpoint is going off');
    for (const label of CHECKS) await flipSwitch(host, label);
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(!hasMatrix(host), 'round-tripping the toggles still disables nothing');
  } finally { unmount(host); }
});

test('built-in read-only guard blocks never show the matrix', async () => {
  const dir = { people: [], groups: [], coverage: coverage() };
  const host = await mount(pageRoutes(dir));
  try {
    // Owner's rules carry no checkpoints: all-off, read-only, no baseline.
    await openPolicy(host, 'Owner');
    assert.ok(host.textContent.includes(GUARD_OFF), 'the standing sentence renders');
    assert.ok(!hasMatrix(host), 'a block that cannot change shows no matrix');
    // Trusted is read-only too — and its guard is off by default now (#127).
    const row = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Trusted') && b.getAttribute('aria-expanded') !== null);
    fire(row, 'click');
    await sleep(30);
    assert.ok(!hasMatrix(host), 'the read-only trusted block shows no matrix either');
  } finally { unmount(host); }
});

test('a person override draft shows the matrix when its last checkpoint goes off', async () => {
  const dir = { people: [person({ policy: 'guarded' })], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record({ policy: 'guarded' })]); // guarded: every checkpoint on
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: true, tool: true, reply: true, prompt: 'be kind' } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    await openPerson(host);
    await openGuardSection(host, 'Guard checks for this person');
    // Inherited view first: the policy's guard is on, so no matrix.
    assert.ok(!hasMatrix(host), 'the inherited all-on guard shows no matrix');
    fire([...host.querySelectorAll('button')].find((b) => b.textContent.includes('Override the policy’s guard')), 'click');
    await sleep(10);
    assert.ok(!hasMatrix(host), 'the seeded override is still all on');
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(hasMatrix(host), 'the override turning every checkpoint off warns before save');
    await flipSwitch(host, 'Check replies');
    assert.ok(!hasMatrix(host), 'one checkpoint back on: the matrix is gone');
  } finally { unmount(host); }
});

test('removing an override that inherited an off guard still shows the matrix', async () => {
  const dir = { people: [person({ policy: 'family' })], groups: [], coverage: coverage() };
  // family carries no guard (all off); the stored override guards everything.
  const stored = record({
    policy: 'family',
    accessOverride: { guard: { input: true, tool: true, reply: true, prompt: 'be kind', sensitiveMcp: [] } },
  });
  const host = await mount(pageRoutes(dir, [stored]));
  try {
    await openPerson(host);
    await openGuardSection(host, 'Guard checks for this person');
    assert.ok(!hasMatrix(host), 'the override keeps every checkpoint on');
    fire([...host.querySelectorAll('button')].find((b) => b.textContent.includes('Override the policy’s guard')), 'click');
    await sleep(10);
    // Now the draft inherits family's all-off guard: the effective set went
    // from all on to all off, so the matrix renders inside the read-only block.
    assert.ok(hasMatrix(host), 'inheriting an off guard after removing the override warns');
  } finally { unmount(host); }
});

test('swapping to a policy whose guard is off shows the matrix on the person page', async () => {
  const dir = { people: [person({ policy: 'guarded' })], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record({ policy: 'guarded' })]); // guarded, no override
  const pols = policies();
  pols.items.push({ id: 'guarded', builtIn: false, rules: { runtimes: ['harness'], guard: { input: true, tool: true, reply: true, prompt: 'be kind' } } });
  routes['GET /api/access-policies'] = pols;
  const host = await mount(routes);
  try {
    await openPerson(host);
    await openGuardSection(host, 'Guard checks for this person');
    const picker = host.querySelector('select[aria-label="Policy"]');
    assert.ok(picker?._slim, 'the policy picker mounted');
    picker._slim.events.afterChange([{ value: 'family' }]); // family guards nothing
    await sleep(10);
    assert.ok(hasMatrix(host), 'the policy swap to an off guard warns before save');
  } finally { unmount(host); }
});

test('the group toggles show the same matrix against the stored guard', async () => {
  const dir = { people: [], groups: [group()], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [], [groupRecord()])); // guard all on
  try {
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(10);
    await openPerson(host, 'Kopi Pagi');
    await openGuardSection(host, 'Guard checks in this group');
    assert.ok(!hasMatrix(host), 'the stored all-on guard shows no matrix');
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(hasMatrix(host), 'the group draft turning every checkpoint off warns before save');
    await flipSwitch(host, 'Check messages');
    assert.ok(!hasMatrix(host), 'one checkpoint back on: the matrix is gone');
  } finally { unmount(host); }
});

test('a group that does not exist yet starts with the guard off and shows no matrix', async () => {
  const notAdded = group({ contactId: undefined, recorded: false, enabled: false, status: 'off', statusReason: 'not_added', name: 'Bandung Mendadak', memberDefault: undefined, ceiling: undefined });
  const dir = { people: [], groups: [notAdded], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [], []));
  try {
    fire(byText(host, 'button', 'Groups (1)'), 'click');
    await sleep(10);
    await openPerson(host, 'Bandung Mendadak');
    await openGuardSection(host, 'Guard checks in this group');
    // The draft and its baseline are both all-off (#127): every toggle
    // starts off and no checkpoint is being disabled — no matrix.
    const checks = CHECKS.map((label) => [...host.querySelectorAll('button[role="switch"]')]
      .find((b) => b.getAttribute('aria-label') === label));
    assert.ok(checks.every((b) => b && b.getAttribute('aria-checked') === 'false'), 'every checkpoint starts off');
    assert.ok(!hasMatrix(host), 'an all-off draft against an all-off baseline warns of nothing');
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(!hasMatrix(host), 'turning checkpoints on disables nothing');
    for (const label of CHECKS) await flipSwitch(host, label);
    assert.ok(!hasMatrix(host), 'round-tripping the toggles still disables nothing');
  } finally { unmount(host); }
});

test('a person create keeps an explicitly edited guard override in the body', () => {
  const draft = {
    kind: 'person', recorded: false, name: 'Bo', policy: 'trusted', enabled: true, offChannels: [],
    notes: '', brief: '', model: {}, identities: [{ channel: 'telegram', externalId: '7' }],
    override: {}, guardOn: true,
    guard: { input: false, tool: false, reply: false, prompt: '', sensitiveMcp: [] },
  };
  const { body } = personBody(person({ recorded: false, contactId: undefined, policy: undefined }), undefined, draft);
  assert.deepEqual(body.accessOverride, { guard: draft.guard }, 'the create carries the edited guard');
  const plain = personBody(person({ recorded: false, contactId: undefined, policy: undefined }), undefined, { ...draft, guardOn: false });
  assert.equal('accessOverride' in plain.body, false, 'no override edited: the key stays out');
});

// ── per-record reads and the return snapshot (#234 C2) ──────────────────
// The page never asks for the whole contacts list: a record is read when
// its entry opens or a row carries a draft, and leaving the page restores
// tab, search, filter, loaded pages, and scroll on the next mount.

const contactReads = (id) => calls.filter((c) => c.url === `/api/contacts/${id}` || c.url === '/api/contacts' || c.url.startsWith('/api/contacts?'));

test('C1 opening the page issues no request to the bare contacts list', async () => {
  const dir = { people: [person()], groups: [group()], coverage: coverage() };
  const host = await mount(pageRoutes(dir, [record()], [groupRecord()]));
  try {
    assert.ok(contains(host, 'Ana'), 'the directory still lists');
    assert.equal(contactReads().length, 0, `the page read the contacts list: ${contactReads().map((c) => c.url)}`);
    assert.ok(calls.some((c) => c.url.startsWith('/api/contacts/directory?')), 'the directory was still asked');
  } finally { unmount(host); }
});

test('C2 opening a person reads exactly its record, renders it, and retries a failed read', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record()]);
  const host = await mount(routes);
  try {
    await openPerson(host);
    await sleep(30);
    const reads = calls.filter((c) => c.method === 'GET' && c.url === '/api/contacts/c_ana');
    assert.equal(reads.length, 1, `the record was read ${reads.length} times`);
    assert.equal(fieldValue(host.querySelector('textarea[aria-label="Notes"]')), 'manager', 'the record fields rendered');
  } finally { unmount(host); }

  const failing = pageRoutes(dir, [record()]);
  failing['GET /api/contacts/c_ana'] = [500, { code: 'internal', detail: 'boom' }];
  const bad = await mount(failing);
  try {
    await openPerson(bad);
    await sleep(30);
    assert.ok(contains(bad, 'Could not load this contact'), 'the failed read was not named');
    const retry = [...bad.querySelectorAll('button')].find((b) => /Retry/.test(b.textContent));
    assert.ok(retry, 'Retry is offered');
    mockApi(pageRoutes(dir, [record()]));
    retry.click();
    await sleep(60);
    assert.equal(fieldValue(bad.querySelector('textarea[aria-label="Notes"]')), 'manager', 'Retry re-read the record');
  } finally { unmount(bad); }
});

test('C3 a row with a draft reads its record; rows without one read none', async () => {
  const zed = person({ key: 'contact:c_zed', contactId: 'c_zed', name: 'Zed', identities: [{ channel: 'telegram', externalId: '77' }] });
  const dir = { people: [person(), zed], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record(), record({ id: 'c_zed', name: 'Zed', identities: [{ channel: 'telegram', externalId: '77' }] })]);
  let host = await mount(routes);
  try {
    await openPerson(host);
    const name = host.querySelector('input[aria-label="Name"]');
    name.value = 'Ana Renamed';
    fire(name, 'input');
    await sleep(10);
    fire(byText(host, 'button', 'People'), 'click'); // back to the list; the draft stays
    await sleep(10);
  } finally { unmount(host); }

  calls.length = 0;
  host = await mount(routes);
  try {
    await sleep(60);
    assert.equal(calls.filter((c) => c.url === '/api/contacts/c_ana').length, 1, 'the drafted row read its record once');
    assert.equal(calls.filter((c) => c.url === '/api/contacts/c_zed').length, 0, 'the draftless row read nothing');
    assert.ok(contains(host, 'Draft'), 'the row still marks the draft');
  } finally { unmount(host); }
});

test('C4 leaving and returning restores the page and refreshes only the shown kind', async () => {
  const people = Array.from({ length: 60 }, (_, i) => person({
    key: `person:telegram:${100 + i}`, contactId: undefined, recorded: false, enabled: false,
    status: 'off', statusReason: 'stranger_rule', policy: undefined, name: `Person ${String(i).padStart(2, '0')}`,
    identities: [{ channel: 'telegram', externalId: String(100 + i) }],
  }));
  const dir = { people, groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  const directoryCalls = () => calls.filter((c) => c.url.startsWith('/api/contacts/directory?'));

  // First visit: the whole first page loads (60 rows, one page).
  let host = await mount(routes);
  try {
    assert.ok(contains(host, 'Person 00'));
    assert.ok(contains(host, 'Person 59'));
  } finally { unmount(host); }

  // Return: everything is on screen at once; the only directory read is one
  // quiet refresh sized to the loaded count.
  mockApi(routes);
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${Contacts} />`, host2);
  assert.ok(host2.textContent.includes('Person 00'), 'the loaded rows render on the first paint');
  assert.ok(host2.textContent.includes('Person 59'));
  await sleep(60);
  let dirs = directoryCalls();
  assert.equal(dirs.length, 1, `return issued ${dirs.length} directory reads: ${dirs.map((c) => c.url)}`);
  assert.ok(dirs[0].url.includes('kind=person'), 'the refresh read the shown kind');
  assert.ok(dirs[0].url.includes('limit=60'), `the refresh was not sized to the loaded count: ${dirs[0].url}`);
  assert.ok(!dirs.some((c) => c.url.includes('kind=group')), 'the other kind was not fetched');

  // A search and a filter join the snapshot.
  const search = [...host2.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search people');
  search.value = 'Person 1';
  fire(search, 'input');
  await sleep(320);
  fire(byText(host2, 'button', 'Off'), 'click');
  await sleep(60);
  unmount(host2);

  mockApi(routes);
  const host3 = doc.createElement('div');
  doc.body.appendChild(host3);
  render(html`<${Contacts} />`, host3);
  await sleep(60);
  assert.equal(fieldValue([...host3.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search people')), 'Person 1', 'the search text came back');
  assert.equal(byText(host3, 'button', 'Off')?.getAttribute('aria-pressed'), 'true', 'the filter came back');
  assert.ok(contains(host3, 'Person 10') && !contains(host3, 'Person 00'), 'the filtered items came back');
  dirs = directoryCalls();
  assert.equal(dirs.length, 1, `the second return issued ${dirs.length} directory reads`);
  assert.ok(dirs[0].url.includes('limit=50'), `the refresh was not capped at the page size: ${dirs[0].url}`);
  unmount(host3);
});

// ── the detail header line never opens with "·" ────────────────────────

const headerOf = async (entry, records = [record()]) => {
  const dir = { people: [entry], groups: [], coverage: coverage() };
  const h = await mount(pageRoutes(dir, records));
  await openPerson(h);
  return h;
};

test('a contact with no ids, channels, or seen line shows no "·" in its header', async () => {
  const bare = person({ channels: [], identities: [] });
  const host = await headerOf(bare);
  try {
    const header = host.querySelector('header');
    assert.ok(header, 'the detail header rendered');
    assert.ok(!header.textContent.includes('·'), `a lone separator reached the header: ${header.textContent}`);
  } finally { unmount(host); }
});

test('a contact with a channel but no id does not start its meta line with "·"', async () => {
  const noIds = person({ identities: [] });
  const host = await headerOf(noIds);
  try {
    const header = host.querySelector('header');
    assert.ok(header.textContent.includes('Telegram'), 'the channel still shows');
    assert.ok(!header.textContent.includes('·'), `the meta line opened with a separator: ${header.textContent}`);
  } finally { unmount(host); }
});

test('a contact with an id and a channel separates them with "· "', async () => {
  const host = await headerOf(person());
  try {
    const header = host.querySelector('header');
    assert.ok(header.textContent.includes('· Telegram'), `the channel lost its separator: ${header.textContent}`);
  } finally { unmount(host); }
});

// ── owner slot (#467) ───────────────────────────────────────────────────

const ownerSlot = (root) => root.querySelector('[aria-label="Owner: you"]');
const openOwnerSlot = async (host) => {
  ownerSlot(host)?.click();
  await sleep(40);
};

test('with no owner contact the slot shows Not set for both channels and the add line', async () => {
  const host = await mount(pageRoutes({ people: [person()], groups: [], coverage: coverage() }));
  try {
    await sleep(40);
    const slot = ownerSlot(host);
    assert.ok(slot, 'the owner slot did not render');
    const text = slot.textContent;
    assert.ok(text.includes('Not set'), `the slot hid missing addresses: ${text}`);
    assert.ok((text.match(/Not set/g) || []).length >= 2, `both channels should show Not set: ${text}`);
    assert.ok(text.includes('Add the number or id you write from'), 'the add line is missing');
  } finally { unmount(host); }
});

test('with an owner who has only Telegram the slot shows the id and Not set on WhatsApp', async () => {
  const owner = person({
    key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
    identities: [{ channel: 'telegram', externalId: '520213916' }], channels: ['telegram'],
  });
  const host = await mount(pageRoutes({ people: [owner, person()], groups: [], coverage: coverage() }, [record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: owner.identities })]));
  try {
    await sleep(40);
    const text = ownerSlot(host).textContent;
    assert.ok(text.includes('520213916'), `telegram id missing: ${text}`);
    assert.ok(text.includes('Not set'), `whatsapp should be unset: ${text}`);
  } finally { unmount(host); }
});

test('the owner row is not in the list and the slot stays under search and a filter that match nobody', async () => {
  const owner = person({
    key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
    identities: [{ channel: 'telegram', externalId: '520213916' }], channels: ['telegram'],
  });
  const routes = pageRoutes({ people: [owner, person()], groups: [], coverage: coverage() });
  const host = await mount(routes);
  try {
    await sleep(40);
    const rowButtons = [...host.querySelectorAll('button.w-full.text-left')].filter((b) => b.getAttribute('aria-label') !== 'Owner: you');
    assert.ok(!rowButtons.some((b) => b.textContent.includes('Owner') && b.textContent.includes('520213916')), 'the owner duplicated in the list');
    const search = host.querySelector('input[aria-label="Search people"]');
    search.value = 'nope';
    fire(search, 'input');
    await sleep(320);
    assert.ok(ownerSlot(host), 'the slot disappeared during search');
    assert.ok(contains(host, 'No one matches.'));
    fire(byText(host, 'button', 'Blocked'), 'click');
    await sleep(40);
    assert.ok(ownerSlot(host), 'the slot disappeared under a filter with no hits');
  } finally { unmount(host); }
});

test('filling the blank owner slot posts once with policy owner and both identities', async () => {
  let created = null;
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir);
  routes['POST /api/contacts'] = (call) => {
    created = call.body;
    const owner = person({
      key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
      identities: created.identities, channels: ['whatsapp', 'telegram'],
    });
    dir.people = [owner, person()];
    return [201, record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: created.identities })];
  };
  routes['GET /api/contacts/c_owner'] = () => record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: created.identities });
  const host = await mount(routes);
  try {
    await sleep(40);
    await openOwnerSlot(host);
    const wa = host.querySelector('input[aria-label="WhatsApp number"]');
    const tg = host.querySelector('input[aria-label="Telegram user id"]');
    wa.value = '628123456789';
    fire(wa, 'input');
    tg.value = '520213916';
    fire(tg, 'input');
    await sleep(20);
    calls.length = 0;
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(60);
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/contacts');
    assert.ok(post, 'no create was sent');
    assert.equal(post.body.policy, 'owner');
    assert.equal(post.body.name, 'Owner');
    assert.equal(post.body.identities.length, 2);
    assert.ok(post.body.identities.some((i) => i.channel === 'whatsapp' && i.externalId === '628123456789@s.whatsapp.net'));
    assert.ok(post.body.identities.some((i) => i.channel === 'telegram' && i.externalId === '520213916'));
    for (let i = 0; i < 15 && !contains(host, 'Answering'); i++) await sleep(40);
    assert.ok(host.querySelector('input[aria-label="WhatsApp number"]') == null, 'chips should replace the blank fields');
    assert.ok(calls.some((c) => c.method === 'GET' && c.url.endsWith('/api/contacts/c_owner')), 'the saved contact record was read');
    assert.ok(contains(host, 'Answering'), 'the saved owner page is open');
  } finally { unmount(host); }
});

test('adding a WhatsApp number to an owner with Telegram patches identities with both', async () => {
  const owner = person({
    key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
    identities: [{ channel: 'telegram', externalId: '520213916' }], channels: ['telegram'],
  });
  const rec = record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: owner.identities });
  let saved = null;
  const routes = {
    ...pageRoutes({ people: [owner, person({ key: 'contact:c_ana', name: 'Ana' })], groups: [], coverage: coverage() }, [rec]),
    'PATCH /api/contacts/c_owner': (call) => {
      saved = call.body;
      return [200, record({ ...rec, identities: saved.identities, updatedAt: '2026-12-02T09:00:00Z' })];
    },
  };
  const host = await mount(routes);
  try {
    await openOwnerSlot(host);
    const wa = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'WhatsApp number');
    assert.ok(wa, 'the WhatsApp field is missing');
    wa.value = '628123456789';
    fire(wa, 'input');
    await sleep(20);
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(60);
    assert.ok(saved, 'no save was sent');
    assert.equal(saved.identities.length, 2);
    assert.ok(saved.identities.some((i) => i.channel === 'whatsapp' && i.externalId === '628123456789@s.whatsapp.net'));
    assert.ok(saved.identities.some((i) => i.channel === 'telegram' && i.externalId === '520213916'));
    assert.equal(saved.expectUpdatedAt, rec.updatedAt);
    assert.equal(Object.keys(saved).sort().join(','), 'expectUpdatedAt,identities');
  } finally { unmount(host); }
});

test('a refused WhatsApp number shows the server message and keeps the typed text', async () => {
  const owner = person({
    key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
    identities: [{ channel: 'telegram', externalId: '520213916' }], channels: ['telegram'],
  });
  const rec = record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: owner.identities });
  const routes = {
    ...pageRoutes({ people: [owner], groups: [], coverage: coverage() }, [rec]),
    'PATCH /api/contacts/c_owner': [409, { code: 'identity_taken', detail: 'identity whatsapp:628123456789@s.whatsapp.net belongs to another contact' }],
  };
  const host = await mount(routes);
  try {
    await openOwnerSlot(host);
    const wa = host.querySelector('input[aria-label="WhatsApp number"]');
    wa.value = '628123456789';
    fire(wa, 'input');
    await sleep(20);
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(40);
    assert.ok(contains(host, 'identity whatsapp:628123456789@s.whatsapp.net belongs to another contact'));
    assert.equal(fieldValue(wa), '628123456789');
  } finally { unmount(host); }
});

test('owner_exists on create keeps the draft and shows the message', async () => {
  const routes = pageRoutes({ people: [person()], groups: [], coverage: coverage() });
  routes['POST /api/contacts'] = [409, { code: 'owner_exists', detail: 'there is already an owner contact' }];
  const host = await mount(routes);
  try {
    await openOwnerSlot(host);
    const tg = host.querySelector('input[aria-label="Telegram user id"]');
    tg.value = '99';
    fire(tg, 'input');
    await sleep(20);
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(40);
    assert.ok(contains(host, 'there is already an owner contact'));
    assert.equal(fieldValue(tg), '99');
  } finally { unmount(host); }
});

test('text that is no address sends nothing, says what to enter, and stays in the field', async () => {
  const host = await mount(pageRoutes({ people: [person()], groups: [], coverage: coverage() }));
  const type = async (label, value) => {
    const field = host.querySelector(`input[aria-label="${label}"]`);
    field.value = value;
    fire(field, 'input');
    await sleep(20);
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    return field;
  };
  try {
    await openOwnerSlot(host);
    calls.length = 0;
    const wa = await type('WhatsApp number', 'abc');
    assert.ok(contains(host, 'Enter the WhatsApp number with its country code'));
    assert.ok(contains(host, 'You have no address here yet'), 'a word counted as an address');
    assert.equal(fieldValue(wa), 'abc');
    wa.value = '';
    fire(wa, 'input');
    const tg = await type('Telegram user id', '@someone');
    assert.ok(contains(host, 'A Telegram user id is digits only'));
    assert.equal(fieldValue(tg), '@someone');
    assert.equal(calls.filter((c) => c.method === 'POST').length, 0);
  } finally { unmount(host); }
});

test('saving the blank owner with nothing typed sends no request and shows the sentence', async () => {
  const host = await mount(pageRoutes({ people: [person()], groups: [], coverage: coverage() }));
  try {
    await openOwnerSlot(host);
    calls.length = 0;
    fire(byText(host, 'button', 'Save'), 'click');
    await sleep(30);
    assert.equal(calls.filter((c) => c.method === 'POST').length, 0);
    assert.ok(contains(host, 'Enter your WhatsApp number or your Telegram user id.'));
  } finally { unmount(host); }
});

test('a guest Policy list has no Owner and the page still opens on Answering', async () => {
  const host = await mount(pageRoutes({ people: [person({ policy: 'guest', status: 'guest' })], groups: [], coverage: coverage() }, [record({ policy: 'guest' })]));
  try {
    await openPerson(host);
    const titles = [...host.querySelectorAll('h3')].map((h) => h.textContent);
    assert.equal(titles[0], 'Answering');
    const picker = host.querySelector('select[aria-label="Policy"]');
    const labels = (picker._slim?.data || []).map((o) => o.text);
    assert.ok(!labels.some((l) => l.startsWith('Owner')));
  } finally { unmount(host); }
});

test('while the first directory read runs the owner slot is a skeleton', async () => {
  const routes = pageRoutes({ people: [person()], groups: [], coverage: coverage() });
  const base = routes['GET /api/contacts/directory'];
  routes['GET /api/contacts/directory'] = (call) => sleep(120).then(() => base(call));
  const host = await mount(routes);
  try {
    assert.ok(host.querySelector('.skeleton.h-20'), 'no skeleton on first load');
    assert.ok(!ownerSlot(host));
    await sleep(160);
    assert.ok(ownerSlot(host));
  } finally { unmount(host); }
});

test('when the directory read fails there is no owner slot until Retry succeeds', async () => {
  const ok = pageRoutes({ people: [person()], groups: [], coverage: coverage() });
  const host = await mount({ ...ok, 'GET /api/contacts/directory': [500, { code: 'internal', detail: 'boom' }] });
  try {
    await sleep(40);
    assert.ok(!ownerSlot(host));
    assert.ok(contains(host, 'Could not load the directory'));
    mockApi(ok);
    const retry = [...host.querySelectorAll('button')].find((b) => /Retry/.test(b.textContent));
    retry.click();
    await sleep(60);
    assert.ok(ownerSlot(host));
  } finally { unmount(host); }
});

test('a failed refresh keeps the owner slot that was already read', async () => {
  const ok = pageRoutes({ people: [person()], groups: [], coverage: coverage() });
  const host = await mount(ok);
  await sleep(40);
  unmount(host);
  mockApi({ ...ok, 'GET /api/contacts/directory': [500, { code: 'internal', detail: 'boom' }] });
  const back = doc.createElement('div');
  doc.body.appendChild(back);
  render(html`<${Contacts} />`, back);
  try {
    await sleep(60);
    assert.ok(contains(back, 'Couldn’t refresh'), 'the refresh did not fail');
    assert.ok(ownerSlot(back), 'the slot went away with the failed refresh');
  } finally { unmount(back); }
});

test('leaving People and returning shows the owner slot from the snapshot with search restored', async () => {
  const host = await mount(pageRoutes({ people: [person()], groups: [], coverage: coverage() }));
  try {
    await sleep(40);
    assert.ok(ownerSlot(host));
    const search = host.querySelector('input[aria-label="Search people"]');
    search.value = 'Ana';
    fire(search, 'input');
    await sleep(320);
  } finally { unmount(host); }
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${Contacts} />`, host2);
  await sleep(10);
  assert.ok(ownerSlot(host2), 'the slot did not restore from snapshot');
  assert.equal(fieldValue(host2.querySelector('input[aria-label="Search people"]')), 'Ana');
  unmount(host2);
});

test('removing the only WhatsApp chip shows the WhatsApp field again', async () => {
  const owner = person({
    key: 'contact:c_owner', contactId: 'c_owner', name: 'Owner', policy: 'owner', status: 'owner',
    identities: [{ channel: 'whatsapp', externalId: '628123456789@s.whatsapp.net' }, { channel: 'telegram', externalId: '520213916' }],
    channels: ['whatsapp', 'telegram'],
  });
  const rec = record({ id: 'c_owner', name: 'Owner', policy: 'owner', identities: owner.identities });
  const host = await mount(pageRoutes({ people: [owner], groups: [], coverage: coverage() }, [rec]));
  try {
    await openOwnerSlot(host);
    const chip = host.querySelector('button[aria-label="Remove 628123456789@s.whatsapp.net"]');
    chip.click();
    await sleep(20);
    assert.ok(host.querySelector('input[aria-label="WhatsApp number"]'));
  } finally { unmount(host); }
});

test('the owner effect sentence warns without an address and clears when a number is typed', async () => {
  const entry = blankOwner();
  assert.ok(effectSentence('person', entry, { ...entry, policy: 'owner', recorded: false, typed: {} }).includes('no address here yet'));
  assert.ok(effectSentence('person', entry, { ...entry, policy: 'owner', recorded: false, typed: { whatsapp: '6281' }, identities: [] }).includes('This is you'));
});
