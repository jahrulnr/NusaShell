// Settings search (#420): the index answers pages and settings for a query,
// the nav list shows one label per page, and openSetting marks the row a
// result names. The index cases hold the contract; the drift guard fails
// when a page stops showing a label the index still names.
import { fireEvent, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev, parseFragment, Element } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();
mockApi({});

// settings.js pulls in the markdown sanitizer, whose vendor bundle degrades
// in this shim document. The nav list never renders markdown, so a no-op
// hook is enough to load it.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};

const { SECTION_GROUPS, SettingsNav } = await import('../components/settings.js');
const { searchSettings, listedLabels } = await import('../components/settings-index.js');
const { openSetting } = await import('../lib/settings-target.js');
const { FIELDS, NOTIFY_LABELS } = await import('../lib/settings-fields.js');
const { ROLES } = await import('../components/models.js');
const { state, emit } = await import('../lib/store.js');
const { skillsRouteState } = await import('../lib/skills.js');

const PAGES = SECTION_GROUPS.flatMap((g) => g.items);
const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// ---------- the index ----------

test('an empty or blank query finds nothing', () => {
  assert.deepEqual(searchSettings('', PAGES), []);
  assert.deepEqual(searchSettings('   ', PAGES), []);
});

test('a setting answers with its page, tab, and row target', () => {
  const hit = searchSettings('port', PAGES).find((x) => x.title === 'Port');
  assert.ok(hit, 'no Port result');
  assert.equal(hit.kind, 'setting');
  assert.equal(hit.where, 'General › Server');
  assert.equal(hit.href, '#/settings/server');
  assert.deepEqual(hit.target, { text: 'Port', advanced: false });
});

test('an advanced setting says so in its target', () => {
  const hit = searchSettings('stream idle', PAGES).find((x) => x.title === 'Stream idle timeout');
  assert.ok(hit, 'no Stream idle timeout result');
  assert.equal(hit.target.advanced, true);
});

test('a channel setting names its page', () => {
  const hit = searchSettings('read receipts', PAGES).find((x) => x.title === 'Send read receipts');
  assert.ok(hit, 'no Send read receipts result');
  assert.equal(hit.where, 'Channels');
  assert.equal(hit.href, '#/settings/channels');
});

test('words find a setting, and api words find the Providers page itself', () => {
  assert.ok(searchSettings('dark mode', PAGES).some((x) => x.title === 'Theme'), 'Theme not found for "dark mode"');
  const page = searchSettings('api key', PAGES).find((x) => x.title === 'Providers');
  assert.ok(page, 'Providers page not found for "api key"');
  assert.equal(page.kind, 'page');
  assert.equal(page.target, null);
});

test('the page name itself ranks first', () => {
  const [first] = searchSettings('providers', PAGES);
  assert.equal(first.kind, 'page');
  assert.equal(first.title, 'Providers');
});

test('a page this install does not have finds neither page nor its settings', () => {
  const pages = PAGES.filter((p) => p.id !== 'skills' && p.id !== 'pet');
  for (const [query, prefix] of [['learned skills', '#/settings/skills'], ['show the pet', '#/settings/pet']]) {
    for (const hit of searchSettings(query, pages)) {
      assert.equal(hit.href.startsWith(prefix), false, `${query} found ${hit.href}`);
    }
  }
});

test('the memory and skills settings entries deep-link to their tabs', () => {
  const reset = searchSettings('reset memory', PAGES).find((x) => x.title === 'Reset memory');
  assert.equal(reset?.href, '#/settings/memory/settings');
  const mode = searchSettings('learned skills', PAGES).find((x) => x.title === 'Learned skills');
  assert.equal(mode?.href, '#/settings/skills/settings');
});

test('every letter produces a list with unique keys', () => {
  for (let i = 0; i < 26; i += 1) {
    const query = String.fromCharCode(97 + i);
    const keys = searchSettings(query, PAGES).map((x) => x.key);
    assert.equal(new Set(keys).size, keys.length, `duplicate keys for "${query}"`);
  }
});

test('every listed setting is found by its own title', () => {
  const titles = [
    ...FIELDS.flatMap((g) => g.items.map((f) => f.label)),
    ...Object.values(NOTIFY_LABELS).map(([title]) => title),
    ...ROLES.map((r) => r.title),
  ];
  for (const title of titles) {
    assert.ok(
      searchSettings(title, PAGES).some((x) => x.title === title),
      `"${title}" was not found by its own title`,
    );
  }
});

// The index names labels by hand; this fails when a page stops showing one.
const PAGE_FILES = {
  general: ['settings.js'],
  providers: ['settings.js'],
  tools: ['settings.js', 'mcp.js', 'browserprofiles.js'],
  web: ['websearch.js'],
  memory: ['memory.js', '../lib/memory.js'],
  skills: ['skills.js'],
  plugins: ['plugins.js'],
  hooks: ['hooks.js'],
  computer: ['computer.js'],
  llama: ['llama.js', 'llama-runtime.js', '../lib/llama.js'],
  ssh: ['sshmachines.js'],
  docker: ['dockermachines.js', 'dockerhosts.js'],
  channels: ['channels.js'],
  contacts: ['contacts.js'],
  profile: ['settings.js'],
  boss: ['settings.js', 'boss.js', 'watchers.js'],
  pet: ['pet.js'],
  backup: ['backup.js'],
  about: ['settings.js'],
};

test('every listed label still appears in its page source', () => {
  const web = new URL('../components/', import.meta.url);
  const source = new Map();
  for (const files of Object.values(PAGE_FILES)) {
    for (const f of files) {
      if (!source.has(f)) source.set(f, fs.readFileSync(new URL(f, web), 'utf8'));
    }
  }
  for (const { page, text } of listedLabels) {
    const files = PAGE_FILES[page];
    assert.ok(files, `listedLabels names page "${page}" which the drift map does not know`);
    const haystack = files.map((f) => source.get(f)).join('\n');
    assert.ok(haystack.includes(text), `${page}: the page no longer shows "${text}"`);
  }
});

// ---------- the nav list and its keyboard ----------

let host = null;
// The shim's selector parser splits on whitespace inside attribute values,
// so "Search settings" is matched on the attribute, not in the selector.
const searchInput = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search settings');
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const press = (el, key) => { const e = new Ev('keydown', { bubbles: true }); e.key = key; el.dispatchEvent(e); };
const options = () => [...doc.querySelectorAll('[role="option"]')];
const selected = () => options().find((el) => el.getAttribute('aria-selected') === 'true');

async function mountNav(section = 'general') {
  state.route = { view: 'settings', section };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsNav} />`, host);
  await until(() => skillsRouteState() === 'offered', 'the skills probe did not settle');
  await sleep(10); // the mount effects have run
}

afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
});

test('each page link shows its label and nothing else', async () => {
  await mountNav('general');
  const shown = PAGES.filter((p) => p.id !== 'pet'); // no desktop bridge in the shim
  const links = [...host.querySelectorAll('a')].filter((a) => (a.getAttribute('href') || '').startsWith('#/settings/'));
  assert.equal(links.length, shown.length, 'the nav did not list every page once');
  for (const item of shown) {
    const link = links.find((a) => a.getAttribute('href') === '#/settings/' + item.id);
    assert.ok(link, `no link for ${item.id}`);
    assert.equal(link.textContent.trim(), item.label, `${item.id} shows more than its label`);
    assert.equal(host.textContent.includes(item.desc), false, `${item.id} still shows its description`);
  }
});

test('the current page scrolls into view on mount and on a route change', async () => {
  const orig = Element.prototype.scrollIntoView;
  const seen = [];
  Element.prototype.scrollIntoView = function (...args) { seen.push({ href: this.getAttribute?.('href'), args }); };
  try {
    await mountNav('general');
    const current = host.querySelector('[aria-current="page"]');
    assert.equal(current?.getAttribute('href'), '#/settings/general');
    assert.ok(seen.some((s) => s.href === '#/settings/general'), 'mount did not scroll the current page into view');
    seen.length = 0;
    // The four General tabs share one nav entry; a page change moves it.
    state.route = { view: 'settings', section: 'boss' };
    emit();
    await until(() => host.querySelector('[aria-current="page"]')?.getAttribute('href') === '#/settings/boss', 'the route change did not move aria-current');
    await sleep(10);
    assert.ok(seen.some((s) => s.href === '#/settings/boss'), 'the route change did not scroll the new current page into view');
  } finally {
    Element.prototype.scrollIntoView = orig;
  }
});

test('typing filters to a listbox the arrow keys walk and wrap', async () => {
  await mountNav('general');
  const input = searchInput();
  type(input, 'timeout');
  await until(() => options().length > 1, 'typing found no listbox');
  assert.equal(host.querySelector('[role="listbox"]') !== null, true, 'the groups did not give way to a listbox');
  assert.equal(selected()?.getAttribute('aria-selected'), 'true');
  assert.equal(input.getAttribute('aria-activedescendant'), selected().getAttribute('id'));

  press(input, 'ArrowDown');
  await sleep(10);
  assert.equal(selected(), options()[1], 'ArrowDown did not select the second option');
  assert.equal(input.getAttribute('aria-activedescendant'), options()[1].getAttribute('id'));

  press(input, 'ArrowUp');
  await sleep(10);
  assert.equal(selected(), options()[0], 'ArrowUp did not return to the first option');
  press(input, 'ArrowUp');
  await sleep(10);
  const last = options().at(-1);
  assert.equal(selected(), last, 'ArrowUp on the first option did not wrap to the last');
  assert.equal(input.getAttribute('aria-activedescendant'), last.getAttribute('id'));
});

test('Enter opens the selected result and empties the box', async () => {
  await mountNav('general');
  const input = searchInput();
  type(input, 'providers');
  await until(() => options().length > 0, 'typing found nothing');
  const href = selected().getAttribute('href');
  press(input, 'Enter');
  await until(() => location.hash === href, 'Enter did not navigate to the selected result');
  await until(() => !input.value && input.getAttribute('value') === '', 'the box was not emptied');
});

test('Escape clears the box without reaching the parent; empty Escape does reach it', async () => {
  await mountNav('general');
  const input = searchInput();
  const heard = [];
  host.addEventListener('keydown', (e) => heard.push(e));
  type(input, 'abc');
  await sleep(10);
  press(input, 'Escape');
  await until(() => !input.value && input.getAttribute('value') === '', 'Escape did not clear the box');
  assert.equal(heard.length, 0, 'the clearing Escape reached the parent');
  press(input, 'Escape');
  await sleep(10);
  assert.equal(heard.length, 1, 'the empty-box Escape did not reach the parent');
});

test('a query with no match says so', async () => {
  await mountNav('general');
  type(searchInput(), 'zzz');
  await until(() => doc.body.textContent.includes('No settings match'), 'the empty answer never showed');
  assert.ok(doc.body.textContent.includes('No settings match “zzz”.'), `unexpected text: ${doc.body.textContent.slice(0, 200)}`);
});

test("'/' focuses the box unless it is typed into a field or with a modifier", async () => {
  await mountNav('general');
  const input = searchInput();
  const key = (over = {}) => fireEvent('keydown', {
    type: 'keydown', key: '/', defaultPrevented: false,
    ctrlKey: false, metaKey: false, altKey: false, target: doc.body,
    preventDefault() { this.defaultPrevented = true; }, stopPropagation() {},
    ...over,
  });
  key();
  await sleep(10);
  assert.equal(doc.activeElement, input, "'/' did not focus the search box");

  input.blur();
  key({ target: input });
  await sleep(10);
  assert.notEqual(doc.activeElement, input, "'/' inside the box itself stole the focus back");

  const other = doc.createElement('input');
  doc.body.appendChild(other);
  key({ target: other });
  await sleep(10);
  assert.notEqual(doc.activeElement, input, "'/' typed into another input focused the box");

  key({ ctrlKey: true });
  await sleep(10);
  assert.notEqual(doc.activeElement, input, "'/' with Ctrl focused the box");
  other.remove();
});

// ---------- openSetting: finding and marking the row ----------

const addPage = (section, inner) => {
  const frag = parseFragment(`<div data-settings-page="${section}">${inner}</div>`);
  const el = frag.childNodes[0];
  doc.body.appendChild(el);
  return el;
};
const rowHtml = (text) => `<div data-setting-row><span>${text}</span></div>`;

afterEach(() => {
  for (const el of doc.querySelectorAll('[data-settings-page]')) el.remove();
  location.hash = '#/';
});

test('the row with the target text is marked; a same-text tab is not', async () => {
  const page = addPage('server', `<div role="tab">Port</div>` + rowHtml('Port'));
  const tab = page.querySelector('[role="tab"]');
  const dataRow = page.querySelector('[data-setting-row]');
  openSetting('#/settings/server', { text: 'Port', advanced: false });
  await until(() => dataRow.hasAttribute('data-found'), 'the row was never marked');
  assert.equal(tab.hasAttribute('data-found'), false, 'the tab was marked instead of the row');
  assert.equal(dataRow.getAttribute('tabindex'), '-1');
});

test('a missing advanced row opens Advanced, then the added row is marked', async () => {
  const page = addPage('server', `<button aria-expanded="false">Advanced</button>`);
  page.querySelector('button').addEventListener('click', () => {
    page.setAttribute('data-open', '');
    const wrap = parseFragment(rowHtml('First-byte timeout'));
    page.appendChild(wrap.childNodes[0]);
    page.querySelector('button').setAttribute('aria-expanded', 'true');
  });
  openSetting('#/settings/server', { text: 'First-byte timeout', advanced: true });
  const dataRow = await (async () => {
    await until(() => page.querySelector('[data-setting-row]')?.hasAttribute('data-found'), 'the revealed row was never marked', 4000);
    return page.querySelector('[data-setting-row]');
  })();
  assert.ok(dataRow, 'no row to mark');
  assert.equal(page.querySelector('button').getAttribute('aria-expanded'), 'true', 'Advanced was never opened');
});

test('marking a second row clears the mark from the first', async () => {
  addPage('server', rowHtml('Port') + rowHtml('Timeout per source'));
  const rows = [...doc.querySelectorAll('[data-setting-row]')];
  openSetting('#/settings/server', { text: 'Port', advanced: false });
  await until(() => rows[0].hasAttribute('data-found'), 'the first row was never marked');
  openSetting('#/settings/server', { text: 'Timeout per source', advanced: false });
  await until(() => rows[1].hasAttribute('data-found'), 'the second row was never marked');
  await sleep(10);
  assert.equal(rows[0].hasAttribute('data-found'), false, 'the first row kept its mark');
});

test('a row that appears after the route changed is not marked', async () => {
  const page = addPage('server', '');
  openSetting('#/settings/server', { text: 'Late arrival', advanced: false });
  await sleep(120); // a few looks ran with no row
  location.hash = '#/settings/general';
  const wrap = parseFragment(rowHtml('Late arrival'));
  page.appendChild(wrap.childNodes[0]);
  await sleep(150);
  assert.equal(page.querySelector('[data-setting-row]')?.hasAttribute('data-found') ?? false, false, 'a stale look marked the late row');
});

test('a row on a different settings page is not marked', async () => {
  const page = addPage('general', rowHtml('Port'));
  openSetting('#/settings/server', { text: 'Port', advanced: false });
  await sleep(200);
  assert.equal(page.querySelector('[data-setting-row]')?.hasAttribute('data-found') ?? false, false, 'the wrong page’s row was marked');
});
