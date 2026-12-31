// #374: the side pane's tab strip — every tab and the close button stay
// reachable at any pane width: the strip scrolls, the close button sits
// outside it, and each tab keeps its word in .sidepane-tab-label for the
// container queries to drop. Widths and outlines are proven in a real
// browser; Node has no layout.
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
// The shim has no HTMLElement global; some components duck-type with
// instanceof, so the alias popover.test.mjs uses applies here too.
globalThis.HTMLElement = Element;
import { mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { SidePane } = await import('../components/sidepane.js');

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };

async function until(what, ok, tries = 200) {
  for (let i = 0; i < tries; i++) { const v = ok(); if (v) return v; await sleep(5); }
  assert.fail('timed out waiting for ' + what);
}

// A project thread whose folder git serves: all five tabs. A plain
// thread drops projectId and the repo answer.
const room = ({ project = true } = {}) => ({
  key: 'c1', id: 'c1',
  info: { projectId: project ? 'p1' : '', workspace: '/w' },
  panes: {}, sel: {},
});

const mountPane = async (r, setPane = () => {}, repo = true, count = 5, answer) => {
  mockApi({
    'GET /api/git': answer || { roots: repo ? [{ path: '/w', available: true }] : [] },
    'GET /api/roots': { roots: ['/w'] },
    'GET /api/fs/list': { path: '/w', parent: '/', roots: [], entries: [], total: 0, offset: 0, limit: 500, hasMore: false },
  });
  const host = mount(html`<${SidePane} room=${r} browser=${{ open: false }} pane="files" setPane=${setPane} />`);
  // The Git tab appears only after the place's repo answer lands.
  await until(count + ' tabs', () => host.querySelector('[role="tablist"]') && tabs(host).length === count);
  return host;
};

const tabs = (host) => [...host.querySelector('[role="tablist"]').querySelectorAll('[role="tab"]')];
const closeButton = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Close the side pane');

beforeEach(() => {
  state.rooms = {};
  state.gitRepos = {};
  state.toasts = [];
});

test('a project thread with a repo shows all five tabs in order, close outside the strip', async () => {
  const host = await mountPane(room());
  try {
    const strip = host.querySelector('[role="tablist"]');
    assert.equal(strip.getAttribute('aria-label'), 'Side pane tabs');
    assert.deepEqual(tabs(host).map((t) => t.getAttribute('aria-label')),
      ['Browser', 'Files', 'Git', 'Board', 'Terminal']);
    const close = closeButton(host);
    assert.ok(close, 'the close button rendered');
    assert.equal(strip.contains(close), false, 'the close button must sit outside the scrolling strip');
  } finally { unmount(host); }
});

test('a plain thread drops the gated tabs', async () => {
  const host = await mountPane(room({ project: false }), () => {}, false, 3);
  try {
    assert.deepEqual(tabs(host).map((t) => t.getAttribute('aria-label')), ['Browser', 'Files', 'Terminal']);
  } finally { unmount(host); }
});

test('a truncated scan with no repository still offers the Git tab', async () => {
  const host = await mountPane(room({ project: false }), () => {}, false, 4, { roots: [], truncated: true });
  try {
    assert.deepEqual(tabs(host).map((t) => t.getAttribute('aria-label')), ['Browser', 'Files', 'Git', 'Terminal']);
  } finally { unmount(host); }
});

test('each tab keeps its aria-label and its word in .sidepane-tab-label', async () => {
  const host = await mountPane(room());
  try {
    for (const t of tabs(host)) {
      const label = t.getAttribute('aria-label');
      const word = t.querySelector('.sidepane-tab-label');
      assert.ok(word, label + ' has no .sidepane-tab-label');
      assert.equal(word.textContent, label);
      assert.equal(t.getAttribute('title'), label);
    }
  } finally { unmount(host); }
});

test('clicking a tab calls setPane with its id; clicking close calls setPane(null)', async () => {
  const picked = [];
  const host = await mountPane(room(), (p) => picked.push(p));
  try {
    tabs(host).find((t) => t.getAttribute('aria-label') === 'Git').click();
    assert.deepEqual(picked, ['git']);
    closeButton(host).click();
    assert.deepEqual(picked, ['git', null]);
  } finally { unmount(host); }
});

test('a wheel event with deltaY scrolls the strip', async () => {
  const host = await mountPane(room());
  try {
    const strip = host.querySelector('[role="tablist"]');
    strip.scrollLeft = 10;
    fire(strip, 'wheel', { deltaY: 40 });
    assert.equal(strip.scrollLeft, 50);
  } finally { unmount(host); }
});
