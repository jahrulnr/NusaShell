// B-139: flow-mode Popover clamps horizontally like placeTop, so a
// bottom-end menu on a narrow sidebar row does not cross the window edge.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { clampLeft, flowPanelLeft } from '../components/ui.js';

test('clampLeft matches placeTop: preferred left may be negative, result stays ≥ 8', () => {
  assert.equal(clampLeft(-124, 224, 390), 8);
  assert.equal(clampLeft(100, 224, 1280), 100);
  assert.equal(clampLeft(1200, 224, 1280), 1280 - 8 - 224);
});

test('bottom-end on a narrow row that used to yield left < 0 is clamped into the viewport', () => {
  // Sidebar pane-min ~200px with sm:w-56 (224) menu: preferred viewport left
  // is negative when the row is only 100px wide at the left edge.
  const anchor = { left: 8, right: 108, width: 100, top: 40, bottom: 72 };
  const width = 224;
  const viewW = 1280;
  const preferred = anchor.right - width; // -116
  assert.ok(preferred < 0, 'without a clamp the panel would start off-screen');
  const rel = flowPanelLeft(anchor, width, 'end', viewW);
  const viewportLeft = anchor.left + rel;
  assert.ok(viewportLeft >= 8, `viewport left ${viewportLeft} must be ≥ 8`);
  assert.ok(viewportLeft + width <= viewW - 8, 'right edge stays inside the margin');
  assert.equal(viewportLeft, 8);
});

test('removing the clamp makes the narrow bottom-end case fail (mutation)', () => {
  const anchor = { left: 8, right: 108, width: 100 };
  const width = 224;
  // The production helper must use clampLeft. A mutation that returns the
  // raw preferred offset (the pre-B-139 behavior) yields viewport left < 0.
  const broken = (a, w, align) => {
    const preferred = align === 'end' ? a.right - w : a.left;
    return preferred - a.left; // no clampLeft
  };
  const viewportLeft = anchor.left + broken(anchor, width, 'end');
  assert.ok(viewportLeft < 0, 'mutation reproduces the overflow');
  assert.notEqual(
    flowPanelLeft(anchor, width, 'end', 1280),
    broken(anchor, width, 'end'),
    'production clamp differs from the unclamped offset',
  );
});
