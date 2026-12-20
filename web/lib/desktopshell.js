// The desktop shell marks its main window's user agent with a
// "NusaShellDesktop/<version>" suffix, so the web client can tell it is
// drawing inside NusaShell Desktop — where the native browser tabs
// composite over the Browser panel's slot. Pure, so the check is testable.
export function inDesktopShell() {
  return typeof navigator !== 'undefined' && (navigator.userAgent || '').includes('NusaShellDesktop/');
}
