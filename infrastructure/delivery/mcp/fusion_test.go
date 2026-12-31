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
// an answered request refuses a second answer, and a resolved request
// leaves the pending set.
func (r *fusionDispatchRooms) AnswerElicitation(convID, id string, a valueobject.ElicitationAnswer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !a.Valid() {
		return apperror.New(400, "invalid elicitation answer action", nil)
	}
	if a.Action != "accept" {
		a.Content = nil
	}
	if r.answers[id].Action != "" {
		return apperror.New(409, "elicitation "+id+" was already answered", nil)
	}
	qs := r.questions[convID]
	for i, q := range qs {
		if q.ID() != id {
			continue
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

type fusionDispatchSidekicks struct {
	side   drepo.ConversationInfo
	critic drepo.ConversationInfo
}

func (s fusionDispatchSidekicks) SideRoom(_ context.Context, _ string, role enum.RoomRole) (drepo.ConversationInfo, bool, error) {
	switch role {
	case enum.RoomSidekick:
		return s.side, true, nil
	case enum.RoomCritic:
		return s.critic, s.critic.ID != "", nil
	}
	return drepo.ConversationInfo{}, false, nil
}
func (s fusionDispatchSidekicks) LastArrival(string) valueobject.InputArrival {
	return valueobject.InputArrival{}
}
func (s fusionDispatchSidekicks) LastQueuedArrival(string) valueobject.InputArrival {
	return valueobject.InputArrival{}
}
func (s fusionDispatchSidekicks) FusionSteering(string) *appjob.SteeringInput { return nil }
func (s fusionDispatchSidekicks) Clear(context.Context, string) error         { return nil }
func (s fusionDispatchSidekicks) RoomBusy(string) bool                        { return false }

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
			"c_side":  {ID: "c_side", Title: "sidekick", Marks: valueobject.RoomMarks{SidekickOf: "c_self"}},
			"c_plain": {ID: "c_plain", Title: "plain"}},
		questions: map[string][]valueobject.Elicitation{},
		answers:   map[string]valueobject.ElicitationAnswer{},
	}
	if withCritic {
		rooms.infos["c_critic"] = drepo.ConversationInfo{ID: "c_critic", Title: "critic", Marks: valueobject.RoomMarks{CriticOf: "c_self"}}
	}
	app := appcontrol.New(t.Context(), rooms,
		fusionDispatchTurns{busy: map[string]bool{"c_side": true, "c_critic": true}},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	sidekicks := fusionDispatchSidekicks{side: rooms.infos["c_side"]}
	if withCritic {
		sidekicks.critic = rooms.infos["c_critic"]
	}
	app.UseFusions(fusionDispatchFusions{f: f}, sidekicks)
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

// #547: critic_answer is sidekick_answer's schema exactly — the same
// optional-at-schema id the handler requires, the same action enum, the
// same content object — so one answer contract serves both roles.
func TestCriticAnswerSchemaIsSidekickAnswerSchema(t *testing.T) {
	tools := map[string]mcp.Tool{}
	for _, tool := range Fusion(nil).Tools {
		tools[tool.Name] = tool
	}
	sidekick, ok := tools[dservice.ToolSidekickAnswer]
	if !ok {
		t.Fatal("no sidekick_answer tool")
	}
	critic, ok := tools[dservice.ToolCriticAnswer]
	if !ok {
		t.Fatal("no critic_answer tool")
	}
	if string(critic.InputSchema) != string(sidekick.InputSchema) {
		t.Fatalf("critic_answer schema = %s, want sidekick_answer's %s", critic.InputSchema, sidekick.InputSchema)
	}
	var s struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(critic.InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Required, []string{"action"}) {
		t.Fatalf("critic_answer required = %v, want [action] — id reaches the handler", s.Required)
	}
}

// #547 end to end through the registered tool path: critic_wait releases
// the critic's open question naming critic_answer, critic_answer records
// the lead's accept, a second answer is the broker's 409, and an id that
// names no question — a permission's — is the handler's 404.
func TestCriticAnswerDispatchesThroughTheCatalog(t *testing.T) {
	_, rooms, cat, _ := fusionDispatchFixtureCritic(t, true)
	ctx := t.Context()

	q, err := valueobject.NewQuestionElicitation("eli_c1", "Which store?",
		enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{
			fusionQuestionOption(t, "pg", "Postgres"),
			fusionQuestionOption(t, "lite", "SQLite"),
		}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	rooms.questions["c_critic"] = []valueobject.Elicitation{q}

	res, err := cat.Call(ctx, "c_self", dservice.ToolCriticWait, nil)
	if err != nil {
		t.Fatalf("critic_wait = %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Text()), &out); err != nil {
		t.Fatalf("wait result is not JSON: %v\n%s", err, res.Text())
	}
	if out["released"] != "waiting_on_question" {
		t.Fatalf("wait = %v, want waiting_on_question", out)
	}
	view, _ := out["question"].(map[string]any)
	if view["id"] != "eli_c1" {
		t.Fatalf("released question = %v", view)
	}
	if next, _ := out["next"].(string); !strings.Contains(next, dservice.ToolCriticAnswer) {
		t.Fatalf("next = %q, want it to name %s", next, dservice.ToolCriticAnswer)
	}

	// An id that names no open question is the handler's refusal — a
	// permission's id lands here, and permissions stay the owner's.
	if _, err := cat.Call(ctx, "c_self", dservice.ToolCriticAnswer,
		json.RawMessage(`{"action":"accept","id":"apr_1","content":{"selected":["pg"]}}`)); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("permission id answer = %v, want 404", err)
	}

	res, err = cat.Call(ctx, "c_self", dservice.ToolCriticAnswer,
		json.RawMessage(`{"action":"accept","id":"eli_c1","content":{"selected":["pg"]}}`))
	if err != nil {
		t.Fatalf("critic_answer = %v", err)
	}
	var answered map[string]any
	if err := json.Unmarshal([]byte(res.Text()), &answered); err != nil {
		t.Fatalf("answer result is not JSON: %v\n%s", err, res.Text())
	}
	if answered["answered"] != true || answered["action"] != "accept" {
		t.Fatalf("answer result = %v", answered)
	}
	critic, _ := answered["critic"].(map[string]any)
	if critic["id"] != "c_critic" {
		t.Fatalf("answer's critic thread = %v, want the critic room c_critic", answered["critic"])
	}
	rooms.mu.Lock()
	got := rooms.answers["eli_c1"]
	rooms.mu.Unlock()
	if got.ResolvedBy != "lead" || got.Action != "accept" {
		t.Fatalf("recorded answer = %+v, want the lead's accept", got)
	}

	// The owner answered first wins: the lead's second answer is 409.
	if _, err := cat.Call(ctx, "c_self", dservice.ToolCriticAnswer,
		json.RawMessage(`{"action":"decline","id":"eli_c1"}`)); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second answer = %v, want 409", err)
	}
}

// The critic tools' declarations are the settled text: the description
// blocks, the checkpoint enum plan/result, the required checkpoint and
// message, and wait as an optional boolean — so a call missing either
// reaches the use case's 400, not the schema's.
func TestFusionCatalogCriticToolDeclaration(t *testing.T) {
	cat := Fusion(nil)
	var tool, waitTool *mcp.Tool
	for i := range cat.Tools {
		switch cat.Tools[i].Name {
		case dservice.ToolCritic:
			tool = &cat.Tools[i]
		case dservice.ToolCriticWait:
			waitTool = &cat.Tools[i]
		}
	}
	if tool == nil || waitTool == nil {
		t.Fatal("the fusion catalog offers no critic tools")
	}
	want := "Ask your critic, an independent reviewer, for one review and wait for it. The critic works in a thread of its own, on the same machine and folders as you. It never sees this conversation, so the message must stand alone: the goal, the acceptance criteria, and the plan (checkpoint plan), or what changed, why, and the test output (checkpoint result). Returns status completed with the critique, or failed or stopped: then go on without the review and tell the owner that it did not happen, and why. The wait ends early with status \"running\" when new input reaches you, when the critic needs the owner's permission or asks a question, or when a configured wait window ends. The review goes on: if this result carries question, answer it with critic_answer before waiting again; if a completion only names a question ID, call critic_wait to receive the question. Otherwise call critic_wait to wait again. With wait false the call returns status \"running\" as soon as the request is delivered, so you can do other work or end your turn; the room gets a completion when the review ends. Do not poll. The critic takes one review at a time: a call while it works is refused. Collect a review before you ask for the next one, because the next request may remove it."
	if tool.Description != want {
		t.Fatalf("critic description = %q", tool.Description)
	}
	wantWait := "Wait for the review your critic is working on, after a critic call that returned status \"running\" or had wait false. Returns the same answer as critic, and ends early for the same reasons. When a completion only names a question ID, call this to receive the question. If a result already carries question, answer it before waiting again. When the critic is idle it returns the last review. It is refused when no review was ever asked for."
	if waitTool.Description != wantWait {
		t.Fatalf("critic_wait description = %q", waitTool.Description)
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
	if !slices.Equal(s.Required, []string{"checkpoint", "message"}) {
		t.Fatalf("critic schema required = %v, want checkpoint and message", s.Required)
	}
	cp, ok := s.Properties["checkpoint"]
	if !ok || cp.Type != "string" || !slices.Equal(cp.Enum, []string{"plan", "result"}) ||
		cp.Description != "What is reviewed: the plan before the work starts, or the finished change" {
		t.Fatalf("checkpoint property = %+v", cp)
	}
	msg, ok := s.Properties["message"]
	if !ok || msg.Type != "string" || msg.Description != "What to review, complete on its own" {
		t.Fatalf("message property = %+v", msg)
	}
	wait, ok := s.Properties["wait"]
	if !ok || wait.Type != "boolean" || !strings.Contains(wait.Description, "Default true") {
		t.Fatalf("wait property = %+v", wait)
	}
	var ws struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(waitTool.InputSchema, &ws); err != nil {
		t.Fatal(err)
	}
	if len(ws.Properties) != 0 {
		t.Fatalf("critic_wait properties = %v, want none", ws.Properties)
	}
	sch, err := valueobject.NewToolSchema(tool.Name, tool.Description, tool.InputSchema, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.ValidateArguments(json.RawMessage(`{"checkpoint":"plan","message":"review the plan"}`)); err != nil {
		t.Fatalf("ValidateArguments = %v, want nil", err)
	}
	if err := sch.ValidateArguments(json.RawMessage(`{"checkpoint":"bogus","message":"x"}`)); err == nil {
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
		for _, gone := range []string{dservice.ToolCritic, dservice.ToolCriticWait, dservice.ToolCriticAnswer} {
			if slices.Contains(names(listed), gone) {
				t.Fatalf("room %s with no critic was offered %s: %v", room, gone, names(listed))
			}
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
	for _, want := range []string{dservice.ToolCritic, dservice.ToolCriticWait, dservice.ToolCriticAnswer} {
		if !slices.Contains(names(listed), want) {
			t.Fatalf("a lead with a critic was not offered %s: %v", want, names(listed))
		}
	}
	plain, err := cat.FilterTools(ctx, "c_plain", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{dservice.ToolCritic, dservice.ToolCriticWait, dservice.ToolCriticAnswer} {
		if slices.Contains(names(plain), gone) {
			t.Fatalf("a plain room was offered %s: %v", gone, names(plain))
		}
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
