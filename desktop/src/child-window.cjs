// A window the app opens for the owner — window.open or a same-origin
// link with a new-window disposition — starts hidden and shows itself
// when its first page commits. When the address turns out to be a
// download, only the Save dialog appears and the window is destroyed once
// the download ends; a first load that fails without a page or a download
// destroys it too, so no hidden window is ever left behind.
function trackChildWindow(window) {
  const contents = window.webContents;
  const { session } = contents;
  let shown = false;
  let downloading = false;

  const destroy = () => {
    if (!window.isDestroyed()) window.destroy();
  };

  contents.once('did-navigate', () => {
    shown = true;
    window.show();
  });

  const failed = (_event, errorCode, _description, _url, isMainFrame) => {
    if (isMainFrame === false || shown || downloading) return;
    if (errorCode === -3) {
      // Aborted: a download usually takes the response over here, and
      // will-download may not have run yet — re-check on the next tick.
      setImmediate(() => {
        if (!shown && !downloading) destroy();
      });
      return;
    }
    destroy();
  };
  contents.once('did-fail-load', failed);
  contents.once('did-fail-provisional-load', failed);

  // The session outlives the window, so its listener must not.
  const downloadStarted = (_event, item, source) => {
    if (source !== contents || shown) return;
    downloading = true;
    item.once('done', () => {
      if (!shown) destroy();
    });
  };
  session.on('will-download', downloadStarted);
  window.once('closed', () => session.off('will-download', downloadStarted));
}

module.exports = { trackChildWindow };
