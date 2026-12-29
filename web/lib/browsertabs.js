// Browser tabs: how a tab is named in the strip. Pure, so the fallbacks are
// testable.

// tabLabel names a tab: its page title, else its host, else "New tab" for a
// blank page.
export function tabLabel(tab) {
  if (tab.title) return tab.title;
  const url = tab.url || '';
  if (!url || url === 'about:blank') return 'New tab';
  try {
    return new URL(url).host || url;
  } catch {
    return url;
  }
}

// browserTabCandidate is what dragging a tab — or choosing "Reference in
// message" — carries into the composer: the server tab id the send resolves,
// the title the composer writes as the label, and the last URL the client
// saw.
export function browserTabCandidate(tab) {
  return { kind: 'browser_tab', id: tab.id, label: tabLabel(tab), url: tab.url || '' };
}

// isLocalPath reports whether raw reads as an absolute local path —
// "/x", "~/x", "C:\x" — rather than an address or a search, the same
// rule the server's address bar applies. A leading "//" stays a
// protocol-relative URL's shape, not a path's.
export function isLocalPath(raw) {
  if (typeof raw !== 'string') return false;
  if (raw.startsWith('\\') ||
    (raw.startsWith('/') && !raw.startsWith('//')) ||
    raw.startsWith('~/') || raw.startsWith('~\\')) return true;
  if (raw.length < 3 || raw[1] !== ':' || (raw[2] !== '\\' && raw[2] !== '/')) return false;
  const c = raw[0];
  return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z');
}
