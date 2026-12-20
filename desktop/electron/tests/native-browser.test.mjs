import assert from 'node:assert/strict';
import test from 'node:test';
import { placeNativeView } from '../src/native-browser.cjs';

const tabs = [
  { id: 'tab-1', roomId: 'room-a' },
  { id: 'tab-2', roomId: 'room-b' },
];

const probe = {
  conversationId: 'room-a',
  tabId: 'tab-1',
  x: 100,
  y: 80,
  width: 640,
  height: 480,
  covered: false,
};

test('a matching tab gets the probed bounds at zoom 1', () => {
  assert.deepEqual(placeNativeView({ probe, tabs, zoomFactor: 1 }), {
    tabId: 'tab-1',
    bounds: { x: 100, y: 80, width: 640, height: 480 },
  });
});

test('zoom 1.25 scales the bounds', () => {
  assert.deepEqual(placeNativeView({ probe, tabs, zoomFactor: 1.25 }), {
    tabId: 'tab-1',
    bounds: { x: 125, y: 100, width: 800, height: 600 },
  });
});

test('a covered probe returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, covered: true }, tabs, zoomFactor: 1 }), null);
});

test('a wrong conversationId returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, conversationId: 'room-c' }, tabs, zoomFactor: 1 }), null);
});

test('a wrong tabId returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, tabId: 'tab-9' }, tabs, zoomFactor: 1 }), null);
});

test('a null probe returns null', () => {
  assert.equal(placeNativeView({ probe: null, tabs, zoomFactor: 1 }), null);
});

test('a tabs list with no matching roomId returns null', () => {
  assert.equal(placeNativeView({ probe, tabs: [{ id: 'tab-9', roomId: 'room-c' }], zoomFactor: 1 }), null);
});

test('a degenerate visible rect returns null', () => {
  assert.equal(placeNativeView({ probe: { ...probe, width: 0 }, tabs, zoomFactor: 1 }), null);
  assert.equal(placeNativeView({ probe: { ...probe, height: -4 }, tabs, zoomFactor: 1 }), null);
});
