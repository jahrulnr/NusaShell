// Why a page failed to load, in the owner's words. Pure, so the mapping is
// testable.

const REASONS = {
  ERR_NAME_NOT_RESOLVED: (host) => `No server was found at ${host}.`,
  ERR_NAME_RESOLUTION_FAILED: (host) => `No server was found at ${host}.`,
  ERR_CONNECTION_REFUSED: (host) => `${host} refused to connect.`,
  ERR_CONNECTION_TIMED_OUT: (host) => `${host} took too long to respond.`,
  ERR_TIMED_OUT: (host) => `${host} took too long to respond.`,
  ERR_INTERNET_DISCONNECTED: () => 'The browser has no internet connection.',
};

// loadErrorText says why page.error's address did not load.
export function loadErrorText({ url, code }) {
  let host = url;
  try { host = new URL(url).host || url; } catch { /* shown as it is */ }
  if (REASONS[code]) return REASONS[code](host);
  if (code?.startsWith('ERR_CERT_')) return `${host}'s certificate could not be verified.`;
  return `${host} could not be loaded.`;
}
