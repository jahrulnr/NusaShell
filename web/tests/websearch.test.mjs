// Settings → Web search: every keyed source row links to the provider page
// that creates or manages its key — the contract sends keyUrl and the row
// renders it beside Add key. Fixed sources have no key page, so no link.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { WebSearch } = await import('../components/websearch.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const status = (sources) => ({
  enabled: true, backend: 'searchwire', provider: '', model: '', agent: '',
  agentOptions: [], providers: [], agents: [], providerProblem: '', agentProblem: '',
  limit: 0, timeout: '', maxResponseBytes: 0, maxRawBytes: 0, userAgent: '', searchIssues: false,
  defaults: { limit: 10, timeout: '30s', maxResponseBytes: 65536, maxRawBytes: 1048576, userAgent: '' },
  sources,
});

const SOURCES = [
  { id: 'brave', label: 'Brave', enabled: true, keyed: true, keyState: 'unset', keyEnv: 'BRAVE_SEARCH_API_KEY', keyUrl: 'https://api-dashboard.search.brave.com/app/keys', active: true },
  { id: 'github', label: 'GitHub', enabled: true, keyed: true, keyState: 'vaulted', keyEnv: 'GITHUB_TOKEN', keyUrl: 'https://github.com/settings/tokens', saved: true, active: true },
  { id: 'pixabay', label: 'Pixabay', enabled: false, keyed: true, needsKey: true, keyState: 'unset', keyEnv: 'PIXABAY_API_KEY', keyUrl: 'https://pixabay.com/api/docs/', media: true, active: false },
  { id: 'startpage', label: 'Startpage', enabled: true, fixed: true, active: true },
];

test('each keyed source links to its key page; fixed sources link nowhere', async () => {
  mockApi({ 'GET /api/websearch': status(SOURCES) });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${WebSearch} />`, host);
    await until(() => doc.querySelector('a[href="https://api-dashboard.search.brave.com/app/keys"]'), 'the Brave key link did not render');

    const hrefs = [...doc.querySelectorAll('a')].map((a) => a.getAttribute('href')).sort();
    assert.deepEqual(hrefs, [
      'https://api-dashboard.search.brave.com/app/keys',
      'https://github.com/settings/tokens',
      'https://pixabay.com/api/docs/',
    ].sort(), 'only the keyed sources carry a link — startpage has none');

    const brave = doc.querySelector('a[href="https://api-dashboard.search.brave.com/app/keys"]');
    assert.equal(brave.getAttribute('target'), '_blank');
    assert.equal(brave.getAttribute('rel'), 'noopener noreferrer');
    assert.ok(brave.textContent.includes('Get API key'), `brave link text: ${brave.textContent}`);

    // github has a saved token, so its row still offers Replace key — and the
    // link stays, worded for a token rather than a key.
    const github = doc.querySelector('a[href="https://github.com/settings/tokens"]');
    assert.ok(github.textContent.includes('Get token'), `github link text: ${github.textContent}`);
    assert.ok(github.closest('li').textContent.includes('Replace key'), 'the saved-token row lost its Replace key button');
  } finally {
    render(null, host);
    host.remove();
  }
});
