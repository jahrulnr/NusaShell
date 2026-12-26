package agent

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// A stdio MCP server that opts into threadEnv gets the conversation id as
// the named environment variable in the session's mcpServers config — on
// the initial session/new and again on a resume, stable per room and
// distinct across rooms.
func TestSessionMCPThreadEnvCarriesConversationID(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_RESUME": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	servers := []dservice.MCPServer{{
		Name:      "bridge",
		Command:   "bridge",
		Args:      []string{"serve"},
		Env:       map[string]string{"BASE": "1"},
		ThreadEnv: "VIRDES_SESSION",
	}}
	in.MCPServers = servers
	ctx := timeout(t)
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	convA := in.Conversation.ID()
	if convA == "" {
		t.Fatal("the conversation has no id")
	}
	wantA := `{"name":"VIRDES_SESSION","value":"` + convA + `"}`

	// A second room gets its own session/new carrying its own id.
	convB, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := convB.BindAgent(in.Agent.ID()); err != nil {
		t.Fatal(err)
	}
	userB, err := entity.NewMessage(enum.RoleUser, "hello from b")
	if err != nil {
		t.Fatal(err)
	}
	convB.Append(userB)
	inB := dservice.AgentPrompt{Agent: in.Agent, Conversation: convB, Workspace: in.Workspace, Inputs: []entity.Message{userB}, MCPServers: servers}
	if err := rt.Prompt(ctx, inB, nil, nil); err != nil {
		t.Fatal(err)
	}
	convBID := convB.ID()
	wantB := `{"name":"VIRDES_SESSION","value":"` + convBID + `"}`
	if convBID == convA {
		t.Fatal("the second conversation reused the first one's id")
	}

	// A changed server set resumes the stored session; the resumed config
	// still names the room's id.
	in.MCPServers = append(append([]dservice.MCPServer(nil), servers...), dservice.MCPServer{
		Name: "extra", Command: "extra", Args: []string{"run"},
	})
	next(t, &in, "hello again")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}

	got := readTrace(t, trace)
	newA := "lifecycle session/new"
	lines := strings.Split(got, "\n")
	var newCount, resumeCount int
	for _, line := range lines {
		if strings.Contains(line, newA) {
			newCount++
		}
		if strings.Contains(line, "lifecycle session/resume") {
			resumeCount++
			if !strings.Contains(line, wantA) {
				t.Fatalf("resumed session did not carry the room id: %s", line)
			}
		}
	}
	if !strings.Contains(got, wantA) || !strings.Contains(got, wantB) {
		t.Fatalf("session configs miss the per-room ids %q / %q:\n%s", wantA, wantB, got)
	}
	if newCount != 2 || resumeCount != 1 {
		t.Fatalf("lifecycle trace = %d session/new + %d session/resume, want 2 + 1:\n%s", newCount, resumeCount, got)
	}
}
