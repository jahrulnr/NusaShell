// The browser panel's tab strip: how a tab is named.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { tabLabel } from '../lib/browsertabs.js';

test('a tab is named by its title, then its host, then "New tab" for a blank page', () => {
  assert.equal(tabLabel({ title: 'Docs', url: 'https://x.test/a' }), 'Docs');
  assert.equal(tabLabel({ title: '', url: 'https://x.test/a' }), 'x.test');
  assert.equal(tabLabel({ title: '', url: 'about:blank' }), 'New tab');
  assert.equal(tabLabel({ title: '', url: '' }), 'New tab');
  assert.equal(tabLabel({ title: '', url: 'not a url' }), 'not a url');
});
