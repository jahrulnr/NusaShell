// The desktop thread rail: the collapse control, what the fixed actions and
// NusaBoss show as named icons, the list that folds away, and the search that
// opens from the rail. The real Sidebar is mounted and driven through its own
// buttons. The 56px width, the tooltips and the breakpoints are checked in a
// browser, not here.
import { mockApi, sleep } from './env.mjs';
import { doc, Ev, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { Sidebar } = await import('../components/sidebar.js');
const { AVATAR_PATHS } = await import('../components/avatar-icons.js');

const at = new Date().toISOString();
const byAttr = (root, name, value) => [...root.querySelectorAll(`[${name}]`)].find((el) => el.getAttribute(name) === value);
const buttonWithText = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const hasClass = (el, cls) => el.classList.contains(cls);
const toggleOf = (root) => [...root.querySelectorAll('[aria-controls="thread-list"]')].find((el) => el.getAttribute('aria-expanded') !== null);

function seed({ boss = false } = {}) {
  state.route = { view: 'home' };
  state.projects = { items: [], status: 'ready', error: null };
  state.deleting = [];
  state.writing = {};
  state.projectThreads = {};
  state.boss = boss ? { conversationId: 'c_boss', incidents: [{ id: 'i1', severity: 'urgent' }], heartbeat: { on: true } } : undefined;
  state.convs = {
    status: 'ready', error: null, total: 1, hasMore: false, more: false,
    items: [
      { id: 'c1', title: 'Parser fix', updatedAt: at, lifecycle: 'idle', runtime: 'harness', bindingStatus: 'ok', messageCount: 2 },
      ...(boss ? [{ id: 'c_boss', title: 'NusaBoss', updatedAt: at, lifecycle: 'idle', runtime: 'harness', bindingStatus: 'ok', messageCount: 2, resident: true }] : []),
    ],
  };
}

// desktop mounts the desktop Sidebar the way the App does: the rail preference is
// the parent's, and a toggle writes it and draws again in the same host element.
function desktop(folded) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const parent = { folded, toggles: 0, host };
  parent.draw = () => render(html`<${Sidebar} compact=${parent.folded} onToggleCompact=${() => {
    parent.toggles += 1;
    parent.folded = !parent.folded;
    parent.draw();
  }} />`, host);
  parent.draw();
  parent.end = () => { render(null, host); host.remove(); };
  return parent;
}

test('expanded, the collapse control names the list it shows, and the list is in view', async () => {
  seed();
  const p = desktop(false);
  try {
    await sleep(20);
    const collapse = byAttr(p.host, 'aria-controls', 'thread-list');
    assert.ok(collapse, 'the desktop sidebar has no collapse control');
    assert.equal(collapse.getAttribute('aria-label'), 'Collapse sidebar');
    assert.equal(collapse.getAttribute('aria-expanded'), 'true');
    const list = byAttr(p.host, 'id', 'thread-list');
    assert.ok(list && !hasClass(list, 'hidden'), 'the list is folded in the expanded sidebar');
    // Text that is visible names itself: no stale label or tooltip on it.
    const newThread = buttonWithText(p.host, 'New thread');
    assert.equal(newThread.getAttribute('aria-label'), null);
    assert.equal(newThread.getAttribute('data-tip'), null);
    assert.equal(byAttr(p.host, 'href', '#/settings').getAttribute('data-tip'), null);
  } finally { p.end(); }
});

test('folded, the actions are named icons, the list folds, and the same control stays', async () => {
  seed({ boss: true });
  const p = desktop(false);
  try {
    await sleep(20);
    const collapse = toggleOf(p.host);
    collapse.click();
    await sleep(20);
    assert.equal(p.toggles, 1);
    assert.ok(toggleOf(p.host) === collapse, 'the control was rebuilt, so keyboard focus would be lost');
    assert.equal(collapse.getAttribute('aria-label'), 'Expand sidebar');
    assert.equal(collapse.getAttribute('aria-expanded'), 'false');
    assert.ok(hasClass(byAttr(p.host, 'id', 'thread-list'), 'hidden'), 'the list is still in view on the rail');

    const newThread = buttonWithText(p.host, 'New thread');
    assert.equal(newThread.getAttribute('aria-label'), 'New thread');
    assert.equal(newThread.getAttribute('data-tip'), 'New thread');
    assert.ok(hasClass(newThread.querySelector('span'), 'hidden'), 'the visible text of New thread stays on the rail');
    assert.equal(byAttr(p.host, 'href', '#/settings').getAttribute('aria-label'), 'Settings');
    assert.equal(byAttr(p.host, 'href', '#/settings').getAttribute('data-tip'), 'Settings');

    const boss = p.host.querySelector('[data-boss-entry]');
    assert.equal(boss.getAttribute('aria-label'), 'NusaBoss');
    assert.equal(boss.getAttribute('data-tip'), 'NusaBoss · 1 urgent incident');
    assert.ok(boss.querySelector('.bg-bad'), 'the urgent dot is gone from NusaBoss on the rail');

    collapse.click();
    await sleep(20);
    assert.equal(collapse.getAttribute('aria-label'), 'Collapse sidebar');
    assert.equal(newThread.getAttribute('aria-label'), null, 'a label from the rail stayed on the expanded button');
    assert.equal(newThread.getAttribute('data-tip'), null, 'a tooltip from the rail stayed on the expanded button');
    assert.ok(!hasClass(byAttr(p.host, 'id', 'thread-list'), 'hidden'));
  } finally { p.end(); }
});

test('from the rail, search expands the sidebar, opens the search, and takes focus', async () => {
  seed();
  const p = desktop(true);
  try {
    await sleep(20);
    byAttr(p.host, 'aria-label', 'Search threads and projects').click();
    await sleep(20);
    assert.equal(p.toggles, 1, 'search from the rail did not expand the sidebar');
    assert.equal(p.folded, false);
    const input = p.host.querySelector('input');
    assert.ok(input, 'the search input did not open');
    assert.equal(doc.activeElement, input, 'the search input did not take focus');
  } finally { p.end(); }
});

test('expanded, search toggles as it always has and never folds the sidebar', async () => {
  seed();
  const p = desktop(false);
  try {
    await sleep(20);
    const search = byAttr(p.host, 'aria-label', 'Search threads and projects');
    search.click();
    await sleep(20);
    assert.ok(p.host.querySelector('input'), 'search did not open');
    search.click();
    await sleep(20);
    assert.equal(p.host.querySelector('input'), null, 'search did not close');
    assert.equal(p.toggles, 0, 'an expanded search folded the sidebar');
  } finally { p.end(); }
});

test('a search open before folding keeps its query, and a hand expand does not steal focus', async () => {
  seed();
  const p = desktop(false);
  try {
    await sleep(20);
    byAttr(p.host, 'aria-label', 'Search threads and projects').click();
    await sleep(20);
    const input = p.host.querySelector('input');
    input.value = 'parser';
    input.dispatchEvent(new Ev('input'));
    await sleep(20);
    toggleOf(p.host).click();
    await sleep(20);
    assert.equal(p.host.querySelector('input'), null, 'the search input stayed on the folded rail');
    toggleOf(p.host).click();
    await sleep(20);
    const again = p.host.querySelector('input');
    assert.ok(again, 'the search did not come back when the sidebar expanded');
    // The harness has no value property on a fresh input: the query is rendered as its value attribute.
    assert.equal(again.getAttribute('value'), 'parser', 'the query was lost while folded');
    assert.notEqual(doc.activeElement, again, 'a hand expand took focus for the search');
  } finally { p.end(); }
});

test('a folded rail does not load the threads of its open projects', async () => {
  seed();
  mockApi({});
  state.projects = { items: [{ id: 'p1', name: 'Alpha', folders: [], threads: 5, pinned: false }], status: 'ready', error: null };
  const p = desktop(true);
  try {
    await sleep(30);
    assert.equal(state.projectThreads.p1, undefined, 'a folded rail loaded a project it does not show');
    toggleOf(p.host).click();
    await sleep(30);
    assert.ok(state.projectThreads.p1, 'an expanded sidebar did not load its open project');
  } finally { p.end(); }
});

test('the top row is the window drag region, expanded and folded', async () => {
  seed();
  const p = desktop(false);
  try {
    await sleep(20);
    const nav = p.host.querySelector('nav');
    const row = nav?.querySelector('.window-drag');
    assert.ok(row?.textContent.includes('NusaShell'), 'the sidebar top row is not a drag region');
    toggleOf(p.host).click();
    await sleep(20);
    assert.ok(p.host.querySelector('nav .window-drag')?.textContent.includes('NusaShell'), 'the folded rail lost the drag region');
  } finally { p.end(); }
});

test('the mobile drawer keeps the full list: no rail control, no list id, names visible', async () => {
  seed();
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} />`, host);
  try {
    await sleep(20);
    assert.equal(byAttr(host, 'aria-controls', 'thread-list'), undefined, 'the drawer has a rail control');
    assert.equal(byAttr(host, 'id', 'thread-list'), undefined, 'the drawer repeats the desktop list id');
    const list = host.querySelector('.overflow-y-auto');
    assert.ok(list && !hasClass(list, 'hidden'), 'the drawer list is folded');
    assert.equal(buttonWithText(host, 'New thread').getAttribute('aria-label'), null);
  } finally { render(null, host); host.remove(); }
});

test('folded, Conversations expands the list and moves focus to the Threads heading', async () => {
  seed();
  const p = desktop(true);
  try {
    await sleep(20);
    const conversations = byAttr(p.host, 'aria-label', 'Conversations');
    assert.ok(conversations, 'the folded rail has no Conversations action');
    assert.equal(conversations.getAttribute('aria-controls'), 'thread-list');
    conversations.click();
    await sleep(20);
    assert.equal(p.toggles, 1, 'Conversations did not expand the sidebar');
    assert.equal(p.folded, false);
    assert.ok(!hasClass(byAttr(p.host, 'id', 'thread-list'), 'hidden'), 'the thread list is still folded');
    const heading = p.host.querySelector('[data-threads-row]');
    assert.equal(heading?.tagName, 'BUTTON');
    assert.match(heading?.textContent, /Threads/);
    assert.ok(doc.activeElement === heading, 'focus did not move to the Threads heading');
    assert.equal(byAttr(p.host, 'aria-label', 'Conversations'), undefined, 'an expanded sidebar still offers Conversations');
  } finally { p.end(); }
});

test('each room row shows its animal or a title letter, without the ACP robot or the label', async () => {
  seed();
  state.convs = {
    ...state.convs,
    total: 4,
    items: [
      { id: 'h1', title: 'Parser fix', label: 'fox-2', runtime: 'harness', updatedAt: at, lifecycle: 'idle', bindingStatus: 'ok', messageCount: 2 },
      { id: 'a1', title: 'Deploy review', label: 'owl', runtime: 'agent', agentId: 'claude', updatedAt: at, lifecycle: 'idle', bindingStatus: 'ok', messageCount: 2 },
      { id: 's1', title: 'Sunset render', label: 'cat', runtime: 'studio', studio: 'image', updatedAt: at, lifecycle: 'idle', bindingStatus: 'ok', messageCount: 2 },
      { id: 'c1', title: 'Research notes', label: 'galaxy', runtime: 'harness', updatedAt: at, lifecycle: 'idle', bindingStatus: 'ok', messageCount: 2 },
    ],
  };
  const p = desktop(false);
  try {
    await sleep(20);
    const expected = { h1: ['fox', 'fox-2', 'Parser fix'], a1: ['owl', 'owl', 'Deploy review'], s1: ['cat', 'cat', 'Sunset render'], c1: ['R', 'galaxy', 'Research notes'] };
    for (const [id, [glyph, label, title]] of Object.entries(expected)) {
      const row = byAttr(p.host, 'data-thread-row', id);
      assert.ok(row, `no row for ${title}`);
      const avatar = row.querySelector('[data-avatar]');
      assert.ok(avatar, `${title} has no avatar`);
      if (glyph !== 'R') {
        const path = avatar.querySelector('svg path');
        assert.equal(path?.getAttribute('d'), AVATAR_PATHS[glyph], `${title} shows the wrong icon`);
        assert.equal(avatar.textContent.trim(), '', `${title} icon avatar carries text`);
      } else {
        assert.equal(avatar.textContent.trim(), glyph, `${title} shows the wrong avatar`);
      }
      assert.ok(!row.textContent.includes(label), `${title} shows its label`);
      assert.ok(row.textContent.includes(title), `${title} lost the title that names it`);
      const robot = [...row.querySelectorAll('path')].some((path) => (path.getAttribute('d') || '').startsWith('M6 8h12'));
      assert.equal(robot, false, `${title} still shows the ACP robot`);
    }
  } finally { p.end(); }
});

// The update badge is one link to About: Core's label wins when both
// products wait, and Desktop's names itself when it is the only one.
test('the badge names the Desktop update when only Desktop has one', async () => {
  seed();
  state.update = { available: false, latest: '0.3.0' };
  state.desktopUpdate = { available: true, latest: '0.2.1' };
  const p = desktop(false);
  try {
    await sleep(20);
    const badge = byAttr(p.host, 'href', '#/settings/about');
    assert.ok(badge, 'no update badge rendered');
    assert.equal(badge.textContent.trim(), 'Desktop update · 0.2.1');
    assert.equal(badge.getAttribute('aria-label'), null, 'expanded rail needs no aria label');
  } finally {
    p.end();
    state.update = null;
    state.desktopUpdate = null;
  }
});

test('the badge keeps Core’s label when both products have an update', async () => {
  seed();
  state.update = { available: true, latest: '0.3.0' };
  state.desktopUpdate = { available: true, latest: '0.2.1' };
  const p = desktop(false);
  try {
    await sleep(20);
    const badge = byAttr(p.host, 'href', '#/settings/about');
    assert.ok(badge, 'no update badge rendered');
    assert.equal(badge.textContent.trim(), 'Update available · 0.3.0');
  } finally {
    p.end();
    state.update = null;
    state.desktopUpdate = null;
  }
});
