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

// tabsForStrip is the strip's tabs: the server's list when there are several,
// else one tab built from the page the single session shows.
export function tabsForStrip(serverTabs, page = {}) {
  if (serverTabs?.length) return serverTabs;
  return [{ id: '', url: page.url || '', title: page.title || '', active: true }];
}
