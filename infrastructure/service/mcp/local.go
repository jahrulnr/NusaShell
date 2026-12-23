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
	// One callers table ties each request to the context of the client
	// call it came from: the connection outlives the turn that opened it,
	// and a later call must read its own caller's values, not that turn's.
	callers := &callers{}
	s.callers = callers
	go func() {
		_ = Serve(context.Background(), b, b, s)
		b.Close()
	}()
	c, err := Connect(ctx, a, clientName, clientVersion)
	if err != nil {
		return nil, err
	}
	// In-process is trusted: its _meta may name files this process wrote.
	c.local = true
	c.callers = callers
	return c, nil
}
