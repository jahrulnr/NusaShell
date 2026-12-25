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
