// The setup wizard's choose step offers an account card between the API
// and ACP cards. Picking it does not open a wizard step: it leaves for the
// Providers page's OAuth tab, where the account providers live.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { SetupWizard } = await import('../components/setup.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const mount = () => {
  mockApi({ 'GET /api/agents/detect': { data: [] } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} onHold=${() => {}} onDone=${() => {}} />`, host);
  return host;
};

const cards = (host) => [...host.querySelectorAll('button')];

// S1 — three cards in order: A model, An account, An agent CLI.
test('S1 choose step renders the three cards in order', async () => {
  const host = mount();
  await until(() => cards(host).length === 3, 'the choose step did not render three cards');
  const titles = ['A model', 'An account', 'An agent CLI'];
  cards(host).forEach((card, i) => assert.ok(card.textContent.includes(titles[i]), `card ${i} is not "${titles[i]}"`));
});

// S2 — the account card leaves the wizard for the OAuth tab.
test('S2 the account card opens the OAuth providers tab', async () => {
  const host = mount();
  await until(() => cards(host).length === 3, 'the choose step did not render three cards');
  location.hash = '';
  cards(host)[1].click();
  await until(() => location.hash === '#/settings/oauth', 'the account card did not route to the OAuth tab');
});

// S3 — the account card's description is the settled copy.
test('S3 the account card carries the exact description', async () => {
  const host = mount();
  await until(() => cards(host).length === 3, 'the choose step did not render three cards');
  assert.ok(
    cards(host)[1].textContent.includes('ChatGPT plan and OpenRouter. Sign in with your account; no key to copy.'),
    'the account card description did not render',
  );
});
