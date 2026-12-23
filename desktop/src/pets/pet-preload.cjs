'use strict';

const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('petHost', Object.freeze({
  onDress: (fn) => ipcRenderer.on('pet:dress', (_event, outfit) => fn(outfit)),
  onPose: (fn) => ipcRenderer.on('pet:pose', (_event, pose) => fn(pose)),
  ready: () => ipcRenderer.send('pet:ready'),
  shape: (rects) => ipcRenderer.send('pet:shape', rects),
  drag: (grip) => ipcRenderer.send('pet:drag', grip),
  click: () => ipcRenderer.send('pet:click'),
  open: () => ipcRenderer.send('pet:open'),
  menu: () => ipcRenderer.send('pet:menu'),
}));
