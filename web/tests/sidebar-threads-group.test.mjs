// Threads is one collapsible section above Channels: its newest few rows, the
// rest behind Load more, so Channels and Projects stay in reach however many
// threads there are.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, THREADS_HEAD } = await import('../lib/store.js');
const { Sidebar } = await import('../components/sidebar.js');

const at = (i) => new Date(Date.parse('2026-12-01T10:00:00Z') - i * 60_000).toISOString();
const thread = (i, over = {}) => ({ id: `c_${i}`, title: `Thread ${i}`, label: `t${i}`, updatedAt: at(i), pinned: false, links: [], ...over });
const list = (n, over) => Array.from({ length: n }, (_, i) => thread(i, over?.(i)));
const rows = () => [...host.querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row'));
const header = () => host.querySelector('[data-threads-row]');
const button = (text) => host.querySelectorAll('button').find((b) => b.textContent.trim() === text);
const listReads = () => calls.filter((c) => /^\/api\/conversations\?offset/.test(String(c.url)));

let host;
const mount = async (convs) => {
  state.convs = { total: convs.items.length, hasMore: false, status: 'ready', error: null, more: false, ...convs };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} onToggleCompact=${() => {}} />`, host);
  await sleep(20);
};

beforeEach(() => {
  calls.length = 0;
  mockApi();
  state.prefs = { ...state.prefs, threadsOpen: undefined };
  state.threadsShown = THREADS_HEAD;
  state.projects = { items: [{ id: 'p_1', name: 'Site', folders: [], threads: 0, pinned: false }], status: 'ready', error: null };
  state.projectThreads = {};
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.route = { view: 'home' };
});
afterEach(() => { render(null, host); host.remove(); });

test('5,000 loaded threads show their head, with Projects right below', async () => {
  await mount({ items: list(5000) });
  assert.deepEqual(rows(), Array.from({ length: THREADS_HEAD }, (_, i) => `c_${i}`));
  const text = host.textContent;
  assert.ok(text.indexOf('Threads') < text.indexOf('Projects'), 'Threads is not above Projects');
  assert.match(header().textContent, /5000$/);
  button('Load more').click();
  await sleep(20);
  assert.ok(rows().includes('c_30'), 'Load more did not show more of the loaded threads');
  assert.equal(listReads().length, 0, 'loaded threads were read again');
  button('Show less').click();
  await sleep(20);
  assert.equal(rows().length, THREADS_HEAD);
});

test('folding the section is remembered, and a working thread still shows on its header', async () => {
  await mount({ items: list(20, (i) => (i === 15 ? { lifecycle: 'running', activeTurnId: 't1' } : {})) });
  assert.equal(header().getAttribute('aria-expanded'), 'true', 'Threads does not start open');
  assert.ok(header().querySelector('.live'), 'the header does not say that a thread below the head works');
  header().click();
  await sleep(20);
  assert.equal(state.prefs.threadsOpen, false);
  assert.deepEqual(rows(), []);
  assert.ok(header().querySelector('.live'));
});

test('Load more reads on until a page holds a thread that belongs here', async () => {
  const inProject = (i) => thread(i, { projectId: 'p_1' });
  const pages = {
    30: Array.from({ length: 30 }, (_, i) => inProject(30 + i)),
    60: [thread(60), thread(61)],
  };
  mockApi({ 'GET /api/conversations?': (call) => {
    const offset = Number(new URL(String(call.url), 'http://x').searchParams.get('offset'));
    return { data: pages[offset] || [], page: { offset, limit: 30, total: 62, hasMore: offset < 60 } };
  } });
  await mount({ items: [thread(0), ...Array.from({ length: 29 }, (_, i) => inProject(i + 1))], total: 62, hasMore: true });
  assert.match(header().textContent, /1\+$/, 'the count does not say that more may load');
  button('Load more').click();
  await sleep(60);
  const inSection = [...host.querySelector('[id="loose-threads"]').querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row'));
  assert.deepEqual(inSection, ['c_0', 'c_60', 'c_61']);
  assert.equal(button('Load more'), undefined);
});

test('an empty section says so', async () => {
  await mount({ items: [thread(1, { projectId: 'p_1' })] });
  assert.match(host.textContent, /No threads outside your projects\./);
});
