// The board list's ref-query empty state: a whole-query ref that finds
// nothing says which ticket is missing, and every other empty result keeps
// the filters copy. refQuery is display-only — the server owns the rule.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep } from './env.mjs';
import { refQuery } from '../lib/board.js';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

function mount() {
  state.projectThreads = { p1: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" room=${{ id: 'c1', info: { projectId: 'p1' } }} />`, host);
  return host;
}

const searchInput = (host) => [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search tickets');
const typeSearch = async (host, value) => {
  const input = searchInput(host);
  assert.ok(input, 'the search input renders');
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};

const EMPTY = { tickets: [], total: 0, counts: { live: 3, archived: 0, unread: 0, byStatus: { todo: 3 } } };

test('S1 refQuery answers the ref number', () => {
  assert.equal(refQuery('#120'), 120);
  assert.equal(refQuery(' 120 '), 120);
  assert.equal(refQuery('1'), 1);
});

test('S2 refQuery refuses non-refs', () => {
  for (const q of ['#0', '00', '#012', '#12abc', '12 login', '', '#']) {
    assert.equal(refQuery(q), 0, JSON.stringify(q));
  }
});

test('S3 a missing ref names the ticket and offers no Clear filters', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount();
  await until('the pane', () => searchInput(host));
  await typeSearch(host, '#999');
  await until('the ref empty copy', () => host.textContent.includes('No ticket #999 in this project.'));
  assert.equal(host.textContent.includes('Clear filters'), false, 'a ref query has no filters to clear');
  host.remove();
});

test('S4 a word query keeps the filters empty state', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount();
  await until('the pane', () => searchInput(host));
  await typeSearch(host, 'login');
  await until('the filters empty copy', () => host.textContent.includes('No tickets match these filters.'));
  assert.ok(host.textContent.includes('Clear filters'), 'the filters empty state keeps its button');
  host.remove();
});
