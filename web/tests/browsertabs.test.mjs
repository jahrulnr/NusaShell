// The browser panel's tab strip: how a tab is named, and what the strip shows.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { tabLabel, tabsForStrip } from '../lib/browsertabs.js';

test('a tab is named by its title, then its host, then "New tab" for a blank page', () => {
  assert.equal(tabLabel({ title: 'Docs', url: 'https://x.test/a' }), 'Docs');
  assert.equal(tabLabel({ title: '', url: 'https://x.test/a' }), 'x.test');
  assert.equal(tabLabel({ title: '', url: 'about:blank' }), 'New tab');
  assert.equal(tabLabel({ title: '', url: '' }), 'New tab');
  assert.equal(tabLabel({ title: '', url: 'not a url' }), 'not a url');
});

test('the strip shows the server tabs when there are several, else one tab for the page', () => {
  const server = [{ id: 't1', url: 'https://a.test', title: 'A', active: false }, { id: 't2', url: 'https://b.test', title: 'B', active: true }];
  assert.deepEqual(tabsForStrip(server, { url: 'https://b.test' }), server);
  assert.deepEqual(tabsForStrip(undefined, { url: 'https://only.test', title: 'Only' }), [{ id: '', url: 'https://only.test', title: 'Only', active: true }]);
  assert.deepEqual(tabsForStrip([], {}), [{ id: '', url: '', title: '', active: true }]);
});
