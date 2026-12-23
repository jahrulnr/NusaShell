'use strict';

// The only window actions the renderer may ask for. Anything outside this
// list is refused before it can reach a BrowserWindow method.
const WINDOW_ACTIONS = ['minimize', 'maximize', 'close'];

function isWindowAction(value) {
  return typeof value === 'string' && WINDOW_ACTIONS.includes(value);
}

function applyWindowAction(win, action) {
  if (!isWindowAction(action)) throw new Error('invalid_window_action');
  if (action === 'minimize') win.minimize();
  else if (action === 'maximize') {
    if (win.isMaximized()) win.unmaximize();
    else win.maximize();
  } else win.close();
}

module.exports = { WINDOW_ACTIONS, isWindowAction, applyWindowAction };
