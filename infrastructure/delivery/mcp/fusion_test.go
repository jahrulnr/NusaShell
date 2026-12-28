package deliverymcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
)

// The sidekick tool takes wait as an optional boolean: only the brief is
// required, and wait false is described as the way to return early.
func TestSidekickToolTakesAnOptionalWait(t *testing.T) {
	for _, tool := range Fusion(nil).Tools {
		if tool.Name != "sidekick" {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Type        string `json:"type"`
				Description string `json:"description"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		wait, ok := s.Properties["wait"]
		if !ok || wait.Type != "boolean" || !strings.Contains(wait.Description, "Default true") {
			t.Fatalf("wait property = %+v", wait)
		}
		if len(s.Required) != 1 || s.Required[0] != "message" {
			t.Fatalf("required = %v, want only message", s.Required)
		}
		if !strings.Contains(tool.Description, "With wait false") {
			t.Fatalf("the description does not name wait false")
		}
		return
	}
	t.Fatal("no sidekick tool")
}

// sidekickAnswerTool is the registered sidekick_answer declaration — the
// schema a provider pipeline validates calls against and the MCP server
// dispatches.
func sidekickAnswerTool(t *testing.T) mcp.Tool {
	t.Helper()
	for _, tool := range Fusion(nil).Tools {
		if tool.Name == dservice.ToolSidekickAnswer {
			return tool
		}
	}
	t.Fatal("no sidekick_answer tool")
	return mcp.Tool{}
}

// #339: id is semantically required but deliberately absent from the
// schema's required list, so a call that omits it passes validation and
// reaches SidekickAnswer — which rejects it and re-arms the question for
// the next wait. action stays schema-required, and the id property keeps
// its type and its "Required" description.
func TestSidekickAnswerSchemaLeavesIDOutOfRequired(t *testing.T) {
	tool := sidekickAnswerTool(t)
	var s struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Required) != 1 || s.Required[0] != "action" {
		t.Fatalf("required = %v, want exactly [action] — id must reach the handler", s.Required)
	}
	var idProp struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(s.Properties["id"], &idProp); err != nil {
		t.Fatal(err)
	}
	if idProp.Type != "string" || !strings.Contains(idProp.Description, "Required") {
		t.Fatalf("id property = type %q description %q — it must stay a required-by-contract string", idProp.Type, idProp.Description)
	}
	var actionProp struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(s.Properties["action"], &actionProp); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actionProp.Enum, []string{"accept", "decline", "cancel"}) {
		t.Fatalf("action enum = %v", actionProp.Enum)
	}
	// The schema object the provider pipeline validates calls against —
	// built the same way toolmcp.Tools builds it from the catalog entry.
	sch, err := valueobject.NewToolSchema(tool.Name, tool.Description, tool.InputSchema, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args string
		ok   bool
	}{
		{`{"action":"accept"}`, true}, // missing id passes — it must reach SidekickAnswer
		{`{"action":"accept","id":"eli_1","content":{"selected":["a"]}}`, true},
		{`{"action":"decline","id":"eli_1"}`, true},
		{`{"id":"eli_1"}`, false},                  // action stays schema-required
		{`{}`, false},                              // nothing at all still fails
		{`{"action":"bogus","id":"eli_1"}`, false}, // the enum still binds
		{`{"action":"accept","id":7}`, false},      // id stays a string when present
	} {
		err := sch.ValidateArguments(json.RawMessage(tc.args))
		if tc.ok && err != nil {
			t.Fatalf("ValidateArguments(%s) = %v, want nil", tc.args, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("ValidateArguments(%s) = nil, want a schema error", tc.args)
		}
	}
}

// fusionDispatchRooms is the Rooms port slice the fusion wait/answer path
// reads: room projections, pending requests for input, and their answers.
type fusionDispatchRooms struct {
	mu        sync.Mutex
	infos     map[string]drepo.ConversationInfo
	questions map[string][]valueobject.Elicitation
	answers   map[string]valueobject.ElicitationAnswer
}

func (r *fusionDispatchRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]drepo.ConversationInfo, 0, len(r.infos))
	for _, i := range r.infos {
		out = append(out, i)
	}
	return out, nil
}

func (r *fusionDispatchRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i, ok := r.infos[id]; ok {
		return i, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}

func (r *fusionDispatchRooms) History(context.Context, string, int, int) ([]entity.Message, error) {
	return nil, nil
}

func (r *fusionDispatchRooms) PendingApprovals(string) []valueobject.ApprovalRequest { return nil }

func (r *fusionDispatchRooms) PendingElicitations(convID string) []valueobject.Elicitation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]valueobject.Elicitation(nil), r.questions[convID]...)
}

func (r *fusionDispatchRooms) LiveActivity(string) []appjob.LiveToolCall { return nil }

// AnswerElicitation mirrors the contract the lead relies on: the request
// must be open, the action valid, accept content must satisfy the question,
// and a resolved request leaves the pending set.
func (r *fusionDispatchRooms) AnswerElicitation(convID, id string, a valueobject.ElicitationAnswer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	qs := r.questions[convID]
	for i, q := range qs {
		if q.ID() != id {
			continue
		}
		if !a.Valid() {
			return apperror.New(400, "invalid elicitation answer action", nil)
		}
		if a.Action == "accept" {
			if err := q.Check(a.Content); err != nil {
				return apperror.New(400, err.Error(), err)
			}
		}
		r.questions[convID] = append(qs[:i], qs[i+1:]...)
		r.answers[id] = a
		return nil
	}
	return apperror.NewNotFoundError("elicitation "+id, nil)
}

func (r *fusionDispatchRooms) Annotate(context.Context, string, appconversation.Annotation) (bool, error) {
	return false, nil
}
func (r *fusionDispatchRooms) Environment(context.Context, string) (enum.Environment, error) {
	return enum.EnvironmentLocal, nil
}
func (r *fusionDispatchRooms) OpenFile(context.Context, appconversation.Place, string) (io.ReadCloser, fs.FileInfo, string, error) {
	return nil, nil, "", fs.ErrNotExist
}
func (r *fusionDispatchRooms) Workspace(context.Context, string) (string, error) { return "", nil }
func (r *fusionDispatchRooms) Workers(context.Context, string) ([]drepo.ConversationInfo, error) {
	return nil, nil
}
func (r *fusionDispatchRooms) Continuing(string) bool { return false }
func (r *fusionDispatchRooms) ContinuationOwed(drepo.ConversationInfo) bool {
	return false
}

type fusionDispatchTurns struct{ busy map[string]bool }

func (t fusionDispatchTurns) Run(context.Context, string, string, string, string, []valueobject.Attachment, appjob.SendOptions, event.TurnEventHandler) (string, appconversation.SendResult, error) {
	return "", appconversation.SendResult{}, errors.New("unused")
}
func (t fusionDispatchTurns) Cancel(string) bool                       { return false }
func (t fusionDispatchTurns) Busy(convID string) bool                  { return t.busy[convID] }
func (t fusionDispatchTurns) ActiveTurn(string) (string, string, bool) { return "", "", false }
func (t fusionDispatchTurns) LastFinishedTurn(string) valueobject.TurnFact {
	return valueobject.TurnFact{}
}

type fusionDispatchFusions struct {
	drepo.Fusion
	f *aggregate.Fusion
}

func (f fusionDispatchFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	if f.f == nil || f.f.ID() != id {
		return nil, apperror.NewNotFoundError("fusion "+id, nil)
	}
	return f.f, nil
}

type fusionDispatchSidekicks struct{ side drepo.ConversationInfo }

func (s fusionDispatchSidekicks) Sidekick(context.Context, string) (drepo.ConversationInfo, bool, error) {
	return s.side, true, nil
}
func (s fusionDispatchSidekicks) LastArrival(string) valueobject.InputArrival {
	return valueobject.InputArrival{}
}

// fusionDispatchFixture wires a lead room and its sidekick room with one
// open native question, the way a fusion mid-wait looks to the tools.
func fusionDispatchFixture(t *testing.T) (*appcontrol.App, *fusionDispatchRooms, Catalog) {
	t.Helper()
	app, rooms, cat, _ := fusionDispatchFixtureCritic(t, false)
	return app, rooms, cat
}

// fusionDispatchFixtureCritic is fusionDispatchFixture returning the fusion
// aggregate too, so a test can give it a critic.
func fusionDispatchFixtureCritic(t *testing.T, withCritic bool) (*appcontrol.App, *fusionDispatchRooms, Catalog, *aggregate.Fusion) {
	t.Helper()
	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leadRuntime, err := valueobject.NewHarnessBinding("prov", "m1")
	if err != nil {
		t.Fatal(err)
	}
	lead, err := valueobject.NewFusionSide(leadRuntime, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	sideRuntime, err := valueobject.NewAgentBinding("codex", "gpt-x")
	if err != nil {
		t.Fatal(err)
	}
	side, err := valueobject.NewFusionSide(sideRuntime, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(lead, side); err != nil {
		t.Fatal(err)
	}
	if withCritic {
		criticRuntime, err := valueobject.NewHarnessBinding("prov", "m2")
		if err != nil {
			t.Fatal(err)
		}
		critic, err := valueobject.NewFusionSide(criticRuntime, "high", nil)
		if err != nil {
			t.Fatal(err)
		}
		f.SetCritic(critic)
	}
	rooms := &fusionDispatchRooms{
		infos: map[string]drepo.ConversationInfo{
			"c_self":  {ID: "c_self", FusionID: f.ID(), Title: "lead"},
			"c_side":  {ID: "c_side", SidekickOf: "c_self", Title: "sidekick"},
			"c_plain": {ID: "c_plain", Title: "plain"},
		},
		questions: map[string][]valueobject.Elicitation{},
		answers:   map[string]valueobject.ElicitationAnswer{},
	}
	app := appcontrol.New(t.Context(), rooms,
		fusionDispatchTurns{busy: map[string]bool{"c_side": true}},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseFusions(fusionDispatchFusions{f: f}, fusionDispatchSidekicks{side: rooms.infos["c_side"]})
	return app, rooms, Fusion(app), f
}

func fusionQuestionOption(t *testing.T, id, label string) valueobject.ElicitationOption {
	t.Helper()
	o, err := valueobject.NewElicitationOption(id, label, "")
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// #339 end to end through the registered tool path: a wait releases the
// open question, a sidekick_answer missing id passes the declared schema
// (the API pipeline's gate) yet fails in the handler — and the next wait
// releases the same question again. A well-formed answer then resolves it
// for good.
func TestSidekickAnswerMissingIDFailsAndTheNextWaitRetells(t *testing.T) {
	_, rooms, cat := fusionDispatchFixture(t)
	ctx := t.Context()

	q, err := valueobject.NewQuestionElicitation("eli_q1", "Pick a database.",
		enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{
			fusionQuestionOption(t, "pg", "Postgres"),
			fusionQuestionOption(t, "lite", "SQLite"),
		}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	rooms.questions["c_side"] = []valueobject.Elicitation{q}

	waitFor := func(ctx context.Context) map[string]any {
		t.Helper()
		res, err := cat.Call(ctx, "c_self", "sidekick_wait", nil)
		if err != nil {
			t.Fatalf("wait = %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Text()), &out); err != nil {
			t.Fatalf("wait result is not JSON: %v\n%s", err, res.Text())
		}
		return out
	}
	releasedID := func(out map[string]any) string {
		t.Helper()
		question, _ := out["question"].(map[string]any)
		id, _ := question["id"].(string)
		return id
	}

	out := waitFor(ctx)
	if out["released"] != "waiting_on_question" || releasedID(out) != "eli_q1" {
		t.Fatalf("first release = %v, want the open question", out)
	}

	// The API pipeline's gate is the registered schema itself: the
	// missing-id call must pass it so the handler — not the validator —
	// owns the rejection and the re-tell.
	tool := sidekickAnswerTool(t)
	sch, err := valueobject.NewToolSchema(tool.Name, tool.Description, tool.InputSchema, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.ValidateArguments(json.RawMessage(`{"action":"accept"}`)); err != nil {
		t.Fatalf("schema refused the missing-id call the handler must see: %v", err)
	}

	// Dispatch through the real tool wrapper and MCP protocol — the same
	// Execute a provider room's turn runs once validation passed.
	pool := toolmcp.NewPool()
	t.Cleanup(pool.Close)
	tools, err := toolmcp.Tools(ctx, toolmcp.Server{
		Name: FusionServer,
		Connect: func(ctx context.Context, convID string) (*mcp.Client, error) {
			return mcp.Local(ctx, cat.Server(convID), "test", "1")
		},
	}, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	var answer dservice.Tool
	for _, tool := range tools {
		if tool.Schema().Name() == dservice.ToolSidekickAnswer {
			answer = tool
		}
	}
	if answer == nil {
		t.Fatal("sidekick_answer is not registered")
	}
	execCtx := dservice.WithConversationID(ctx, "c_self")

	call, err := entity.NewToolCall("call_1", dservice.ToolSidekickAnswer, `{"action":"accept"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := answer.Execute(execCtx, call, nil); err == nil || !strings.Contains(err.Error(), "id is required") {
		t.Fatalf("missing-id answer = %v, want the handler's id-required failure", err)
	}

	out = waitFor(ctx)
	if out["released"] != "waiting_on_question" || releasedID(out) != "eli_q1" {
		t.Fatalf("re-release after the missing id = %v, want the same question again", out)
	}

	call, err = entity.NewToolCall("call_2", dservice.ToolSidekickAnswer,
		`{"action":"accept","id":"eli_q1","content":{"selected":["pg"]}}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := answer.Execute(execCtx, call, nil)
	if err != nil {
		t.Fatalf("valid answer = %v", err)
	}
	var accepted map[string]any
	if err := json.Unmarshal([]byte(res.Text), &accepted); err != nil {
		t.Fatalf("answer result is not JSON: %v\n%s", err, res.Text)
	}
	if accepted["answered"] != true {
		t.Fatalf("answer result = %v", accepted)
	}
	rooms.mu.Lock()
	got := rooms.answers["eli_q1"]
	rooms.mu.Unlock()
	if got.ResolvedBy != "lead" || got.Action != "accept" {
		t.Fatalf("recorded answer = %+v, want the lead's accept", got)
	}

	// The answered question is closed: a later wait must not release it
	// again — it keeps waiting instead.
	short, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if _, err := cat.Call(short, "c_self", "sidekick_wait", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait after the answer = %v, want it to keep waiting", err)
	}
}

// The critic tool's declaration is the settled text: the description block,
// the checkpoint enum plan/result, the message string, and no required list
// — so a call without a message reaches the use case's wait path.
func TestFusionCatalogCriticToolDeclaration(t *testing.T) {
	cat := Fusion(nil)
	var tool *mcp.Tool
	for i := range cat.Tools {
		if cat.Tools[i].Name == dservice.ToolCritic {
			tool = &cat.Tools[i]
		}
	}
	if tool == nil {
		t.Fatal("the fusion catalog offers no critic tool")
	}
	want := "Ask your critic, a read-only reviewer, for one review and wait for it. It sees only this message and the files it opens, never the conversation, and it starts from nothing each time. Send the goal, the acceptance criteria, and the plan (checkpoint plan) or the diff and test output (checkpoint result); for a long diff give the absolute path of a file that holds it, because the critic cannot run commands. Returns status completed with the critique, or failed with the reason: then go on without the review and tell the owner it did not happen. Status running means new input or the wait window released the call while the critic still works: call critic without a message to keep waiting. One review runs at a time, and it stops when your turn ends."
	if tool.Description != want {
		t.Fatalf("critic description = %q", tool.Description)
	}
	var s struct {
		Properties map[string]struct {
			Type        string   `json:"type"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Required) != 0 {
		t.Fatalf("critic schema required = %v, want none", s.Required)
	}
	cp, ok := s.Properties["checkpoint"]
	if !ok || cp.Type != "string" || !slices.Equal(cp.Enum, []string{"plan", "result"}) ||
		cp.Description != "What is reviewed: the plan before the work starts, or the finished change. Required with message." {
		t.Fatalf("checkpoint property = %+v", cp)
	}
	msg, ok := s.Properties["message"]
	if !ok || msg.Type != "string" ||
		msg.Description != "What to review, complete on its own. Leave it out to wait for the review that is already running." {
		t.Fatalf("message property = %+v", msg)
	}
	sch, err := valueobject.NewToolSchema(tool.Name, tool.Description, tool.InputSchema, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{}`, `{"checkpoint":"plan","message":"review the plan"}`, `{"message":"x"}`} {
		if err := sch.ValidateArguments(json.RawMessage(args)); err != nil {
			t.Fatalf("ValidateArguments(%s) = %v, want nil", args, err)
		}
	}
	if err := sch.ValidateArguments(json.RawMessage(`{"checkpoint":"bogus"}`)); err == nil {
		t.Fatal("checkpoint outside plan/result passed validation")
	}
}

// The fusion catalog's relay list hides the critic tool from every room whose
// fusion has no critic — a lead without one, a sidekick room, a plain room —
// and offers it to a lead whose fusion has one.
func TestFusionFilterHidesCriticWithoutACritic(t *testing.T) {
	names := func(tools []mcp.Tool) []string {
		var out []string
		for _, t := range tools {
			out = append(out, t.Name)
		}
		return out
	}
	_, _, cat, f := fusionDispatchFixtureCritic(t, false)
	ctx := t.Context()
	for _, room := range []string{"c_self", "c_side", "c_plain"} {
		listed, err := cat.FilterTools(ctx, room, cat.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(names(listed), dservice.ToolCritic) {
			t.Fatalf("room %s with no critic was offered the critic tool: %v", room, names(listed))
		}
		for _, keep := range []string{dservice.ToolSidekick, dservice.ToolSidekickWait, dservice.ToolSidekickStop, dservice.ToolSidekickAnswer} {
			if !slices.Contains(names(listed), keep) {
				t.Fatalf("room %s lost %s: %v", room, keep, names(listed))
			}
		}
	}

	b, _ := valueobject.NewHarnessBinding("prov", "m2")
	critic, err := valueobject.NewFusionSide(b, "high", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SetCritic(critic)
	listed, err := cat.FilterTools(ctx, "c_self", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names(listed), dservice.ToolCritic) {
		t.Fatalf("a lead with a critic was not offered the critic tool: %v", names(listed))
	}
	plain, err := cat.FilterTools(ctx, "c_plain", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(names(plain), dservice.ToolCritic) {
		t.Fatalf("a plain room was offered the critic tool: %v", names(plain))
	}
}

// The fusion server's launch environment names the critic tool set only when
// the fusion has one, so adding or removing the critic changes the launched
// server's environment and reopens the agent's session with the new list.
func TestLaunchToolsetEnvNamesTheCriticSet(t *testing.T) {
	l := Launch{Exec: "/bin/nusashell", URL: "http://127.0.0.1:1", Grants: NewGrants()}
	plain := l.ServerWithToolset("c1", FusionServer, "")
	if v, ok := plain.Env[EnvToolset]; ok {
		t.Fatalf("a fusion without a critic named toolset %q", v)
	}
	with := l.ServerWithToolset("c1", FusionServer, ToolsetCritic)
	if with.Env[EnvToolset] != "critic" {
		t.Fatalf("toolset env = %q, want critic", with.Env[EnvToolset])
	}
	if with.Env[EnvURL] != l.URL || with.Env[EnvToken] == "" {
		t.Fatalf("toolset launch lost the relay env: %v", with.Env)
	}
}
