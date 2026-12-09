package service

import "context"

// NetworkProbe tells whether this host can reach the network: the public
// anchors or the given provider endpoint.
type NetworkProbe interface {
	Online(ctx context.Context, endpoint string) bool
	// EndpointResolves reports whether the provider endpoint's hostname can
	// currently be resolved. It separates a host DNS outage from a provider
	// that has resolved but is not accepting connections.
	EndpointResolves(ctx context.Context, endpoint string) bool
}
