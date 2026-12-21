import assert from 'node:assert/strict';
import test from 'node:test';

import { buildTrayMenuTemplate } from '../src/tray.cjs';

test('the tray menu is the five settled items in order', () => {
  const template = buildTrayMenuTemplate({
    onShow: () => {},
    onOpenBoss: () => {},
    onNewThread: () => {},
    onRestart: () => {},
    onQuit: () => {},
  });
  assert.deepEqual(template.map((item) => item.label), [
    'Show app',
    'Open NusaBoss',
    'New thread',
    'Restart',
    'Quit',
  ]);
});

test('each tray item click calls its matching callback once', () => {
  const calls = { onShow: 0, onOpenBoss: 0, onNewThread: 0, onRestart: 0, onQuit: 0 };
  const spy = (name) => () => { calls[name] += 1; };
  const template = buildTrayMenuTemplate({
    onShow: spy('onShow'),
    onOpenBoss: spy('onOpenBoss'),
    onNewThread: spy('onNewThread'),
    onRestart: spy('onRestart'),
    onQuit: spy('onQuit'),
  });
  assert.equal(template.length, 5);
  for (const item of template) {
    assert.equal(typeof item.click, 'function');
    item.click();
  }
  assert.deepEqual(calls, { onShow: 1, onOpenBoss: 1, onNewThread: 1, onRestart: 1, onQuit: 1 });
});
