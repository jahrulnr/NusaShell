// PageBoundary keeps a crashed page local: the error is the page's, navigation
// outside it still renders, a new route gets a fresh child, and Retry tries the
// same route again once its child is healthy.
import { sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();

const { html, render, useState } = await import('/vendor/preact/htm-preact.mjs');
const { PageBoundary } = await import('../components/ui.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const realError = console.error;
let consoleErrors = [];
beforeEach(() => {
  consoleErrors = [];
  console.error = (e) => consoleErrors.push(e);
  doc.body.textContent = '';
});
afterEach(() => {
  console.error = realError;
});

const tree = (route, child, sibling = 'before') => html`<div>
  <span data-sibling="">${sibling}</span>
  <${PageBoundary} route=${route}>${child}</${PageBoundary}>
</div>`;

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => {
  render(null, host);
  host.remove();
};
const retryButton = (host) => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Retry');

function Throws({ message }) {
  throw new Error(message);
}

test('a child that throws on first render shows the page error, and a sibling outside still updates', async () => {
  const route = { view: 'bad' };
  const host = mount(tree(route, html`<${Throws} message="first boom" />`));
  try {
    await until(() => host.textContent.includes('This page could not be shown'), 'the boundary error did not render');
    assert.ok(host.textContent.includes('first boom'), 'the error message is missing');

    render(tree(route, html`<${Throws} message="first boom" />`, 'after'), host);
    await until(() => host.textContent.includes('after'), 'the sibling outside the boundary did not update');
    assert.ok(host.textContent.includes('This page could not be shown'), 'the boundary did not stay on its error');
  } finally {
    unmount(host);
  }
});

test('a child that throws on a state update shows the page error, and a sibling outside still updates', async () => {
  let setBroken;
  function ThrowsLater() {
    const [broken, setState] = useState(false);
    setBroken = setState;
    if (broken) throw new Error('late boom');
    return html`<p>late healthy</p>`;
  }

  const route = { view: 'bad' };
  const host = mount(tree(route, html`<${ThrowsLater} />`));
  try {
    await until(() => host.textContent.includes('late healthy'), 'the healthy child did not render');
    setBroken(true);
    await until(() => host.textContent.includes('This page could not be shown'), 'the boundary error did not render');
    assert.ok(host.textContent.includes('late boom'), 'the error message is missing');

    render(tree(route, html`<${ThrowsLater} />`, 'after'), host);
    await until(() => host.textContent.includes('after'), 'the sibling outside the boundary did not update');
    assert.ok(host.textContent.includes('This page could not be shown'), 'the boundary did not stay on its error');
  } finally {
    unmount(host);
  }
});

test('after a crash, a new route object renders its healthy child', async () => {
  const first = { view: 'bad' };
  const second = { view: 'healthy' };
  const host = mount(tree(first, html`<${Throws} message="first boom" />`));
  try {
    await until(() => host.textContent.includes('first boom'), 'the first error did not render');

    render(tree(second, html`<p>healthy page</p>`, 'navigated'), host);
    await until(() => host.textContent.includes('healthy page'), 'the healthy child did not render on the new route');
    assert.ok(!host.textContent.includes('This page could not be shown'), 'the old route error still covered the new page');
    assert.ok(host.textContent.includes('navigated'), 'the sibling outside the boundary is missing');
  } finally {
    unmount(host);
  }
});

test('after a crash, Retry renders the child once it no longer throws', async () => {
  let broken = true;
  function Sometimes() {
    if (broken) throw new Error('recoverable boom');
    return html`<p>recovered child</p>`;
  }

  const route = { view: 'bad' };
  const host = mount(tree(route, html`<${Sometimes} />`));
  try {
    await until(() => host.textContent.includes('recoverable boom'), 'the first error did not render');
    broken = false;
    const retry = retryButton(host);
    assert.ok(retry, 'the Retry button is missing');
    retry.click();

    await until(() => host.textContent.includes('recovered child'), 'Retry did not render the healthy child');
    assert.ok(!host.textContent.includes('This page could not be shown'), 'the error stayed visible after recovery');
  } finally {
    unmount(host);
  }
});

test('after crash and navigation, a second throwing page shows the second error', async () => {
  const first = { view: 'first' };
  const second = { view: 'second' };
  const host = mount(tree(first, html`<${Throws} message="first boom" />`));
  try {
    await until(() => host.textContent.includes('first boom'), 'the first error did not render');

    render(tree(second, html`<${Throws} message="second boom" />`, 'navigated'), host);
    await until(() => host.textContent.includes('second boom'), 'the second error did not render');
    assert.ok(host.textContent.includes('This page could not be shown'), 'the boundary error is missing');
    assert.ok(!host.textContent.includes('first boom'), 'the first error did not clear');
  } finally {
    unmount(host);
  }
});
