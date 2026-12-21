'use strict';

// buildTrayMenuTemplate is the desktop tray's whole menu, in order. The
// shell wires each click to its own action; the template stays pure like
// context-menu.cjs so the shape is testable without Electron.
function buildTrayMenuTemplate({ onShow, onOpenBoss, onNewThread, onRestart, onQuit }) {
  return [
    { label: 'Show app', click: onShow },
    { label: 'Open NusaBoss', click: onOpenBoss },
    { label: 'New thread', click: onNewThread },
    { label: 'Restart', click: onRestart },
    { label: 'Quit', click: onQuit },
  ];
}

module.exports = { buildTrayMenuTemplate };
