import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import test from 'node:test';

import { trackChildWindow } from '../src/child-window.cjs';

function fakeWindow(session) {
  const contents = Object.assign(new EventEmitter(), { session });
  const calls = { show: 0, destroy: 0 };
  let destroyed = false;
  return Object.assign(new EventEmitter(), {
    contents,
    calls,
    webContents: contents,
    isDestroyed: () => destroyed,
    show() { calls.show += 1; },
    destroy() {
      calls.destroy += 1;
      destroyed = true;
      this.emit('closed');
    },
  });
}

function fakeItem() {
  return new EventEmitter();
}

const tick = () => new Promise((resolve) => setImmediate(resolve));

test('a committed page shows the window', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-navigate', {}, 'https://app.local/file', 200, 'OK');
  assert.equal(win.calls.show, 1);
  assert.equal(win.calls.destroy, 0);
});

test('a download before any page keeps it hidden and destroys it when done', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  const item = fakeItem();
  session.emit('will-download', {}, item, win.contents);
  assert.equal(win.calls.show, 0);
  assert.equal(win.calls.destroy, 0, 'the window dies only after the download ends');

  item.emit('done', {}, 'completed');
  assert.equal(win.calls.destroy, 1);
  assert.equal(win.calls.show, 0);
});

test('a download belonging to another webContents is ignored', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  const item = fakeItem();
  session.emit('will-download', {}, item, new EventEmitter());
  item.emit('done', {}, 'completed');
  assert.equal(win.calls.destroy, 0);
});

test('a download after the page showed does not destroy the window', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-navigate', {}, 'https://app.local/', 200, 'OK');
  const item = fakeItem();
  session.emit('will-download', {}, item, win.contents);
  item.emit('done', {}, 'completed');
  assert.equal(win.calls.destroy, 0);
  assert.equal(win.calls.show, 1);
});

test('a page that commits after a download started still shows and survives', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  const item = fakeItem();
  session.emit('will-download', {}, item, win.contents);
  win.contents.emit('did-navigate', {}, 'https://app.local/page', 200, 'OK');
  item.emit('done', {}, 'completed');
  assert.equal(win.calls.show, 1);
  assert.equal(win.calls.destroy, 0);
});

test('a failed first load destroys the hidden window', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', 'https://app.local/x', true);
  assert.equal(win.calls.destroy, 1);
  assert.equal(win.calls.show, 0);
});

test('a failed provisional first load destroys the hidden window too', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-fail-provisional-load', {}, -102, 'ERR_CONNECTION_REFUSED', 'https://app.local/x', true);
  assert.equal(win.calls.destroy, 1);
});

test('a subframe failure and a post-commit failure leave the window alone', () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-navigate', {}, 'https://app.local/', 200, 'OK');
  win.contents.emit('did-fail-load', {}, -7, 'ERR_TIMED_OUT', 'https://app.local/sub', false);
  win.contents.emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', 'https://app.local/x', true);
  assert.equal(win.calls.destroy, 0);
});

test('an aborted load waits a tick so a starting download can register first', async () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-fail-load', {}, -3, 'ERR_ABORTED', 'https://app.local/f.zip', true);
  await tick();
  assert.equal(win.calls.destroy, 1, 'no download arrived — the hidden window must not leak');
});

test('an aborted load followed by will-download is left to the download', async () => {
  const session = new EventEmitter();
  const win = fakeWindow(session);
  trackChildWindow(win);

  win.contents.emit('did-fail-load', {}, -3, 'ERR_ABORTED', 'https://app.local/f.zip', true);
  const item = fakeItem();
  session.emit('will-download', {}, item, win.contents);
  await tick();
  assert.equal(win.calls.destroy, 0);
  item.emit('done', {}, 'completed');
  assert.equal(win.calls.destroy, 1);
});

test('a closed window leaves no listener on the session', () => {
  const session = new EventEmitter();
  const downloaded = fakeWindow(session);
  const page = fakeWindow(session);
  trackChildWindow(downloaded);
  trackChildWindow(page);
  assert.equal(session.listenerCount('will-download'), 2);

  const item = fakeItem();
  session.emit('will-download', {}, item, downloaded.contents);
  item.emit('done', {}, 'cancelled');
  page.contents.emit('did-navigate', {}, 'https://app.local/', 200, 'OK');
  page.emit('closed');
  assert.equal(session.listenerCount('will-download'), 0);
});
