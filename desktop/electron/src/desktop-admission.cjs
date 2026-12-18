'use strict';

// The desktop admission header Electron main injects into the spawned
// Core's /api/ws WebSocket upgrade — and nowhere else. The value is the
// per-spawn secret shared with the private native-browser bridge; it is
// never rendered, logged, or sent to any other origin or path.
const DESKTOP_TOKEN_HEADER = 'X-NusaShell-Desktop-Token';
const DESKTOP_WS_PATH = '/api/ws';
const INJECTABLE_PROTOCOLS = new Set(['http:', 'https:', 'ws:', 'wss:']);

// desktopTokenForRequest answers the token to inject for one outgoing
// request, or null when the request must carry none: only a WebSocket
// upgrade to the spawned Core's own /api/ws qualifies. The Core origin is
// compared by host (hostname:port), which is scheme-agnostic — the wire
// URL arrives as ws:// while the Core origin is http://.
function desktopTokenForRequest(details, state) {
  if (!state?.token || !state?.coreOrigin) return null;
  if (details?.resourceType !== 'webSocket') return null;
  let url;
  try {
    url = new URL(details.url);
  } catch {
    return null;
  }
  if (!INJECTABLE_PROTOCOLS.has(url.protocol)) return null;
  let core;
  try {
    core = new URL(state.coreOrigin);
  } catch {
    return null;
  }
  if (url.host !== core.host) return null;
  if (url.pathname !== DESKTOP_WS_PATH) return null;
  return state.token;
}

// desktopRequestHeaders returns the request headers to send: every
// case-variant of the desktop header is stripped first (a page must not
// smuggle its own value — repeated header lines are a 403 at Core), then
// the token is set only when the request qualifies. The input object is
// never mutated.
function desktopRequestHeaders(requestHeaders, details, state) {
  const headers = { ...(requestHeaders ?? {}) };
  for (const name of Object.keys(headers)) {
    if (name.toLowerCase() === DESKTOP_TOKEN_HEADER.toLowerCase()) delete headers[name];
  }
  const token = desktopTokenForRequest(details, state);
  if (token !== null) headers[DESKTOP_TOKEN_HEADER] = token;
  return headers;
}

module.exports = {
  DESKTOP_TOKEN_HEADER,
  DESKTOP_WS_PATH,
  desktopRequestHeaders,
  desktopTokenForRequest,
};
