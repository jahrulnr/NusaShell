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

// The desktop pet lives in the shell, not the server: its settings and
// imported pets go through this bridge, and a browser has none.
export function hasDesktopPet() {
  return typeof window !== 'undefined' && typeof window.nusashellDesktop?.pet === 'function';
}

export function desktopPet(action, arg) {
  return window.nusashellDesktop.pet(action, arg);
}

export function onDesktopPetChanged(fn) {
  return window.nusashellDesktop.onPetChanged(fn);
}

// The shell announces a native show/restore the DOM never sees — a
// tray-hidden window coming back. A browser has no bridge and no wake.
export function onWindowWake(fn) {
  return window?.nusashellDesktop?.onWindowWake?.(fn);
}
