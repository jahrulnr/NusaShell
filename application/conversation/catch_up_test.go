package appconversation

import (
	"context"
	"errors"
	"strings"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// cutThread is an agent thread the previous process died under: one finished
// turn, then a prompt whose reply stops in a call's output.
func cutThread(t *testing.T, app *ConversationApp, id string) {
	t.Helper()
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "", "", "hello", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	ask, _ := entity.NewMessage(enum.RoleUser, "fix the tests")
	if _, err := app.deps.Convs.AppendMessage(ctx, id, ask); err != nil {
		t.Fatal(err)
	}
	test, _ := entity.NewToolCall("t1", "make test", `{"command":"make test"}`, enum.TooltypeDelegated)
	seedOpenReply(t, app, id,
		drepo.ReplyStreamPiece{Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "Let me run them."}},
		drepo.ReplyStreamPiece{Call: &test},
		drepo.ReplyStreamPiece{Part: &entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: "t1"}})
	if err := app.ContinueSweep(ctx); err != nil {
		t.Fatal(err)
	}
}

// keptWork is the agent's own history of that session: it finished the work.
func keptWork(t *testing.T) []entity.Message {
	t.Helper()
	user := func(text string) entity.Message {
		m, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first, _ := entity.NewMessage(enum.RoleAssistant, "found README.md")
	first.SetParts([]entity.MessagePart{{Kind: entity.MessagePartText, Text: "found README.md"}})
	test, _ := entity.NewToolCall("t1", "make test", `{"command":"make test"}`, enum.TooltypeDelegated)
	test.SetStoredOutput("1 failed: TestSum", "")
	edit, _ := entity.NewToolCall("t2", "Edit sum.go", `{"path":"sum.go"}`, enum.TooltypeDelegated)
	edit.SetStoredOutput("ok", "")
	reply, _ := entity.NewMessage(enum.RoleAssistant, "Let me run them.Fixed.")
	_ = reply.AddToolCall(test)
	_ = reply.AddToolCall(edit)
	reply.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "Let me run them."},
		{Kind: entity.MessagePartToolCall, ToolCallID: "t1"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "t2"},
		{Kind: entity.MessagePartText, Text: "Fixed."},
	})
	reply.SetFinishReason(enum.FinishReasonStop)
	return []entity.Message{user("<rules>be kind</rules>\nhello"), first, user("<rules>be kind</rules>\nfix the tests"), reply}
}

// Work an agent did after the server died shows up when the owner opens the
// thread: the cut call gets its result and the rest follows, marked. A second
// look changes nothing.
func TestCatchUpAddsWhatTheAgentDidUnseen(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	cutThread(t, app, "c_cut")
	before, err := app.deps.Convs.Load(ctx, "c_cut")
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reads) != 0 {
		t.Fatalf("the start read a history: %v", rt.reads)
	}
	rt.history = keptWork(t)

	view, err := app.CatchUp(ctx, "c_cut", false)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "added" || view.Messages != 1 || view.Results != 1 || view.SessionID != "sess-c_cut" || view.AgentID != "fake" {
		t.Fatalf("view = %+v", view)
	}
	conv, err := app.deps.Convs.Load(ctx, "c_cut")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != len(before.Messages())+2 {
		t.Fatalf("%d messages became %d", len(before.Messages()), len(msgs))
	}
	for i, m := range before.Messages() {
		if msgs[i].ID() != m.ID() || msgs[i].Content() != m.Content() {
			t.Fatalf("message %d changed", i)
		}
	}
	cut, note, rest := msgs[len(msgs)-3], msgs[len(msgs)-2], msgs[len(msgs)-1]
	if c := cut.ToolCalls()[0]; c.Output() != "1 failed: TestSum" || c.Failed() {
		t.Fatalf("the cut call reads %q, failed %v", c.Output(), c.Failed())
	}
	if note.Event().Source != "catch-up" || note.UserType().OwnerInput() || !strings.Contains(note.Content(), "after NusaShell stopped") {
		t.Fatalf("note = %q, %+v", note.Content(), note.Event())
	}
	if rest.Content() != "Fixed." || len(rest.ToolCalls()) != 1 || rest.ToolCalls()[0].ID() != "t2" || rest.Author().AgentID != "fake" {
		t.Fatalf("the rest = %q, %+v", rest.Content(), rest.ToolCalls())
	}
	if i, ok := conv.Interruption(); !ok || i.Cause != enum.InterruptCauseDied || i.CaughtUp != enum.CatchUpAdded {
		t.Fatalf("interruption = %+v", i)
	}

	// The answer is kept, and asking once more finds what was added.
	if view, err = app.CatchUp(ctx, "c_cut", false); err != nil || view.State != "added" || view.Messages != 0 || len(rt.reads) != 1 {
		t.Fatalf("second look: %+v, %v, reads %v", view, err, rt.reads)
	}
	if view, err = app.CatchUp(ctx, "c_cut", true); err != nil || view.State != "current" || len(rt.reads) != 2 {
		t.Fatalf("asked again: %+v, %v, reads %v", view, err, rt.reads)
	}
	if conv, err = app.deps.Convs.Load(ctx, "c_cut"); err != nil || len(conv.Messages()) != len(msgs) {
		t.Fatalf("looking again added messages: %v", err)
	}
}

// A message sent before anyone opened the thread comes after the missed work.
func TestNextPromptCatchesUpFirst(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	cutThread(t, app, "c_cut")
	rt.history = keptWork(t)
	if _, err := app.Send(ctx, "c_cut", "", "", "and now?", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(ctx, "c_cut")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Event().Source == "" || m.Content() == "Fixed." {
			order = append(order, m.Content())
		}
	}
	if got := strings.Join(order, "|"); got != "hello|fix the tests|Fixed.|and now?" {
		t.Fatalf("order = %s", got)
	}
	// Nothing was cut since, so there is nothing to look for.
	if view, err := app.CatchUp(ctx, "c_cut", true); err != nil || view.State != "" || len(rt.reads) != 1 {
		t.Fatalf("after a finished turn: %+v, %v, reads %v", view, err, rt.reads)
	}
}

// A history that cannot be read or lined up adds nothing, and a failed look
// neither counts as one nor stops the next message.
func TestCatchUpWithoutAUsableHistory(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	cutThread(t, app, "c_cut")
	before, _ := app.deps.Convs.Load(ctx, "c_cut")

	rt.historyErr = errors.New("locked")
	if _, err := app.CatchUp(ctx, "c_cut", false); err == nil {
		t.Fatal("a failed look answered")
	}
	rt.historyErr = nil
	stranger, _ := entity.NewMessage(enum.RoleUser, "something else")
	rt.history = []entity.Message{stranger, keptWork(t)[1]}
	rt.history[1].SetParts([]entity.MessagePart{{Kind: entity.MessagePartText, Text: "unrelated"}})
	if view, err := app.CatchUp(ctx, "c_cut", false); err != nil || view.State != "unmatched" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	rt.historyErr = dservice.ErrAgentHistoryUnsupported
	if view, err := app.CatchUp(ctx, "c_cut", true); err != nil || view.State != "unsupported" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	after, err := app.deps.Convs.Load(ctx, "c_cut")
	if err != nil || len(after.Messages()) != len(before.Messages()) {
		t.Fatalf("messages were added: %v", err)
	}

	cutThread(t, app, "c_other")
	rt.historyErr = errors.New("locked")
	if _, err := app.Send(ctx, "c_other", "", "", "go on", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatalf("the message did not go through: %v", err)
	}
}

// A server that dies in a thread's very first turn still knows the session.
func TestFirstTurnKeepsItsSessionAtOnce(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	var during drepo.ConversationInfo
	rt.beforePrompt = func(ctx context.Context) error {
		var err error
		during, err = app.deps.Convs.Info(ctx, "c_first")
		return err
	}
	if _, err := app.Send(ctx, "c_first", "", "", "hello", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	if during.AgentSession != "sess-c_first" || during.Terminal != "running" {
		t.Fatalf("during the turn: session %q, %s", during.AgentSession, during.Terminal)
	}
}
