package toolweb

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// contactWebTransport is the harness web tools' only network under a
// scoped contact: no proxy (the owner's proxy could reach destinations
// the contact never named), and every dial resolves first and connects
// only to a public address — loopback, private, and reserved ranges are
// unreachable. This bounds the web tools alone; it is not a sandbox for
// MCP servers, agents, or native processes.
var contactWebTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = dialContactWeb
	return t
}()

func dialContactWeb(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var dialErr error
	for _, ip := range ips {
		ip = ip.Unmap()
		if !publicWebIP(ip) {
			continue
		}
		c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		dialErr = err
	}
	if dialErr != nil {
		return nil, dialErr
	}
	return nil, errors.New("contact web requests require a public network address")
}

func publicWebIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range nonPublicWebRanges {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var nonPublicWebRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
}
