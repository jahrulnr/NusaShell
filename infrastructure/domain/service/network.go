package service

import "context"

// NetworkProbe tells whether this host can reach the network: the public
// anchors or the given provider endpoint.
type NetworkProbe interface {
	Online(ctx context.Context, endpoint string) bool
}
