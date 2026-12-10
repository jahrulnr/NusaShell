package job

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// projectDeps wires a real project store behind the turn, so what a test
// proves is what the gate and the repository produce together.
func projectDeps(t *testing.T) (Deps, drepo.Project) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	projects := repoproject.New(db)
	return Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Projects:    projects,
	}, projects
}

// projectWith seeds a project holding text through the repository.
func projectWith(t *testing.T, projects drepo.Project, text string) *aggregate.Project {
	t.Helper()
	p, err := aggregate.NewProject("", "Site", []string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetInstructions(text); err != nil {
		t.Fatal(err)
	}
	if err := projects.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

// roomInProject seeds a room and points it at p, the way a send with a
// project does.
func roomInProject(t *testing.T, d Deps, convID string, p *aggregate.Project) *aggregate.Conversation {
	t.Helper()
	conv := seedRoom(t, d.Convs, convID, "hi")
	if err := conv.SetProject(p.ID()); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

// turnOn runs one turn on a freshly loaded room — what the worker does —
// and answers the system prompt the provider read.
func turnOn(t *testing.T, d Deps, ctx context.Context, convID string) string {
	t.Helper()
	conv, err := d.Convs.Load(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	if err := d.runTurn(ctx, convID, conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	return svc.sawPrompt
}

// A room in a project reads the owner's instructions as a labeled section
// after the room's prompt; a later edit reaches the next turn, and a room
// moved out of the project reads none.
func TestProjectInstructionsReachTheNextTurn(t *testing.T) {
	d, projects := projectDeps(t)
	p := projectWith(t, projects, "Always run go test ./... before you report.")
	roomInProject(t, d, "room", p)

	sp := turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "# Project instructions") || !strings.Contains(sp, "Always run go test ./... before you report.") {
		t.Fatalf("system prompt lacks the project instructions:\n%s", sp[max(0, len(sp)-400):])
	}

	// The owner edits the project: the next turn carries the new text, not
	// the old one.
	stored, err := projects.Get(t.Context(), p.ID())
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt()
	if err := stored.SetInstructions("Report in Indonesian."); err != nil {
		t.Fatal(err)
	}
	stored.Touch(readAt.Add(time.Minute))
	if err := projects.Update(t.Context(), stored, readAt); err != nil {
		t.Fatal(err)
	}
	sp = turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "Report in Indonesian.") || strings.Contains(sp, "Always run go test ./...") {
		t.Fatalf("edited instructions did not replace the old ones:\n%s", sp[max(0, len(sp)-400):])
	}

	// Moving the room out of the project ends them.
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject(""); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if sp := turnOn(t, d, t.Context(), "room"); strings.Contains(sp, "# Project instructions") || strings.Contains(sp, "Report in Indonesian.") {
		t.Fatalf("a room outside the project still carries instructions:\n%s", sp[max(0, len(sp)-400):])
	}
}

// A room moved from one project to another reads the second project's
// instructions on its next turn — the first project's text is gone, not
// layered under the new one.
func TestProjectInstructionsFollowAProjectSwitch(t *testing.T) {
	d, projects := projectDeps(t)
	a := projectWith(t, projects, "A-text: answer in Indonesian.")
	b := projectWith(t, projects, "B-text: answer in English.")
	roomInProject(t, d, "room", a)

	sp := turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "A-text: answer in Indonesian.") || strings.Contains(sp, "B-text") {
		t.Fatalf("turn in project A = prompt without A-text:\n%s", sp[max(0, len(sp)-400):])
	}

	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject(b.ID()); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	sp = turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "# Project instructions") || !strings.Contains(sp, "B-text: answer in English.") {
		t.Fatalf("turn after moving to project B lacks B-text:\n%s", sp[max(0, len(sp)-400):])
	}
	if strings.Contains(sp, "A-text: answer in Indonesian.") {
		t.Fatalf("turn after moving to project B still carries project A's text:\n%s", sp[max(0, len(sp)-400):])
	}
}

// The gate is the owner-profile gate: a contact-scoped turn without owner
// memory reads no project instructions, one whose grant carries owner
// memory does.
func TestProjectInstructionsFollowTheOwnerMemoryGate(t *testing.T) {
	d, projects := projectDeps(t)
	p := projectWith(t, projects, "Ask before you touch production.")
	roomInProject(t, d, "room", p)

	confined := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:    []string{"*"},
		Projects:   []string{"*"},
		MCPServers: []string{},
	}
	ctx := dservice.WithContactAccess(t.Context(), confined)
	if sp := turnOn(t, d, ctx, "room"); strings.Contains(sp, "# Project instructions") || strings.Contains(sp, "Ask before you touch production.") {
		t.Fatalf("a confined turn read the project's owner context:\n%s", sp[max(0, len(sp)-400):])
	}

	granted := ownerRules(t)
	ctx = dservice.WithContactAccess(t.Context(), granted)
	if sp := turnOn(t, d, ctx, "room"); !strings.Contains(sp, "Ask before you touch production.") {
		t.Fatalf("a turn granted owner memory read no project instructions:\n%s", sp[max(0, len(sp)-400):])
	}
}

// The ACP turn hands the runtime the project's instructions for an owner
// turn, and none for a scoped contact turn whose grant carries no owner
// memory — the same gate as the API prompt.
func TestAgentTurnCarriesProjectInstructionsThroughTheGate(t *testing.T) {
	stub := &approveStub{}
	d, projects := projectDeps(t)
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	d.Agents = agents
	d.AgentRuntime = stub
	p := projectWith(t, projects, "Never edit the release notes.")

	conv, input := agentRoom(t, d, "room", "hello")
	if err := conv.SetProject(p.ID()); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{}, ""); err != nil {
		t.Fatal(err)
	}
	if stub.prompt.ProjectInstructions != "Never edit the release notes." {
		t.Fatalf("owner turn ProjectInstructions = %q", stub.prompt.ProjectInstructions)
	}

	conv2, input2 := agentRoom(t, d, "room-confined", "hello")
	if err := conv2.SetProject(p.ID()); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv2); err != nil {
		t.Fatal(err)
	}
	confined := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:    []string{"*"},
		Projects:   []string{"*"},
		MCPServers: []string{},
	}
	ctx := dservice.WithContactAccess(t.Context(), confined)
	if err := d.runAgentTurn(ctx, conv2.ID(), conv2, nil, input2, nil, nil, valueobject.TurnOrigin{}, ""); err != nil {
		t.Fatal(err)
	}
	if stub.prompt.ProjectInstructions != "" {
		t.Fatalf("confined turn ProjectInstructions = %q, want none", stub.prompt.ProjectInstructions)
	}
}
