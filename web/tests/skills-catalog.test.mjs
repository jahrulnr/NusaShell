// The Skills catalog's paged contract: the server owns the search, the
// group filter, the order, and the counts; the page fetches one window at
// a time, folds groups past twenty, windows the rows, and reads the
// digest from the detail — never from a list row. Nothing here is a live
// server.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { fixtureRows, flushPagedCache, mountedRowCount } from './growth.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';

installDOM();

const SKILL_GROUP = { nusashell: 'learned', global: 'owner', workspace: 'owner', builtin: 'builtin', plugin: 'plugin' };
const skill = (over = {}) => {
  const source = over.source ?? 'nusashell';
  return {
    name: 'release-notes',
    description: 'Use when writing release notes',
    source,
    group: SKILL_GROUP[source] || source,
    path: '/data/skills/release-notes/SKILL.md',
    level: 'agent',
    tracked: true,
    changed: false,
    changedCause: '',
    ...over,
  };
};

const page = (items, extra = {}) => {
  const counts = {};
  for (const row of items) {
    const g = row.group || 'learned';
    counts[g] = (counts[g] || 0) + 1;
  }
  return {
    data: items,
    total: extra.total ?? items.length,
    catalog: extra.catalog ?? items.length,
    counts: extra.counts ?? counts,
    offset: extra.offset ?? 0,
    limit: extra.limit ?? 100,
    diagnostics: extra.diagnostics ?? [],
    ...(extra.budget !== undefined ? { budget: extra.budget } : {}),
    ...(extra.userSkills !== undefined ? { userSkills: extra.userSkills } : {}),
    ...(extra.review !== undefined ? { review: extra.review } : {}),
    ...(extra.reset !== undefined ? { reset: extra.reset } : {}),
  };
};

const detail = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  group: 'learned',
  digest: 'd1',
  level: 'agent',
  command: false,
  body: '',
  frontmatter: [],
  tree: [],
  truncated: false,
  ...over,
});

// serveCatalog answers GET /api/skills the way the server does: q is a
// case-insensitive substring over name, description, and path; group is a
// comma-separated display-group filter; the page is group-rank then name
// order; total counts the q+group matches, catalog the unfiltered rows,
// and counts the per-group breakdown over the q matches ignoring group.
const GROUP_RANK = { learned: 0, owner: 1, builtin: 2, plugin: 3 };
const serveCatalog = (rows) => (call) => {
  const url = new URL(call.url, 'http://local');
  const q = (url.searchParams.get('q') || '').trim().toLowerCase();
  const groups = (url.searchParams.get('group') || '').split(',').map((g) => g.trim()).filter(Boolean);
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 100);
  const matched = rows.filter((r) => !q || [r.name, r.description, r.path].some((v) => String(v ?? '').toLowerCase().includes(q)));
  const counts = {};
  for (const r of matched) counts[r.group] = (counts[r.group] || 0) + 1;
  const sorted = [...matched].sort((a, b) => (GROUP_RANK[a.group] ?? 9) - (GROUP_RANK[b.group] ?? 9) || String(a.name).localeCompare(String(b.name)));
  const filtered = groups.length ? sorted.filter((r) => groups.includes(r.group)) : sorted;
  return page(filtered.slice(offset, offset + limit), { total: filtered.length, catalog: rows.length, counts, offset, limit });
};

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const dialogButton = (text) => [...doc.querySelectorAll('dialog')].filter((d) => d.open)
  .flatMap((d) => [...d.querySelectorAll('button')]).find((el) => el.textContent.trim() === text);
const submitMove = () => doc.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
const rowOf = (name) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === name);
const headerButton = (label) => [...doc.querySelectorAll('.windowed-list button[aria-expanded]')]
  .find((el) => el.textContent.includes(label));
const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills?'));
const searchBox = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search skills');
// The overview's controls carry their accessible name in aria-label; the
// shim's selector parser cannot hold a quoted value with spaces, so the
// tests find them by attribute value instead of a selector.
const showOnly = (label) => [...doc.querySelectorAll('button[aria-label]')].find((el) => el.getAttribute('aria-label') === `Show only ${label}`);
const showAllGroups = () => [...doc.querySelectorAll('button[aria-label]')].find((el) => el.getAttribute('aria-label') === 'Show all groups');

// The catalog picks its list on the app's 768px shell breakpoint: wide
// mounts the windowed scroller, narrow pages the loaded rows in document
// flow. env.mjs's matchMedia already answers wide; a narrow test swaps in
// this stub before mount, and set() fires 'change' for a mid-test resize.
const viewport = (wide) => {
  const prev = globalThis.matchMedia;
  const listeners = new Set();
  const box = { wide };
  globalThis.matchMedia = (query) => ({
    get matches() { return query === '(min-width: 768px)' ? box.wide : true; },
    media: query,
    addEventListener: (_t, fn) => listeners.add(fn),
    removeEventListener: (_t, fn) => listeners.delete(fn),
    addListener: (fn) => listeners.add(fn),
    removeListener: (fn) => listeners.delete(fn),
  });
  return {
    set(next) {
      box.wide = next;
      for (const fn of [...listeners]) fn({ matches: next });
    },
    restore() { globalThis.matchMedia = prev; },
  };
};

const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-changes': { data: [] },
  ...table,
});

let host;
let vp;

beforeEach(async () => {
  // The paged controller's module-level LRU survives mounts inside this
  // file's process; flush it so no test inherits another's catalog.
  await flushPagedCache();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  proto.onsubmit = null;
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.projects = {
    items: [{ id: 'p1', name: 'NusaShell', folders: ['/w/proj'] }],
    status: 'ready',
    error: null,
  };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'home' };
});

afterEach(() => {
  vp?.restore();
  vp = null;
  if (host) render(null, host);
  host = null;
  state.sidebarOpen = false;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  if (state.confirm) { state.confirm.resolve(false); state.confirm = null; }
  state.route = { view: 'home' };
});

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} /><${ConfirmHost} />`, host);
  return host;
}

const pickSkill = async (name) => {
  await until(() => rowOf(name), `${name} did not render`);
  rowOf(name).querySelector('button').click();
};

// scrollToEnd walks the windowed list to its far edge and back, so the
// edge-triggered onEndReached can fire once per visit.
const scrollToEnd = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
  list.scrollTop = 1e7;
  list.dispatchEvent(new Ev('scroll'));
};

// scrollToTop returns the list to its head. The windowed list's restore
// store is module-level: a test that scrolled to the end leaves that
// offset for the next mount, so a test asserting head rows calls this
// once the catalog has answered.
const scrollToTop = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
};

test('S1 a 5,000-skill catalog mounts a bounded window and never reads it all', async () => {
  const rows = fixtureRows(5000, (i) => skill({
    name: `growth-skill-${String(i).padStart(4, '0')}`,
    path: `/data/skills/growth-skill-${i}/SKILL.md`,
  }));
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => headerButton('Learned'), 'the learned header did not render');

  // The learned count is 5,000 — past the fold — so the group starts
  // closed and only its header mounts.
  const header = headerButton('Learned');
  assert.equal(header.getAttribute('aria-expanded'), 'false');
  assert.equal(mountedRowCount(doc), 1, 'a folded group still mounted its rows');

  header.click();
  await until(() => rowOf('growth-skill-0000'), 'the opened group did not mount its rows');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows for a 5,000-skill catalog`);

  // The catalog is 50 pages deep; a folded tail does not page ahead, so
  // the head read is the only request — never the whole collection.
  assert.equal(listCalls().length, 1, `the catalog fetched ${listCalls().length} pages without a scroll`);
  for (const c of listCalls()) assert.ok(c.url.includes('limit=100'), 'the page did not ask for the contract window');
});

test('S2 paging forward asks each offset once and never refetches the head', async () => {
  const rows = fixtureRows(250, (i) => skill({ name: `page-skill-${String(i).padStart(3, '0')}` }));
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => headerButton('Learned'), 'the learned header did not render');

  // A folded tail does not page ahead on its own: the head read is the
  // only request until the owner opens the group and reaches the end.
  await sleep(30);
  assert.equal(listCalls().length, 1, 'the folded catalog fetched ahead');
  headerButton('Learned').click();
  await until(() => rowOf('page-skill-000'), 'page one did not mount');

  await scrollToEnd();
  await until(() => listCalls().length === 2, 'page two was not asked for');
  await until(() => rowOf('page-skill-199'), 'page two did not mount');
  await scrollToEnd();
  await until(() => listCalls().length === 3, 'page three was not asked for');
  await until(() => rowOf('page-skill-249'), 'page three did not mount');
  await sleep(30);

  const offsets = listCalls().map((c) => new URL(c.url, 'http://x').searchParams.get('offset'));
  assert.deepEqual(offsets, ['0', '100', '200'], 'the page walk was not one pass over the offsets');
});

test('S3 group headers sit exactly where row.group changes, with the server counts', async () => {
  skillsApi({
    'GET /api/skills': serveCatalog([
      skill({ name: 'l-2' }),
      skill({ name: 'l-1' }),
      skill({ name: 'o-1', source: 'global' }),
      skill({ name: 'b-1', source: 'builtin' }),
      skill({ name: 'p-1', source: 'plugin' }),
    ]),
  });
  mount();
  await until(() => rowOf('l-2'), 'the list did not render');
  // S2 left the shared restore store at the far edge; the head keys this
  // test reads sit at index 0, one row past the restored window.
  await scrollToTop();

  // Nine items is one past the shim's mount window, so the head view shows
  // every header and all but the last row; the tail row mounts on scroll.
  const keys = [...doc.querySelectorAll('.windowed-list [data-windowed-row]')].map((el) => el.dataset.key);
  assert.deepEqual(keys, ['/learned', 'l-1', 'l-2', '/owner', 'o-1', '/builtin', 'b-1', '/plugin']);
  const headerEl = (key) => [...doc.querySelectorAll('.windowed-list [data-windowed-row]')].find((w) => w.dataset.key === key);
  for (const [key, label, n] of [['/learned', 'Learned', '2'], ['/owner', 'Owner', '1'], ['/builtin', 'Built in', '1'], ['/plugin', 'Plugin', '1']]) {
    assert.ok(headerEl(key).textContent.includes(label), `${key} lost its label`);
    assert.ok(headerEl(key).textContent.includes(n), `${key} did not carry the server count ${n}`);
  }
  await scrollToEnd();
  await until(() => rowOf('p-1'), 'the plugin row never mounted');
});

test('S4 a group past twenty starts folded, and its toggle shows the loaded rows', async () => {
  const rows = fixtureRows(25, (i) => skill({ name: `fold-skill-${String(i).padStart(2, '0')}` }));
  rows.push(skill({ name: 'other-note', source: 'global', path: '/g/other-note/SKILL.md' }));
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => rowOf('other-note'), 'the list did not render');
  // S2 and S3 scrolled the shared windowed list to its end; its restore
  // store is module-level, so this mount opened at the far edge. The
  // unfolded learned rows sit at the head — walk back before toggling.
  await scrollToTop();

  assert.equal(rowOf('fold-skill-00'), undefined, 'a folded group mounted its rows anyway');
  assert.equal(headerButton('Learned').getAttribute('aria-expanded'), 'false');
  assert.equal(headerButton('Owner').getAttribute('aria-expanded'), 'true', 'a group under the fold started closed');

  headerButton('Learned').click();
  await until(() => rowOf('fold-skill-00'), 'the toggle did not mount the loaded rows');
  assert.equal(headerButton('Learned').getAttribute('aria-expanded'), 'true');
  assert.ok(mountedRowCount(doc) <= 40, 'the opened group mounted more than a window');
});

test('S5 a group overview entry sends group= once, and Show all groups clears it', async () => {
  skillsApi({
    'GET /api/skills': serveCatalog([
      skill({ name: 'l-one' }),
      skill({ name: 'l-two' }),
      skill({ name: 'o-one', source: 'global', path: '/g/o-one/SKILL.md' }),
      skill({ name: 'b-one', source: 'builtin', path: '/b/b-one/SKILL.md' }),
    ]),
  });
  mount();
  await until(() => rowOf('o-one') && rowOf('b-one'), 'the list did not render');

  const groupReads = () => listCalls().filter((c) => c.url.includes('group='));
  showOnly('Learned').click();
  await until(() => groupReads().length === 1, 'the overview did not ask the server for the group');
  await sleep(30);
  assert.equal(groupReads().length, 1, 'the overview sent more than one group read');
  assert.ok(groupReads()[0].url.includes('group=learned'), 'the overview sent the wrong group');
  await until(() => !rowOf('o-one') && !rowOf('b-one') && rowOf('l-one'), 'the group filter did not narrow the page');
  assert.ok(showAllGroups(), 'the active group did not offer Show all groups');

  showAllGroups().click();
  await until(() => rowOf('o-one') && rowOf('b-one'), 'Show all groups did not clear the group');
  assert.equal(groupReads().length, 1, 'clearing the group sent another group read');
});

test('S6 a burst of keystrokes is one debounced read carrying the last value', async () => {
  skillsApi({ 'GET /api/skills': serveCatalog([skill({ name: 'alpha' }), skill({ name: 'alpine' })]) });
  mount();
  await until(() => rowOf('alpha'), 'the list did not render');

  const qReads = () => calls.filter((c) => c.method === 'GET' && /[?&]q=/.test(c.url));
  for (const v of ['al', 'alp', 'alpha']) {
    searchBox().value = v;
    searchBox().dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(30);
  }
  await until(() => qReads().length === 1, 'the debounce did not collapse the burst');
  assert.ok(qReads()[0].url.includes('q=alpha'), 'the read did not carry the last value');
  await sleep(250);
  assert.equal(qReads().length, 1, 'a second read fired after the burst settled');
});

test('the search debounce does not fire after the page unmounts', async () => {
  skillsApi({ 'GET /api/skills': serveCatalog([skill({ name: 'alpha' }), skill({ name: 'alpine' })]) });
  mount();
  await until(() => rowOf('alpha'), 'the list did not render');

  searchBox().value = 'alp';
  searchBox().dispatchEvent(new Ev('input', { bubbles: true }));
  render(null, host);
  host = null;
  await sleep(300);
  assert.equal(calls.filter((c) => c.method === 'GET' && /[?&]q=alp/.test(c.url)).length, 0, 'the debounce fired after unmount');
});

test('S7 move and delete send the detail digest, never a digest off a list row', async () => {
  // The row deliberately carries a digest field the contract says it does
  // not have; if the page read it, the witness would be 'row-digest'.
  skillsApi({
    'GET /api/skills/release-notes': { data: detail({ digest: 'detail-digest' }) },
    'GET /api/skills': serveCatalog([skill({ digest: 'row-digest' })]),
    'POST /api/skills/': [204, null],
    'DELETE /api/skills/': [204, null],
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('input[value="user"]'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  await until(() => calls.some((c) => c.method === 'POST'), 'no move was sent');
  assert.deepEqual(calls.find((c) => c.method === 'POST').body, { level: 'user', digest: 'detail-digest' });

  // The move's catalog reload clears the rows until its page lands; the
  // detail re-read that follows is the settle point — clicking Delete in
  // the loading window would hit a button the reload is about to unmount.
  const detailReads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/skills/release-notes').length;
  await until(() => detailReads() === 2, 'the detail did not re-read after the move');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Delete'), 'the delete confirm did not open');
  dialogButton('Delete').click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url.startsWith('/api/skills/')), 'no delete was sent');
  assert.deepEqual(calls.find((c) => c.method === 'DELETE' && c.url.startsWith('/api/skills/')).body, { digest: 'detail-digest' });
});

test('S8 a detail 404 falls the selection back to the first loaded row', async () => {
  skillsApi({
    'GET /api/skills/zed-skill': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/skills/alpha-skill': { data: detail({ name: 'alpha-skill' }) },
    'GET /api/skills': serveCatalog([
      skill({ name: 'alpha-skill' }),
      skill({ name: 'mid-skill' }),
      skill({ name: 'zed-skill' }),
    ]),
  });
  mount();
  await until(() => rowOf('zed-skill'), 'the list did not render');
  rowOf('zed-skill').querySelector('button').click();
  await until(() => doc.body.textContent.includes('This skill is no longer in the list.'), 'the gone notice did not render');
  await until(() => doc.querySelector('.skills-detail')?.textContent.includes('alpha-skill'), 'the fallback was not the first loaded row');
  assert.equal(doc.querySelector('.skills-detail')?.textContent.includes('mid-skill'), false, 'the fallback picked the next row instead of the first');
});

test('S9 the zero-result state offers Clear, which clears the query and the group', async () => {
  skillsApi({
    'GET /api/skills': serveCatalog([
      skill({ name: 'l-one' }),
      skill({ name: 'o-one', source: 'global', path: '/g/o-one/SKILL.md' }),
    ]),
  });
  mount();
  await until(() => rowOf('o-one'), 'the list did not render');

  showOnly('Learned').click();
  await until(() => rowOf('l-one') && !rowOf('o-one'), 'the group filter did not apply');
  searchBox().value = 'zzz-nothing';
  searchBox().dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => doc.body.textContent.includes('No skills match'), 'the zero-result state did not render');

  button(doc.body, 'Clear filters').click();
  await until(() => rowOf('l-one') && rowOf('o-one'), 'Clear did not restore the unfiltered list');
  const last = listCalls().at(-1);
  assert.equal(/[?&]q=/.test(last.url), false, 'Clear left the query on the request');
  assert.equal(/[?&]group=/.test(last.url), false, 'Clear left the group on the request');
});

test('S10 a failed first read offers Retry, which reads the first page again', async () => {
  let fail = true;
  const serve = serveCatalog([skill()]);
  skillsApi({
    'GET /api/skills': (call) => (fail ? [500, { code: 'internal', detail: 'the catalog could not be read' }] : serve(call)),
  });
  mount();
  await until(() => doc.body.textContent.includes('Could not load skills') && button(doc.body, 'Retry'), 'the error state did not render');
  assert.equal(doc.body.textContent.includes('the catalog could not be read'), true, 'the server sentence was not shown');

  const before = listCalls().length;
  fail = false;
  button(doc.body, 'Retry').click();
  await until(() => listCalls().length === before + 1, 'Retry did not read the list again');
  await until(() => rowOf('release-notes'), 'the retried page did not render');
});

test('N1 the group overview names every populated group and jumps to one', async () => {
  const rows = [
    ...fixtureRows(5000, (i) => skill({
      name: `growth-skill-${String(i).padStart(4, '0')}`,
      path: `/data/skills/growth-skill-${i}/SKILL.md`,
    })),
    ...fixtureRows(25, (i) => skill({
      name: `own-${String(i).padStart(2, '0')}`,
      source: 'global',
      path: `/g/own-${i}/SKILL.md`,
    })),
    skill({ name: 'bi-one', source: 'builtin', path: '/b/bi-one/SKILL.md' }),
    skill({ name: 'pl-one', source: 'plugin', path: '/p/pl-one/SKILL.md' }),
  ];
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => doc.querySelector('.skills-groups'), 'the group overview did not render');
  assert.ok(doc.body.textContent.includes('Browse by group'), 'the overview lost its heading');

  // Every populated group is named with its server count, in group order.
  const entries = [...doc.querySelectorAll('.skills-groups [data-group]')];
  assert.deepEqual(entries.map((el) => el.dataset.group), ['learned', 'owner', 'builtin', 'plugin']);
  const entry = (key) => entries.find((el) => el.dataset.group === key);
  for (const [key, label, n] of [['learned', 'Learned', '5000'], ['owner', 'Owner', '25'], ['builtin', 'Built in', '1'], ['plugin', 'Plugin', '1']]) {
    assert.ok(entry(key).textContent.includes(label), `${key} lost its label`);
    assert.ok(entry(key).textContent.includes(n), `${key} did not carry the server count ${n}`);
  }

  // The learned group is folded past the fold, so the head page is the
  // only read — a folded tail does not page ahead on its own.
  await sleep(30);
  assert.equal(listCalls().length, 1, 'the folded catalog fetched ahead');
  assert.equal(new URL(listCalls()[0].url, 'http://x').searchParams.get('offset'), '0');

  // Show only Owner asks the server once for that group and shows its
  // rows — the selected group opens even though it is past the fold.
  showOnly('Owner').click();
  const ownerReads = () => listCalls().filter((c) => c.url.includes('group=owner'));
  await until(() => ownerReads().length === 1, 'Show only did not ask the server for the group');
  await sleep(30);
  assert.equal(ownerReads().length, 1, 'Show only sent more than one group read');
  const url = new URL(ownerReads()[0].url, 'http://x');
  assert.equal(url.searchParams.get('offset'), '0');
  await until(() => rowOf('own-00'), 'the owner rows did not mount');
  assert.equal(rowOf('growth-skill-0000'), undefined, 'learned rows stayed under the owner filter');
  assert.equal(headerButton('Owner').getAttribute('aria-expanded'), 'true', 'the selected group stayed folded past twenty');
});

test('N2 a phone-width catalog pages the loaded rows instead of nesting a scroller', async () => {
  vp = viewport(false);
  const rows = fixtureRows(5000, (i) => skill({
    name: `growth-skill-${String(i).padStart(4, '0')}`,
    path: `/data/skills/growth-skill-${i}/SKILL.md`,
  }));
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => doc.querySelector('.skills-narrow-list'), 'the narrow list did not render');
  assert.equal(doc.querySelector('.windowed-list'), null, 'the windowed scroller mounted on a phone');

  const narrowRows = () => [...doc.querySelectorAll('.skills-narrow-list [data-catalog-row]')];
  const pageLabel = () => (doc.body.textContent.match(/Page \d+/) || [])[0];
  const groupReads = () => listCalls().filter((c) => c.url.includes('group=learned'));
  const learnedOffsets = () => groupReads().map((c) => new URL(c.url, 'http://x').searchParams.get('offset'));

  // The folded learned group offers no rows to page: Next stays disabled
  // and nothing fetches ahead.
  assert.equal(narrowRows().length, 0, 'a folded group mounted its rows on a phone');
  assert.equal(button(doc.body, 'Next').hasAttribute('disabled'), true, 'Next stayed live at a folded tail');
  await sleep(30);
  assert.equal(listCalls().length, 1, 'the folded catalog fetched ahead');

  // Show only Learned opens the selected group past the fold; the first
  // slice holds at most twenty rows.
  showOnly('Learned').click();
  await until(() => narrowRows().length > 0, 'the learned rows did not mount');
  await until(() => groupReads().length === 1, 'Show only did not ask the server');
  assert.ok(narrowRows().length <= 20, `the first slice mounted ${narrowRows().length} rows`);
  assert.equal(pageLabel(), 'Page 1');

  // Slices inside the loaded page never fetch, and the page change moves
  // keyboard focus to the top of the list.
  const first = narrowRows()[0].getAttribute('data-catalog-row');
  button(doc.body, 'Next').click();
  await until(() => pageLabel() === 'Page 2', 'Next did not advance the slice');
  await until(() => doc.activeElement === doc.querySelector('.skills-narrow-list'), 'the page change did not focus the list top');
  assert.notEqual(narrowRows()[0].getAttribute('data-catalog-row'), first, 'Next showed the same rows');
  assert.ok(narrowRows().length <= 20, `a slice mounted ${narrowRows().length} rows`);
  await sleep(20);
  assert.equal(groupReads().length, 1, 'an inner slice fetched ahead');

  // Previous never refetches.
  const before = listCalls().length;
  button(doc.body, 'Previous').click();
  await until(() => pageLabel() === 'Page 1', 'Previous did not return');
  await sleep(20);
  assert.equal(listCalls().length, before, 'Previous fetched');

  // Walk to the last loaded slice: the inner pages cost no read, and the
  // Next there asks for offset 100 exactly once.
  for (let want = 2; want <= 6; want++) {
    button(doc.body, 'Next').click();
    await until(() => pageLabel() === `Page ${want}`, `Page ${want} did not render`);
  }
  await sleep(20);
  assert.deepEqual(learnedOffsets(), ['0'], 'paging inside the loaded page fetched ahead');
  button(doc.body, 'Next').click();
  await until(() => pageLabel() === 'Page 7', 'the deep Next did not fetch and advance');
  await until(() => learnedOffsets().length === 2, 'offset 100 was not asked for once');
  assert.deepEqual(learnedOffsets(), ['0', '100'], 'the deep read was not the next offset');
  await sleep(20);
  assert.equal(learnedOffsets().length, 2, 'the deep page fetched more than once');

  // Previous still does not fetch after the deep read.
  const settled = listCalls().length;
  button(doc.body, 'Previous').click();
  await until(() => pageLabel() === 'Page 6', 'Previous did not step back');
  await sleep(20);
  assert.equal(listCalls().length, settled, 'Previous fetched after the deep read');

  // A resize keeps the slice: wide mounts the windowed list, narrow again
  // returns the same page of the same rows.
  vp.set(true);
  await until(() => doc.querySelector('.windowed-list'), 'the wide list did not mount on resize');
  assert.equal(doc.querySelector('.skills-narrow-list'), null);
  vp.set(false);
  await until(() => doc.querySelector('.skills-narrow-list'), 'the narrow list did not return');
  assert.equal(pageLabel(), 'Page 6');
});

test('the browse header shows no count or budget summary lines', async () => {
  const rows = fixtureRows(165, (i) => skill({ name: `bulk-skill-${String(i).padStart(3, '0')}` }));
  skillsApi({
    'GET /api/skills': () => page(rows, { budget: { limit: 32768, used: 12160, remaining: 20608 }, userSkills: 121 }),
  });
  mount();
  await until(() => headerButton('Learned'), 'the learned group header did not render');
  headerButton('Learned').click();
  await until(() => rowOf('bulk-skill-000'), 'the first skill row did not mount');

  const body = doc.body.textContent;
  assert.equal(body.includes('165 skills'), false, 'the skill count rendered');
  assert.equal(body.includes('Learned skills:'), false, 'the budget line rendered');
  assert.equal(body.includes('not counted against the budget'), false, 'the not-counted line rendered');
  assert.ok(searchBox(), 'the search box did not render');
  assert.ok(rowOf('bulk-skill-000'), 'the first skill row did not render');
});
