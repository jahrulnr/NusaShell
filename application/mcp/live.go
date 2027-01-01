package appmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// settleWait bounds how long a live lookup waits for servers that are still
// connecting. A var so a test can shorten it.
var settleWait = 10 * time.Second

const (
	liveToolsDefault = 10
	liveToolsMax     = 50
)

// LiveCatalog is the owner's MCP servers as they are at this moment, with the
// tools one search matched.
type LiveCatalog struct {
	Servers []LiveServer `json:"servers"`
	Tools   []LiveTool   `json:"tools"`
	// More counts the matches left out by the limit.
	More int `json:"more,omitempty"`
}

// LiveServer is one server and how its connection is doing: "connected",
// "starting", or "failed".
type LiveServer struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Tools int    `json:"tools"`
	Error string `json:"error,omitempty"`
}

// LiveTool is one tool, complete enough to call.
type LiveTool struct {
	Ref         string          `json:"ref"`
	Server      string          `json:"server"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// SearchLive answers the servers and the tools whose name or description holds
// a word of query, best match first. It first takes in what was added, turned
// on, or removed since, and gives a server that is still connecting a moment
// to finish. An empty query lists the servers alone.
func (a *App) SearchLive(ctx context.Context, query string, limit int) LiveCatalog {
	a.sync(ctx)
	out := LiveCatalog{Servers: []LiveServer{}, Tools: []LiveTool{}}
	for name, st := range a.settle(ctx) {
		if name == dservice.ComputerMCPServer {
			continue
		}
		state := "failed"
		switch {
		case st.Connected:
			state = "connected"
		case st.Starting:
			state = "starting"
		}
		out.Servers = append(out.Servers, LiveServer{Name: name, State: state, Tools: st.Tools, Error: st.Error})
	}
	slices.SortFunc(out.Servers, func(x, y LiveServer) int { return strings.Compare(x.Name, y.Name) })
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return out
	}
	type match struct {
		tool LiveTool
		hits int
	}
	var found []match
	for _, t := range a.liveTools() {
		s := t.Schema()
		hay := strings.ToLower(s.Name() + " " + s.Description())
		hits := 0
		for _, w := range words {
			if strings.Contains(hay, w) {
				hits++
			}
		}
		if hits > 0 {
			found = append(found, match{LiveTool{Ref: s.Name(), Server: s.MCPServer(), Description: s.Description(), Parameters: s.Parameters()}, hits})
		}
	}
	slices.SortFunc(found, func(x, y match) int {
		return cmp.Or(cmp.Compare(y.hits, x.hits), strings.Compare(x.tool.Ref, y.tool.Ref))
	})
	if limit <= 0 {
		limit = liveToolsDefault
	}
	limit = min(limit, liveToolsMax, len(found))
	for _, m := range found[:limit] {
		out.Tools = append(out.Tools, m.tool)
	}
	out.More = len(found) - limit
	return out
}

// LiveTool finds one tool by the ref SearchLive gave it. A ref nobody offers
// yet waits for the servers that are still connecting before it is unknown.
func (a *App) LiveTool(ctx context.Context, ref string) (dservice.Tool, bool) {
	a.sync(ctx)
	find := func() (dservice.Tool, bool) {
		for _, t := range a.liveTools() {
			if t.Schema().Name() == ref {
				return t, true
			}
		}
		return nil, false
	}
	if t, ok := find(); ok {
		return t, true
	}
	a.settle(ctx)
	return find()
}

// liveTools are the tools an agent may reach through the relay. Computer use
// is left out: its access is decided per turn, when the session gets its list.
func (a *App) liveTools() []dservice.Tool {
	if a.runtime == nil {
		return nil
	}
	return slices.DeleteFunc(a.runtime.Tools(), func(t dservice.Tool) bool {
		return !t.Schema().CallableByAgent() || t.Schema().MCPServer() == dservice.ComputerMCPServer
	})
}

// settle waits until no server is connecting for the first time, or until
// settleWait ends, and answers the state it left.
func (a *App) settle(ctx context.Context) map[string]Status {
	ctx, cancel := context.WithTimeout(ctx, settleWait)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		st := a.status()
		starting := false
		for name, s := range st {
			starting = starting || (s.Starting && name != dservice.ComputerMCPServer)
		}
		if !starting {
			return st
		}
		select {
		case <-ctx.Done():
			return st
		case <-tick.C:
		}
	}
}
