package pagescript

import (
	"encoding/json"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// WSShim builds the document-start WebSocket rewrite shim, or "" when
// there are no rules. It wraps window.WebSocket so a matching URL is
// retargeted before the socket opens; the constructor has no channel
// back to the harness, so hits are not counted.
func WSShim(routes []dservice.BrowserWSShimRule) string {
	if len(routes) == 0 {
		return ""
	}
	encoded, err := json.Marshal(routes)
	if err != nil {
		return ""
	}
	return `(() => {
  const Native = window.WebSocket;
  if (!Native || Native.__nusaRouteWS) return;
  const rules = ` + string(encoded) + `;
  class NusaWebSocket extends Native {
    constructor(url, protocols) {
      const original = String(url);
      let target = original;
      for (const rule of rules) {
        let re;
        try { re = new RegExp(rule.re); } catch (_) { continue; }
        if (re.test(original)) { target = rule.target; break; }
      }
      super(target, protocols);
      if (target !== original) {
        try {
          Object.defineProperty(this, "url", { value: original, configurable: true, enumerable: true });
        } catch (_) {}
      }
    }
  }
  Object.defineProperty(Native, "__nusaRouteWS", { value: true });
  Object.defineProperty(window, "WebSocket", { value: NusaWebSocket, configurable: true, writable: true });
})();`
}
