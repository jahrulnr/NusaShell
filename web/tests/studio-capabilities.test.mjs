// The shared Studio capability read: one bounded cache behind every
// consumer, per provider/model/endpoint, that dedupes in-flight and ready
// answers, keeps the last good answer through a refresh or an error, and
// backs off a failed read briefly. The descriptor checks are the client
// half of the server's validation and split staged values into unverified
// warnings and blocked send refusals.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const caps = await import('../lib/studio-capabilities.js');
const { useStudioCaps } = await import('../components/studio.js');

const CAPS = {
  media: 'image', status: 'ready', aggregated: false, endpoint: '', endpoints: [],
  options: [], providerOptions: [], unavailable: [], fetchedAt: '',
  studio: { parameters: {}, references: {} },
};
const capsReads = () => calls.filter((c) => c.url.includes('/media-capabilities'));

beforeEach(() => {
  mockApi();
  caps.clearStudioCaps();
});

test('descriptorAccepts mirrors the server descriptor check', () => {
  const { descriptorAccepts } = caps;
  assert.equal(descriptorAccepts({ type: 'enum', values: ['1:1', '16:9'] }, '16:9'), true);
  assert.equal(descriptorAccepts({ type: 'enum', values: ['1:1'] }, '4:3'), false);
  assert.equal(descriptorAccepts({ type: 'boolean' }, true), true);
  assert.equal(descriptorAccepts({ type: 'boolean' }, 'yes'), false);
  assert.equal(descriptorAccepts({ type: 'string', maxLength: 4 }, 'abcd'), true);
  assert.equal(descriptorAccepts({ type: 'string', maxLength: 4 }, 'abcde'), false);
  assert.equal(descriptorAccepts({ type: 'string', maxLength: 4 }, '😀'), true, 'one emoji is 4 UTF-8 bytes and 1 code point');
  assert.equal(descriptorAccepts({ type: 'string', maxLength: 4 }, '😀😀'), false);
  assert.equal(descriptorAccepts({ type: 'string' }, 'x'.repeat(32)), true);
  assert.equal(descriptorAccepts({ type: 'string' }, 'a'.repeat(33)), false, 'the 32-code-point cap stands under any byte bound');
  assert.equal(descriptorAccepts({ type: 'integer', min: 1, max: 4 }, 2), true);
  assert.equal(descriptorAccepts({ type: 'integer', min: 1, max: 4 }, 5), false);
  assert.equal(descriptorAccepts({ type: 'integer', values: ['4', '6', '8'] }, 6), true, 'numeric values are a closed discrete allowlist');
  assert.equal(descriptorAccepts({ type: 'integer', values: ['4', '6', '8'] }, 5), false);
  assert.equal(descriptorAccepts({ type: 'integer', values: ['8'], min: 1, max: 6 }, 8), true, 'a discrete list is not clipped by a stale range');
  assert.equal(descriptorAccepts({ type: 'number', min: 0 }, 2.5), false, 'a number descriptor does not widen the domain');
  assert.equal(descriptorAccepts(null, 'x'), false);
});

test('classifyStudioParams splits blocked evidence from unverified evidence by kind', () => {
  const { classifyStudioParams, studioParamNoticeText } = caps;
  const unset = { aspectRatio: '', size: '', resolution: '', count: 0, duration: 0, generateAudio: null };
  const report = {
    size: { status: 'supported', descriptor: { type: 'enum', values: ['1024x1024'] } },
    count: { status: 'supported', descriptor: { type: 'integer', min: 1, max: 4 } },
    duration: { status: 'unsupported' },
    generateAudio: { status: 'supported', descriptor: { type: 'boolean' } },
  };
  assert.deepEqual(classifyStudioParams(unset, report, 'image'), { unverified: [], blocked: [] },
    'unset values verify nothing and flag nothing');
  assert.deepEqual(classifyStudioParams({ ...unset, size: '1024x1024', count: 2 }, report, 'image'), { unverified: [], blocked: [] });
  assert.deepEqual(classifyStudioParams({ ...unset, size: '2048x2048' }, report, 'image'), { unverified: [], blocked: ['size'] },
    'a value outside positive evidence is blocked');
  assert.deepEqual(classifyStudioParams({ ...unset, count: 9 }, report, 'image'), { unverified: [], blocked: ['count'] },
    'a descriptor rejection is blocked');
  assert.deepEqual(classifyStudioParams({ ...unset, aspectRatio: '16:9' }, report, 'image'), { unverified: ['aspectRatio'], blocked: [] },
    'a missing entry is unverified, not refused');
  assert.deepEqual(classifyStudioParams({ ...unset, duration: 8, generateAudio: false }, report, 'video'), { unverified: [], blocked: ['duration'] },
    'an explicit unsupported entry blocks while a supported explicit false verifies');
  assert.deepEqual(classifyStudioParams({ ...unset, duration: 8 }, report, 'image'), { unverified: [], blocked: [] },
    'a video-only staged value is dormant in an image studio');
  assert.deepEqual(classifyStudioParams({ ...unset, size: '1024x1024' }, {
    size: { status: 'supported', descriptor: { type: 'integer', values: 'bogus' } },
  }, 'image'), { unverified: ['size'], blocked: [] }, 'malformed positive evidence is unverified');
  assert.equal(studioParamNoticeText('unverified', ['aspectRatio', 'size']),
    'Unverified for this model: Aspect ratio, Size. The provider decides whether to accept them.');
  assert.equal(studioParamNoticeText('blocked', ['duration']),
    'Not supported by this model: Duration. Reset them before sending.');
});

test('one key dedupes in-flight and ready reads; another endpoint reads its own', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': CAPS });
  caps.ensureStudioCaps('p', 'm1', '');
  caps.ensureStudioCaps('p', 'm1', '');
  caps.ensureStudioCaps('p', 'm1', 'ep-x');
  await sleep(20);
  const urls = capsReads().map((c) => c.url);
  assert.equal(urls.length, 2, 'the same key asked once; the endpoint asked its own');
  assert.ok(urls.some((u) => u.includes('model=m1') && !u.includes('endpoint=')), 'the automatic read carried no endpoint');
  assert.ok(urls.some((u) => u.includes('endpoint=ep-x')), 'the pinned read carried its endpoint');
  const auto = caps.peekStudioCaps('p', 'm1', '');
  const pinned = caps.peekStudioCaps('p', 'm1', 'ep-x');
  assert.equal(auto.phase, 'ready');
  assert.equal(pinned.phase, 'ready');
  // A ready entry answers again without a read.
  caps.ensureStudioCaps('p', 'm1', '');
  await sleep(10);
  assert.equal(capsReads().length, 2, 'a ready answer is not re-read');
});

test('a stale ready entry revalidates while its last answer stays visible', async () => {
  let reads = 0;
  mockApi({
    'GET /api/providers/p/media-capabilities': () => {
      reads++;
      return { ...CAPS, fetchedAt: 'read' + reads };
    },
  });
  caps.ensureStudioCaps('p', 'm1', '');
  await sleep(20);
  assert.equal(reads, 1);
  assert.equal(caps.peekStudioCaps('p', 'm1', '').phase, 'ready');

  // Backdate the answer past the server cache's own lifetime: it is stale
  // evidence, and the next read revalidates through the same dedupe path.
  const fresh = caps.peekStudioCaps('p', 'm1', '');
  fresh.at = Date.now() - 16 * 60 * 1000;
  const stale = caps.peekStudioCaps('p', 'm1', '');
  assert.equal(stale.caps.fetchedAt, 'read1', 'the last answer stays visible through the revalidation');
  await sleep(20);
  assert.equal(reads, 2, 'the stale entry revalidated instead of gating on old evidence');
  const renewed = caps.peekStudioCaps('p', 'm1', '');
  assert.equal(renewed.phase, 'ready');
  assert.equal(renewed.caps.fetchedAt, 'read2');

  // The renewed answer is fresh again: no further read inside the lifetime.
  caps.ensureStudioCaps('p', 'm1', '');
  await sleep(10);
  assert.equal(reads, 2, 'a fresh answer is not re-read');
});

test('an empty pick stays idle and never fetches', async () => {
  mockApi({ 'GET /api/providers/p/media-capabilities': CAPS });
  const entry = caps.ensureStudioCaps('', 'm1', '');
  assert.equal(entry.phase, 'idle');
  caps.ensureStudioCaps('p', '', '');
  await sleep(10);
  assert.equal(capsReads().length, 0);
});

test('a refresh keeps the last answer visible and an error backs off briefly', async () => {
  let calls2 = 0;
  mockApi({
    'GET /api/providers/p/media-capabilities': () => {
      calls2++;
      if (calls2 === 1) return CAPS;
      if (calls2 === 2) return new Promise((_, rej) => setTimeout(() => rej(new Error('boom')), 5));
      return { ...CAPS, fetchedAt: 'later' };
    },
  });
  caps.ensureStudioCaps('p', 'm1', '');
  await sleep(20);
  assert.equal(caps.peekStudioCaps('p', 'm1', '').phase, 'ready');

  // Refresh: loading again, but the ready answer stays on the entry.
  caps.ensureStudioCaps('p', 'm1', '', true);
  const loading = caps.peekStudioCaps('p', 'm1', '');
  assert.equal(loading.phase, 'loading');
  assert.deepEqual(loading.caps, CAPS, 'the previous answer stays visible while refreshing');
  await sleep(20);
  const errored = caps.peekStudioCaps('p', 'm1', '');
  assert.equal(errored.phase, 'error');
  assert.deepEqual(errored.caps, CAPS, 'the error keeps the last good answer');
  assert.ok(errored.err, 'the failure is named');

  // Inside the backoff window a plain ensure does not read again.
  caps.ensureStudioCaps('p', 'm1', '');
  await sleep(10);
  assert.equal(calls2, 2, 'a fresh error is not retried inside the backoff');

  // Refresh overrides the backoff and the third answer lands ready.
  caps.ensureStudioCaps('p', 'm1', '', true);
  await sleep(20);
  const again = caps.peekStudioCaps('p', 'm1', '');
  assert.equal(again.phase, 'ready');
  assert.equal(again.caps.fetchedAt, 'later');
});

test('two hook consumers share one read; a different endpoint reads its own', async () => {
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => ({
      ...CAPS, tag: new URL(req.url, 'http://x').searchParams.get('endpoint') || 'auto',
    }),
  });
  const Probe = ({ ep }) => {
    const c = useStudioCaps('p', 'm1', ep);
    return html`<i>${c.phase}:${c.caps ? c.caps.tag : ''}</i>`;
  };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Probe} ep="" /><${Probe} ep="" /><${Probe} ep="ep-x" />`, host);
    await sleep(30);
    const reads = capsReads();
    assert.equal(reads.length, 2, 'two consumers on one key made one request; the endpoint made its own');
    const cells = [...host.querySelectorAll('i')].map((n) => n.textContent);
    assert.deepEqual(cells, ['ready:auto', 'ready:auto', 'ready:ep-x'], 'each consumer shows its own key’s answer');
  } finally {
    render(null, host);
    host.remove();
  }
});
