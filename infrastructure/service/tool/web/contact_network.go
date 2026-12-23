package toolweb

import (
	"net/http"

	"github.com/jahrulnr/nusashell/infrastructure/service/network"
)

// contactWebTransport is the harness web tools' only network under a
// scoped contact: no proxy (the owner's proxy could reach destinations
// the contact never named), and every dial goes through network.DialPublic
// — loopback, private, and reserved ranges are unreachable. This bounds
// the web tools alone; it is not a sandbox for MCP servers, agents, or
// native processes.
var contactWebTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = network.DialPublic
	return t
}()
