// Diagrams and pictures open in the preview popup: the popup mounts a fresh
// diagram or shows the picture through the one shared ZoomView, and a
// diagram's Copy as image rasterises its SVG — clipboard first, a
// diagram.png download when the browser refuses image writes.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep, fireEvent } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { openDiagram, FilePreview } = await import('../components/preview.js');
const { Markdown } = await import('../components/transcript.js');
const { copyDiagramImage, DIAGRAM_COPY_OK, DIAGRAM_COPY_FALLBACK, DIAGRAM_SOURCE_FAIL, validateDiagramSource } = await import('../lib/diagram.js');

const SRC = 'graph TD\n  A[Start] --> B[End]';
const BAD = 'graph TD\n  A --> B\n  click A callback "https://evil.example"';
const fence = (s) => '```mermaid\n' + s + '\n```';

// Pele is a vendor global the app loads in index.html; the stub mounts an
// svg the way the real engine does and records the options it was given.
const mounts = [];
globalThis.pele = {
  mount(el, _source, opts = {}) {
    const svg = doc.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('width', '100%');
    svg.setAttribute('height', '100%');
    svg.setAttribute('viewBox', '-24 -12 1600 800');
    el.appendChild(svg);
    const handle = { opts, destroy() { svg.remove(); } };
    mounts.push(handle);
    return handle;
  },
};

// Window keydown listeners, captured so a test can press + - 0 the way the
// ZoomView's own handler sees them (the env's fireEvent carries no key).
const winKeys = new Set();
const origAdd = globalThis.addEventListener;
const origRemove = globalThis.removeEventListener;
globalThis.addEventListener = (type, fn) => { if (type === 'keydown') winKeys.add(fn); return origAdd(type, fn); };
globalThis.removeEventListener = (type, fn) => { if (type === 'keydown') winKeys.delete(fn); return origRemove(type, fn); };
function pressKey(key, extra = {}) {
  const e = { key, target: doc.body, ctrlKey: false, metaKey: false, altKey: false, preventDefault() { this.defaultPrevented = true; }, ...extra };
  for (const fn of [...winKeys]) fn(e);
  return e;
}

beforeEach(() => {
  state.preview = null;
  state.route = { view: 'home' };
  state.toasts = [];
  mounts.length = 0;
});

function mount(vnode) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(vnode, host);
  return host;
}
function unmount(host) { render(null, host); host.remove(); }
function click(el) {
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  el.dispatchEvent(e);
  return e;
}
function keydown(el, key) {
  const e = new Ev('keydown', { bubbles: true });
  e.key = key;
  el.dispatchEvent(e);
  return e;
}
async function until(check, ms = 2000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  return check();
}
const zoomOf = (host) => host.querySelector('[data-zoom]')?.getAttribute('data-zoom');
// The shim's selector engine reads bare attribute names only; match the
// label in JS instead of an [aria-label="..."] selector.
const zoomBtn = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label || b.getAttribute('title') === label);

// Raster stubs: the SVG→PNG path needs an Image that loads, an
// XMLSerializer, a canvas that answers a Blob, and a clipboard that records
// what it was asked to write. restore puts the document's createElement back.
function stubRaster({ denyClipboard = false } = {}) {
  const writes = [];
  const downloads = [];
  globalThis.Image = class {
    set src(_v) { queueMicrotask(() => this.onload?.()); }
  };
  globalThis.XMLSerializer = class { serializeToString() { return '<svg xmlns="http://www.w3.org/2000/svg" width="400" height="200"></svg>'; } };
  globalThis.ClipboardItem = class { constructor(items) { this.items = items; } };
  const origCreate = doc.createElement.bind(doc);
  doc.createElement = (tag) => {
    if (tag === 'canvas') {
      return { width: 0, height: 0, getContext: () => ({ drawImage() {} }), toBlob: (cb) => cb(new Blob(['png'], { type: 'image/png' })) };
    }
    if (tag === 'a') {
      const a = origCreate(tag);
      a.click = () => downloads.push(a.download || a.href);
      return a;
    }
    return origCreate(tag);
  };
  const origCreateObjectURL = URL.createObjectURL;
  const origRevoke = URL.revokeObjectURL;
  URL.createObjectURL = () => 'blob:fake-diagram';
  URL.revokeObjectURL = () => {};
  // Node's navigator is a getter-only global; defineProperty is the only
  // way a test can hand the code under test a clipboard.
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'navigator', { value: {
    clipboard: {
      write: denyClipboard ? async () => { throw new Error('denied'); } : async (items) => { writes.push(items); },
    },
  }, configurable: true });
  return {
    writes,
    downloads,
    restore() {
      doc.createElement = origCreate;
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevoke;
      delete globalThis.Image;
      delete globalThis.XMLSerializer;
      delete globalThis.ClipboardItem;
      if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc);
      else delete globalThis.navigator;
    },
  };
}

test('a click on a rendered diagram opens the preview popup with its source', async () => {
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text=${fence(SRC)} />`);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const canvas = await until(() => host.querySelector('.diagram .canvas'));
    assert.ok(canvas, 'the transcript renders the diagram canvas');
    assert.ok(canvas.getAttribute('role') === 'button', 'the canvas is a button');
    click(canvas);
    assert.equal(state.preview?.kind, 'diagram');
    assert.equal(state.preview?.source.trim(), SRC);
    const svg = await until(() => pv.querySelector('.diagram-mount svg'));
    assert.ok(svg, 'the popup mounts a fresh diagram');
    assert.ok(mounts.some((m) => m.opts?.zoom === false), 'the popup mount leaves zoom to ZoomView');
    assert.ok(pv.textContent.includes('Diagram source'), 'the source stays reachable');
    assert.ok(pv.textContent.includes(SRC.split('\n')[0]), 'the source text is in the popup');
  } finally {
    unmount(host); unmount(pv);
  }
});

test('Enter on the focused diagram canvas opens the popup too', async () => {
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text=${fence(SRC)} />`);
  try {
    const canvas = await until(() => host.querySelector('.diagram .canvas'));
    keydown(canvas, 'Enter');
    assert.equal(state.preview?.kind, 'diagram');
    assert.equal(state.preview?.source.trim(), SRC);
  } finally {
    unmount(host);
  }
});

test('a click on a picture opens the popup with the shared zoom view', async () => {
  mockApi({
    'GET /api/conversations/c1/files': () => new Response('PNGDATA', {
      status: 200,
      headers: { 'content-type': 'image/png' },
    }),
  });
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text="![p](pic.png)" />`);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const b = await until(() => host.querySelector('[data-media-url]'));
    assert.ok(b, 'the transcript renders the picture embed');
    click(b);
    assert.equal(state.preview?.url?.includes('pic.png'), true);
    const zv = await until(() => pv.querySelector('[data-zoom-view]'));
    assert.ok(zv, 'the picture opens with the zoom view');
    assert.ok(pv.querySelector('img'), 'the picture itself is shown');
    assert.ok(zoomBtn(pv, 'Zoom in'), 'the zoom in button is labelled');
    assert.ok(zoomBtn(pv, 'Zoom out'), 'the zoom out button is labelled');
    assert.ok(zoomBtn(pv, 'Reset zoom'), 'the reset button is labelled');
  } finally {
    unmount(host); unmount(pv);
  }
});

test('zoom clamps at 4 and 0.25, and 0 resets to fit', async () => {
  openDiagram(SRC);
  const pv = mount(html`<${FilePreview} />`);
  try {
    await until(() => pv.querySelector('[data-zoom-view]'));
    for (let i = 0; i < 10; i++) click(zoomBtn(pv, 'Zoom in'));
    assert.equal(await until(() => zoomOf(pv) === '4' ? '4' : null), '4', 'zoom in clamps at 4');
    for (let i = 0; i < 20; i++) click(zoomBtn(pv, 'Zoom out'));
    assert.equal(await until(() => zoomOf(pv) === '0.25' ? '0.25' : null), '0.25', 'zoom out clamps at 0.25');
    pressKey('0');
    assert.equal(await until(() => zoomOf(pv) === '1' ? '1' : null), '1', '0 resets to fit');
    pressKey('+');
    pressKey('+');
    assert.equal(await until(() => zoomOf(pv) === String(1.25 * 1.25) ? 'ok' : null), 'ok', '+ steps by 1.25');
    pressKey('-');
    assert.equal(await until(() => zoomOf(pv) === '1.25' ? 'ok' : null), 'ok', '- steps back down');
  } finally {
    unmount(pv);
  }
});

test('the popup fits and zooms a diagram by its viewBox size', async () => {
  openDiagram(SRC);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const svg = await until(() => pv.querySelector('.diagram-mount svg'));
    assert.ok(svg, 'the popup mounts a fresh diagram');
    // The transform inner is the mount's parent: it takes the measured
    // natural size (the svg's viewBox, since its width/height are %) and
    // the fit transform.
    const inner = svg.closest('.diagram-mount').parentElement;
    await until(() => (inner.style.width === '1600px' ? true : null));
    assert.equal(inner.style.width, '1600px');
    assert.equal(inner.style.height, '800px');
    assert.match(inner.style.transform, /scale\(/);
    // A real viewport size: stub the box the shim reports as 0 and let the
    // resize listener re-measure, so fit is 800/1600 = 400/800 = 0.5.
    const vpEl = pv.querySelector('[data-zoom]');
    Object.defineProperty(vpEl, 'clientWidth', { value: 800, configurable: true });
    Object.defineProperty(vpEl, 'clientHeight', { value: 400, configurable: true });
    fireEvent('resize');
    await until(() => (inner.style.transform.includes('scale(0.5)') ? true : null));
    assert.ok(inner.style.transform.includes('scale(0.5)'), `fit transform, got ${inner.style.transform}`);
    // Zoomed out to the clamp the scale is fit × 0.25 = 0.125.
    for (let i = 0; i < 20; i++) click(zoomBtn(pv, 'Zoom out'));
    assert.equal(await until(() => zoomOf(pv) === '0.25' ? '0.25' : null), '0.25');
    await until(() => (inner.style.transform.includes('scale(0.125)') ? true : null));
    assert.ok(inner.style.transform.includes('scale(0.125)'), `clamped transform, got ${inner.style.transform}`);
  } finally {
    unmount(pv);
  }
});

test('a diagram that fails validation shows source with no zoom and no copy', async () => {
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text=${fence(BAD)} />`);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const canvas = await until(() => host.querySelector('.diagram .canvas'));
    assert.ok(host.textContent.includes(DIAGRAM_SOURCE_FAIL), 'the inline view says why');
    assert.equal(host.querySelector('[data-diagram-copy]'), null, 'no inline copy action');
    click(canvas);
    assert.equal(state.preview?.kind, 'diagram');
    const seen = await until(() => pv.textContent.includes(DIAGRAM_SOURCE_FAIL));
    assert.equal(seen, true, 'the popup shows the same wording');
    assert.equal(pv.querySelector('[data-zoom-view]'), null, 'no zoom view');
    assert.equal(pv.querySelector('[data-diagram-copy]'), null, 'no copy action');
    assert.ok([...pv.querySelectorAll('button')].every((b) => !b.textContent.includes('Copy as image')), 'no copy-as-image button');
    assert.ok(pv.textContent.includes(BAD.split('\n')[0]), 'the source stays reachable');
  } finally {
    unmount(host); unmount(pv);
  }
});

test('the inline copy button rasterises to the clipboard and says so', async () => {
  const stub = stubRaster();
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text=${fence(SRC)} />`);
  try {
    const btn = await until(() => host.querySelector('[data-diagram-copy]'));
    assert.ok(btn, 'a valid diagram offers Copy as image inline');
    click(btn);
    await until(() => state.toasts[0]?.message === DIAGRAM_COPY_OK);
    assert.equal(stub.writes.length, 1, 'the PNG went to the clipboard');
    assert.equal(stub.downloads.length, 0, 'no download on success');
  } finally {
    unmount(host);
    stub.restore();
  }
});

test('a refused clipboard write downloads diagram.png and says so', async () => {
  const stub = stubRaster({ denyClipboard: true });
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text=${fence(SRC)} />`);
  try {
    const btn = await until(() => host.querySelector('[data-diagram-copy]'));
    click(btn);
    await until(() => state.toasts[0]?.message === DIAGRAM_COPY_FALLBACK);
    assert.deepEqual(stub.downloads, ['diagram.png'], 'the PNG downloaded as diagram.png');
  } finally {
    unmount(host);
    stub.restore();
  }
});

test('the popup copy button uses the same rasterise path', async () => {
  const stub = stubRaster();
  openDiagram(SRC);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const btn = await until(() => [...pv.querySelectorAll('button')].find((b) => b.textContent.includes('Copy as image')));
    assert.ok(btn, 'the popup offers Copy as image');
    click(btn);
    await until(() => state.toasts[0]?.message === DIAGRAM_COPY_OK);
    assert.equal(stub.writes.length, 1);
  } finally {
    unmount(pv);
    stub.restore();
  }
});

test('copyDiagramImage answers download when the browser has no image clipboard', async () => {
  const stub = stubRaster();
  Object.defineProperty(globalThis, 'navigator', { value: {}, configurable: true });
  try {
    const svg = doc.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('width', '400');
    svg.setAttribute('height', '200');
    const how = await copyDiagramImage(svg);
    assert.equal(how, 'download');
    assert.deepEqual(stub.downloads, ['diagram.png']);
  } finally {
    stub.restore();
  }
});

test('HTML in a label passes the gate, resources and behavior do not', () => {
  const gate = (label) => validateDiagramSource(`graph TD\n  A["${label}"] --> B`);
  for (const ok of ['a<br/>b', '<b>x</b>', '<span style=color:red>x</span>', '<b onclick=x>y</b>',
    '+data: string', 'metadata:x', 'Docker image: nginx']) {
    assert.equal(gate(ok), true, ok);
  }
  for (const bad of ['<a href=https://evil.example>x</a>', '<a href=javascript:x>y</a>',
    'data:text/html,x', 'file:/etc/passwd']) {
    assert.equal(gate(bad), false, bad);
  }
  assert.equal(validateDiagramSource('graph TD\n  A@{ img: "/api/files", label: "x" }'), false);
});
