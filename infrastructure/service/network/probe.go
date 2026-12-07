// Package network implements the host connectivity probe behind the domain
// NetworkProbe port. It uses TCP only: ICMP echo needs privileges this
// process does not have.
package network

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"time"
)

// DialFunc is the network dial seam. Implementations honor ctx and return
// nil when the address accepts a TCP connection.
type DialFunc func(ctx context.Context, network, address string) error

// Probe TCP-dials public anchors and a provider endpoint concurrently. One
// reachable address means the host has a network path; the rest are canceled.
type Probe struct {
	dial    DialFunc
	timeout time.Duration
}

// NewProbe builds the production TCP probe.
func NewProbe() *Probe {
	return NewProbeWithDialer(nil)
}

// NewProbeWithDialer builds a probe around dial; nil uses net.Dialer.
func NewProbeWithDialer(dial DialFunc) *Probe {
	if dial == nil {
		dialer := &net.Dialer{}
		dial = func(ctx context.Context, network, address string) error {
			conn, err := dialer.DialContext(ctx, network, address)
			if err == nil {
				_ = conn.Close()
			}
			return err
		}
	}
	return &Probe{dial: dial, timeout: 3 * time.Second}
}

var anchors = []string{"1.1.1.1:443", "8.8.8.8:443"}

// Online reports whether any anchor or endpoint accepts TCP. endpoint is a
// URL; an empty or unparsable one simply leaves the anchors as the probe.
func (p *Probe) Online(ctx context.Context, endpoint string) bool {
	addresses := append([]string(nil), anchors...)
	if address := endpointAddress(endpoint); address != "" {
		addresses = append(addresses, address)
	}
	probeCtx, stop := context.WithCancel(ctx)
	defer stop()
	results := make(chan error, len(addresses))
	for _, address := range addresses {
		go func(address string) {
			callCtx, cancel := context.WithTimeout(probeCtx, p.timeout)
			defer cancel()
			results <- p.dial(callCtx, "tcp", address)
		}(address)
	}
	for range addresses {
		if err := <-results; err == nil {
			stop()
			return true
		}
		if ctx.Err() != nil {
			return false
		}
	}
	return false
}

func endpointAddress(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		default:
			port = "443"
		}
	}
	if _, err := strconv.Atoi(port); err != nil {
		return ""
	}
	return net.JoinHostPort(u.Hostname(), port)
}
