import { test } from 'node:test';
import assert from 'node:assert/strict';
import { zoomStep } from '../lib/browserzoom.js';

test('zoom steps between the ends, from any percent', () => {
  assert.deepEqual([zoomStep(100, 1), zoomStep(100, -1), zoomStep(105, 1), zoomStep(105, -1)], [110, 90, 110, 100]);
  assert.deepEqual([zoomStep(200, 1), zoomStep(50, -1)], [null, null]);
});
