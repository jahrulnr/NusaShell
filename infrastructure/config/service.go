package config

// ServiceConfig tunes the model-service transport — the HTTP deadlines the
// wire adapters apply when no client overrides them.
type ServiceConfig struct {
	// ConnectTimeout bounds DNS lookup and TCP connection establishment; the
	// built-in client also uses the same bound for its TLS handshake.
	ConnectTimeout Duration `json:"connect_timeout" default:"15s"`
	// HeaderTimeout bounds the wait for response headers after the request is
	// written. A reasoning model working through a large prompt can take well
	// over half a minute to start answering, so the default is deliberately
	// longer than a typical short API call.
	HeaderTimeout Duration `json:"header_timeout" default:"2m"`
	// IdleTimeout is the per-progress deadline on a response body — slow
	// reasoning models are fine, dead connections are not.
	IdleTimeout Duration `json:"idle_timeout" default:"90s"`
}

// Normalize clamps invalid values back to unconfigured, then fills zeros
// from the `default` tags — a negative deadline would fire instantly, so
// it is treated as unconfigured, not "fire now".
func (c *ServiceConfig) Normalize() {
	if c.ConnectTimeout < 0 {
		c.ConnectTimeout = 0
	}
	if c.HeaderTimeout < 0 {
		c.HeaderTimeout = 0
	}
	if c.IdleTimeout < 0 {
		c.IdleTimeout = 0
	}
	ApplyDefaults(c)
}
