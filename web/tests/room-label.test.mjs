// The thread header's @label chip: a role label may run to 48 characters
// (valueobject.RoomLabelMax), so the chip truncates instead of pushing the
// title and badges and the editor takes the whole 48.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();
mockApi({});

const { LabelChip } = await import('../components/links.js');

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
});

test('a long role label truncates in the chip and the editor takes 48 characters', async () => {
  const label = 'automation-nightly-report-of-the-weekly-sales';
  mount(html`<${LabelChip} room=${{ id: 'r1', info: { label } }} />`);
  const chip = host.querySelector('button');
  assert.ok(chip, 'the label chip did not render');
  assert.ok(chip.className.includes('max-w-48'), 'the chip is not bounded: ' + chip.className);
  const text = chip.querySelector('span');
  assert.ok(text && text.className.includes('truncate'), 'the chip label does not truncate');
  assert.equal(text.textContent, '@' + label);
  assert.ok(chip.getAttribute('title').includes('@' + label), 'the full handle must stay on the tooltip');

  chip.click();
  await sleep(10);
  const input = host.querySelector('input');
  assert.ok(input, 'the chip did not open its editor');
  assert.equal(input.getAttribute('maxlength'), '48');
  assert.equal(input.getAttribute('value'), label);
});
