// FolderBrowser names its scroll owner. Panel mode lets the listing fill the
// space between the header and footer — it grows and scrolls itself, so the
// footer sits at the panel's bottom — identical across entry counts and
// states. Both modes give the path row as an input: Enter or blur navigates,
// Escape restores, a failed path keeps the typed text. List mode only caps
// the list's height.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import * as ui from '../components/ui.js';
import { FolderBrowser } from '../components/folders.js';

const MANY = ['sub', ...Array.from({ length: 40 }, (_, i) => `dir-${i}`)];
const listing = (path, names) => ({
  path,
  parent: path.replace(/\/[^/]+$/, '') || '/',
  roots: [],
  truncated: false,
  entries: names.map((name) => ({ name, path: `${path}/${name}`, hidden: false })),
});
function serveFolders() {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const path = new URL(call.url, 'http://localhost').searchParams.get('path') || '/a';
      return [200, listing(path, path === '/a' ? MANY : ['deep'])];
    },
  });
}
const host = () => {
  const h = doc.createElement('div');
  doc.body.appendChild(h);
  return h;
};
// scrollers answers every element under node (node included) that scrolls.
const scrollers = (node) => [node, ...node.querySelectorAll('*')].filter((n) => /(^| )overflow-(y-)?auto( |$)/.test(n.className || ''));
// region is the fill listing region panel mode renders: it grows between
// the header and footer and is the panel's own scroll owner.
const region = (node) => [...node.querySelectorAll('*')].find((n) => /\bflex-1\b/.test(n.className || '') && /\bmin-h-0\b/.test(n.className || '') && /\boverflow-y-auto\b/.test(n.className || ''));
const browser = (scroll, props = {}) => html`<${FolderBrowser} scroll=${scroll} title="Test" start=${props.start || ''}
  onPick=${props.onPick || (() => {})} onCancel=${() => {}} />`;
const inPopover = (scroll, props) => html`<${ui.Popover} open=${true} placement="top-start" label="Working directory">${browser(scroll, props)}</${ui.Popover}>`;
const inBody = (scroll, props) => html`<div class="px-5">${browser(scroll, props)}</div>`;
const setInput = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const key = (k) => Object.assign(new Ev('keydown', { bubbles: true }), { key: k });
// pathInput finds the panel-mode path field; the shim's selector parser
// splits on spaces, so the quoted aria-label value cannot be a selector.
const pathInput = (node) => [...node.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Folder path');
// shown answers the input's text: before any typing the shim carries it as
// the value attribute; once a test sets .value the property takes over.
const shown = (el) => el.value !== undefined ? el.value : el.getAttribute('value');
const isDisabled = (el) => el.disabled === true || el.hasAttribute('disabled');

test('panel mode: the listing fills the panel between the header and footer and scrolls itself', async () => {
  serveFolders();
  const h = host();
  render(inPopover('panel'), h);
  await sleep(20);
  const dialog = doc.querySelector('[role="dialog"]');
  assert.ok(dialog, 'the panel is open');
  const reg = region(dialog);
  assert.ok(reg, 'the fill listing region exists');
  assert.match(reg.className, /\bflex-1\b/, 'the region grows');
  assert.match(reg.className, /\bmin-h-0\b/, 'the region can shrink');
  assert.doesNotMatch(reg.className, /\bh-72\b/, 'the region has no fixed height');
  assert.match(reg.className, /overflow-y-auto/, 'the region scrolls itself');
  assert.match(reg.parentElement.className, /\bflex-1\b/, 'the browser root grows too');
  const input = pathInput(dialog);
  const cancel = [...dialog.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Cancel');
  const use = [...dialog.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use this folder');
  assert.ok(input && cancel && use, 'path input and footer buttons exist');
  for (const el of [input, cancel, use]) assert.ok(!reg.contains(el), 'header and footer stay outside the region');
  render(null, h);
});

test('list mode: the list is the only scroll owner, and it is the capped one', async () => {
  serveFolders();
  const h = host();
  render(inBody('list'), h);
  await sleep(20);
  const owners = scrollers(h);
  assert.equal(owners.length, 1);
  assert.match(owners[0].className, /max-h-\[min\(18rem,34dvh\)\]/, 'the owner is the list under its height cap');
  assert.doesNotMatch(owners[0].className, /\bh-72\b/, 'list mode keeps no fixed height');
  render(null, h);
});

test('a browser with no scroll mode does not render: the caller names the owner', () => {
  assert.throws(() => render(html`<${FolderBrowser} title="Test" />`, host()), /scroll must be "panel" or "list"/);
});

// The listing region's classes never depend on what it holds: the same
// fill-and-scroll classes in every state the contract names.
test('panel mode: the fill region is identical across 0, 3, and 40 entries and in loading and error states', async () => {
  const counts = {
    '/empty': [],
    '/three': ['a', 'b', 'c'],
    '/forty': Array.from({ length: 40 }, (_, i) => `d${i}`),
    '/missing': '404',
  };
  const routes = (delay = 0) => mockApi({
    'GET /api/fs/browse': async (call) => {
      if (delay) await sleep(delay);
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/empty';
      if (counts[p] === '404') return [404, { code: 'not_found', detail: 'no such folder' }];
      const names = counts[p] || [];
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: names.map((n) => ({ name: n, path: `${p}/${n}`, hidden: false })) }];
    },
  });
  const clsAt = async (start) => {
    const h = host();
    render(inPopover('panel', { start }), h);
    await sleep(30);
    const cls = region(doc)?.className || '';
    render(null, h);
    return cls;
  };
  for (const start of ['/empty', '/three', '/forty', '/missing']) {
    routes();
    const cls = await clsAt(start);
    assert.match(cls, /\bflex-1\b/, `${start} keeps its grow`);
    assert.match(cls, /\bmin-h-0\b/, `${start} keeps its shrink`);
    assert.doesNotMatch(cls, /\bh-72\b/, `${start} has no fixed height`);
    assert.match(cls, /overflow-y-auto/, `${start} keeps its own scroller`);
  }
  // Loading: a slow answer still renders the same region.
  routes(80);
  const h = host();
  render(inPopover('panel', { start: '/three' }), h);
  await sleep(10);
  const cls = region(doc)?.className || '';
  assert.match(cls, /\bflex-1\b/, 'loading keeps its grow');
  assert.match(cls, /\bmin-h-0\b/, 'loading keeps its shrink');
  assert.doesNotMatch(cls, /\bh-72\b/, 'loading has no fixed height');
  assert.match(cls, /overflow-y-auto/, 'loading keeps its own scroller');
  render(null, h);
});

for (const scroll of ['panel', 'list']) {
  test(`a new listing starts at the top of its scroll owner (${scroll})`, async () => {
    serveFolders();
    const h = host();
    render(scroll === 'panel' ? inPopover(scroll) : inBody(scroll), h);
    await sleep(20);
    const owner = scroll === 'panel' ? region(doc) : scrollers(h)[0];
    owner.scrollTop = 120;
    [...h.querySelectorAll('button')].find((b) => b.textContent.trim() === 'sub').click();
    await sleep(20);
    assert.equal(owner.scrollTop, 0, 'the new folder starts at its top');
    render(null, h);
  });
}

test('panel mode: the path input navigates on Enter, restores on Escape, and keeps text on a failed path', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/start';
      if (p === '/missing') return [404, { code: 'not_found', detail: 'no such folder' }];
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: [] }];
    },
  });
  const h = host();
  render(inPopover('panel', { start: '' }), h);
  await sleep(20);
  // Rerenders can replace the input node, so every step re-queries it.
  const input = () => pathInput(doc.querySelector('[role="dialog"]'));
  assert.equal(shown(input()), '/start', 'the input shows the current path');
  // Enter navigates to the typed path.
  setInput(input(), '/typed');
  await sleep(30);
  input().dispatchEvent(key('Enter'));
  await sleep(60);
  assert.equal(shown(input()), '/typed', 'Enter browsed the typed path');
  // Escape restores the previous path.
  setInput(input(), '/discarded');
  await sleep(30);
  input().dispatchEvent(key('Escape'));
  await sleep(30);
  assert.equal(shown(input()), '/typed', 'Escape restored the current path');
  // A failed path shows the error and keeps the typed text.
  setInput(input(), '/missing');
  await sleep(30);
  input().dispatchEvent(key('Enter'));
  await sleep(60);
  assert.equal(shown(input()), '/missing', 'the failed path keeps its text');
  assert.ok(doc.querySelector('[role="dialog"]').textContent.includes('Folder not found'), 'the not-found error shows');
  render(null, h);
});

test('panel mode: blur navigates a changed path, and "Use this folder" picks a typed path after browsing it', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/start';
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: [] }];
    },
  });
  const picked = [];
  const h = host();
  render(inPopover('panel', { start: '', onPick: (p) => picked.push(p) }), h);
  await sleep(20);
  const dialog = () => doc.querySelector('[role="dialog"]');
  const input = () => pathInput(dialog());
  // Blur with an unchanged path does not browse again.
  const browseCalls = () => calls.filter((c) => c.url.includes('/api/fs/browse')).length;
  const n0 = browseCalls();
  input().dispatchEvent(new Ev('focusout', { bubbles: true }));
  await sleep(30);
  assert.equal(browseCalls(), n0, 'an unchanged blur does not browse');
  // Blur with a changed path navigates.
  setInput(input(), '/blurred');
  await sleep(30);
  input().dispatchEvent(new Ev('focusout', { bubbles: true }));
  await sleep(60);
  assert.equal(shown(input()), '/blurred', 'blur browsed the typed path');
  // "Use this folder" with typed-but-unnavigated text picks the resolved path.
  setInput(input(), '/picked');
  await sleep(30);
  [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use this folder').click();
  await sleep(60);
  assert.deepEqual(picked, ['/picked'], 'the typed path was browsed, then picked');
  render(null, h);
});

test('list mode: the path row is the same input — it shows the path, Enter browses, Escape restores', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/start';
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: [] }];
    },
  });
  const h = host();
  render(inBody('list', { start: '' }), h);
  await sleep(20);
  // The path is an input value, not a span label.
  const input = () => pathInput(h);
  assert.ok(input(), 'list mode renders the path input');
  assert.equal(shown(input()), '/start', 'the input shows the current path');
  assert.ok(![...h.querySelectorAll('span')].some((s) => s.getAttribute('title') === '/start'), 'no span carries the path');
  // Enter browses the typed path.
  setInput(input(), '/typed');
  await sleep(30);
  input().dispatchEvent(key('Enter'));
  await sleep(60);
  assert.equal(shown(input()), '/typed', 'Enter browsed the typed path');
  // Escape restores the current path.
  setInput(input(), '/discarded');
  await sleep(30);
  input().dispatchEvent(key('Escape'));
  await sleep(30);
  assert.equal(shown(input()), '/typed', 'Escape restored the current path');
  render(null, h);
});

test('list mode: "Use this folder" picks a typed path after browsing it', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/start';
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: [] }];
    },
  });
  const picked = [];
  const h = host();
  render(inBody('list', { start: '', onPick: (p) => picked.push(p) }), h);
  await sleep(20);
  const input = () => pathInput(h);
  setInput(input(), '/picked');
  await sleep(30);
  [...h.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use this folder').click();
  await sleep(60);
  assert.deepEqual(picked, ['/picked'], 'the typed path was browsed, then picked');
  render(null, h);
});

// At a Windows drive root with other drives beside it, Up opens the drive
// list — drives are folder rows, the field empties for typing, and the
// pick button waits for a real folder (#351). No drive buttons live in
// the header.
test('panel mode: Up at a drive root lists the drives and the pick button waits', async () => {
  const winRoots = [{ name: 'C:', path: 'C:\\' }, { name: 'D:', path: 'D:\\' }];
  mockApi({
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || 'C:\\';
      if (p === 'C:\\' || p === 'D:\\') return [200, { path: p, parent: '', roots: winRoots, truncated: false, entries: [] }];
      return [200, { path: p, parent: '/', roots: [], truncated: false, entries: [] }];
    },
  });
  const h = host();
  render(inPopover('panel', { start: 'C:\\' }), h);
  await sleep(30);
  const dialog = () => doc.querySelector('[role="dialog"]');
  const up = () => [...dialog().querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Parent folder');
  const pick = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use this folder');
  const input = () => pathInput(dialog());
  await sleep(20);
  assert.equal(isDisabled(up()), false, 'Up stays enabled at a drive root with drives beside it');
  assert.equal([...dialog().querySelectorAll('button')].some((b) => ['C:', 'D:', '/'].includes(b.textContent.trim())), false, 'a drive button rendered');
  up().click();
  await sleep(20);
  assert.ok([...dialog().querySelectorAll('button')].some((b) => b.textContent.trim() === 'D:'), 'the D: drive row never rendered');
  assert.equal(input().getAttribute('placeholder'), 'Drives');
  assert.equal(shown(input()), '', 'the path field emptied');
  assert.equal(isDisabled(up()), true, 'Up is disabled in the drive list');
  assert.equal(isDisabled(pick()), true, 'the pick button is disabled in the drive list');
  [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'D:').click();
  await sleep(40);
  assert.equal(isDisabled(pick()), false, 'the pick button re-enabled after browsing D:\\');
  render(null, h);
});
