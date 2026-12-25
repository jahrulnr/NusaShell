package toolmcp

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	servicemcp "github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// TestMCPHelperProcess is not a test: it is the fake stdio MCP server the
// registry tests spawn — look and listen, like Optimus offers.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	srv := servicemcp.Server{
		Name:    "computer",
		Version: "1",
		Tools: []servicemcp.Tool{
			{Name: "look", InputSchema: json.RawMessage(`{"type":"object"}`)},
			{Name: "listen", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
		Call: func(context.Context, string, json.RawMessage) (servicemcp.Result, error) {
			return servicemcp.Result{Content: []servicemcp.Content{{Type: "text", Text: "ok"}}}, nil
		},
	}
	_ = servicemcp.Serve(context.Background(), os.Stdin, os.Stdout, srv)
	os.Exit(0)
}

// The computer server's listen tool never reaches the runtime — it needs
// the Mercury host's voice protocol. Every other tool registers.
func TestComputerServerHidesListen(t *testing.T) {
	reg := NewRegistry(nil, "test", "1", nil)
	reg.Load(context.Background(), []External{{
		Name:      "computer",
		Transport: enum.MCPStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestMCPHelperProcess"},
		Env:       map[string]string{"GO_WANT_MCP_HELPER": "1"},
	}})
	deadline := time.Now().Add(10 * time.Second)
	for {
		var names []string
		for _, tool := range reg.Tools() {
			names = append(names, tool.Schema().Name())
		}
		if len(names) > 0 || time.Now().After(deadline) {
			for _, want := range []string{"computer_look"} {
				found := false
				for _, n := range names {
					if n == want {
						found = true
					}
				}
				if !found {
					t.Fatalf("tools = %v, want %s", names, want)
				}
			}
			for _, n := range names {
				if n == "computer_listen" {
					t.Fatalf("listen registered: %v", names)
				}
			}
			// The status count must reflect the dropped tool too.
			for _, st := range reg.Status() {
				if st.Name == "computer" && st.Connected && st.Tools != 1 {
					t.Fatalf("computer tools = %d, want 1", st.Tools)
				}
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
