package appmcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type liveTool struct{ schema valueobject.ToolSchema }

func (t liveTool) Schema() valueobject.ToolSchema { return t.schema }
func (t liveTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{}, nil
}

func newLiveTool(t *testing.T, server, name, description string) dservice.Tool {
	t.Helper()
	s, err := valueobject.NewToolSchema(server+"_"+name, "["+server+"] "+description, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return liveTool{s.WithExternalMCPServer(server, enum.MCPStdio).WithMCPTool(name)}
}

// A search takes in a server another process stored a moment ago, without
// waiting for the watch, and one change is loaded once.
func TestSearchLiveTakesInAServerStoredSince(t *testing.T) {
	app, rt, repo := setup(t)
	ctx := t.Context()
	app.Reload(ctx)
	s, _ := aggregate.NewMCPServer("", "docs", time.Now())
	_ = s.SetStdio("x", nil, nil)
	if err := repo.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	app.SearchLive(ctx, "", 0)
	app.SearchLive(ctx, "", 0)
	if got := rt.last(); len(rt.loaded) != 2 || len(got) != 1 || got[0] != "docs" {
		t.Fatalf("loads = %v", rt.loaded)
	}
}

func TestSearchLiveRanksAndLimits(t *testing.T) {
	app, rt, _ := setup(t)
	rt.status = map[string]Status{
		"docs":                     {Connected: true, Tools: 3},
		"bad":                      {Error: "exit status 1"},
		dservice.ComputerMCPServer: {Connected: true, Tools: 1},
	}
	rt.tools = []dservice.Tool{
		newLiveTool(t, "docs", "remove", "Remove a document"),
		newLiveTool(t, "docs", "lookup", "Look up a document by id"),
		newLiveTool(t, "docs", "ping", "Answer"),
		newLiveTool(t, dservice.ComputerMCPServer, "lookup", "Look up a window on the screen"),
	}
	got := app.SearchLive(t.Context(), "Lookup document", 1)
	if len(got.Tools) != 1 || got.Tools[0].Ref != "docs_lookup" || got.Tools[0].Server != "docs" || string(got.Tools[0].Parameters) != `{"type":"object"}` || got.More != 1 {
		t.Fatalf("search = %+v", got)
	}
	if len(got.Servers) != 2 || got.Servers[0] != (LiveServer{Name: "bad", State: "failed", Error: "exit status 1"}) || got.Servers[1] != (LiveServer{Name: "docs", State: "connected", Tools: 3}) {
		t.Fatalf("servers = %+v", got.Servers)
	}
	if got := app.SearchLive(t.Context(), " ", 0); len(got.Tools) != 0 || len(got.Servers) != 2 {
		t.Fatalf("an empty query = %+v", got)
	}
	if _, ok := app.LiveTool(t.Context(), dservice.ComputerMCPServer+"_lookup"); ok {
		t.Fatal("computer use is reachable through the relay")
	}
}

// A tool whose server is still connecting is waited for, and the wait ends.
func TestLiveToolWaitsForAStartingServer(t *testing.T) {
	app, rt, _ := setup(t)
	rt.status = map[string]Status{"docs": {Starting: true}}
	tool := newLiveTool(t, "docs", "lookup", "Look up")
	timer := time.AfterFunc(150*time.Millisecond, func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		rt.status, rt.tools = map[string]Status{"docs": {Connected: true, Tools: 1}}, []dservice.Tool{tool}
	})
	defer timer.Stop()
	if got, ok := app.LiveTool(t.Context(), "docs_lookup"); !ok || got.Schema().MCPTool() != "lookup" {
		t.Fatalf("tool = %v, %v", got, ok)
	}

	defer func(d time.Duration) { settleWait = d }(settleWait)
	settleWait = 100 * time.Millisecond
	rt.mu.Lock()
	rt.status, rt.tools = map[string]Status{"slow": {Starting: true}}, nil
	rt.mu.Unlock()
	got := app.SearchLive(t.Context(), "lookup", 0)
	if len(got.Servers) != 1 || got.Servers[0].State != "starting" {
		t.Fatalf("servers = %+v", got.Servers)
	}
	raw, _ := json.Marshal(got)
	if !strings.Contains(string(raw), `"tools":[]`) {
		t.Fatalf("no match must be an empty list: %s", raw)
	}
}
