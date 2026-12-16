// The recent-folders list behind the picker's Recent tab: one localStorage
// key, most recent first, deduplicated, capped at ten, and a stored value
// that is not a JSON array of strings reads as empty.
import './env.mjs';
import { installDOM } from './dom.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { readRecentFolders, recordRecentFolder, removeRecentFolder } from '../lib/recent-folders.js';

const KEY = 'nusashell.recentFolders';
const stored = () => JSON.parse(localStorage.getItem(KEY) || 'null');

beforeEach(() => localStorage.removeItem(KEY));

test('record moves a path to the front and keeps most-recent-first order', () => {
  recordRecentFolder('/a');
  recordRecentFolder('/b');
  recordRecentFolder('/c');
  assert.deepEqual(readRecentFolders(), ['/c', '/b', '/a']);
  assert.deepEqual(stored(), ['/c', '/b', '/a']);
});

test('record deduplicates: picking a known path again moves it to the front', () => {
  recordRecentFolder('/a');
  recordRecentFolder('/b');
  recordRecentFolder('/a');
  assert.deepEqual(readRecentFolders(), ['/a', '/b']);
  assert.equal(stored().length, 2, 'the duplicate is not stored twice');
});

test('the list caps at ten, dropping the oldest', () => {
  for (let i = 1; i <= 12; i++) recordRecentFolder(`/p${i}`);
  const list = readRecentFolders();
  assert.equal(list.length, 10);
  assert.equal(list[0], '/p12', 'newest first');
  assert.equal(list[9], '/p3', 'the two oldest fell off');
  assert.ok(!list.includes('/p1') && !list.includes('/p2'));
});

test('remove drops the path and persists', () => {
  recordRecentFolder('/a');
  recordRecentFolder('/b');
  recordRecentFolder('/c');
  removeRecentFolder('/b');
  assert.deepEqual(readRecentFolders(), ['/c', '/a']);
  assert.deepEqual(stored(), ['/c', '/a']);
  removeRecentFolder('/absent');
  assert.deepEqual(readRecentFolders(), ['/c', '/a'], 'removing an absent path changes nothing');
});

test('empty and non-string paths are a no-op', () => {
  recordRecentFolder('/a');
  recordRecentFolder('');
  recordRecentFolder(null);
  recordRecentFolder(42);
  assert.deepEqual(readRecentFolders(), ['/a']);
});

test('a corrupt or wrong-shaped stored value reads as empty', () => {
  for (const bad of ['not json{', '"a string"', '{"a":1}', '42', '["/a", 5]', '[""]', 'null']) {
    localStorage.setItem(KEY, bad);
    assert.deepEqual(readRecentFolders(), [], `stored ${bad} reads empty`);
  }
  localStorage.setItem(KEY, '["/x", "/x", "/y"]');
  assert.deepEqual(readRecentFolders(), ['/x', '/y'], 'duplicates and order survive a clean read');
});
