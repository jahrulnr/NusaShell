// The desktop shell marks its main window's user agent with a
// "NusaShellDesktop/<version>" suffix, so the web client can tell it is
// drawing inside NusaShell Desktop — where the native browser tabs
// composite over the Browser panel's slot. Its preload also exposes
// window.nusashellDesktop.windowControl(action), the header window
// controls' only bridge; hasWindowControls/windowControl are the only
// readers. Pure, so the checks are testable.
export function inDesktopShell() {
  return typeof navigator !== 'undefined' && (navigator.userAgent || '').includes('NusaShellDesktop/');
}

export function hasWindowControls() {
  return typeof window !== 'undefined' && typeof window.nusashellDesktop?.windowControl === 'function';
}

export function windowControl(action) {
  return window.nusashellDesktop.windowControl(action);
}
