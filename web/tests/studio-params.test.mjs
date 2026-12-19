// Studio params follow the server's capability report: only fields the
// ready answer marks supported render, drawn from the reported descriptor;
// missing or unknown evidence warns as unverified while explicit refusals
// block and offer a reset; a stale capability answer can never resurrect
// another model or endpoint's controls.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { GenerationPicker } = await import('../components/studio.js');
const studioCaps = await import('../lib/studio-capabilities.js');

const UNKNOWN_PARAMS = {
  aspectRatio: { status: 'unknown' }, size: { status: 'unknown' }, resolution: { status: 'unknown' },
  count: { status: 'unknown' }, duration: { status: 'unknown' }, generateAudio: { status: 'unknown' },
};
const UNKNOWN_REFS = {
  image: { status: 'unknown' }, firstFrame: { status: 'unknown' },
  lastFrame: { status: 'unknown' }, audio: { status: 'unknown' },
};
const caps = (params = {}, refs = {}, over = {}) => ({
  media: 'image', status: 'ready', aggregated: false, endpoint: '', endpoints: [],
  options: [], providerOptions: [], unavailable: [], fetchedAt: '',
  studio: { parameters: { ...UNKNOWN_PARAMS, ...params }, references: { ...UNKNOWN_REFS, ...refs } },
  ...over,
});
const SIZE = { status: 'supported', descriptor: { key: 'size', label: 'Size', type: 'enum', values: ['1024x1024', '1536x1024', '1024x1536'] } };
const COUNT = { status: 'supported', descriptor: { key: 'n', label: 'Count', type: 'integer', min: 1, max: 4 } };
const SIZE_COUNT = caps({ size: SIZE, count: COUNT });
const COUNT_ONLY = caps({ count: COUNT });
const NONE = caps();

const catalog = () => {
  const model = (id, name, endpoint = '') => ({
    id, name, modelType: 'image', listed: false,
    inputModalities: ['text'], outputModalities: ['image'],
    mediaOptions: { endpoint, options: {}, providerOptions: {} },
  });
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    model('img-a', 'Image A'), model('img-b', 'Image B', 'ep-b'),
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: { provider: 'p', model: 'img-a' }, video: {}, speech: {}, music: {} };
};

let ws;
before(() => { mockApi(); chat.start(); ws = sockets[0]; ws.open(); });
beforeEach(() => {
  state.rooms = {}; state.toasts = []; state.prefs = {};
  ws.sent.length = 0;
  chat.navigate('#/');
  catalog();
  studioCaps.clearStudioCaps();
});

// mountPicker renders the generation chip and opens its panel, the way the
// composer does; rerender repeats the same call after a selection change.
const mountPicker = (room, host) => {
  render(html`<${GenerationPicker} room=${room} />`, host);
  const trigger = host.querySelector('button[aria-haspopup="dialog"]');
  if (trigger && trigger.getAttribute('aria-expanded') !== 'true') {
    const e = new Ev('click', { bubbles: true });
    Object.assign(e, { detail: 0 });
    trigger.dispatchEvent(e);
  }
};
const panel = () => doc.querySelector('[role="dialog"]');
const controlLabels = (p) => [...(p?.querySelectorAll('label') || [])].map((l) => l.textContent).join('|');
const studioRoom = () => { const r = chat.freshRoom(); chat.setStudioMode(r, 'image'); return r; };

test('only supported fields render, drawn from the descriptor', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': SIZE_COUNT });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    assert.ok(p, 'the generation panel opened');
    assert.equal(p.textContent.includes('Parameters'), true);
    assert.equal(p.textContent.includes('Size'), true, 'the supported enum field renders');
    assert.equal(p.textContent.includes('Count'), true, 'the supported integer field renders');
    for (const absent of ['Aspect ratio', 'Resolution', 'Duration', 'Audio']) {
      assert.equal(p.textContent.includes(absent), false, `${absent} stays hidden while unknown`);
    }
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('unverified and blocked staged values show their own exact notices; reset clears only the blocked value', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': SIZE_COUNT });
  const room = studioRoom();
  chat.setSelection(room, {
    studioParams: { aspectRatio: '16:9', size: '9999x9999', resolution: '', count: 0, duration: 0, generateAudio: null },
    studioOptions: { endpoint: '', options: { quality: 'high' }, providerOptions: {} },
  });
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    assert.equal(p.textContent.includes('Unverified for this model: Aspect ratio. The provider decides whether to accept them.'), true,
      'the unknown aspect ratio is a warning, not a refusal');
    assert.equal(p.textContent.includes('Not supported by this model: Size. Reset them before sending.'), true,
      'the out-of-enum size is blocked with the exact copy');
    const reset = [...p.querySelectorAll('button')].find((b) => b.textContent === 'Reset');
    assert.ok(reset, 'the reset button is there');
    reset.dispatchEvent(new Ev('click', { bubbles: true }));
    await sleep(10);
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.deepEqual(chat.studioParams(room), { aspectRatio: '16:9', size: '', resolution: '', count: 0, duration: 0, generateAudio: null },
      'the click clears only the blocked param');
    assert.equal(chat.studioOptions(room).options.quality, 'high', 'model options are untouched');
    assert.equal(p.textContent.includes('Not supported by this model: Size.'), false, 'the blocked notice is gone once size resets');
    assert.equal(p.textContent.includes('Unverified for this model: Aspect ratio.'), true,
      'the unverified value is never auto-cleared');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('a staged value inside the descriptor passes without a notice', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': SIZE_COUNT });
  const room = studioRoom();
  chat.setSelection(room, { studioParams: { aspectRatio: '', size: '1024x1024', resolution: '', count: 2, duration: 0, generateAudio: null } });
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    assert.equal(p.textContent.includes('Unverified for this model:'), false, 'verified values raise no unverified warning');
    assert.equal(p.textContent.includes('Not supported by this model:'), false, 'verified values raise no blocked notice');
    assert.equal(p.textContent.includes('Parameters'), true);
  } finally { render(null, host); host.remove(); mockApi(); }
});


test('malformed positive evidence renders no control and warns as unverified', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': caps({
      size: { status: 'supported', descriptor: { key: 'size', label: 'Size', type: 'enum', values: 'bogus' } },
    }),
  });
  const room = studioRoom();
  chat.setSelection(room, { studioParams: { aspectRatio: '', size: '1024x1024', resolution: '', count: 0, duration: 0, generateAudio: null } });
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    assert.equal(controlLabels(p).includes('Size'), false, 'the malformed descriptor is not a control');
    assert.equal(p.textContent.includes('Unverified for this model: Size. The provider decides whether to accept them.'), true,
      'the staged value is unverified rather than blocked');
    assert.equal(p.textContent.includes('Not supported by this model:'), false);
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('loading and failed reads show no controls and claim nothing', async () => {
  let resolveCaps;
  mockApi({ 'GET /api/providers/p/media-capabilities': () => new Promise((res) => { resolveCaps = res; }) });
  const room = studioRoom();
  chat.setSelection(room, { studioParams: { aspectRatio: '16:9', size: 'bogus', resolution: '', count: 0, duration: 0, generateAudio: null } });
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    let p = panel();
    assert.equal(p.textContent.includes('Parameters'), false, 'no parameter section while loading');
    assert.equal(p.textContent.includes('Unverified for this model:'), false, 'no unverified claim before a ready report');
    assert.equal(p.textContent.includes('Not supported by this model:'), false, 'no blocked claim before a ready report');

    resolveCaps(SIZE_COUNT);
    await sleep(30);
    p = panel();
    assert.equal(p.textContent.includes('Size'), true, 'the ready report brings the controls up');

    // A failed refresh keeps the settings staged and shows no controls.
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: 'bogus', resolution: '', count: 0, duration: 0, generateAudio: null } });
    mockApi({ 'GET /api/providers/p/media-capabilities': [500, { code: 'boom', detail: 'no' }] });
    const refresh = [...p.querySelectorAll('button')].find((b) => b.textContent.includes('Refresh'));
    assert.ok(refresh, 'the options head carries the refresh control');
    refresh.dispatchEvent(new Ev('click', { bubbles: true }));
    await sleep(30);
    p = panel();
    assert.equal(p.textContent.includes('Parameters'), false, 'a failed read hides the parameter controls');
    assert.equal(p.textContent.includes('Unverified for this model:'), false, 'a failed read claims nothing unverified');
    assert.equal(p.textContent.includes('Not supported by this model:'), false, 'a failed read claims nothing blocked');
    assert.equal(chat.studioParams(room).size, 'bogus', 'the staged value is retained, not cleared');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('a model switch hides the old controls, keeps params, and a stale answer cannot resurrect them', async () => {
  const pending = new Map();
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => {
      const model = new URL(req.url, 'http://x').searchParams.get('model');
      return new Promise((res) => pending.set(model, res));
    },
  });
  const room = studioRoom();
  chat.setSelection(room, { studioParams: { aspectRatio: '', size: '1024x1024', resolution: '', count: 0, duration: 0, generateAudio: null } });
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    assert.equal(pending.has('img-a'), true, 'the first model asked for capabilities');
    pending.get('img-a')(SIZE_COUNT);
    await sleep(30);
    assert.equal(controlLabels(panel()).includes('Size'), true, 'img-a controls are up');

    chat.setStudioModel(room, 'p', 'img-b');
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    assert.equal(pending.has('img-b'), true, 'the new model asked for its own capabilities');
    let p = panel();
    assert.equal(controlLabels(p).includes('Size'), false, 'img-a controls are gone the moment the selection moves');
    assert.equal(controlLabels(p).includes('Count'), false);
    assert.equal(p.textContent.includes('Unverified for this model:'), false, 'no unverified claim while loading');
    assert.equal(p.textContent.includes('Not supported by this model:'), false, 'no blocked claim while loading');
    assert.equal(chat.studioParams(room).size, '1024x1024', 'the staged param survives the model change');

    // img-b's report verifies count only: size is now unverified.
    pending.get('img-b')(COUNT_ONLY);
    await sleep(30);
    p = panel();
    assert.equal(controlLabels(p).includes('Count'), true, 'img-b controls render from its own report');
    assert.equal(controlLabels(p).includes('Size'), false, 'img-a-only fields stay hidden');
    assert.equal(p.textContent.includes('Unverified for this model: Size. The provider decides whether to accept them.'), true,
      'the carried-over size is unverified, not blocked');

    // A late answer for img-a must not resurrect its controls.
    pending.get('img-a') && pending.get('img-a')(SIZE_COUNT);
    await sleep(30);
    p = panel();
    assert.equal(controlLabels(p).includes('Size'), false, 'the stale img-a answer changed nothing');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('an endpoint change re-reads capabilities and never shows the old endpoint’s controls', async () => {
  const pending = new Map();
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => {
      const u = new URL(req.url, 'http://x');
      return new Promise((res) => pending.set(`${u.searchParams.get('model')}|${u.searchParams.get('endpoint') || ''}`, res));
    },
  });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    pending.get('img-a|')(SIZE_COUNT);
    await sleep(30);
    assert.equal(panel().textContent.includes('Size'), true);

    chat.setSelection(room, { studioOptions: { endpoint: 'ep-x', options: {}, providerOptions: {} } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    assert.equal(pending.has('img-a|ep-x'), true, 'the endpoint change asked for its own report');
    assert.equal(panel().textContent.includes('Size'), false, 'the old endpoint’s controls are gone while loading');

    pending.get('img-a|ep-x')(NONE);
    await sleep(30);
    assert.equal(panel().textContent.includes('Parameters'), false, 'an all-unknown report renders no parameter section');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('descriptor kinds drive their controls: boolean tri-state and bounded text', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => req.url.includes('model=img-a')
      ? caps({
          generateAudio: { status: 'supported', descriptor: { key: 'generate_audio', label: 'Generate audio', type: 'boolean' } },
        }, {}, { media: 'video' })
      : SIZE_COUNT,
  });
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'video');
  // The video seed falls back to an image role model only if catalog lacks
  // video; give the room an explicit video binding instead.
  chat.setStudioModel(room, 'p', 'img-a');
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    const audioLabel = [...p.querySelectorAll('label')].find((l) => l.textContent.includes('Generate audio'));
    assert.ok(audioLabel, 'the boolean field renders under its descriptor label');
    assert.ok(audioLabel.querySelector('select'), 'the boolean field is a tri-state select');
    // Picking Off stores an explicit false — a set value, not an absent one.
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: false } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(p.textContent.includes('Unverified for this model:'), false, 'an explicit false inside a supported boolean is not unverified');
    assert.equal(p.textContent.includes('Not supported by this model:'), false, 'an explicit false inside a supported boolean is not blocked');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('a failed read errors for its own selection only', async () => {
  const pending = new Map();
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => {
      const model = new URL(req.url, 'http://x').searchParams.get('model');
      return new Promise((res) => pending.set(model, res));
    },
  });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    // The initial read fails: the panel must say so, not spin forever.
    pending.get('img-a')([500, { code: 'boom', detail: 'no' }]);
    await sleep(30);
    let p = panel();
    assert.equal(p.textContent.includes('Could not check the options'), true, 'the initial failure surfaces as an error');
    assert.equal(p.textContent.includes('Checking which options'), false, 'it does not claim to still be loading');
    assert.equal(p.textContent.includes('Parameters'), false);

    // Switching selection clears the old error while the new read loads…
    chat.setStudioModel(room, 'p', 'img-b');
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    p = panel();
    assert.equal(p.textContent.includes('Could not check the options'), false, 'img-a’s error never leaks onto img-b');
    assert.equal(p.textContent.includes('Checking which options'), true, 'img-b is honestly loading');

    // …and img-b’s own failure reports itself.
    pending.get('img-b')([500, { code: 'boom', detail: 'no' }]);
    await sleep(30);
    p = panel();
    assert.equal(p.textContent.includes('Could not check the options'), true, 'img-b’s failure surfaces for img-b');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('string params respect code points and UTF-8 byte bounds', async () => {
  const stringCaps = (maxLength) => caps({
    size: { status: 'supported', descriptor: { key: 'size', label: 'Size', type: 'string', maxLength } },
  });
  mockApi({ 'GET /api/providers/p/media-capabilities': stringCaps(4) });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  const notice = () => panel().textContent.includes('Not supported by this model: Size.');
  try {
    // 4 ASCII bytes fit; a fifth does not.
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: 'abcd', resolution: '', count: 0, duration: 0, generateAudio: null } });
    mountPicker(room, host);
    await sleep(30);
    assert.equal(notice(), false, 'a value inside the byte bound is fine');

    chat.setSelection(room, { studioParams: { aspectRatio: '', size: 'abcde', resolution: '', count: 0, duration: 0, generateAudio: null } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(notice(), true, 'one byte over the descriptor bound is flagged');

    // One emoji is 4 UTF-8 bytes and 1 code point — inside a 4-byte bound.
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: '😀', resolution: '', count: 0, duration: 0, generateAudio: null } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(notice(), false, 'a multibyte character is measured in bytes, not UTF-16 units');
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: '😀😀', resolution: '', count: 0, duration: 0, generateAudio: null } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(notice(), true, 'two emojis exceed the 4-byte bound');

    // The text field itself enforces both limits on commit: one emoji is
    // 4 UTF-8 bytes — exactly the reported bound — and commits.
    const sizeField = () => {
      const label = [...panel().querySelectorAll('label')].find((l) => l.textContent.includes('Size'));
      return { label, input: label.querySelector('input') };
    };
    const type = async (v) => {
      const { input } = sizeField();
      input.value = v;
      input.dispatchEvent(new Ev('input', { bubbles: true }));
      await sleep(10);
      input.dispatchEvent(new Ev('change', { bubbles: true }));
      await sleep(10);
      // The composer re-renders on the selection emit in the real app;
      // flush it here so the field's shown-value sync settles.
      render(html`<${GenerationPicker} room=${room} />`, host);
      await sleep(10);
    };
    await type('😀');
    assert.equal(chat.studioParams(room).size, '😀', 'a multibyte value inside the byte bound commits');
    await type('abcde'); // 5 bytes > the reported 4
    assert.equal(chat.studioParams(room).size, '😀', 'a value over the byte bound is refused');
    assert.equal(sizeField().label.textContent.includes('At most 4 bytes.'), true, 'the byte bound message shows');
    await type('a'.repeat(33)); // 33 code points — over StudioParams' own cap
    assert.equal(chat.studioParams(room).size, '😀', '33 code points are refused on commit');
    assert.equal(sizeField().label.textContent.includes('At most 32 characters.'), true, 'the code-point bound message shows');

    // StudioParams' own cap is 32 code points regardless of byte headroom.
    mockApi({ 'GET /api/providers/p/media-capabilities': stringCaps(200) });
    chat.setSelection(room, { studioOptions: { endpoint: 'wide', options: {}, providerOptions: {} } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(30);
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: '🎉'.repeat(33), resolution: '', count: 0, duration: 0, generateAudio: null } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(notice(), true, '33 code points are over StudioParams’ cap even within the byte bound');
    chat.setSelection(room, { studioParams: { aspectRatio: '', size: '🎉'.repeat(32), resolution: '', count: 0, duration: 0, generateAudio: null } });
    render(html`<${GenerationPicker} room=${room} />`, host);
    await sleep(10);
    assert.equal(notice(), false, '32 code points inside the byte bound pass');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('a fractional entry is refused even under a number descriptor', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': caps({
      count: { status: 'supported', descriptor: { key: 'n', label: 'Count', type: 'number', min: 1, max: 4 } },
    }),
  });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    const countLabel = [...p.querySelectorAll('label')].find((l) => l.textContent.includes('Count'));
    const input = countLabel.querySelector('input');
    const type = async (v) => {
      input.value = v;
      input.dispatchEvent(new Ev('input', { bubbles: true }));
      await sleep(10);
      input.dispatchEvent(new Ev('change', { bubbles: true }));
      await sleep(10);
    };
    // count is a whole number by the domain; a 'number' descriptor does not
    // widen it, so 2.5 never becomes a staged value.
    await type('2.5');
    assert.equal(chat.studioParams(room).count, 0, 'a fraction is refused on commit');
    assert.equal(countLabel.textContent.includes('whole number'), true);
    await type('3');
    assert.equal(chat.studioParams(room).count, 3, 'a whole number inside the bounds commits');
    assert.equal(panel().textContent.includes('Not supported by this model: Count.'), false);
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('a discrete numeric descriptor renders a select and stores numbers', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': caps({
      duration: { status: 'supported', descriptor: { key: 'duration', label: 'Duration', type: 'integer', values: ['4', '6', '8'] } },
    }, {}, { media: 'video' }),
  });
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'video');
  chat.setStudioModel(room, 'p', 'img-a');
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    const durationLabel = [...p.querySelectorAll('label')].find((l) => l.textContent.includes('Duration'));
    assert.ok(durationLabel, 'the discrete duration field renders');
    assert.equal(durationLabel.querySelector('input'), null, 'a closed numeric list is not free text');
    const select = durationLabel.querySelector('select');
    assert.ok(select, 'a closed numeric list is a select');
    select._slim.events.afterChange([{ value: '6' }]);
    await sleep(10);
    assert.equal(chat.studioParams(room).duration, 6, 'the chosen decimal string stores as a number');
    select._slim.events.afterChange([{ value: '' }]);
    await sleep(10);
    assert.equal(chat.studioParams(room).duration, 0, 'Default clears the staged duration');
  } finally { render(null, host); host.remove(); mockApi(); }
});

test('the count field respects the reported integer bounds', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': SIZE_COUNT });
  const room = studioRoom();
  const host = doc.createElement('div'); doc.body.appendChild(host);
  try {
    mountPicker(room, host);
    await sleep(30);
    const p = panel();
    const countLabel = [...p.querySelectorAll('label')].find((l) => l.textContent.includes('Count'));
    assert.ok(countLabel, 'the Count field is mounted');
    const input = countLabel.querySelector('input');
    assert.ok(input, 'Count is a numeric text field');
    const type = async (v) => {
      input.value = v;
      input.dispatchEvent(new Ev('input', { bubbles: true }));
      await sleep(10);
      input.dispatchEvent(new Ev('change', { bubbles: true }));
      await sleep(10);
    };
    await type('9');
    assert.equal(chat.studioParams(room).count, 0, 'a value over the reported max is refused');
    assert.equal(countLabel.textContent.includes('from 1 to 4'), true, 'the bound message names the descriptor range');
    await type('2');
    assert.equal(chat.studioParams(room).count, 2, 'a value inside the bounds commits');
  } finally { render(null, host); host.remove(); mockApi(); }
});
