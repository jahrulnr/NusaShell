package mcp

import (
	"context"
	"sync"
)

// callers hands an in-process server the context of the client call each
// request came from. One connection serves a room across turns, and turns
// differ in whose access they run under, so a call reads the values of its
// own caller, never those of the turn that opened the connection.
type callers struct {
	mu   sync.Mutex
	byID map[string]context.Context
}

func (c *callers) put(id string, ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = map[string]context.Context{}
	}
	c.byID[id] = ctx
}

func (c *callers) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byID, id)
}

// bind returns ctx reading the caller's values behind its own. It answers
// false when the caller has gone: the call must not run then, because
// without its caller's values it would read as an unscoped owner call.
func (c *callers) bind(ctx context.Context, id string) (context.Context, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	caller, ok := c.byID[id]
	if !ok {
		return nil, false
	}
	return callerCtx{Context: ctx, caller: caller}, true
}

// callerCtx is a server call's context: lifetime from the server, values
// from the server and then from the caller.
type callerCtx struct {
	context.Context
	caller context.Context
}

func (c callerCtx) Value(key any) any {
	if v := c.Context.Value(key); v != nil {
		return v
	}
	return c.caller.Value(key)
}
