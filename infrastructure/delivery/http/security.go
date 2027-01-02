package http

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// guard is the contract's security envelope: Host and Origin checks keep
// other websites from driving the API through a victim's browser, with or
// without a login (see the auth boundary for sessions). Host must match a
// configured authority on every request; unsafe methods also require an
// Origin matching that authority. Safe methods need no Origin: the server
// sends no CORS allow-headers, so a cross-origin page could not read
// responses anyway.
func guard(authorities []string) gin.HandlerFunc {
	allowedHosts := make(map[string]struct{}, len(authorities))
	allowedOrigins := make(map[string]struct{}, len(authorities))
	for _, authority := range authorities {
		allowedHosts[strings.ToLower(authority)] = struct{}{}
		allowedOrigins[strings.ToLower("http://"+authority)] = struct{}{}
		// A bare host (no port) is a reverse proxy's public name; a TLS
		// proxy presents it as https. The server itself never serves TLS,
		// so a host:port authority stays http-only.
		if !strings.Contains(authority, ":") {
			allowedOrigins[strings.ToLower("https://"+authority)] = struct{}{}
		}
	}
	return func(c *gin.Context) {
		// A hook is called by outside services, often through a tunnel or proxy
		// whose Host is not a configured authority; it carries no cookie, and
		// every request is authenticated by the automation's secret, so neither
		// DNS rebinding nor CSRF gains anything.
		if strings.HasPrefix(c.Request.URL.Path, "/api/hooks/") {
			c.Next()
			return
		}
		if _, ok := allowedHosts[strings.ToLower(c.Request.Host)]; !ok {
			transport.WriteProblem(c, http.StatusForbidden, "forbidden_origin",
				"Host header does not match a configured server host")
			return
		}
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			origin := c.GetHeader("Origin")
			// The desktop bridge is called by Electron's main process — a
			// non-browser client that sends no Origin; its bearer credential
			// is the authentication, like a hook's secret. A presented Origin
			// is still checked, and Host always applies.
			if origin != "" || c.Request.URL.Path != "/api/desktop/browser-bridge" {
				if _, ok := allowedOrigins[strings.ToLower(origin)]; !ok {
					transport.WriteProblem(c, http.StatusForbidden, "forbidden_origin",
						"unsafe methods require an Origin matching a configured server host")
					return
				}
			}
		}
		c.Next()
	}
}

// recoverProblem renders a panic as a contract-shaped 500 instead of
// gin's plain-text recovery — every error response is problem+json.
func recoverProblem() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				serverlog.ReportPanic("http.recoverProblem", rec)
				transport.WriteProblem(c, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		c.Next()
	}
}
