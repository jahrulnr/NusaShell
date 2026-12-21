'use strict';

const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('nusashellDesktop', Object.freeze({
  windowControl: (action) => ipcRenderer.invoke('nusashell:window-control', action),
}));
