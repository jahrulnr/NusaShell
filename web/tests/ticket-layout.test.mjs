// Ticket detail layout: blockedSummary's one-line account (pure), and the
// header/section structure — the manual-block switch lives only inside the
// Dependencies disclosure, the header indicator opens it, and a long
// description renders in full inside the pane's one scroll.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep } from './env.mjs';
import { blockedSummary } from '../lib/board.js';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');

const link = (number, status, title = 'Linked') => ({ id: 'tk_' + number, number, ref: '#' + number, title, status });
const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'high', labels: [], blocked: false, blockedManual: false, blockedReason: '',
  blockedBy: [], blocks: [], archived: false, ownerUnread: false,
  assignee: null, reporter: { kind: 'owner', name: 'owner' }, files: [],
  createdAt: new Date(Date.now() - 3600e3).toISOString(), updatedAt: new Date(Date.now() - 60e3).toISOString(),
  ...over,
});

// ---------- blockedSummary (pure) ----------

test('L1 blockers only: refs with status labels, manual null', () => {
  const s = blockedSummary(ticket({ blocked: true, blockedBy: [link(176, 'in_progress'), link(206, 'todo')] }));
  assert.equal(s.text, 'Blocked by #176 (In progress), #206 (To do)');
  assert.equal(s.manual, null);
  assert.equal(s.blockers.length, 2);
});

test('L2 manual with reason, no blockers', () => {
  const s = blockedSummary(ticket({ blocked: true, blockedManual: true, blockedReason: 'waiting on legal' }));
  assert.equal(s.text, 'Blocked: waiting on legal');
  assert.equal(s.manual, 'waiting on legal');
});

test('L3 manual without reason reads "Blocked manually"', () => {
  const s = blockedSummary(ticket({ blocked: true, blockedManual: true, blockedReason: '' }));
  assert.equal(s.text, 'Blocked manually');
  assert.equal(s.manual, '');
});

test('L4 manual reason and a blocker join with a middot', () => {
  const s = blockedSummary(ticket({
    blocked: true, blockedManual: true, blockedReason: 'waiting on legal',
    blockedBy: [link(176, 'in_progress')],
  }));
  assert.equal(s.text, 'Blocked: waiting on legal · Blocked by #176 (In progress)');
});

test('L5 not blocked: null', () => {
  assert.equal(blockedSummary(ticket()), null);
  assert.equal(blockedSummary(ticket({ blocked: false, blockedManual: true })), null);
});

test('L6 blocked with neither manual nor blockers reads "Blocked"', () => {
  const s = blockedSummary(ticket({ blocked: true }));
  assert.equal(s.text, 'Blocked');
  assert.equal(s.manual, null);
  assert.deepEqual(s.blockers, []);
});

// ---------- the pane ----------

const detailDoc = (t) => ({ ticket: t, comments: [], activity: [], watchers: [] });
const LIST_EMPTY = { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } };

function mountTicket(t) {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc(t),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} />`, host);
  return host;
}

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const unmount = (host) => { render(null, host); host.remove(); };
const byLabel = (host, label) => [...host.querySelectorAll('[aria-label]')].filter((el) => el.getAttribute('aria-label') === label);
const buttonText = (host, text) => [...host.querySelectorAll('button')].find((b) => b.textContent.includes(text));

test('L7 the manual-block switch lives only inside the Dependencies section', async () => {
  const host = mountTicket(ticket());
  await until('the dependencies disclosure', () => buttonText(host, 'Dependencies'));
  // Closed by default on an empty ticket: open it to reach the switch.
  buttonText(host, 'Dependencies').click();
  await until('the manual switch', () => byLabel(host, 'Blocked manually').length > 0);
  const switches = [...byLabel(host, 'Blocked manually'), ...byLabel(host, 'Blocked (manual)')];
  assert.equal(switches.length, 1, 'exactly one manual-block switch renders');
  assert.ok(switches[0].closest('#ticket-dependencies'), 'the switch sits inside the Dependencies section');
  assert.equal(byLabel(host, 'Blocked (manual)').length, 0, 'the old header switch is gone');
  unmount(host);
});

test('L8 the header indicator opens the Dependencies disclosure', async () => {
  const host = mountTicket(ticket({
    blocked: true, blockedManual: true, blockedReason: 'waiting on legal',
    blockedBy: [link(176, 'in_progress')],
  }));
  await until('the blocked indicator', () => host.textContent.includes('Blocked: waiting on legal · Blocked by #176 (In progress)'));
  const indicator = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-controls') === 'ticket-dependencies');
  assert.ok(indicator, 'the indicator is a button controlling the section');
  const disclosure = buttonText(host, 'Dependencies');
  assert.equal(disclosure.getAttribute('aria-expanded'), 'true', 'open by default when blocked');
  disclosure.click();
  await until('the closed disclosure', () => disclosure.getAttribute('aria-expanded') === 'false');
  indicator.click();
  await until('the reopened disclosure', () => disclosure.getAttribute('aria-expanded') === 'true');
  unmount(host);
});

test('L9 a long description renders in full — no clamp and no Show more', async () => {
  const body = Array.from({ length: 12 }, (_, i) => 'x'.repeat(i === 0 ? 50 : 49)).join('\n'); // 600 chars, 12 lines
  assert.equal(body.length, 600);
  const host = mountTicket(ticket({ body, labels: [] }));
  await until('the description', () => host.textContent.includes('Description'));
  assert.ok(host.textContent.includes(body.split('\n').at(-1)), 'the last line of the body renders');
  assert.equal(buttonText(host, 'Show more'), undefined, 'no Show more toggle');
  assert.equal(buttonText(host, 'Show less'), undefined, 'no Show less toggle');
  const descLabel = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Description');
  const descRoot = descLabel?.parentElement?.parentElement;
  assert.ok(descRoot, 'the description block exists');
  assert.equal([...descRoot.querySelectorAll('div')].some((d) => (d.className || '').includes('max-h')), false, 'no height clamp class');
  unmount(host);
});
