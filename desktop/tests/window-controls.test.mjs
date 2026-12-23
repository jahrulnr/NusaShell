import assert from 'node:assert/strict';
import test from 'node:test';

import { WINDOW_ACTIONS, applyWindowAction, isWindowAction } from '../src/window-controls.cjs';

test('isWindowAction accepts exactly the three window actions', () => {
  assert.deepEqual(WINDOW_ACTIONS, ['minimize', 'maximize', 'close']);
  for (const action of WINDOW_ACTIONS) assert.equal(isWindowAction(action), true);
  for (const bad of ['fullscreen', '', 'Minimize', 'close ', undefined, null, 0, {}, ['close']]) {
    assert.equal(isWindowAction(bad), false, JSON.stringify(bad));
  }
});

function fakeWindow({ maximized = false } = {}) {
  const calls = [];
  return {
    calls,
    isMaximized: () => { calls.push('isMaximized'); return maximized; },
    minimize: () => calls.push('minimize'),
    maximize: () => calls.push('maximize'),
    unmaximize: () => calls.push('unmaximize'),
    close: () => calls.push('close'),
  };
}

test('applyWindowAction dispatches each action to its window method', () => {
  const win = fakeWindow();
  assert.equal(applyWindowAction(win, 'minimize'), undefined);
  assert.deepEqual(win.calls, ['minimize']);

  win.calls.length = 0;
  applyWindowAction(win, 'close');
  assert.deepEqual(win.calls, ['close']);
});

test('applyWindowAction maximize toggles on the window state', () => {
  const grown = fakeWindow({ maximized: false });
  applyWindowAction(grown, 'maximize');
  assert.deepEqual(grown.calls, ['isMaximized', 'maximize']);

  const restored = fakeWindow({ maximized: true });
  applyWindowAction(restored, 'maximize');
  assert.deepEqual(restored.calls, ['isMaximized', 'unmaximize']);
});

test('applyWindowAction refuses anything outside the allowlist before touching the window', () => {
  for (const bad of ['fullscreen', '', undefined, {}, ['close']]) {
    const win = fakeWindow();
    assert.throws(() => applyWindowAction(win, bad), /^Error: invalid_window_action$/);
    assert.deepEqual(win.calls, [], `${JSON.stringify(bad)} reached the window`);
  }
});
