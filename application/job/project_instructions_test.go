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
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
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
// and answers the system prompt the provider read plus the room it left.
func turnOn(t *testing.T, d Deps, ctx context.Context, convID string) (string, *aggregate.Conversation) {
	t.Helper()
	conv, err := d.Convs.Load(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	if err := d.runTurn(ctx, convID, conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	return svc.sawPrompt, conv
}

// A room in a project reads the owner's instructions as a labeled section
// of the committed head; a later edit reaches the next turn as one
// harness reminder — the frozen prompt never rewrites — and a room moved
// out of the project hears the section was removed.
func TestProjectInstructionsReachTheNextTurn(t *testing.T) {
	d, projects := projectDeps(t)
	p := projectWith(t, projects, "Always run go test ./... before you report.")
	roomInProject(t, d, "room", p)

	sp, conv := turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "# Project instructions") || !strings.Contains(sp, "Always run go test ./... before you report.") {
		t.Fatalf("system prompt lacks the project instructions:\n%s", sp[max(0, len(sp)-400):])
	}
	requireAnnounced(t, conv, headProject, "Always run go test ./... before you report.")

	// The owner edits the project: the next turn's prompt is the frozen
	// head — still the committed text — and exactly one reminder carries
	// the replacement the model must now follow.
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
	sp, conv = turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "Always run go test ./...") || strings.Contains(sp, "Report in Indonesian.") {
		t.Fatalf("the frozen head rewrote its project section:\n%s", sp[max(0, len(sp)-400):])
	}
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("edit turn reminders = %d, want exactly 1:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], `Head section "project" changed:`) || !strings.Contains(reminders[0], "Report in Indonesian.") {
		t.Fatalf("project reminder = %q", reminders[0])
	}
	requireAnnounced(t, conv, headProject, "Report in Indonesian.")

	// Moving the room out of the project announces the removal; the
	// announced baseline empties and the frozen prompt still shows what
	// the room committed with.
	conv, err = d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject(""); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	sp, conv = turnOn(t, d, t.Context(), "room")
	reminders = headReminders(conv)
	if len(reminders) != 2 {
		t.Fatalf("removal turn reminders = %d, want the edit plus the removal:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[1], `Head section "project" was removed.`) {
		t.Fatalf("removal reminder = %q", reminders[1])
	}
	if text := conv.Announced()[headProject]; text != "" {
		t.Fatalf("announced[project] = %q after the section was removed", text)
	}
	if !strings.Contains(sp, "Always run go test ./...") {
		t.Fatal("the frozen head lost its committed project text — it must never rewrite")
	}
}

// A room moved from one project to another hears the second project's
// instructions as the next reminder — the announced baseline carries the
// new text whole, and the frozen prompt keeps citing project A until a
// fold rebuilds the head.
func TestProjectInstructionsFollowAProjectSwitch(t *testing.T) {
	d, projects := projectDeps(t)
	a := projectWith(t, projects, "A-text: answer in Indonesian.")
	b := projectWith(t, projects, "B-text: answer in English.")
	roomInProject(t, d, "room", a)

	sp, conv := turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "A-text: answer in Indonesian.") || strings.Contains(sp, "B-text") {
		t.Fatalf("turn in project A = prompt without A-text:\n%s", sp[max(0, len(sp)-400):])
	}
	requireAnnounced(t, conv, headProject, "A-text: answer in Indonesian.")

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

	sp, conv = turnOn(t, d, t.Context(), "room")
	if !strings.Contains(sp, "A-text: answer in Indonesian.") {
		t.Fatal("the frozen head rewrote its project section on a switch")
	}
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("switch turn reminders = %d, want exactly 1:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], `Head section "project" changed:`) || !strings.Contains(reminders[0], "B-text: answer in English.") {
		t.Fatalf("switch reminder = %q", reminders[0])
	}
	if strings.Contains(reminders[0], "A-text") {
		t.Fatalf("the reminder still carries project A's text: %q", reminders[0])
	}
	requireAnnounced(t, conv, headProject, "B-text: answer in English.")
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
	if sp, _ := turnOn(t, d, ctx, "room"); strings.Contains(sp, "# Project instructions") || strings.Contains(sp, "Ask before you touch production.") {
		t.Fatalf("a confined turn read the project's owner context:\n%s", sp[max(0, len(sp)-400):])
	}

	granted := ownerRules(t)
	ctx = dservice.WithContactAccess(t.Context(), granted)
	if sp, _ := turnOn(t, d, ctx, "room"); !strings.Contains(sp, "Ask before you touch production.") {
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
