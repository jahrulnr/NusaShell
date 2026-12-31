// capture-picker-preload.cjs — the chooser window's only bridge (#541).
// It exposes share(index)/choose(allow)/cancel() to the chooser page and
// forwards them on the channel capture-picker.cjs listens for. The
// channel literal is duplicated there because a sandboxed preload
// cannot require it.
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('capturePicker', {
  share: (index) => ipcRenderer.send('nusashell:capture-picker', { index }),
  choose: (allow) => ipcRenderer.send('nusashell:capture-picker', { choose: allow === true }),
  cancel: () => ipcRenderer.send('nusashell:capture-picker', { cancel: true }),
});
