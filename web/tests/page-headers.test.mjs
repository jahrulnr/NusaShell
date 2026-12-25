// Every settings page opens with the shared PageHeader: one h1 named for
// the sidebar entry, shown while the page's own requests are still in
// flight. The header is the page's contract — a page that loses it, or
// grows a second h1, fails here before a reviewer sees it.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

installDOM();

// settings.js pulls in the markdown sanitizer, whose vendor bundle degrades
// in this shim document. The pages under test render no markdown body.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};

const { state } = await import('../lib/store.js');
const { skillsRouteState } = await import('../lib/skills.js');
const { SECTION_GROUPS, SettingsView } = await import('../components/settings.js');
const { PageHeader } = await import('../components/ui.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// unrouted calls answer 404; the skills probe answers offered so its page
// is not redirected away while the test looks at it.
mockApi({ 'GET /api/skills': [200, { data: [] }] });

const PAGES = SECTION_GROUPS.flatMap((g) => g.items).filter((x) => x.id !== 'pet');

test('every settings page renders exactly one h1 named for its nav entry, while its requests are pending', async () => {
  assert.ok(PAGES.length >= 15, 'the nav list itself looks truncated');
  for (const item of PAGES) {
    state.route = { view: 'settings', section: item.id, arg: '' };
    const host = doc.createElement('div');
    doc.body.appendChild(host);
    try {
      render(html`<${SettingsView} />`, host);
      if (item.id === 'skills') {
        // The skills page needs its route probe answered as offered before
        // it is allowed to stay on the route; the page's own reads stay in
        // flight, which is what this test is really holding it to.
        await until(() => skillsRouteState() === 'offered', 'the skills route probe did not answer offered');
      }
      const heads = [...host.querySelectorAll('h1')];
      assert.equal(heads.length, 1, `${item.id}: expected one h1, found ${heads.length}`);
      assert.equal(heads[0].textContent, item.label, `${item.id}: h1 text`);
    } finally {
      render(null, host);
      host.remove();
    }
  }
});

test('PageHeader puts its action under the title on a phone and beside it on a wide screen', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${PageHeader} title="Tools" desc="d" action=${html`<button type="button">Add</button>`} />`, host);
    const header = host.querySelector('header');
    assert.ok(header.classList.contains('flex-col'), 'the header must stack on a phone');
    assert.ok(header.classList.contains('sm:flex-row'), 'the header must sit in a row from sm up');
    const h1 = host.querySelector('h1');
    const btn = host.querySelector('button');
    const kids = header.children;
    assert.ok(kids[0].contains(h1), 'the title leads the header');
    assert.ok(kids[kids.length - 1].contains(btn), 'the action follows the title in the document');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('no component still defines the private SectionTitle the shared Section replaced', () => {
  const dir = join(dirname(fileURLToPath(import.meta.url)), '..', 'components');
  const offenders = [];
  for (const name of readdirSync(dir).filter((n) => n.endsWith('.js'))) {
    const src = readFileSync(join(dir, name), 'utf8');
    if (/function\s+SectionTitle\b/.test(src)) offenders.push(name);
  }
  assert.deepEqual(offenders, []);
});
