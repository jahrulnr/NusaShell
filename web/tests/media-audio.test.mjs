import './env.mjs';
// A reply from a model that declares audio output carries its spoken answer
// as a media part: the transcript draws the shared player under the text,
// fed by the same files-API URL every stored attachment uses. Replies with
// no media part — and files a person attached — keep the chip-and-overlay
// path: no audio element mounts for them.
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class FakeIntersectionObserver {
  static instances = [];
  constructor(call, options) {
    this.call = call;
    this.options = options;
    this.targets = new Set();
    FakeIntersectionObserver.instances.push(this);
  }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
  fire(target, isIntersecting) { this.call([{ target, isIntersecting }]); }
}
globalThis.IntersectionObserver = FakeIntersectionObserver;

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
class FakeResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeResizeObserver;
globalThis.CSS = { highlights: undefined };

const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const tick = () => new Promise((res) => setTimeout(res, 10));
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const mediaPart = (att) => ({ kind: 'media', text: JSON.stringify(att) });
const audioAtt = { uri: 'file:///conv/tool-output/reply.wav', mediaType: 'audio/wav', name: 'reply.wav', sha256: 'abc123' };

const roomWith = (messages) => {
  const r = chat.room('c_audio');
  Object.assign(r, {
    messages,
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
  });
  return r;
};

const mountRoom = async (r) => {
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  await tick();
  return host;
};

beforeEach(() => {
  FakeIntersectionObserver.instances.length = 0;
  state.rooms = {};
  state.toasts = [];
});

test('a reply media part with audio/wav draws the player under the text', async () => {
  const r = roomWith([
    { id: 'u0', role: 'user', content: 'say hello' },
    {
      id: 'm0', role: 'assistant', content: 'This is the spoken reply text.',
      parts: [
        { kind: 'text', text: 'This is the spoken reply text.' },
        mediaPart(audioAtt),
      ],
    },
  ]);
  const host = await mountRoom(r);
  try {
    const audio = host.querySelector('audio');
    assert.ok(audio, 'no audio element rendered for the reply media part');
    const src = audio.src || audio.getAttribute('src') || '';
    assert.ok(src.includes('/api/conversations/c_audio/files'), `audio src is not the files API: ${src}`);
    assert.ok(src.includes('reply.wav'), `audio src lost the file name: ${src}`);
    assert.equal(audio.hasAttribute('controls'), false, 'native media controls are banned (web/README)');
    assert.ok(host.textContent.includes('This is the spoken reply text.'), 'the reply text did not render');
    assert.ok(host.querySelectorAll('button[aria-label]').length > 0, 'the player drew no transport controls');
  } finally {
    unmount(host);
  }
});

test('a reply with no media part mounts no audio element', async () => {
  const r = roomWith([
    { id: 'u0', role: 'user', content: 'ping' },
    { id: 'm0', role: 'assistant', content: 'plain text only', parts: [{ kind: 'text', text: 'plain text only' }] },
  ]);
  const host = await mountRoom(r);
  try {
    assert.equal(host.querySelector('audio'), null, 'a text-only reply mounted an audio element');
    assert.ok(host.textContent.includes('plain text only'));
  } finally {
    unmount(host);
  }
});

test('a reply media part that is not audio mounts no audio element', async () => {
  const r = roomWith([
    { id: 'u0', role: 'user', content: 'make a picture' },
    {
      id: 'm0', role: 'assistant', content: 'here it is',
      parts: [
        { kind: 'text', text: 'here it is' },
        mediaPart({ uri: 'file:///conv/tool-output/pic.png', mediaType: 'image/png', name: 'pic.png' }),
      ],
    },
  ]);
  const host = await mountRoom(r);
  try {
    assert.equal(host.querySelector('audio'), null, 'an image media part mounted an audio element');
    assert.ok(host.querySelector('img'), 'the image media part did not render its thumbnail');
  } finally {
    unmount(host);
  }
});

test('an audio file a person attached stays a chip, not an inline player', async () => {
  const r = roomWith([
    { id: 'u0', role: 'user', content: 'listen to this', attachments: [audioAtt] },
    { id: 'm0', role: 'assistant', content: 'heard it', parts: [{ kind: 'text', text: 'heard it' }] },
  ]);
  const host = await mountRoom(r);
  try {
    assert.equal(host.querySelector('audio'), null, 'a user-attached audio file mounted an inline player');
    assert.ok(host.textContent.includes('reply.wav'), 'the attachment name did not render as a chip');
  } finally {
    unmount(host);
  }
});
