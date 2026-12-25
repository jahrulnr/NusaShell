package aggregate

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// OnThisMachine reports whether the provider's endpoint lives on this
// machine and it is not declared as an aggregator (ADR-0021): the host is
// exactly localhost or a loopback address — 127.0.0.0/8, ::1, or an
// IPv4-mapped loopback. Only those names are safe: Go's proxy bypass does
// not cover *.localhost or a trailing dot, so HTTP_PROXY could carry the
// call away. A private-network address, 0.0.0.0, and lookalike names such
// as 127.0.0.1.evil.com or localhost.evil.com are not local. Aggregators
// forward to upstreams they do not name, so they never count as local even
// on a loopback address.
func (g Provider) OnThisMachine() bool {
	if g.aggregator != enum.AggregatorNone {
		return false
	}
	return EndpointOnThisMachine(g.endpoint)
}

// EndpointOnThisMachine reports whether an endpoint address names this
// machine: exactly localhost or a loopback address — 127.0.0.0/8, ::1, or
// an IPv4-mapped loopback. Pickers and gates that hold the endpoint string
// rather than the aggregate read this directly.
func EndpointOnThisMachine(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	return addr.IsLoopback()
}
