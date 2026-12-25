// The studio composer's drag hint is a pointer-fine affordance: a touch
// primary pointer cannot drag files in, so the hint <p> carries the
// vendored Tailwind pointer-coarse:hidden variant and the capability
// query hides it. The DOM shim has no CSS engine — the test pins the
// class token and the exact copy; the rendered proof is the evidence
// chapter's. Desktop keeps the same text.
import { mockApi, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');
const studioCaps = await import('../lib/studio-capabilities.js');

const IMAGE_HINT = 'Drop images here to use them as references.';
const VIDEO_HINT = 'Drop a first frame, a last frame, or audio for the soundtrack.';
const HINTS = [IMAGE_HINT, VIDEO_HINT];

const imageModel = {
  id: 'img-1', name: 'Image One', modelType: 'image', listed: false,
  inputModalities: ['text', 'image'], outputModalities: ['image'],
};
const catalog = () => {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'chat-1', name: 'Chat One', modelType: 'chat', listed: true },
    imageModel,
    { id: 'vid-1', name: 'Video One', modelType: 'video', listed: false, inputModalities: ['text', 'image', 'audio'] },
    { id: 'tts-1', name: 'Speech One', modelType: 'speech', listed: false, inputModalities: ['text'] },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = { image: { provider: 'p', model: 'img-1' }, video: { provider: 'p', model: 'vid-1' }, speech: {}, music: {} };
};

let ws;
before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.prefs = {};
  ws.sent.length = 0;
  chat.navigate('#/');
  catalog();
  studioCaps.clearStudioCaps();
  mockApi({
    'GET /api/providers/p/media-capabilities': (req) => ({
      studio: req.url.includes('model=vid-1')
        ? { parameters: {}, references: {
            firstFrame: { status: 'supported', maxCount: 1 },
            lastFrame: { status: 'supported', maxCount: 1 },
            audio: { status: 'supported', maxCount: 0 },
          } }
        : { parameters: {}, references: { image: { status: 'supported', maxCount: 0 } } },
    }),
  });
});

// The affirmative hint is positive-evidence copy: prime the same endpoint
// report the composer reads before asserting its layout.
const primeCaps = async (model) => {
  const entry = studioCaps.ensureStudioCaps('p', model, '');
  await entry.flight;
};

const withComposer = (room, check) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Composer} room=${room} />`, host);
    check(host);
  } finally {
    render(null, host);
    host.remove();
  }
};

// hintParas finds the hint <p> itself — the element the capability class
// sits on — among every paragraph the composer drew.
const hintParas = (host) => [...host.querySelectorAll('p')].filter((p) => HINTS.includes(p.textContent));
const hasHintText = (host) => HINTS.some((h) => host.textContent.includes(h));

test('a fresh image studio draft hints with the coarse-pointer hide class', async () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  await primeCaps('img-1');
  withComposer(room, (host) => {
    const hints = hintParas(host);
    assert.equal(hints.length, 1);
    assert.equal(hints[0].textContent, IMAGE_HINT);
    assert.ok((hints[0].getAttribute('class') || '').split(/\s+/).includes('pointer-coarse:hidden'),
      'the hint lost its pointer-coarse:hidden token');
  });
});

test('a fresh video studio draft hints with the coarse-pointer hide class', async () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'video');
  await primeCaps('vid-1');
  withComposer(room, (host) => {
    const hints = hintParas(host);
    assert.equal(hints.length, 1);
    assert.equal(hints[0].textContent, VIDEO_HINT);
    assert.ok((hints[0].getAttribute('class') || '').split(/\s+/).includes('pointer-coarse:hidden'),
      'the hint lost its pointer-coarse:hidden token');
  });
});

test('an agent draft carries no studio hint', () => {
  const room = chat.freshRoom();
  withComposer(room, (host) => {
    assert.equal(hasHintText(host), false);
  });
});

test('an image studio that already holds a reference shows no hint', () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'image');
  room.files = [{ key: 'k1', name: 'ref.png', mediaType: 'image/png', status: 'ready' }];
  withComposer(room, (host) => {
    assert.equal(hasHintText(host), false);
  });
});

test('a speech studio draft carries no studio hint', () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'speech');
  withComposer(room, (host) => {
    assert.equal(hasHintText(host), false);
  });
});

// The hint sits flush against the composer border without top padding —
// pt-2.5 is the token that lifts it; the rest of the class stays put.
test('the studio hint keeps top padding off the border on image and video', async () => {
  for (const kind of ['image', 'video']) {
    const room = chat.freshRoom();
    chat.setStudioMode(room, kind);
    await primeCaps(kind === 'video' ? 'vid-1' : 'img-1');
    withComposer(room, (host) => {
      const p = hintParas(host)[0];
      assert.ok(p, `${kind} hint missing`);
      const cls = (p.getAttribute('class') || '').split(/\s+/);
      assert.ok(cls.includes('pt-2.5'), `${kind} hint lost its top padding`);
      assert.ok(cls.includes('px-3') && cls.includes('pb-1') && cls.includes('text-xs')
        && cls.includes('text-faint') && cls.includes('pointer-coarse:hidden'),
        `${kind} hint lost an existing class token`);
    });
  }
});

const placeholderOf = (host) => [...host.querySelectorAll('textarea')]
  .find((t) => t.getAttribute('aria-label') === 'Message')?.getAttribute('placeholder');

test('a fresh music studio draft asks for the music', () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'music');
  withComposer(room, (host) => {
    assert.equal(placeholderOf(host), 'Describe the music…');
  });
});

test('a saved idle music room keeps the music placeholder', () => {
  const room = chat.room('c_music');
  room.info = { runtime: 'studio', studio: 'music' };
  withComposer(room, (host) => {
    assert.equal(placeholderOf(host), 'Describe the music…');
  });
});

test('a busy music room still offers the queue placeholder', () => {
  const room = chat.freshRoom();
  chat.setStudioMode(room, 'music');
  room.live = { turnId: 't1', steerable: false, terminal: null, canceling: false };
  withComposer(room, (host) => {
    assert.equal(placeholderOf(host), 'Queue a follow-up…');
  });
});
