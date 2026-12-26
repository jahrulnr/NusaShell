// #439 chapter C: the Contacts page follows contact/setting notices — quiet,
// in-place re-reads with no skeleton, kept drafts whose save still carries
// the updatedAt the editor opened with, a deep list whose tail and cursor
// survive a head refresh, and reads that never pile up.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Contacts, resetDrafts, resetContactsSnapshot } = await import('../components/contacts.js');
const { resourceChanged } = await import('../lib/freshness.js');

const until = async (ok, message, ms = 3500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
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
  id: 'c_ana', name: 'Ana', notes: '', brief: '', model: {}, policy: 'trusted', enabled: true,
  accessOverride: {}, identities: [{ channel: 'telegram', externalId: '42' }],
  createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const coverage = () => [
  { channel: 'telegram', connected: false, people: 'seen_only', groups: 'seen_only', strangerRule: 'refuse' },
  { channel: 'whatsapp', connected: true, people: 'address_book', groups: 'joined', strangerRule: 'refuse' },
];
const policies = () => ({ items: [
  { id: 'owner', builtIn: true, rules: { folders: ['*'], runtimes: ['harness', 'agent', 'studio'] } },
  { id: 'trusted', builtIn: true, rules: { runtimes: ['harness', 'agent'], guard: { input: false, tool: false, reply: false } } },
  { id: 'guest', builtIn: true, rules: { runtimes: ['harness'] } },
  { id: 'blocked', builtIn: true, rules: {} },
] });

// pageRoutes is the whole page's API for one directory: the entry path
// precedes the page path so the prefix match lands on it, and each record
// gets its own GET /api/contacts/{id} route before the bare list path.
const pageRoutes = (dir, records = [], groups = []) => {
  const routes = {
    'GET /api/contacts/directory/entry': (call) => {
      const key = new URL(call.url, 'http://localhost').searchParams.get('key');
      const entry = [...(dir.people || []), ...(dir.groups || [])].find((e) => e.key === key);
      if (!entry) return [404, { code: 'not_found', detail: 'no such entry' }];
      return { entry, duplicates: [], coverage: dir.coverage || coverage() };
    },
    'GET /api/contacts/directory': (call) => {
      const url = new URL(call.url, 'http://localhost');
      const kind = url.searchParams.get('kind') || 'person';
      const src = (kind === 'group' ? dir.groups : dir.people) || [];
      return { items: src, next: '', matched: src.length, counts: { people: (dir.people || []).length, groups: (dir.groups || []).length }, coverage: dir.coverage || coverage() };
    },
    'GET /api/contact-groups': { items: groups },
    'GET /api/access-policies': policies(),
    'GET /api/settings': { models: {} },
    'GET /api/contact-rules/whatsapp': { channel: 'whatsapp', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/contact-rules/telegram': { channel: 'telegram', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/agents': { data: [] },
    'GET /api/providers': { data: [] },
  };
  for (const r of records) routes[`GET /api/contacts/${r.id}`] = r;
  routes['GET /api/contacts'] = { items: records, page: { offset: 0, limit: 50, total: records.length, hasMore: false } };
  return routes;
};

let host = null;
const mount = async (routes) => {
  mockApi(routes);
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Contacts} />`, host);
  await sleep(40);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

beforeEach(() => {
  doc.body.textContent = '';
  calls.length = 0;
  resetDrafts();
  resetContactsSnapshot();
  try { globalThis.navigator = { clipboard: { writeText: async () => {} } }; } catch { /* the shim owns navigator */ }
  Object.assign(globalThis.navigator || {}, { clipboard: { writeText: async () => {} } });
});

const dirCalls = (kind = 'person') => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/contacts/directory?')
  && new URL(c.url, 'http://localhost').searchParams.get('kind') === kind);
const recordCalls = (cid = 'c_ana') => calls.filter((c) => c.method === 'GET' && c.url === `/api/contacts/${cid}`);

// openPerson clicks the row the way the owner does and waits for the
// record-fed form — the detail's own entry read lands first, the record
// read fills the fields after it.
const openPerson = async (h, name = 'Ana') => {
  const row = [...h.querySelectorAll('button')].find((b) => b.getAttribute('class')?.includes('w-full text-left') && b.textContent.includes(name));
  assert.ok(row, `the ${name} row never rendered`);
  row.click();
  await until(() => h.querySelector('input[aria-label="Name"]'), 'the person form never opened', 4000);
};

// ---- the list follows a notice in place ----

test('a contact notice re-reads the list in place; the other kind waits stale', async () => {
  const dir = {
    people: [person(), person({ key: 'contact:c_bob', contactId: 'c_bob', name: 'Bob', identities: [{ channel: 'telegram', externalId: '43' }] })],
    groups: [group()],
    coverage: coverage(),
  };
  const h = await mount(pageRoutes(dir, [record(), record({ id: 'c_bob', name: 'Bob' })], [group()]));
  try {
    await until(() => h.textContent.includes('Ana') && h.textContent.includes('Bob'), 'the people never rendered');
    const before = dirCalls().length;
    dir.people[0] = { ...dir.people[0], name: 'Ana Maria' };
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => dirCalls().length > before && h.textContent.includes('Ana Maria'), 'the notice never re-read the list', 4000);
    await sleep(30);
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');
    // The hidden kind was only marked stale: its tab fetches on showing.
    const groupCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/contacts/directory?')
      && new URL(c.url, 'http://localhost').searchParams.get('kind') === 'group').length;
    const groupsBefore = groupCalls();
    const tab = [...h.querySelectorAll('[role="tab"]')].find((el) => el.textContent.includes('Groups'));
    assert.ok(tab, 'the Groups tab never rendered');
    fire(tab, 'click');
    await until(() => groupCalls() > groupsBefore, 'the stale groups kind never re-read on its tab', 4000);
    await until(() => h.textContent.includes('Kopi Pagi'), 'the group row never rendered', 4000);
  } finally { unmount(); }
});

test('a failed quiet read keeps the rows and shows no error', async () => {
  let fail = false;
  const dir = { people: [person()], groups: [], coverage: coverage() };
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/contacts/directory'] = () => fail
    ? [500, { code: 'x', detail: 'directory down' }]
    : { items: dir.people, next: '', matched: 1, counts: { people: 1, groups: 0 }, coverage: coverage() };
  const h = await mount(routes);
  try {
    await until(() => h.textContent.includes('Ana'), 'the people never rendered');
    fail = true;
    const before = dirCalls().length;
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => dirCalls().length > before, 'the failed read never left', 4000);
    await sleep(50);
    assert.ok(h.textContent.includes('Ana'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load the directory'), 'the failed quiet read surfaced an error');
    assert.ok(!h.querySelector('.skeleton'));
  } finally { unmount(); }
});

// ---- a deep list keeps its tail and its cursor ----

// deepPerson rows page by key cursor: next is the last row's key, so a
// head refresh that keeps the tail cursor still continues correctly after
// rows ahead of it change. box.people is the live server side — a test
// reassigns it to land a remote edit.
const deepPerson = (i) => person({
  key: `contact:p${i}`, contactId: `p${i}`, name: `Person ${i}`,
  identities: [{ channel: 'telegram', externalId: String(1000 + i) }],
});
const deepRoutes = (box) => ({
  'GET /api/contacts/directory': (call) => {
    const url = new URL(call.url, 'http://localhost');
    if (url.searchParams.get('kind') === 'group') return { items: [], next: '', matched: 0, counts: { people: box.people.length, groups: 0 }, coverage: coverage() };
    const cursor = url.searchParams.get('cursor') || '';
    const limit = Number(url.searchParams.get('limit')) || 50;
    const from = cursor ? box.people.findIndex((e) => e.key === cursor) + 1 : 0;
    const items = box.people.slice(from, from + limit);
    return { items, next: items.length ? items[items.length - 1].key : '', matched: box.people.length, counts: { people: box.people.length, groups: 0 }, coverage: coverage() };
  },
  'GET /api/contact-groups': { items: [] },
  'GET /api/access-policies': policies(),
  'GET /api/settings': { models: {} },
  'GET /api/contact-rules/whatsapp': { channel: 'whatsapp', unknownSender: 'refuse', intake: 'queue' },
  'GET /api/contact-rules/telegram': { channel: 'telegram', unknownSender: 'refuse', intake: 'queue' },
  'GET /api/agents': { data: [] },
  'GET /api/providers': { data: [] },
  'GET /api/contacts': { items: [], page: { offset: 0, limit: 50, total: 0, hasMore: false } },
});
const moreButton = (root) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Load more');

test('a notice over a deep list replaces the head and keeps the tail and its cursor', async () => {
  const box = { people: Array.from({ length: 300 }, (_, i) => deepPerson(i)) };
  const h = await mount(deepRoutes(box));
  try {
    await until(() => h.textContent.includes('Person 0'), 'the first page never rendered');
    // Load four more pages: 250 rows held, cursor at Person 249.
    for (let i = 0; i < 4; i++) {
      fire(moreButton(h), 'click');
      await until(() => h.textContent.includes(`Person ${50 * (i + 2) - 1}`), `page ${i + 2} never landed`);
    }
    await until(() => h.textContent.includes('Person 249'), 'the fifth page never landed');
    assert.ok(!h.textContent.includes('Person 250'), 'a row past the held pages rendered early');
    // The server renames a head row and deletes one inside the head range.
    box.people = box.people.map((e, i) => (i === 0 ? { ...e, name: 'Person Zero Renamed' } : i === 150 ? null : e)).filter(Boolean);
    const before = dirCalls().length;
    resourceChanged({ kind: 'contact', id: 'p0' });
    await until(() => dirCalls().length > before && h.textContent.includes('Person Zero Renamed'), 'the notice never re-read the head', 4000);
    await sleep(40);
    assert.ok(h.textContent.includes('Person 249'), 'the held tail was dropped by the head refresh');
    assert.ok(!h.textContent.includes('Person 150'), 'the deleted head row stayed');
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');
    // The tail's cursor still continues the list: Load more asks after
    // Person 249, not after the fresh page's last row.
    const cursors = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/contacts/directory?')
      && new URL(c.url, 'http://localhost').searchParams.get('cursor'));
    const had = cursors().length;
    fire(moreButton(h), 'click');
    await until(() => h.textContent.includes('Person 299'), 'the tail page never landed', 4000);
    const last = cursors().at(-1);
    assert.equal(new URL(last.url, 'http://localhost').searchParams.get('cursor'), 'contact:p249',
      'the tail cursor was not kept');
    assert.ok(h.textContent.includes('Person 298'), 'rows past the cursor never appended');
    assert.equal(cursors().length, had + 1, 'load more fetched more than one page');
  } finally { unmount(); }
});

// ---- an open detail keeps its record and its draft ----

test('an open detail re-reads quietly: the old record stays until the fresh one lands', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  let rec = record();
  const gates = [];
  let reads = 0;
  const routes = pageRoutes(dir, [record()]);
  // The first record read answers at once; notice-driven re-reads queue on
  // gates the test releases, so the held record is observable mid-flight.
  routes['GET /api/contacts/c_ana'] = () => {
    reads += 1;
    if (reads === 1) return rec;
    return new Promise((resolve) => gates.push(() => resolve(rec)));
  };
  const h = await mount(routes);
  try {
    await openPerson(h);
    // The remote save lands: new updatedAt and a new name on the record.
    rec = record({ name: 'Ana Remote', updatedAt: '2026-12-02T09:00:00Z' });
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => reads > 1, 'the quiet record re-read never left', 4000);
    await sleep(60);
    assert.ok(h.querySelector('textarea[aria-label="Notes"]'), 'the detail flashed its spinner over the held record');
    assert.ok(!h.textContent.includes('Loading…'), 'a loading line showed over the held record');
    gates.splice(0).forEach((g) => g());
    await until(() => fieldValue(h.querySelector('input[aria-label="Name"]')) === 'Ana Remote', 'the fresh record never landed', 4000);
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed after the fresh record landed');
  } finally { unmount(); }
});

test('a draft survives a remote save, and the save still sends the opened updatedAt', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  let rec = record();
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/contacts/c_ana'] = () => rec;
  routes['PATCH /api/contacts/c_ana'] = { id: 'c_ana' };
  const h = await mount(routes);
  try {
    await openPerson(h);
    const notes = h.querySelector('textarea[aria-label="Notes"]');
    notes.value = 'typed before the remote save';
    fire(notes, 'input');
    await sleep(30);
    // The remote save lands while the draft sits: new stamp, new name.
    const before = recordCalls().length;
    rec = record({ name: 'Ana Remote', notes: 'server notes', updatedAt: '2026-12-02T09:00:00Z' });
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => recordCalls().length > before, 'the fresh record never landed', 4000);
    await sleep(40);
    assert.equal(fieldValue(h.querySelector('textarea[aria-label="Notes"]')), 'typed before the remote save', 'the notice wiped the draft');
    assert.equal(fieldValue(h.querySelector('input[aria-label="Name"]')), 'Ana', 'the refreshed record name leaked into the draft');
    // Save must carry the stamp the editor OPENED with — the remote
    // change answers 409, never a silent overwrite.
    const save = byText(h, 'button', 'Save');
    assert.ok(save, 'the save bar never offered Save');
    fire(save, 'click');
    await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/contacts/c_ana'), 'the save never left', 4000);
    const patch = calls.find((c) => c.method === 'PATCH' && c.url === '/api/contacts/c_ana');
    assert.equal(patch.body.expectUpdatedAt, '2026-12-01T09:00:00Z',
      'the save sent the refreshed stamp — the remote change would overwrite silently');
    assert.equal(patch.body.notes, 'typed before the remote save');
  } finally { unmount(); }
});

// ---- Reload latest rebases the draft onto the fresh record ----

test('Reload latest after a 409 keeps the owner’s field, takes the rest, and re-stamps', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  let rec = record();
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/contacts/c_ana'] = () => rec;
  let patches = 0;
  routes['PATCH /api/contacts/c_ana'] = () => {
    patches += 1;
    return patches === 1 ? [409, { code: 'save_conflict', detail: 'changed elsewhere' }] : { id: 'c_ana' };
  };
  const h = await mount(routes);
  try {
    await openPerson(h);
    // The owner edits the name while the record is still the old one —
    // the draft's base freezes to it.
    const nameInput = h.querySelector('input[aria-label="Name"]');
    nameInput.value = 'Owner Name';
    fire(nameInput, 'input');
    await sleep(30);

    // The remote save lands: new stamp, new name, new notes.
    rec = record({ name: 'Ana Remote', notes: 'server notes', updatedAt: '2026-12-02T09:00:00Z' });
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => fieldValue(h.querySelector('textarea[aria-label="Notes"]')) === '', 'the draft did not survive the quiet refresh');

    // Save conflicts on the old stamp; the conflict bar offers Reload latest.
    fire(byText(h, 'button', 'Save'), 'click');
    await until(() => h.textContent.includes('changed somewhere else'), 'the conflict bar never showed', 4000);
    // It sits in the bar that stays on screen, beside the Save that met it.
    assert.ok(byText(h, 'button', 'Reload latest').closest('.sticky')?.contains(byText(h, 'button', 'Save')), 'the conflict is away from the Save bar');
    fire(byText(h, 'button', 'Reload latest'), 'click');

    // The fresh record lands and the draft folds onto it: the name the
    // owner typed stays, the untouched notes adopt the server's, and the
    // conflict clears.
    await until(() => fieldValue(h.querySelector('textarea[aria-label="Notes"]')) === 'server notes',
      'the untouched field never adopted the fresh record', 4000);
    assert.equal(fieldValue(h.querySelector('input[aria-label="Name"]')), 'Owner Name', 'the rebase dropped the owner’s edit');
    await until(() => !h.textContent.includes('changed somewhere else'), 'the conflict bar stayed after the rebase', 4000);

    // The next save stamps the fresh updatedAt and sends only what moved:
    // the name, never the notes folded back to their old value.
    fire(byText(h, 'button', 'Save'), 'click');
    await until(() => patches === 2, 'the second save never left', 4000);
    const patch = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/contacts/c_ana').at(-1);
    assert.equal(patch.body.expectUpdatedAt, '2026-12-02T09:00:00Z', 'the save still carried the pre-reload stamp');
    assert.equal(patch.body.name, 'Owner Name');
    assert.ok(!('notes' in patch.body), `the rebase sent notes back: ${JSON.stringify(patch.body)}`);
  } finally { unmount(); }
});

// ---- record re-reads never pile up either ----

test('a second notice during a record read queues exactly one more read', async () => {
  const dir = { people: [person()], groups: [], coverage: coverage() };
  let rec = record();
  const gates = [];
  let reads = 0;
  const routes = pageRoutes(dir, [record()]);
  routes['GET /api/contacts/c_ana'] = () => {
    reads += 1;
    if (reads === 1) return rec;
    return new Promise((resolve) => gates.push(() => resolve(rec)));
  };
  const h = await mount(routes);
  try {
    await openPerson(h);
    await until(() => reads === 1, 'the first record read never landed');
    // Two remote writes land while the first refresh is still in flight.
    rec = record({ name: 'Ana V2', updatedAt: '2026-12-02T09:00:00Z' });
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await until(() => reads === 2, 'the first refresh read never left', 4000);
    rec = record({ name: 'Ana V3', updatedAt: '2026-12-03T09:00:00Z' });
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await sleep(320);
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await sleep(320);
    assert.equal(reads, 2, 'notices piled up record reads while one was in flight');
    // The running read answers V2; the one queued read must then run and
    // answer V3 — the last write's truth, not a dropped notice.
    gates.splice(0).forEach((g) => g());
    await until(() => reads === 3, 'the queued record read never ran', 4000);
    await sleep(60);
    assert.equal(reads, 3, 'the burst left more than one queued record read');
    gates.splice(0).forEach((g) => g());
    await until(() => fieldValue(h.querySelector('input[aria-label="Name"]')) === 'Ana V3',
      'the last record answer never showed', 4000);
  } finally { unmount(); }
});

// ---- reads never pile up ----

test('a burst of notices leaves at most one running read plus one queued', async () => {
  const people = [person()];
  const gates = [];
  let dirReads = 0;
  const routes = pageRoutes({ people, groups: [], coverage: coverage() }, [record()]);
  routes['GET /api/contacts/directory'] = () => {
    dirReads += 1;
    if (dirReads === 1) return { items: people, next: '', matched: 1, counts: { people: 1, groups: 0 }, coverage: coverage() };
    return new Promise((resolve) => gates.push(() => resolve({ items: people, next: '', matched: 1, counts: { people: 1, groups: 0 }, coverage: coverage() })));
  };
  const h = await mount(routes);
  try {
    await until(() => h.textContent.includes('Ana'), 'the people never rendered');
    // Three notices, each its own flush, while the first refresh is held.
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await sleep(320);
    assert.equal(dirReads, 2, 'the first notice never started a refresh read');
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await sleep(320);
    resourceChanged({ kind: 'contact', id: 'c_ana' });
    await sleep(320);
    assert.equal(dirReads, 2, 'notices piled up reads while one was in flight');
    gates.splice(0).forEach((g) => g());
    await until(() => dirReads === 3, 'the queued refresh never ran', 4000);
    gates.splice(0).forEach((g) => g());
    await sleep(60);
    assert.equal(dirReads, 3, 'the burst left more than one queued read');
  } finally { unmount(); }
});
