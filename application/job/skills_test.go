package job

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// workspaceContextText is the extra system tool's fixture output.
const workspaceContextText = `{"root":"/workspace","entries":["go.mod","cmd"]}`

type skillDiscovery struct {
	schema          valueobject.ToolSchema
	text, workspace string
	err             error
	calls           int
}

func (s *skillDiscovery) Schema() valueobject.ToolSchema { return s.schema }
func (s *skillDiscovery) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	s.workspace = dservice.WorkspaceDir(ctx)
	s.calls++
	return dservice.ToolResult{Text: s.text}, s.err
}

func skillsDriver(t *testing.T) (EnvironmentBundle, *skillDiscovery) {
	t.Helper()
	schema, err := valueobject.NewToolSchema("skills", "catalog", nil, true, enum.ToolPermissionGeneral)
	if err != nil {
		t.Fatal(err)
	}
	discovery := &skillDiscovery{schema: schema, text: `{"skills":[{"name":"fixture","description":"Fixture"}]}`}
	return EnvironmentBundle{DefaultRoot: "/workspace", Tools: map[string]dservice.Tool{"skills": discovery}}, discovery
}

// The provider reads the skills catalog inside the committed head from
// the first call — never as an injection record — a catalog change lands
// as one harness reminder, and persistence keeps the head and its
// announced baseline.
func TestRunTurnCarriesSkillsCatalogInTheHead(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("fixture")}
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Skills:      store,
	}
	conv := seedRoom(t, d.Convs, "skills-room", "go")
	driver, _ := skillsDriver(t)
	workspaceSchema, err := valueobject.NewToolSchema("workspace", "workspace", nil, true, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools["workspace"] = &skillDiscovery{schema: workspaceSchema, text: workspaceContextText}
	svc := &skillsSeeingService{t: t}
	for turn := range 3 {
		if turn > 0 {
			// The worker loads the room fresh every turn — the system
			// prompt is not persisted, so each turn re-syncs the head.
			var err error
			conv, err = d.Convs.Load(t.Context(), conv.ID())
			if err != nil {
				t.Fatal(err)
			}
			user, _ := entity.NewMessage(enum.RoleUser, "again")
			conv.Append(user)
			if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), user); err != nil {
				t.Fatal(err)
			}
		}
		if turn == 2 {
			store.catalog.Skills = append(store.catalog.Skills, deltaSkill("late"))
		}
		if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(headSectionReminders(conv)); got != 1 {
		t.Fatalf("catalog change reminders = %d, want exactly 1", got)
	}
	stored, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !stored.HeadCommitted() {
		t.Fatal("the committed head did not persist")
	}
	requireAnnounced(t, stored, headSkills, `"name": "late"`)
}

func TestAgentCanCallSkillsCatalogAfterHydration(t *testing.T) {
	d := Deps{
		Convs:  repoconversation.NewConversationRepository(t.TempDir()),
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "skills-agent-call", "find a skill")
	driver, discovery := skillsDriver(t)
	svc := &skillsCallingService{t: t}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 2 {
		t.Fatalf("provider calls = %d, want tool call followed by answer", svc.calls)
	}
	for _, msg := range conv.Messages() {
		for _, call := range msg.ToolCalls() {
			if call.Name() != "skills" || call.Type() != enum.TooltypeOrigin {
				continue
			}
			if !call.HasOutput() || call.Output() != discovery.text {
				t.Fatalf("agent skills call output = %q", call.Output())
			}
			return
		}
	}
	t.Fatal("agent skills call was not recorded")
}

type skillsCallingService struct {
	t     *testing.T
	calls int
}

func (s *skillsCallingService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	s.calls++
	if s.calls == 1 {
		agentCallable := false
		for _, schema := range conv.Tools() {
			if schema.Name() == "skills" && schema.CallableByAgent() {
				agentCallable = true
				break
			}
		}
		if !agentCallable {
			s.t.Fatal("skills catalog was not offered to the agent")
		}
		message, _ := entity.NewMessage(enum.RoleAssistant, "refreshing the skill catalog")
		call, err := entity.NewToolCall("skills_agent_1", "skills", `{}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		message.AddToolCall(call)
		message.SetFinishReason(enum.FinishReasonToolCalls)
		conv.Append(message)
		return nil
	}
	message, _ := entity.NewMessage(enum.RoleAssistant, "done")
	message.SetFinishReason(enum.FinishReasonStop)
	conv.Append(message)
	return nil
}

type skillsSeeingService struct{ t *testing.T }

func (s *skillsSeeingService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	s.t.Helper()
	if !conv.HeadCommitted() {
		s.t.Fatal("provider called before the head committed")
	}
	if !strings.Contains(conv.SystemPrompt(), `"name": "fixture"`) {
		s.t.Fatal("provider called without the skills catalog in the head")
	}
	if got := recordReminders(conv, "skills"); len(got) != 0 {
		s.t.Fatal("skills catalog still arrives as a context reminder")
	}
	if len(recordReminders(conv, "workspace")) == 0 {
		s.t.Fatal("provider called without the workspace context reminder")
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	conv.Append(m)
	return nil
}

// A fold clears the committed head, but the prompt the turn already
// carries keeps the catalog text — the model never goes blind mid-turn —
// and the next turn recommits silently (covered in head_test.go).
func TestSkillsHeadSurvivesCompaction(t *testing.T) {
	for _, reactive := range []bool{false, true} {
		t.Run(map[bool]string{false: "budget", true: "413"}[reactive], func(t *testing.T) {
			store := &scriptedSkillsStore{catalog: deltaCatalog("fixture")}
			d := Deps{
				SummaryTool: mustSummaryTool(t),
				Convs:       repoconversation.NewConversationRepository(t.TempDir()),
				Config:      config.ConversationConfig{MaxTurnStep: 4, CompactBudgetPct: 100, CompactKeepTail: 1},
				Skills:      store,
			}
			conv := seedRoom(t, d.Convs, "skills-fold", "go")
			driver, _ := skillsDriver(t)
			schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
			driver.Tools["push"] = fatTool{schema: schema}
			model := entity.Model{}
			inner := &foldWatchSvc{}
			if reactive {
				inner.failAt = 2
			} else {
				model.SetContextWindow(entity.DefaultUnknownMaxOutputTokens + 500)
			}
			svc := &skillsFoldService{t: t, inner: inner}
			if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
				t.Fatal(err)
			}
			if conv.Messages()[0].UserType() != enum.LLMUserTypeCompaction {
				t.Fatal("fixture did not compact")
			}
			if conv.HeadCommitted() {
				t.Fatal("the fold kept the committed head — the next turn must recommit")
			}
			if !strings.Contains(conv.SystemPrompt(), `"name": "fixture"`) {
				t.Fatal("the post-fold prompt lost the catalog the committed head carried")
			}
			stored, err := d.Convs.Load(t.Context(), conv.ID())
			if err != nil {
				t.Fatal(err)
			}
			if stored.HeadCommitted() {
				t.Fatal("persisted head state wrong: the fold's uncommitted head was stored")
			}
		})
	}
}

type skillsFoldService struct {
	t     *testing.T
	inner *foldWatchSvc
}

func (s *skillsFoldService) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, model entity.Model, emit event.TurnEventHandler) error {
	if isFoldRequest(conv) {
		return s.inner.Send(ctx, conv, prov, model, emit)
	}
	if !strings.Contains(conv.SystemPrompt(), `"name": "fixture"`) {
		s.t.Fatal("provider cannot see catalog after compaction")
	}
	return s.inner.Send(ctx, conv, prov, model, emit)
}
