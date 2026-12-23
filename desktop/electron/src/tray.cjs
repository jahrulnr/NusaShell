'use strict';

// buildTrayMenuTemplate is the desktop tray's whole menu, in order. The
// shell wires each click to its own action; the template stays pure like
// context-menu.cjs so the shape is testable without Electron. pet is
// absent where the display cannot host the desktop pet.
function buildTrayMenuTemplate({ onShow, onOpenBoss, onNewThread, pet, onRestart, onQuit }) {
  return [
    { label: 'Show app', click: onShow },
    { label: 'Open NusaBoss', click: onOpenBoss },
    { label: 'New thread', click: onNewThread },
    ...(pet ? [{ label: 'Show pet', type: 'checkbox', checked: pet.shown, click: pet.onToggle }] : []),
    { label: 'Restart', click: onRestart },
    { label: 'Quit', click: onQuit },
  ];
}

module.exports = { buildTrayMenuTemplate };
