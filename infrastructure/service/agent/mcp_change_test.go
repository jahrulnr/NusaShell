package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// mcpChangeRoom runs one turn per call with the given servers and answers the
// reply; calls reads what the agent's sessions went through.
func mcpChangeRoom(t *testing.T, env map[string]string) (turn func(text string, servers ...dservice.MCPServer) string, calls func(line string) int, session func() string) {
	t.Helper()
	rt, in := setup(t, "hello")
	trace := filepath.Join(t.TempDir(), "trace")
	env["FAKE_ACP_TRACE"], env["FAKE_ACP_TRACE_SESSION_PROMPT"] = trace, "1"
	if err := in.Agent.SetEnv(env); err != nil {
		t.Fatal(err)
	}
	turn = func(text string, servers ...dservice.MCPServer) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		user, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		in.Conversation.Append(user)
		in.Inputs, in.MCPServers = []entity.Message{user}, servers
		if err := rt.Prompt(ctx, in, nil, nil); err != nil {
			t.Fatal(err)
		}
		return in.Conversation.Last().Content()
	}
	calls = func(line string) int { return strings.Count(readTrace(t, trace), line) }
	return turn, calls, in.Conversation.AgentSession
}

var (
	relayServer = dservice.MCPServer{Name: "owner_mcp", Command: "nusashell", Args: []string{"mcp", "run", "owner_mcp"}, Relay: true}
	docsServer  = dservice.MCPServer{Name: "docs", Command: "docs-mcp", Live: true}
)

// An agent that can neither resume nor load keeps its session, and the
// conversation in it, when the owner adds a server it reaches live. A server
// that leaves, or one it cannot reach live, still needs the new list.
func TestAddedServerKeepsASessionThatCannotBeRestored(t *testing.T) {
	turn, calls, session := mcpChangeRoom(t, map[string]string{"FAKE_ACP_NO_RESTORE": "1"})
	turn("hello", relayServer)
	first := session()
	turn("hello again", relayServer, docsServer)
	turn("and again", relayServer)
	if session() != first || calls("lifecycle session/new") != 1 {
		t.Fatalf("session %q -> %q after %d session/new, want the first one kept", first, session(), calls("lifecycle session/new"))
	}

	fusion := dservice.MCPServer{Name: "fusion", Command: "nusashell", Args: []string{"mcp", "run", "fusion"}, Relay: true}
	turn("lead now", relayServer, fusion)
	if calls("lifecycle session/new") != 2 {
		t.Fatal("a server that is not reached live did not open a session with the new list")
	}
	turn("stop leading", relayServer)
	if calls("lifecycle session/new") != 3 {
		t.Fatal("a server that left stayed in the session")
	}
}

// Some agents merge the servers a resume names into the session they still
// hold. The session is closed first when a server left, so the agent drops it,
// and left alone when one was only added.
func TestRemovedServerLeavesAnAgentThatOnlyAddsOnResume(t *testing.T) {
	turn, calls, session := mcpChangeRoom(t, map[string]string{"FAKE_ACP_RESUME": "1", "FAKE_ACP_STICKY_MCP": "1"})
	turn("hello", relayServer)
	first := session()
	if got := turn("mcp-call docs lookup", relayServer, docsServer); strings.Contains(got, "no MCP server docs") {
		t.Fatalf("the added server did not reach the session: %q", got)
	}
	if calls("session_close") != 0 {
		t.Fatal("adding a server closed the session")
	}
	if got := turn("mcp-call docs lookup", relayServer); !strings.Contains(got, "no MCP server docs in this session") {
		t.Fatalf("the removed server is still in the session: %q", got)
	}
	if session() != first || calls("session_close") != 1 || calls("lifecycle session/resume") != 2 || calls("lifecycle session/new") != 1 {
		t.Fatalf("session %q -> %q, close %d, resume %d, new %d", first, session(), calls("session_close"), calls("lifecycle session/resume"), calls("lifecycle session/new"))
	}
}
