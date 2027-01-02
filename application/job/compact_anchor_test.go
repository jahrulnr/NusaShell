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
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	toolplan "github.com/jahrulnr/nusashell/infrastructure/service/tool/plan"
)

// anchorSvc answers the fold's scratch dialogue with a plain-text
// checkpoint; these tests only ever aim it at the fold.
type anchorSvc struct{}

func (anchorSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	m, _ := entity.NewMessage(enum.RoleAssistant, "CHECKPOINT-TEXT")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

func anchorDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{CompactKeepTail: 2},
	}
}

func anchorProvModel(t *testing.T) (*aggregate.Provider, entity.Model) {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	return &prov, model
}

func anchorAppend(t *testing.T, d Deps, conv *aggregate.Conversation, m entity.Message) {
	t.Helper()
	conv.Append(m)
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), m); err != nil {
		t.Fatal(err)
	}
}

func anchorMsg(t *testing.T, role enum.Role, text string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(role, text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// planCallMsg is an assistant message carrying one update_plan tool call.
func planCallMsg(t *testing.T, id string, calls ...entity.ToolCall) entity.Message {
	t.Helper()
	m := anchorMsg(t, enum.RoleAssistant, "planning")
	for _, tc := range calls {
		if err := m.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func planCall(t *testing.T, id, input string) entity.ToolCall {
	t.Helper()
	tc, err := entity.NewToolCall(id, toolplan.ToolName, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

// A fold anchors the requests the room was given — verbatim, inside
// <request> tags — and the newest parseable update_plan while it has an
// open step. The newest call wins; an unparseable one loses to an older
// valid call, inside one message and across messages alike.
func TestCompactAnchorCarriesRequestsAndPlan(t *testing.T) {
	d := anchorDeps(t)
	conv := seedRoom(t, d.Convs, "room", "owner request ALPHA")
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply one"))
	anchorAppend(t, d, conv, planCallMsg(t, "p0",
		planCall(t, "p0a", `{"steps":[{"step":"finished long ago","status":"completed"}]}`)))
	// The newest-position call on this message is unparseable: the walk
	// reads calls last-to-first, skips it, and lands on the valid one.
	anchorAppend(t, d, conv, planCallMsg(t, "p1",
		planCall(t, "p1a", `{"steps":[{"step":"research","status":"completed"},{"step":"implement","status":"in_progress"}]}`),
		planCall(t, "p1b", `{"steps":`)))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "follow-up request BETA"))
	anchorAppend(t, d, conv, planCallMsg(t, "p2", planCall(t, "p2a", `{"steps":`)))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply two"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "latest request GAMMA"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply three"))

	prov, model := anchorProvModel(t)
	if err := d.compact(t.Context(), conv.ID(), conv, EnvironmentBundle{}, prov, model, anchorSvc{}, 2, nil); err != nil {
		t.Fatal(err)
	}

	head := conv.Messages()[0]
	if head.UserType() != enum.LLMUserTypeCompaction {
		t.Fatalf("head userType = %q, want compaction", head.UserType())
	}
	anchor := head.CheckpointAnchor()
	if !anchor.Set() {
		t.Fatal("the checkpoint carries no anchor")
	}
	// GAMMA is still live tail — only sealed requests anchor.
	if len(anchor.Requests) != 2 || anchor.Requests[0] != "owner request ALPHA" || anchor.Requests[1] != "follow-up request BETA" {
		t.Fatalf("Requests = %q", anchor.Requests)
	}
	if len(anchor.Plan) != 2 || anchor.Plan[0].Step != "research" || anchor.Plan[0].Status != "completed" ||
		anchor.Plan[1].Step != "implement" || anchor.Plan[1].Status != "in_progress" {
		t.Fatalf("Plan = %+v, want the p1 plan", anchor.Plan)
	}
	content := head.Content()
	for _, want := range []string{
		"[REQUESTS]",
		"<request>\nowner request ALPHA\n</request>",
		"<request>\nfollow-up request BETA\n</request>",
		"[PLAN]",
		"1. [completed] research",
		"2. [in_progress] implement",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("checkpoint content lacks %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "GAMMA") || strings.Contains(content, "finished long ago") {
		t.Fatalf("checkpoint content leaked tail or older plan:\n%s", content)
	}
	// The anchor persisted with the checkpoint, not only in memory.
	stored, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	got := stored.Messages()[0].CheckpointAnchor()
	if len(got.Requests) != 2 || got.Requests[0] != "owner request ALPHA" || len(got.Plan) != 2 {
		t.Fatalf("stored anchor = %+v", got)
	}
}

// Fold twice: the second checkpoint still opens with the room's first
// request — carried by the first checkpoint's anchor record after the
// original line sealed — and renders it verbatim again.
func TestCompactSecondFoldKeepsFirstRequest(t *testing.T) {
	d := anchorDeps(t)
	conv := seedRoom(t, d.Convs, "room", "FIRST-REQUEST-ALPHA")
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply one"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "SECOND-REQUEST-BETA"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply two"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "THIRD-REQUEST-GAMMA"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply three"))

	prov, model := anchorProvModel(t)
	if err := d.compact(t.Context(), conv.ID(), conv, EnvironmentBundle{}, prov, model, anchorSvc{}, 2, nil); err != nil {
		t.Fatal(err)
	}
	first := conv.Messages()[0].CheckpointAnchor()
	if len(first.Requests) != 2 || first.Requests[0] != "FIRST-REQUEST-ALPHA" || first.Requests[1] != "SECOND-REQUEST-BETA" {
		t.Fatalf("first fold anchor = %+v", first)
	}

	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "FOURTH-REQUEST-DELTA"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply four"))
	if err := d.compact(t.Context(), conv.ID(), conv, EnvironmentBundle{}, prov, model, anchorSvc{}, 2, nil); err != nil {
		t.Fatal(err)
	}
	head := conv.Messages()[0]
	anchor := head.CheckpointAnchor()
	want := []string{"FIRST-REQUEST-ALPHA", "SECOND-REQUEST-BETA", "THIRD-REQUEST-GAMMA"}
	if len(anchor.Requests) != len(want) {
		t.Fatalf("second fold Requests = %q, want %q", anchor.Requests, want)
	}
	for i := range want {
		if anchor.Requests[i] != want[i] {
			t.Fatalf("second fold Requests = %q, want %q", anchor.Requests, want)
		}
	}
	if !strings.Contains(head.Content(), "<request>\nFIRST-REQUEST-ALPHA\n</request>") {
		t.Fatalf("second checkpoint lost the first request verbatim:\n%s", head.Content())
	}
}

// A fold whose sealed history holds no request and no plan writes the
// checkpoint exactly as before the anchor existed: the placeholder
// renders empty and no record is stored.
func TestCompactEmptyAnchorMatchesOldRendering(t *testing.T) {
	d := anchorDeps(t)
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := []entity.Message{
		anchorMsg(t, enum.RoleAssistant, "work one"),
		func() entity.Message {
			m := anchorMsg(t, enum.RoleUser, "a system note")
			m.SetUserType(enum.LLMUserTypeSystem)
			return m
		}(),
		anchorMsg(t, enum.RoleAssistant, "work two"),
	}
	for _, m := range msgs {
		conv.Append(m)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), m); err != nil {
			t.Fatal(err)
		}
	}

	prov, model := anchorProvModel(t)
	if err := d.compact(t.Context(), conv.ID(), conv, EnvironmentBundle{}, prov, model, anchorSvc{}, 1, nil); err != nil {
		t.Fatal(err)
	}
	head := conv.Messages()[0]
	want := strings.NewReplacer("{{checkpoint_anchor}}", "", "{{compacted_summaries}}", "CHECKPOINT-TEXT").
		Replace(prompt.UserPrompt("compacted-continue"))
	if head.Content() != want {
		t.Fatalf("empty-anchor checkpoint differs from the old rendering:\n got %q\nwant %q", head.Content(), want)
	}
	if head.CheckpointAnchor().Set() {
		t.Fatalf("empty anchor stored %+v", head.CheckpointAnchor())
	}
}

// Under a scoped contact fold the messages the contact message filter
// hides stay out of the anchor: the reminder's sentinel never reaches the
// requests or the content, and its update_plan call — hidden with the
// message — is never seen by the plan lookup.
func TestCompactAnchorOmitsContactHiddenMessages(t *testing.T) {
	d := anchorDeps(t)
	conv := seedRoom(t, d.Convs, "room", "VISIBLE-REQUEST-ONE")
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply one"))
	reminder, err := entity.NewUserMessage(valueobject.UserInput{
		Text: entity.ReminderText("HIDDEN-REMINDER-SENTINEL"),
	})
	if err != nil {
		t.Fatal(err)
	}
	reminder.SetUserType(enum.LLMUserTypeHarness)
	if err := reminder.AddToolCall(planCall(t, "hidden_plan", `{"steps":[{"step":"hidden plan step","status":"in_progress"}]}`)); err != nil {
		t.Fatal(err)
	}
	anchorAppend(t, d, conv, reminder)
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply two"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleUser, "VISIBLE-REQUEST-TWO"))
	anchorAppend(t, d, conv, anchorMsg(t, enum.RoleAssistant, "reply three"))

	prov, model := anchorProvModel(t)
	ctx := dservice.WithContactAccess(t.Context(), valueobject.AccessRules{})
	if err := d.compact(ctx, conv.ID(), conv, EnvironmentBundle{}, prov, model, anchorSvc{}, 2, nil); err != nil {
		t.Fatal(err)
	}
	head := conv.Messages()[0]
	anchor := head.CheckpointAnchor()
	if len(anchor.Requests) != 1 || anchor.Requests[0] != "VISIBLE-REQUEST-ONE" {
		t.Fatalf("Requests = %q, want only the visible sealed request", anchor.Requests)
	}
	if len(anchor.Plan) != 0 {
		t.Fatalf("Plan = %+v, want none — the hidden call must not be seen", anchor.Plan)
	}
	content := head.Content()
	for _, banned := range []string{"HIDDEN-REMINDER-SENTINEL", "hidden plan step"} {
		if strings.Contains(content, banned) {
			t.Fatalf("checkpoint content leaked %q:\n%s", banned, content)
		}
	}
	if !strings.Contains(content, "<request>\nVISIBLE-REQUEST-ONE\n</request>") {
		t.Fatalf("checkpoint content lost the visible request:\n%s", content)
	}
}
