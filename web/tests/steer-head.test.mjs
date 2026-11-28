// B-134: live steer bubble head from frame provenance (same as history).
// Transcript's Markdown needs a real DOM purify path; this test mounts the
// same UserMessage wiring the transcript uses for a steer segment.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { before, test } from 'node:test';
import assert from 'node:assert/strict';

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};

const { html, render, useEffect, useRef } = await import('/vendor/preact/htm-preact.mjs');
const { Icon } = await import('../components/icons.js');
const { cx } = await import('../components/ui.js');
const { relayName, userLayout, applyFrame, newTurn } = await import('../lib/turn.js');

// Mirrors transcript.js RelayHead + the steer branch of renderItem — the
// production path for a live segment that already carries userType/relay.
function RelayHead({ relay }) {
  const name = relayName(relay);
  const inner = html`
    <span class="flex items-center justify-center size-8 rounded-xl bg-accent/15 text-accent"><${Icon} name="bot" size=${16} /></span>
    <span class="min-w-0 flex-1 leading-tight">
      <span class="block text-[10.5px] font-semibold uppercase tracking-[0.08em] text-accent">Relayed</span>
      <span class="flex items-baseline gap-1.5 min-w-0 text-[13px] mt-0.5">
        <span class="font-medium text-fg">${name}</span>
        ${relay.label && relay.title && html`<span class="text-muted truncate">${relay.title}</span>`}
      </span>
    </span>`;
  return html`<div data-relay-head class="group/relay flex items-center gap-2.5 px-3 py-2">${inner}</div>`;
}

function SteerBubble({ seg }) {
  const relayed = seg.userType === 'relay' && !!seg.relay;
  const layout = userLayout(relayed);
  const relay = layout.relayed ? seg.relay : null;
  return html`<div class="group flex flex-col items-end gap-1">
    <span class="text-[11px] text-faint">steered</span>
    ${seg.text && relay && html`<div class="max-w-[85%] rounded-2xl bg-raised border border-accent/25 overflow-hidden">
      <${RelayHead} relay=${relay} />
      <div class="px-3.5 py-2.5">${seg.text}</div>
    </div>`}
    ${seg.text && !relay && html`<div class="max-w-[85%] rounded-2xl bg-raised border border-line border-dashed px-3.5 py-2">${seg.text}</div>`}
  </div>`;
}

function mount(seg) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SteerBubble} seg=${seg} />`, host);
  return host;
}

test('a relay steer segment draws the head without a history reload', () => {
  const host = mount({
    id: 't1:1', kind: 'steer', inputId: 'req-1', text: 'ship it', final: true,
    userType: 'relay', relay: { id: 'c_SENDER', label: 'bobcat', title: 'BE room' },
  });
  try {
    const head = host.querySelector('[data-relay-head]');
    assert.ok(head, 'relay head present on the live bubble');
    assert.ok(head.textContent.includes('@bobcat'));
    assert.ok(head.textContent.includes('BE room'));
    assert.ok(host.textContent.includes('steered'));
  } finally {
    render(null, host);
    host.remove();
  }
});

test('an owner steer segment has no head — even when the body looks like a relay', () => {
  const host = mount({
    id: 't1:1', kind: 'steer', inputId: 'req-2',
    text: '[From thread @hawk Lead]\nown words', final: true,
  });
  try {
    assert.equal(host.querySelector('[data-relay-head]'), null);
    assert.ok(host.textContent.includes('steered'));
    assert.ok(host.textContent.includes('[From thread @hawk Lead]'));
  } finally {
    render(null, host);
    host.remove();
  }
});

test('applyFrame provenance renders the same head history would show after refresh', () => {
  const t = newTurn({ turnId: 't2', requestId: 'r2', conversationId: 'c_x', kind: 'send' });
  applyFrame(t, {
    type: 'turn.steer', seq: 0,
    payload: {
      text: 'from live frame', final: true, inputId: 'req-3',
      userType: 'relay', relay: { id: 'c_A', label: 'hawk', title: 'Lead' },
    },
  });
  const live = mount(t.segments[0]);
  const history = mount({
    // Same fields a reloaded history row carries after the store writes the relay.
    text: 'from live frame', userType: 'relay',
    relay: { id: 'c_A', label: 'hawk', title: 'Lead' },
  });
  try {
    assert.equal(
      live.querySelector('[data-relay-head]')?.textContent.replace(/\s+/g, ' ').trim(),
      history.querySelector('[data-relay-head]')?.textContent.replace(/\s+/g, ' ').trim(),
    );
  } finally {
    render(null, live); live.remove();
    render(null, history); history.remove();
  }
});
