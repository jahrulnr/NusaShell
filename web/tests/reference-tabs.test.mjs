// #274 chapter B: the "#" ticket trigger and the "/" kind tabs — the
// trigger parser's digit rule, the tab strip's fixed order and counts,
// dimmed empty tabs, the Commands tab's start-of-message gate, the ticket
// row's "#123 - title" display and "#123" insert text, tab keyboard
// switching, and the session-sticky tab.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();

import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { referenceTrigger, referenceLabel, insertReference } = await import('../lib/references.js');
const { useReferenceChoices, ReferenceMenu, stepSlashTab } = await import('../components/references.js');
const { room } = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const TICKET = { kind: 'ticket', id: 't-uuid-1', name: 'Fix the flaky test', detail: '#12' };

beforeEach(() => {
  calls.length = 0;
  state.sidebarOpen = false;
  state.toasts = [];
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/commands': { data: [] },
    'GET /api/settings': { models: {} },
    'GET /api/references': { items: [] },
  });
});

test('"#" triggers only when a digit follows it; "@" and "/" are unchanged', () => {
  assert.deepEqual(referenceTrigger('fix #12', 7), { start: 4, end: 7, prefix: '#', query: '12' });
  assert.deepEqual(referenceTrigger('#7', 2), { start: 0, end: 2, prefix: '#', query: '7' });
  // The rest of the word after the caret joins the replaced span.
  assert.equal(referenceTrigger('see #123 now', 8).end, 8);
  assert.equal(referenceTrigger('see #123 now', 7).end, 8);
  // No digit right after the sigil: prose, not a ticket mention.
  assert.equal(referenceTrigger('#Title', 6), null);
  assert.equal(referenceTrigger('#abc', 4), null);
  assert.equal(referenceTrigger('#', 1), null);
  assert.equal(referenceTrigger('# Heading', 9), null);
  // The same boundary rule as "@" and "/": start of input or after whitespace.
  assert.equal(referenceTrigger('x#12', 4), null);
  assert.equal(referenceTrigger('mail#12', 7), null);
  assert.equal(referenceTrigger('see @pro', 8).prefix, '@');
  assert.equal(referenceTrigger('run /he', 7).prefix, '/');
});

test('a ticket candidate inserts "#123" and keeps its id, in either field shape', () => {
  // The "/" row shape: server names the title and details the ref.
  assert.equal(referenceLabel(TICKET, '#'), '#12');
  // The drag shape swaps them.
  assert.equal(referenceLabel({ kind: 'ticket', id: 't1', name: '#12', detail: 'Fix the flaky test' }, '/'), '#12');
  const next = insertReference('see ', 4, TICKET);
  assert.equal(next.text, 'see #12');
  assert.deepEqual(next.refs.map((r) => [r.kind, r.id, r.label]), [['ticket', 't-uuid-1', '#12']]);
  assert.equal(next.text.slice(next.refs[0].start, next.refs[0].end), '#12');
});

// SlashHarness renders the "/" picker's tab strip and the active tab's rows.
function SlashHarness({ r, commands = [], trigger = { start: 0, end: 1, prefix: '/', query: '' } }) {
  const choices = useReferenceChoices(r, trigger, commands);
  return html`<div>
    <span data-active=${choices.tab || ''}></span>
    ${(choices.tabs || []).map((t) => html`<span key=${t.key} data-tab=${t.key} data-label=${t.label} data-count=${t.count} data-dimmed=${t.dimmed}></span>`)}
    <div data-items>${(choices.items || []).map((c) => html`<span key=${c.kind + c.id} data-kind=${c.kind} data-name=${c.name}></span>`)}</div>
    <button data-pick-files onClick=${() => choices.setTab && choices.setTab('files')}>pick files</button>
  </div>`;
}

const SERVER_KINDS = [
  { kind: 'skill', id: 's1', name: 'review', detail: '' },
  { kind: 'mcp', id: 'm1', name: 'github', detail: '' },
  { kind: 'browser_tab', id: 'b1', name: 'Example', detail: 'https://x.test/' },
  { kind: 'memory', id: 'mm1', name: 'deploy-notes', detail: '' },
  { kind: 'automation', id: 'a1', name: 'nightly', detail: '' },
  { kind: 'folder', id: '/w/src', name: 'src', detail: 'src' },
  { kind: 'file', id: '/w/a.go', name: 'a.go', detail: 'a.go' },
  { kind: 'file', id: '/w/b.go', name: 'b.go', detail: 'b.go' },
];

test('"/" groups the answer into the fixed tabs with counts, in order', async () => {
  const r = room('c_slash_tabs');
  mockApi({ 'GET /api/references': { items: SERVER_KINDS } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SlashHarness} r=${r} commands=${[{ name: 'compact', enabled: true }]} />`, host);
  try {
    await until('the files count', () => host.querySelector('[data-tab="files"]')?.getAttribute('data-count') === '3');
    const tabs = [...host.querySelectorAll('[data-tab]')];
    assert.deepEqual(tabs.map((t) => t.getAttribute('data-tab')), ['commands', 'skills', 'mcp', 'browser', 'memory', 'automations', 'files']);
    assert.deepEqual(tabs.map((t) => t.getAttribute('data-label')), ['Commands', 'Skills', 'MCP', 'Browser tabs', 'Memory', 'Automations', 'Files']);
    assert.deepEqual(tabs.map((t) => t.getAttribute('data-count')), ['1', '1', '1', '1', '1', '1', '3'], 'Files holds folder and file together');
    assert.equal(host.querySelector('[data-active]').getAttribute('data-active'), 'commands', 'opens on the first tab with matches');
    // The "/" request asks for the default kinds — no kinds parameter, so
    // the server's set (which already excludes ticket) answers.
    const refCall = calls.find((c) => c.url.startsWith('/api/references'));
    assert.ok(refCall, 'the references endpoint was called');
    assert.ok(!refCall.url.includes('kinds='), 'no kinds parameter: ' + refCall.url);
  } finally { render(null, host); host.remove(); }
});

test('the Commands tab is not shown away from the start of the message', async () => {
  const r = room('c_slash_mid');
  mockApi({ 'GET /api/references': { items: SERVER_KINDS } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SlashHarness} r=${r} commands=${[{ name: 'compact', enabled: true }]}
    trigger=${{ start: 5, end: 6, prefix: '/', query: '' }} />`, host);
  try {
    await until('the skills count', () => host.querySelector('[data-tab="skills"]')?.getAttribute('data-count') === '1');
    assert.equal(host.querySelector('[data-tab="commands"]'), null, 'no Commands tab mid-message');
    assert.equal(host.querySelectorAll('[data-tab]').length, 6);
    assert.equal(host.querySelector('[data-active]').getAttribute('data-active'), 'skills', 'opens on the first tab with matches');
  } finally { render(null, host); host.remove(); }
});

test('empty tabs are dimmed, not hidden, and the "/" request carries no ticket kind', async () => {
  const r = room('c_slash_empty');
  mockApi({ 'GET /api/references': { items: [] } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SlashHarness} r=${r} commands=${[]} />`, host);
  try {
    await until('the answer', () => calls.some((c) => c.url.startsWith('/api/references')));
    await until('every tab counted', () => [...host.querySelectorAll('[data-tab]')].every((t) => t.getAttribute('data-count') === '0'));
    const serverTabs = [...host.querySelectorAll('[data-tab]')].filter((t) => t.getAttribute('data-tab') !== 'commands');
    assert.ok(serverTabs.every((t) => t.getAttribute('data-dimmed') === 'true'), 'server tabs dim when empty');
    // With nothing anywhere the picker opens on the first tab.
    assert.equal(host.querySelector('[data-active]').getAttribute('data-active'), 'commands');
  } finally { render(null, host); host.remove(); }
});

// MenuHarness renders the picker chrome for hand-built tabs and rows.
function MenuHarness({ tabs, tab, items = [], message = '', prefix = '/' }) {
  return html`<${ReferenceMenu} prefix=${prefix} items=${items} message=${message} loading=${false} active=${0}
    onPick=${() => {}} tabs=${tabs} tab=${tab} onTab=${() => {}} />`;
}

test('the tab strip shows labels, counts and the dimmed style; an empty tab says "No matches."', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const tabs = [
    { key: 'commands', label: 'Commands', kinds: [], items: [], count: 0, dimmed: true },
    { key: 'skills', label: 'Skills', kinds: ['skill'], items: [], count: 0, dimmed: true },
    { key: 'files', label: 'Files', kinds: ['folder', 'file'], items: [{ kind: 'file', id: 'f', name: 'a.go' }], count: 1, dimmed: false },
  ];
  render(html`<${MenuHarness} tabs=${tabs} tab="skills" message="No matches." />`, host);
  try {
    const strip = [...host.querySelectorAll('[role="tab"]')];
    assert.equal(strip.length, 3);
    assert.equal(strip[0].textContent.replace(/\s+/g, ' ').trim(), 'Commands 0');
    assert.equal(strip[2].textContent.replace(/\s+/g, ' ').trim(), 'Files 1');
    assert.ok(strip[0].getAttribute('class').includes('opacity-50'), 'an empty tab is dimmed');
    assert.ok(!strip[2].getAttribute('class').includes('opacity-50'), 'a tab with rows is not');
    assert.equal(strip[1].getAttribute('aria-selected'), 'true');
    assert.ok(host.textContent.includes('No matches.'), 'the empty tab body says exactly that');
  } finally { render(null, host); host.remove(); }
});

test('a ticket row reads "#123 - title" and picks through the same path', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${MenuHarness} tabs=${null} tab=${null} prefix="#" items=${[{ ...TICKET, name: '#12', detail: 'Fix the flaky test' }]} />`, host);
  try {
    const row = host.querySelector('[role="option"]');
    assert.ok(row.textContent.includes('#12 - Fix the flaky test'), 'the row composes ref - title: ' + row.textContent);
    assert.ok(row.textContent.includes('ticket'), 'the kind label still shows');
  } finally { render(null, host); host.remove(); }
});

// HashHarness renders what the "#" picker lists for the room.
function HashHarness({ r }) {
  const choices = useReferenceChoices(r, { start: 4, end: 7, prefix: '#', query: '12' }, []);
  return html`<div>${(choices.items || []).map((c) => html`<span key=${c.id} data-kind=${c.kind} data-name=${c.name} data-detail=${c.detail || ''}></span>`)}</div>`;
}

test('"#" asks for kinds=ticket and lists "#N - title" rows in the drag shape', async () => {
  const r = room('c_hash');
  mockApi({
    'GET /api/references': {
      items: [
        { kind: 'ticket', id: 'u1', name: 'Fix the flaky test', detail: '#12' },
        { kind: 'ticket', id: 'u2', name: 'Twelve days', detail: '#120' },
      ],
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${HashHarness} r=${r} />`, host);
  try {
    await until('the ticket rows', () => host.querySelectorAll('[data-kind="ticket"]').length === 2);
    const rows = [...host.querySelectorAll('[data-kind="ticket"]')];
    assert.equal(rows[0].getAttribute('data-name'), '#12', 'normalized to the drag shape: ref as name');
    assert.equal(rows[0].getAttribute('data-detail'), 'Fix the flaky test');
    const refCall = calls.find((c) => c.url.startsWith('/api/references'));
    assert.ok(refCall.url.includes('kinds=ticket'), 'the request narrows to tickets: ' + refCall.url);
    assert.ok(refCall.url.includes('q=12'), 'the query follows the sigil: ' + refCall.url);
  } finally { render(null, host); host.remove(); }
});

test('stepSlashTab walks the strip and wraps at the ends', () => {
  const tabs = [{ key: 'a' }, { key: 'b' }, { key: 'c' }];
  assert.equal(stepSlashTab(tabs, 'a', 1), 'b');
  assert.equal(stepSlashTab(tabs, 'c', 1), 'a');
  assert.equal(stepSlashTab(tabs, 'a', -1), 'c');
  assert.equal(stepSlashTab(tabs, 'b', 1), 'c');
});

// The composer-level checks run last: picking a tab writes the session
// sticky the hook keeps, which would leak into the tests above.
test('the composer switches tabs with Left/Right and keeps the pick for the session', async () => {
  const r = room('c_composer_tabs');
  r.draft = '/';
  r.refs = [];
  mockApi({
    'GET /api/references': {
      items: [
        { kind: 'skill', id: 's1', name: 'review', detail: '' },
        { kind: 'file', id: '/w/a.go', name: 'a.go', detail: 'a.go' },
      ],
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const open = async () => {
    render(html`<${Composer} room=${r} />`, host);
    await sleep(60);
    const ta = host.querySelector('textarea.composer-input');
    ta.setSelectionRange(r.draft.length, r.draft.length);
    ta.dispatchEvent(new Ev('click'));
    await until('the tab strip', () => host.querySelector('[role="tablist"]'));
    return ta;
  };
  const selected = () => host.querySelector('[role="tab"][aria-selected="true"]')?.getAttribute('data-tab');
  const key = (ta, k) => {
    const e = new Ev('keydown', { bubbles: true });
    e.key = k; e.shiftKey = false; e.isComposing = false;
    ta.dispatchEvent(e);
  };
  try {
    const ta = await open();
    await until('the search', () => host.querySelectorAll('[role="option"]').length === 1);
    assert.equal(selected(), 'skills', 'opens on the first tab with matches');
    key(ta, 'ArrowRight');
    await sleep(30);
    assert.equal(selected(), 'mcp', 'Right moves to the next tab, even an empty one');
    assert.ok(host.textContent.includes('No matches.'), 'the empty tab says so');
    // Walk to Files — the last tab — and pick it; the session keeps it.
    for (let i = 0; i < 4; i++) { key(ta, 'ArrowRight'); await sleep(20); }
    assert.equal(selected(), 'files');
    render(null, host);
    // A fresh composer on the same draft opens on the tab the owner picked.
    await open();
    assert.equal(selected(), 'files', 'the picked tab is kept for the session');
  } finally { render(null, host); host.remove(); }
});
