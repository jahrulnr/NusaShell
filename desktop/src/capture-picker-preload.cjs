// capture-picker-preload.cjs — the picker window's only bridge (#541).
// It exposes share(index)/cancel() to the picker page and forwards them
// on the channel capture-picker.cjs listens for. The channel literal is
// duplicated there because a sandboxed preload cannot require it.
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('capturePicker', {
  share: (index) => ipcRenderer.send('nusashell:capture-picker', { index }),
  cancel: () => ipcRenderer.send('nusashell:capture-picker', { cancel: true }),
});
