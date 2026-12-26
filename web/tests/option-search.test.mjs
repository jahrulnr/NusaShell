// OptionSearch is the shared searchable picker: a trigger opens a Popover
// with a search input, a pinned none row, and a WindowedList, so a
// 5,000-row collection mounts only the window on screen. These tests pin
// the contract the two callers (the automation result-chat picker and the
// agent's session-default model picker) rely on.
import { sleep } from './env.mjs';
import { installDOM, doc, Ev, Element } from './dom.mjs';
import { inLayout } from './viewport.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { OptionSearch } from '../components/option-search.js';

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const key = (el, k) => fire(el, 'keydown', { key: k });
const options = () => [...doc.querySelectorAll('[role="option"]')];
// The shim's selector engine splits on whitespace, so an attribute value
// with a space cannot be selected — match it by hand (contacts.test.mjs
// does the same).
const searchInput = () => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Pick one');

function Harness({ os }) {
  return html`<${OptionSearch} label=${os.label || 'Pick one'} value=${os.value || ''} text=${os.text || 'Choose'}
    none=${os.none || { value: '', text: 'None' }} items=${os.items || []} query=${os.query || ''}
    onQuery=${os.onQuery} status=${os.status || 'ready'} hasMore=${!!os.hasMore} onMore=${os.onMore}
    onRetry=${os.onRetry} onOpen=${os.onOpen} onPick=${os.onPick} placeholder=${os.placeholder || 'Search'}
    emptyText=${os.emptyText || 'Nothing here.'} disabled=${os.disabled} />`;
}

const mount = (os = {}) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Harness} os=${os} />`, host);
  return host;
};

const triggerOf = (host) => host.querySelector('button[aria-haspopup="listbox"]');
const openPicker = async (host) => {
  const trigger = triggerOf(host);
  assert.ok(trigger, 'the trigger rendered');
  fire(trigger, 'click', { detail: 0 });
  await sleep(50);
  return trigger;
};

beforeEach(() => {
  doc.body.innerHTML = '';
});

test('O1 a 5,000-item list mounts at most 40 options', async () => {
  const big = Array.from({ length: 5000 }, (_, i) => ({ value: `m${i}`, text: `Model ${i}` }));
  const host = mount({ items: big });
  try {
    await openPicker(host);
    const count = options().length;
    assert.ok(count <= 40, `mounted ${count} [role=option] rows`);
    assert.ok(count > 10, 'the window still shows a screen of rows');
    assert.ok(doc.querySelectorAll('[data-windowed-row]').length <= 40, 'the windowed rows stay bounded too');
    assert.ok(doc.querySelector('[role="listbox"]'), 'the list root is a listbox');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('O2 arrows move the active row through none and items; Enter picks it once and closes', async () => {
  const picked = [];
  const host = mount({
    items: [{ value: 'a', text: 'Alpha' }, { value: 'b', text: 'Beta' }, { value: 'c', text: 'Gamma' }],
    onPick: (v) => picked.push(v),
  });
  try {
    const trigger = await openPicker(host);
    const input = searchInput();
    assert.ok(input, 'the search input is in the popover');
    // active starts on the none row: ArrowUp stays, ArrowDown walks items.
    key(input, 'ArrowUp');
    key(input, 'ArrowDown');
    key(input, 'ArrowDown');
    key(input, 'ArrowUp');
    await sleep(20);
    assert.equal(doc.querySelectorAll('[data-active="true"]').length, 1, 'one row is active');
    assert.ok(doc.querySelector('[data-active="true"]').textContent.includes('Alpha'), 'the active row is the first item');
    key(input, 'Enter');
    await sleep(30);
    assert.deepEqual(picked, ['a'], 'Enter picked the active row once');
    assert.equal(trigger.getAttribute('aria-expanded'), 'false', 'the popover closed');
    assert.equal(options().length, 0, 'the options unmounted with the popover');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('O3 Escape closes the popover and focus returns to the trigger', async () => {
  const host = mount({ items: [{ value: 'a', text: 'Alpha' }] });
  try {
    const trigger = await openPicker(host);
    const input = searchInput();
    assert.equal(doc.activeElement, input, 'the search input took focus on open');
    key(input, 'Escape');
    await sleep(30);
    assert.equal(trigger.getAttribute('aria-expanded'), 'false', 'Escape closed the popover');
    assert.equal(doc.activeElement, trigger, 'focus went back to the trigger');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('O4 the none row stays first and visible for an empty items list', async () => {
  const host = mount({ items: [], none: { value: '', text: 'No pick' }, emptyText: 'Nothing here.' });
  try {
    await openPicker(host);
    const rows = options();
    assert.equal(rows.length, 1, 'only the pinned none row is an option');
    assert.ok(rows[0].textContent.includes('No pick'), 'the none row shows its text');
    assert.ok(doc.body.textContent.includes('Nothing here.'), 'the empty text shows');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('O5 status lines: loading, error with Retry, ready+empty', async () => {
  let retried = 0;
  const host = mount({ status: 'loading', items: [{ value: 'a', text: 'Alpha' }], onRetry: () => { retried++; } });
  try {
    await openPicker(host);
    assert.ok(doc.body.textContent.includes('Searching…'), 'loading shows Searching…');
  } finally {
    render(null, host);
    host.remove();
  }

  const host2 = mount({ status: 'error', items: [], onRetry: () => { retried++; } });
  try {
    await openPicker(host2);
    assert.ok(doc.body.textContent.includes('Could not load.'), 'error shows the failure line');
    const retry = [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Retry');
    assert.ok(retry, 'the error offers Retry');
    fire(retry, 'click', { detail: 0 });
    await sleep(20);
    assert.equal(retried, 1, 'Retry called onRetry');
  } finally {
    render(null, host2);
    host2.remove();
  }

  const host3 = mount({ status: 'ready', items: [], emptyText: 'Nothing here.' });
  try {
    await openPicker(host3);
    assert.ok(doc.body.textContent.includes('Nothing here.'), 'ready+empty shows emptyText');
    assert.ok(!doc.body.textContent.includes('Searching…'), 'no loading line when ready');
  } finally {
    render(null, host3);
    host3.remove();
  }
});

test('O6 onOpen fires once each time the popover opens', async () => {
  let opens = 0;
  const host = mount({ items: [{ value: 'a', text: 'Alpha' }], onOpen: () => { opens++; } });
  try {
    const trigger = await openPicker(host);
    assert.equal(opens, 1, 'first open fired onOpen once');
    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    assert.equal(trigger.getAttribute('aria-expanded'), 'false', 'second click closed');
    await openPicker(host);
    assert.equal(opens, 2, 'reopening fired onOpen again, once');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('O7 a desktop open uses the top layer so the panel has popover auto and no flow overlay', () => inLayout('desktop', async () => {
  const prevHtml = globalThis.HTMLElement;
  const prevWidth = globalThis.innerWidth;
  const prevMatch = globalThis.matchMedia;
  globalThis.HTMLElement = Element;
  globalThis.innerWidth = 1280;
  globalThis.matchMedia = (query) => ({
    matches: query.includes('min-width'),
    addEventListener() {},
    removeEventListener() {},
  });
  Object.defineProperty(Element.prototype, 'popover', {
    configurable: true,
    get() { return this.getAttribute('popover'); },
    set(v) { if (v == null || v === false) this.removeAttribute('popover'); else this.setAttribute('popover', v === true ? 'auto' : String(v)); },
  });
  const host = mount({ items: [{ value: 'a', text: 'Alpha' }] });
  try {
    const wrap = host.querySelector('.relative');
    const rect = () => ({ top: 200, bottom: 230, left: 100, right: 276, width: 176, height: 30 });
    wrap.getBoundingClientRect = rect;
    triggerOf(host).getBoundingClientRect = rect;
    await openPicker(host);
    await sleep(20);
    const panel = doc.querySelector('[role="dialog"]');
    assert.ok(panel, 'the picker panel rendered');
    assert.equal(panel.getAttribute('popover'), 'auto');
    assert.equal(panel.hasAttribute('data-overlay'), false);
  } finally {
    delete Element.prototype.popover;
    delete Element.prototype.showPopover;
    globalThis.HTMLElement = prevHtml;
    globalThis.innerWidth = prevWidth;
    globalThis.matchMedia = prevMatch;
    render(null, host);
    host.remove();
  }
}));
