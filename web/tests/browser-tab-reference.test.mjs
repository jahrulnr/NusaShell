// Browser tabs as composer references (#202): the strip's drag payload, the
// "Reference in message" action, the "/" menu rows the server returns, and
// the chip's label with its URL tooltip.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();

import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BrowserPanel } = await import('../components/browser.js');
const { useReferenceChoices } = await import('../components/references.js');
const { room, freshRoom } = await import('../lib/chat.js');
const { DRAG_KINDS, dragKind, readDrag, setDrag } = await import('../lib/dnd.js');
const { browserTabCandidate } = await import('../lib/browsertabs.js');
const { insertReference, referencesForSend, referenceLabel, referenceURL, KIND_LABEL } = await import('../lib/references.js');
const { withRefSentinels, applyRefHighlights } = await import('../lib/usermark.js');

// A DataTransfer as a drag handler sees it: types listed, data kept per type.
class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const TABS = [
  { id: 't1', url: 'https://a.test/', title: 'Alpha', active: true },
  { id: 't2', url: 'https://github.com/jahrulnr/NusaShell', title: 'GitHub - NusaShell', active: false },
];

function browser() {
  return {
    id: 'c1', open: true, panel: true, page: { url: 'https://a.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
  };
}

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

// mountPanel renders the live panel and answers its socket with a state
// frame carrying the given tabs — the strip's whole input.
async function mountPanel(r, tabs) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const opened = sockets.length;
  render(html`<${BrowserPanel} room=${r} browser=${browser()} />`, host);
  await until('the live socket', () => sockets.length > opened);
  const sock = sockets.at(-1);
  sock.open();
  sock.serve({ type: 'hello', viewer: 'v1' });
  sock.serve({
    type: 'state',
    page: { url: 'https://a.test/', width: 1280, height: 800, loading: false },
    device: { preset: 'desktop', width: 1280, height: 800 },
    lease: { controller: 'v1', agentLock: false },
    profile: 'default',
    tabs,
  });
  await until('the tab strip', () => host.querySelector('[role="tablist"]'));
  return { host, sock, done: () => { render(null, host); host.remove(); } };
}

// tabButton is the strip's tab control for an id; its parent div is the row.
const tabButton = (host, id) => host.querySelector('[id="browser-tab-' + id + '"]');

beforeEach(() => {
  calls.length = 0;
  state.sidebarOpen = false;
  state.toasts = [];
  mockApi({
    'GET /api/conversations/': { data: [] },
    'GET /api/browser/profiles': { data: [] },
    'GET /api/references': { items: [] },
  });
});

test('a tab drag carries exactly kind, id, label and url', () => {
  assert.ok(DRAG_KINDS.includes('browser_tab'), 'the composer accepts a tab drop');
  const e = { dataTransfer: new FakeTransfer() };
  setDrag(e, browserTabCandidate(TABS[1]));
  assert.equal(dragKind(e.dataTransfer), 'browser_tab');
  assert.deepEqual(
    JSON.parse(e.dataTransfer.getData('application/x-nusashell-drag+browser_tab')),
    { kind: 'browser_tab', id: 't2', label: 'GitHub - NusaShell', url: 'https://github.com/jahrulnr/NusaShell' });
  assert.deepEqual(readDrag(e.dataTransfer), {
    kind: 'browser_tab', id: 't2', name: '', detail: '',
    label: 'GitHub - NusaShell', url: 'https://github.com/jahrulnr/NusaShell',
  });
});

test('the dropped or picked tab becomes a reference that carries its url to the wire', () => {
  const candidate = browserTabCandidate(TABS[1]);
  const next = insertReference('see', 3, candidate, []);
  assert.equal(next.text, 'see GitHub - NusaShell');
  assert.deepEqual(next.refs, [{
    kind: 'browser_tab', id: 't2', label: 'GitHub - NusaShell',
    start: 4, end: 22, url: 'https://github.com/jahrulnr/NusaShell',
  }]);
  assert.deepEqual(referencesForSend(next.text, next.refs), [{
    kind: 'browser_tab', id: 't2', label: 'GitHub - NusaShell',
    start: 4, end: 22, url: 'https://github.com/jahrulnr/NusaShell',
  }]);
  // The "/" menu row shape ({name, detail}) resolves to the same label and url.
  const row = { kind: 'browser_tab', id: 't2', name: 'GitHub - NusaShell', detail: 'https://github.com/jahrulnr/NusaShell' };
  assert.equal(referenceLabel(row, '/'), 'GitHub - NusaShell');
  assert.deepEqual(referenceURL(row), { url: 'https://github.com/jahrulnr/NusaShell' });
  assert.deepEqual(referenceURL({ kind: 'file', detail: 'src/a.go' }), {});
  assert.deepEqual(referenceURL({ kind: 'browser_tab', id: 't2', name: 'X' }), {});
});

test('a tab with a server id drags as browser_tab through the shared wrapper', async () => {
  const r = room('c_tabdrag');
  const { host, done } = await mountPanel(r, TABS);
  try {
    const box = tabButton(host, 't2').parentElement;
    assert.equal(box.getAttribute('data-reference-kind'), 'browser_tab');
    assert.equal(box.getAttribute('draggable'), 'true');
    const e = new Ev('dragstart');
    e.dataTransfer = new FakeTransfer();
    box.dispatchEvent(e);
    assert.deepEqual(readDrag(e.dataTransfer), {
      kind: 'browser_tab', id: 't2', name: '', detail: '',
      label: 'GitHub - NusaShell', url: 'https://github.com/jahrulnr/NusaShell',
    });
  } finally { done(); }
});

test('a single tab is listed and referenced like any other', async () => {
  const { host, done } = await mountPanel(room('c_tabsingle'), [TABS[0]]);
  try {
    assert.equal(host.querySelectorAll('[role="tab"]').length, 1);
    const box = tabButton(host, 't1').parentElement;
    assert.equal(box.getAttribute('data-reference-kind'), 'browser_tab');
    assert.equal(box.getAttribute('draggable'), 'true');
  } finally { done(); }
});

test('"Reference in message" queues the tab reference and the composer lands the same chip', async () => {
  const r = room('c_tabref');
  r.draft = 'what is on';
  r.refs = [];
  state.route = { view: 'chat', id: 'c_tabref' };
  state.pendingReferences = {};
  const { host, done } = await mountPanel(r, TABS);
  const composerHost = doc.createElement('div');
  doc.body.appendChild(composerHost);
  const { Composer } = await import('../components/composer.js');
  render(html`<${Composer} room=${r} />`, composerHost);
  try {
    const box = tabButton(host, 't2').parentElement;
    const menuBtn = [...box.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Tab actions');
    assert.ok(menuBtn, 'the tab offers its actions menu');
    menuBtn.click();
    await until('the menu row', () => [...host.querySelectorAll('button')].some((b) => (b.textContent || '').trim() === 'Reference in message'));
    [...host.querySelectorAll('button')].find((b) => (b.textContent || '').trim() === 'Reference in message').click();
    await sleep(60);
    assert.equal(r.draft, 'what is on GitHub - NusaShell');
    assert.equal(r.refs.length, 1);
    assert.equal(r.refs[0].kind, 'browser_tab');
    assert.equal(r.refs[0].id, 't2');
    assert.equal(r.refs[0].label, 'GitHub - NusaShell');
    assert.equal(r.refs[0].url, 'https://github.com/jahrulnr/NusaShell');
    // The reference names the tab; it does not switch to it — no select call.
    assert.equal(calls.filter((c) => c.method === 'PUT' && c.url.includes('/browser/tabs/')).length, 0,
      'no tab was selected: ' + JSON.stringify(calls.map((c) => c.method + ' ' + c.url)));
  } finally {
    render(null, composerHost);
    composerHost.remove();
    done();
  }
});

// ChoicesHarness renders what the "/" picker would list for the room: the
// tab strip and every tab's rows, so a test sees the whole answer.
function ChoicesHarness({ r }) {
  const choices = useReferenceChoices(r, { start: 0, end: 1, prefix: '/', query: '' }, []);
  return html`<div data-choices>${(choices.tabs || []).map((t) => html`<div key=${t.key} data-tab=${t.key}>${t.items.map((c) => html`<span key=${c.kind + c.id} data-kind=${c.kind} data-name=${c.name} data-detail=${c.detail || ''}></span>`)}</div>`)}</div>`;
}

test('the "/" menu lists browser_tab rows only when the server returns them', async () => {
  const r = room('c_tabmenu');
  mockApi({
    'GET /api/references': {
      items: [
        { kind: 'browser_tab', id: 't1', name: 'Alpha', detail: 'https://a.test/' },
        { kind: 'browser_tab', id: 't2', name: '', detail: 'https://github.com/jahrulnr/NusaShell' },
        { kind: 'file', id: '/w/a.go', name: 'a.go', detail: 'a.go' },
      ],
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ChoicesHarness} r=${r} />`, host);
  await until('the browser tab rows', () => host.querySelectorAll('[data-tab="browser"] [data-kind="browser_tab"]').length === 2);
  const names = [...host.querySelectorAll('[data-tab="browser"] [data-kind="browser_tab"]')].map((el) => el.getAttribute('data-name'));
  assert.deepEqual(names, ['Alpha', 'github.com'], 'a blank title falls back to the tab naming rule');
  assert.equal(host.querySelectorAll('[data-tab="files"] [data-kind="file"]').length, 1);
  // The request named the room, so the server could offer its tabs.
  assert.ok(calls.some((c) => c.url.startsWith('/api/references') && c.url.includes('conversationId=c_tabmenu')), 'the place went with the query');
  render(null, host);
  host.remove();

  // With no browser_tab rows in the answer, none are shown.
  const r2 = room('c_tabmenu2');
  mockApi({ 'GET /api/references': { items: [{ kind: 'file', id: '/w/b.go', name: 'b.go', detail: 'b.go' }] } });
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${ChoicesHarness} r=${r2} />`, host2);
  await until('the file row', () => host2.querySelectorAll('[data-tab="files"] [data-kind="file"]').length === 1);
  assert.equal(host2.querySelectorAll('[data-tab="browser"] [data-kind="browser_tab"]').length, 0, 'no session rows, no tab rows');
  render(null, host2);
  host2.remove();
});

test('the "/" menu asks for a draft\'s tabs by its browser id, never a thread\'s', async () => {
  const refCalls = () => calls.filter((c) => c.url.startsWith('/api/references'));
  // A thread not started yet has no conversation id: the browser it opened
  // is what its first send will carry, so the request names that instead.
  const draft = freshRoom();
  draft.draftBrowserId = 'c_draft';
  mockApi({ 'GET /api/references': { items: [] } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ChoicesHarness} r=${draft} />`, host);
  try {
    await until('the draft references request', () => refCalls().length > 0);
    const draftCall = refCalls()[0];
    assert.ok(draftCall.url.includes('browserId=c_draft'), draftCall.url);
    assert.equal(draftCall.url.includes('conversationId'), false, `a draft named a room: ${draftCall.url}`);
  } finally {
    render(null, host);
    host.remove();
  }

  // An open thread sends its own id; a browser id beside it changes nothing.
  calls.length = 0;
  const open = room('c_openmenu');
  open.draftBrowserId = 'c_draft';
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${ChoicesHarness} r=${open} />`, host2);
  try {
    await until('the room references request', () => refCalls().length > 0);
    const openCall = refCalls()[0];
    assert.ok(openCall.url.includes('conversationId=c_openmenu'), openCall.url);
    assert.equal(openCall.url.includes('browserId'), false, `a room sent a browser id: ${openCall.url}`);
  } finally {
    render(null, host2);
    host2.remove();
  }
});

test('a sent browser_tab chip shows its label and hovers its URL; no URL, no tooltip', () => {
  const label = 'GitHub - NusaShell';
  const text = 'see ' + label + ' now';
  const start = text.indexOf(label);
  const refs = [{ kind: 'browser_tab', id: 't2', label, start, end: start + label.length, url: 'https://github.com/jahrulnr/NusaShell' }];
  const root = doc.createElement('div');
  root.innerHTML = '<p>' + withRefSentinels(text, refs) + '</p>';
  applyRefHighlights(root, refs);
  const chip = root.querySelector('span.useref');
  assert.equal(chip.textContent, label, 'the chip reads the tab title');
  assert.equal(chip.title, 'https://github.com/jahrulnr/NusaShell', 'the hover is the URL');

  const root2 = doc.createElement('div');
  const refs2 = [{ kind: 'browser_tab', id: 't2', label, start, end: start + label.length }];
  root2.innerHTML = '<p>' + withRefSentinels(text, refs2) + '</p>';
  applyRefHighlights(root2, refs2);
  const chip2 = root2.querySelector('span.useref');
  assert.equal(chip2.textContent, label);
  assert.ok(!chip2.title, 'a tab with no URL shows no tooltip');
});

test('KIND_LABEL names the kind "Browser tab"', () => {
  assert.equal(KIND_LABEL.browser_tab, 'Browser tab');
});

test('a tab shows its site icon from the server, and a globe without one or when the image breaks', async () => {
  const { host, done } = await mountPanel(room('c_tabicon'), [{ ...TABS[0], icon: 'abc' }, TABS[1]]);
  try {
    const img = (id) => tabButton(host, id).parentElement.querySelector('img');
    assert.equal(img('t1').getAttribute('src'), '/api/conversations/c1/browser/tabs/t1/icon/abc');
    assert.equal(img('t2'), null);
    img('t1').dispatchEvent(new Ev('Error'));
    await until('the globe', () => !img('t1'));
  } finally { done(); }
});
