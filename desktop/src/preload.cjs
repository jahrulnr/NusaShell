'use strict';

const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('nusashellDesktop', Object.freeze({
  windowControl: (action) => ipcRenderer.invoke('nusashell:window-control', action),
  pet: (action, arg) => ipcRenderer.invoke('nusashell:pet', action, arg),
  onPetChanged: (fn) => {
    const listen = () => fn();
    ipcRenderer.on('nusashell:pet-changed', listen);
    return () => ipcRenderer.off('nusashell:pet-changed', listen);
  },
  onWindowWake: (fn) => {
    const listen = () => fn();
    ipcRenderer.on('nusashell:window-wake', listen);
    return () => ipcRenderer.off('nusashell:window-wake', listen);
  },
}));
