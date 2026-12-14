package mcp

import (
	"context"
	"net"
)

// Local runs s in this process and connects a client to it over an
// in-memory pipe — the same protocol an external server speaks, without a
// child process. Closing the client stops the server.
func Local(ctx context.Context, s Server, clientName, clientVersion string) (*Client, error) {
	a, b := net.Pipe()
	go func() {
		_ = Serve(context.WithoutCancel(ctx), b, b, s)
		b.Close()
	}()
	c, err := Connect(ctx, a, clientName, clientVersion)
	if err != nil {
		return nil, err
	}
	// In-process is trusted: its _meta may name files this process wrote.
	c.local = true
	return c, nil
}
