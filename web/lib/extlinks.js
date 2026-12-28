// External-link activation. On the desktop shell a primary click on a
// link that leaves the app opens the thread's browser pane instead of a
// host window — the same pane the agent's browser tools drive, so the
// owner never leaves NusaShell for a page a thread mentioned. Everywhere
// else anchors keep the browser's own handling, and the terminal's link
// callback asks the same question before falling back to window.open.
import { externalURL } from './mdlinks.js';
import { inDesktopShell } from './desktopshell.js';
import { requestBrowserURL } from './chat.js';

// routeExternalClick answers whether the activation was taken over. Only
// an unmodified primary click — keyboard activation reports button 0 —
// on a real external http(s) href is intercepted: modifiers keep their
// normal semantics, a download attribute is never hijacked, an
// already-prevented default is respected, and the href is reclassified
// here rather than trusted from a data attribute or a title. Returns
// true when the click was handled and the caller must not navigate.
export function routeExternalClick(event, href) {
  if (!inDesktopShell() || event?.defaultPrevented) return false;
  if (event && (event.button ?? 0) !== 0) return false;
  if (event?.metaKey || event?.ctrlKey || event?.shiftKey || event?.altKey) return false;
  const a = event?.target?.closest?.('a[href]');
  if (a?.hasAttribute('download')) return false;
  const url = externalURL(href);
  if (!url) return false;
  event?.preventDefault();
  // A multi-click's repeat activations are prevented but queue nothing:
  // the first click already asked for the tab.
  if ((event?.detail ?? 1) > 1) return true;
  requestBrowserURL(url);
  return true;
}

// installExternalLinkRouting delegates every click once: the anchor's
// own href is the only thing classified, so a mark or a tooltip can
// never smuggle a different destination through.
export function installExternalLinkRouting() {
  document.addEventListener('click', (event) => {
    const a = event.target?.closest?.('a[href]');
    if (a) routeExternalClick(event, a.getAttribute('href'));
  });
}
