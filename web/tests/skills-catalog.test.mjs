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
const groupChip = (label) => [...doc.querySelectorAll('button[aria-pressed]')].find((el) => el.textContent.includes(label));

const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-changes': { data: [] },
  ...table,
});

let host;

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

  // The catalog is 50 pages deep; the page asked for at most the head and
  // one edge-triggered next page — never the whole collection up front.
  assert.ok(listCalls().length <= 2, `the catalog fetched ${listCalls().length} pages up front`);
  for (const c of listCalls()) assert.ok(c.url.includes('limit=100'), 'the page did not ask for the contract window');
});

test('S2 paging forward asks each offset once and never refetches the head', async () => {
  const rows = fixtureRows(250, (i) => skill({ name: `page-skill-${String(i).padStart(3, '0')}` }));
  skillsApi({ 'GET /api/skills': serveCatalog(rows) });
  mount();
  await until(() => headerButton('Learned'), 'the learned header did not render');
  headerButton('Learned').click();
  await until(() => rowOf('page-skill-000'), 'page one did not mount');

  // While the group is folded the list is one header, which already sits
  // at the window's end — the edge read pulls page two on its own. Let it
  // land, then walk to the end for page three.
  await until(() => listCalls().length === 2, 'the edge page was not asked for');
  await sleep(50);
  await scrollToEnd();
  await until(() => listCalls().length === 3, 'page three was not asked for');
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

test('S5 a group chip sends group= once, and a second click clears it', async () => {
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
  groupChip('Learned · 2').click();
  await until(() => groupReads().length === 1, 'the chip did not ask the server for the group');
  await sleep(30);
  assert.equal(groupReads().length, 1, 'the chip sent more than one group read');
  assert.ok(groupReads()[0].url.includes('group=learned'), 'the chip sent the wrong group');
  await until(() => !rowOf('o-one') && !rowOf('b-one') && rowOf('l-one'), 'the group filter did not narrow the page');

  groupChip('Learned · 2').click();
  await until(() => rowOf('o-one') && rowOf('b-one'), 'the second click did not clear the group');
  assert.equal(groupReads().length, 1, 'clearing the chip sent another group read');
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

  groupChip('Learned · 1').click();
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
