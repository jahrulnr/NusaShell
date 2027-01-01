// #489: the sidebar's Threads section mounts the rows around the visible part
// of the sidebar, however many threads are loaded. The Node DOM has no layout,
// so this file gives the sidebar's scroller a size and derives the section's
// place from the scroll position.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, afterEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, setPref } = await import('../lib/store.js');
const { applyRoomInfo } = await import('../lib/chat.js');
const { Sidebar } = await import('../components/sidebar.js');

const VIEW = 800;
const ROW = 29;
const MOST = 64; // a screenful at 29 px, the margins, and the window's step
const at = (i) => new Date(Date.parse('2026-12-01T10:00:00Z') - i * 60_000).toISOString();
const threads = (n) => Array.from({ length: n }, (_, i) => ({ id: `c_${i}`, title: `Thread ${i}`, label: `t${i}`, updatedAt: at(i), pinned: false, links: [] }));
const rowsIn = (host) => [...host.querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row'));
const row = (host, id) => host.querySelector(`[data-thread-row="${id}"]`);
const fire = (el, type, extra) => el.dispatchEvent(Object.assign(new Ev(type, { bubbles: true }), extra));

let host;
let list; // the sidebar's scroller
let sectionTop; // what sits above Threads, in px
const layout = () => {
  list = host.querySelector('[id="thread-list"]');
  Object.defineProperty(list, 'clientHeight', { configurable: true, value: VIEW });
  const section = [...host.querySelectorAll('ul')].find((ul) => ul.querySelector('[data-windowed-row]'));
  section.getBoundingClientRect = () => ({ top: sectionTop - list.scrollTop });
};
const scrollTo = async (top) => {
  list.scrollTop = top;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(5);
};
const heightOf = (section) => [...section.children].reduce((sum, li) => sum + (li.dataset.windowedRow ? (li.dataset.windowedRow.startsWith('group:') ? 25 : ROW) : parseFloat(li.style.height)), 0);

beforeEach(async () => {
  calls.length = 0;
  mockApi({ '*': { ok: true, status: 200, body: { data: [], page: { offset: 0, limit: 60, total: 0, hasMore: false } } } });
  state.convs = { items: threads(5000), total: 5000, hasMore: false, status: 'ready', error: null, more: false };
  state.projects = { items: [], status: 'ready', error: null };
  state.projectThreads = {};
  // As after many presses of Load more.
  state.threadsShown = 5000;
  state.route = { view: 'chat', id: 'c_3' };
  sectionTop = 200;
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} onToggleCompact=${() => {}} />`, host);
  await sleep(20);
  layout();
  await scrollTo(0);
});
afterEach(() => { render(null, host); host.remove(); });

test('5,000 threads mount one bounded window, and every thread is reachable by scrolling', async () => {
  const seen = new Set();
  let most = 0;
  const end = sectionTop + 25 + 5000 * ROW - VIEW;
  for (let top = 0; top <= end + VIEW; top += VIEW) {
    await scrollTo(Math.min(top, end));
    const rows = rowsIn(host);
    most = Math.max(most, rows.length);
    for (const id of rows) seen.add(id);
  }
  assert.ok(most <= MOST, `${most} rows were mounted at once`);
  assert.equal(seen.size, 5000, 'a thread never appeared');
  assert.equal(calls.filter((c) => String(c.url ?? c[0]).includes('/api/conversations')).length, 0, 'scrolling loaded threads that were already loaded');
});

test('the visible rows are the ones at the scroll position, and the full height is kept', async () => {
  await scrollTo(sectionTop + 25 + 2500 * ROW);
  const rows = rowsIn(host);
  for (let i = 2500; i < 2500 + Math.ceil(VIEW / ROW); i++) assert.ok(rows.includes(`c_${i}`), `c_${i} is on screen and not mounted`);
  const section = row(host, 'c_2500').closest('ul');
  assert.equal(heightOf(section), 25 + 5000 * ROW, 'the scroll extent moved');
});

test('a section that moves up without a scroll event fills the screen again', async () => {
  sectionTop = 3300;
  await scrollTo(3300);
  assert.ok(rowsIn(host).includes('c_0'));
  // A project above Threads folds: the same scroll position is 100 rows deeper.
  sectionTop = 0;
  setPref('collapsedProjects', ['p_x']);
  await sleep(30);
  assert.ok(rowsIn(host).includes('c_100'), 'the window stayed where the section used to be');
  setPref('collapsedProjects', []);
});

test('the focused row and its neighbours stay mounted while the list scrolls away', async () => {
  row(host, 'c_3').focus();
  await scrollTo(60_000);
  const rows = rowsIn(host);
  assert.deepEqual(rows.slice(0, 3), ['c_2', 'c_3', 'c_4'], 'Tab from the focused row would jump to the window');
  assert.ok(rows.length <= MOST);
  assert.equal(row(host, 'c_3').getAttribute('aria-current'), 'page');
  row(host, 'c_3').blur();
  await scrollTo(90_000);
  assert.equal(row(host, 'c_3'), null, 'the row stayed after focus left it');
});

test('the dragged row keeps its element until the drag ends', async () => {
  const source = row(host, 'c_5');
  fire(source, 'dragstart', { dataTransfer: { setData() {}, setDragImage() {} } });
  await scrollTo(60_000);
  assert.equal(row(host, 'c_5'), source, 'the drag lost its source');
  fire(source, 'dragend');
  await scrollTo(90_000);
  assert.equal(row(host, 'c_5'), null);
});

test('a folded sidebar keeps its window, and the list returns at the same rows', async () => {
  await scrollTo(60_000);
  const before = rowsIn(host);
  Object.defineProperty(list, 'clientHeight', { configurable: true, value: 0 });
  await scrollTo(60_000);
  assert.deepEqual(rowsIn(host), before);
  Object.defineProperty(list, 'clientHeight', { configurable: true, value: VIEW });
  await scrollTo(60_000);
  assert.deepEqual(rowsIn(host), before);
});

test('a change from the server updates a mounted row in place', async () => {
  await scrollTo(60_000);
  const [id] = rowsIn(host).slice(20);
  const el = row(host, id);
  applyRoomInfo({ ...state.convs.items.find((c) => c.id === id), title: 'Renamed elsewhere' });
  await sleep(30);
  assert.equal(row(host, id), el, 'the row was rebuilt');
  assert.match(el.textContent, /Renamed elsewhere/);
  assert.equal(list.scrollTop, 60_000);
});
