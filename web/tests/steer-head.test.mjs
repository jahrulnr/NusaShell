// B-134: live steer bubble head from frame provenance (same as history).
// The live row and the history row both go through senderHead, so a
// dispatch or a bare relay cannot look like the owner on one path and
// named on the other.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Icon } = await import('../components/icons.js');
const { provenance, senderHead, applyFrame, newTurn } = await import('../lib/turn.js');

function SenderHead({ head }) {
  return html`<div data-sender-head class="flex items-start gap-2.5 px-3 py-2 min-h-11">
    <${Icon} name=${head.icon} size=${16} />
    <span>
      ${head.eyebrow && html`<span>${head.eyebrow}</span>`}
      <span>${head.name}</span>
      ${head.detail && html`<span>${head.detail}</span>`}
      ${head.by && html`<span>${head.by}</span>`}
    </span>
  </div>`;
}

function SteerBubble({ seg }) {
  const head = senderHead(provenance(seg));
  return html`<div class="group flex flex-col items-end gap-1">
    <span class="text-2xs text-faint">steered</span>
    ${seg.text && head && html`<div class="max-w-[85%] rounded-2xl bg-raised border border-accent/25 overflow-hidden">
      <${SenderHead} head=${head} />
      <div class="px-3.5 py-2.5">${seg.text}</div>
    </div>`}
    ${seg.text && !head && html`<div class="max-w-[85%] rounded-2xl bg-raised border border-line border-dashed px-3.5 py-2">${seg.text}</div>`}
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
    const head = host.querySelector('[data-sender-head]');
    assert.ok(head, 'sender head present on the live bubble');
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
    assert.equal(host.querySelector('[data-sender-head]'), null);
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
    text: 'from live frame', userType: 'relay',
    relay: { id: 'c_A', label: 'hawk', title: 'Lead' },
  });
  try {
    assert.equal(
      live.querySelector('[data-sender-head]')?.textContent.replace(/\s+/g, ' ').trim(),
      history.querySelector('[data-sender-head]')?.textContent.replace(/\s+/g, ' ').trim(),
    );
  } finally {
    render(null, live); live.remove();
    render(null, history); history.remove();
  }
});

test('a dispatch steer frame draws the same head a snapshot would', () => {
  const t = newTurn({ turnId: 't3', requestId: 'r3', conversationId: 'c_x', kind: 'send' });
  applyFrame(t, {
    type: 'turn.steer', seq: 0,
    payload: {
      text: 'run the watch', final: true, inputId: 'req-4',
      userType: 'dispatch', dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' },
    },
  });
  const live = mount(t.segments[0]);
  try {
    const head = live.querySelector('[data-sender-head]');
    assert.ok(head, 'dispatch head present on the live bubble');
    assert.match(head.textContent, /Automation/);
    assert.match(head.textContent, /WEC CVE watch/);
  } finally {
    render(null, live);
    live.remove();
  }
});
