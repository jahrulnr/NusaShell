// A failing assert on a shim element must stay cheap: node:assert prints
// every enumerable field of both values, so an element that reaches its
// document or Preact's tree through one prints gigabytes.
import './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render, useState } = await import('/vendor/preact/htm-preact.mjs');

function Box() {
  const [rows] = useState(() => Array.from({ length: 200 }, (_, i) => ({ id: i })));
  return html`<dialog open><input name="q" onInput=${() => rows} />${rows.map((r) => html`<p key=${r.id} onClick=${() => r}>row ${r.id}</p>`)}</dialog>`;
}

test('a failing assert on an element, its host, or the document prints a short message', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Box} />`, host);
  try {
    for (const el of [host.querySelector('input'), host.querySelector('dialog'), host, doc.body, doc]) {
      let message = '';
      try { assert.equal(el, null); } catch (e) { message = e.message; }
      assert.ok(message.includes('null'), 'the assert did not fail');
      assert.ok(message.length < 3000, `the message is ${message.length} characters`);
    }
  } finally { render(null, host); host.remove(); }
});
