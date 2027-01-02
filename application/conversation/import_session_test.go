package appconversation

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A session from outside becomes a thread that holds the record and nothing of
// the session itself: going on opens a new session, and deleting the thread
// asks the agent to remove only that one.
func TestImportAgentSessionMakesACopy(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	updated := func(id string) time.Time {
		infos, err := app.deps.Convs.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, info := range infos {
			if info.ID == id {
				return info.UpdatedAt
			}
		}
		t.Fatalf("no thread %s", id)
		return time.Time{}
	}
	if _, err := app.Send(ctx, "c_mine", "", "", "hello", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	mine, err := app.deps.Convs.Load(ctx, "c_mine")
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	at := time.Date(2026, 11, 3, 9, 30, 0, 0, time.UTC)
	rt.kept = dservice.AgentSessionList{Supported: true, Sessions: []dservice.AgentSession{
		{ID: mine.AgentSession(), Title: "a thread of this install"},
		{ID: "outside", Folder: folder, UpdatedAt: at},
		{ID: "gone", Title: "Its folder is gone", Folder: filepath.Join(folder, "missing")},
	}}
	ask, _ := entity.NewMessage(enum.RoleUser, "why does\nthe build fail?")
	answer, _ := entity.NewMessage(enum.RoleAssistant, "A tab is missing.")
	rt.history = []entity.Message{ask, answer}

	view, err := app.AgentSessions(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Supported || view.Own != 1 || len(view.Sessions) != 2 || view.Sessions[0].ID != "outside" ||
		view.Sessions[0].ConversationID != "" || view.Sessions[1].UpdatedAt != nil {
		t.Fatalf("sessions = %+v", view)
	}

	res, err := app.ImportAgentSession(ctx, "fake", "outside")
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "why does the build fail?" || res.MessageCount != 2 {
		t.Fatalf("result = %+v", res)
	}
	conv, err := app.deps.Convs.Load(ctx, res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conv.AgentID() != "fake" || conv.AgentSession() != "" || conv.Workspace() != folder || !updated(res.ID).Equal(at) {
		t.Fatalf("thread: agent %q session %q folder %q updated %s", conv.AgentID(), conv.AgentSession(), conv.Workspace(), updated(res.ID))
	}
	msgs := conv.Messages()
	if len(msgs) != 3 || msgs[0].Event().Title != "Imported from Fake" || msgs[0].UserType().OwnerInput() ||
		!strings.Contains(msgs[0].Content(), "outside") || msgs[2].Author().AgentID != "fake" {
		t.Fatalf("messages = %+v", msgs)
	}
	for i := 1; i < len(msgs); i++ {
		if !msgs[i].CreatedAt().After(msgs[i-1].CreatedAt()) || msgs[i].CreatedAt().After(at) {
			t.Fatalf("message %d is at %s", i, msgs[i].CreatedAt())
		}
	}

	view, err = app.AgentSessions(ctx, "fake")
	if err != nil || view.Sessions[0].ConversationID != res.ID {
		t.Fatalf("after the import: %+v, %v", view, err)
	}
	if _, err := app.ImportAgentSession(ctx, "fake", "outside"); apperror.As(err).Code() != "agent_session_imported" {
		t.Fatalf("a second import answered %v", err)
	}

	if _, err := app.Send(ctx, res.ID, "", "", "fix it", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	prompts := rt.Prompts()
	last := prompts[len(prompts)-1]
	rt.mu.Lock()
	arrived := rt.sessions[len(rt.sessions)-1]
	rt.mu.Unlock()
	if arrived != "" || last.Workspace != folder || len(last.Conversation.Messages()) < 4 {
		t.Fatalf("the first prompt came with session %q, folder %q, %d messages", arrived, last.Workspace, len(last.Conversation.Messages()))
	}
	if err := app.Delete(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	retired := slices.Clone(rt.retired)
	rt.mu.Unlock()
	if slices.Contains(retired, "fake/outside") {
		t.Fatalf("deleting the copy removed the original: %v", retired)
	}

	res, err = app.ImportAgentSession(ctx, "fake", "gone")
	if err != nil {
		t.Fatal(err)
	}
	if conv, err = app.deps.Convs.Load(ctx, res.ID); err != nil || conv.Workspace() != "" || time.Since(updated(res.ID)) > time.Minute {
		t.Fatalf("without a folder and a time: folder %q, updated %s, %v", conv.Workspace(), updated(res.ID), err)
	}
	if _, err := os.Stat(folder); err != nil {
		t.Fatal(err)
	}
}

func TestImportAgentSessionRefusesAnEmptyOne(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	rt.kept = dservice.AgentSessionList{Supported: true, Sessions: []dservice.AgentSession{{ID: "blank"}}}
	if _, err := app.ImportAgentSession(t.Context(), "fake", "blank"); apperror.As(err).Code() != "agent_session_empty" {
		t.Fatalf("err = %v", err)
	}
	if _, err := app.ImportAgentSession(t.Context(), "fake", "another"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("err = %v", err)
	}
}
