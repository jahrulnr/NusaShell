package appcontrol

import (
	"context"
	"sync"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeDeleter stands in for the conversation broker's delete use case and
// records each admission choice.
type fakeDeleter struct {
	mu     sync.Mutex
	calls  []deleteCall
	report appconversation.DeleteReport
	err    error
}

type deleteCall struct {
	convID      string
	requireIdle bool
}

func (f *fakeDeleter) DeleteReport(_ context.Context, convID string, requireIdle bool) (appconversation.DeleteReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, deleteCall{convID: convID, requireIdle: requireIdle})
	return f.report, f.err
}

func (f *fakeDeleter) callLog() []deleteCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]deleteCall(nil), f.calls...)
}

// deleteSetup wires a resident caller (c_boss) beside the usual rooms and a
// recording deleter.
func deleteSetup(t *testing.T) (*App, *fakeRooms, *fakeTurns, *fakeDeleter) {
	t.Helper()
	app, rooms, turns := setup(t)
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_boss",
		Label: "boss",
		Title: "Boss", Marks: valueobject.RoomMarks{Resident: true}})
	rooms.add("c_boss", enum.RoleUser, "resident")
	d := &fakeDeleter{report: appconversation.DeleteReport{
		Messages: 3,
		Files:    appconversation.DeleteFileReport{Uploads: 1, Picks: 2},
	}}
	app.deleter = d
	return app, rooms, turns, d
}

// Only the resident room may delete; every other caller is refused before
// the target is resolved, and the deleter never hears about it. A caller
// that cannot be loaded at all propagates the lookup error instead.
func TestDeleteRequiresResident(t *testing.T) {
	app, _, _, d := deleteSetup(t)
	for _, self := range []string{"c_self", "c_other"} {
		if _, err := app.Delete(t.Context(), self, DeleteInput{Thread: "c_other"}); apperror.As(err).StatusCode() != 403 {
			t.Fatalf("self %q delete = %v, want 403", self, err)
		}
	}
	for _, self := range []string{"", "c_missing"} {
		if _, err := app.Delete(t.Context(), self, DeleteInput{Thread: "c_other"}); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("self %q delete = %v, want the propagated 404", self, err)
		}
	}
	if len(d.callLog()) != 0 {
		t.Fatalf("deleter saw %v calls for refused deletes", d.callLog())
	}
}

// A resident delete answers the settled shape: what was removed, under the
// files caveat — counts of room-scoped artifacts, never a claim about
// owner-scoped uploads.
func TestDeleteResidentSuccess(t *testing.T) {
	app, _, _, d := deleteSetup(t)
	out, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "@crow"})
	if err != nil {
		t.Fatal(err)
	}
	if out["deleted"] != true || out["id"] != "c_other" || out["label"] != "crow" || out["title"] != "Builder" {
		t.Fatalf("out = %+v", out)
	}
	if out["messages"] != 3 {
		t.Fatalf("messages = %v", out["messages"])
	}
	files, ok := out["files"].(map[string]any)
	if !ok || files["uploads"] != 1 || files["picks"] != 2 {
		t.Fatalf("files = %+v", out["files"])
	}
	if _, has := out["interruptedTurn"]; has {
		t.Fatalf("idle delete reported an interrupted turn: %+v", out)
	}
	calls := d.callLog()
	if len(calls) != 1 || calls[0].convID != "c_other" || !calls[0].requireIdle {
		t.Fatalf("deleter calls = %+v, want one idle-admission delete of c_other", calls)
	}
}

// A live transport turn refuses a plain delete; force interrupts it and the
// answer names the turn it cut.
func TestDeleteBusyAndForce(t *testing.T) {
	app, _, turns, d := deleteSetup(t)
	turns.active = map[string][2]string{"c_other": {"t_9", "send"}}

	if _, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "c_other"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("busy delete without force = %v, want 409", err)
	}
	if len(d.callLog()) != 0 {
		t.Fatal("a refused delete reached the deleter")
	}

	out, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "c_other", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	calls := d.callLog()
	if len(calls) != 1 || calls[0].requireIdle {
		t.Fatalf("forced delete must preempt, not require idle: %+v", calls)
	}
	interrupted, ok := out["interruptedTurn"].(map[string]any)
	if !ok || interrupted["id"] != "t_9" || interrupted["kind"] != "send" {
		t.Fatalf("interruptedTurn = %+v", out["interruptedTurn"])
	}
}

// Force on an idle room interrupts nothing, so the answer carries no
// interruptedTurn — the field marks a real cut, not the flag.
func TestDeleteForceOnIdleOmitsInterruptedTurn(t *testing.T) {
	app, _, _, _ := deleteSetup(t)
	out, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "c_other", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, has := out["interruptedTurn"]; has {
		t.Fatalf("idle force reported an interrupted turn: %+v", out)
	}
}

// The resident room is permanent — deleting itself (or any resident) is a
// coded refusal before the deleter runs.
func TestDeleteResidentTargetRefused(t *testing.T) {
	app, _, _, d := deleteSetup(t)
	_, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "c_boss"})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("resident self-delete = %v, want 409", err)
	}
	if len(d.callLog()) != 0 {
		t.Fatal("a refused resident delete reached the deleter")
	}
}

func TestDeleteInputValidation(t *testing.T) {
	app, _, _, d := deleteSetup(t)
	for _, in := range []DeleteInput{{}, {Thread: "   "}, {Thread: longThread()}} {
		if _, err := app.Delete(t.Context(), "c_boss", in); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("Delete(%+v) = %v, want 400", in, err)
		}
	}
	if len(d.callLog()) != 0 {
		t.Fatal("an invalid delete reached the deleter")
	}
}

func longThread() string {
	b := make([]byte, 400)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}

// The worker's idle admission is the atomic backstop: when it refuses with
// busy, the 409 propagates untouched.
func TestDeletePropagatesIdleRefusal(t *testing.T) {
	app, _, _, d := deleteSetup(t)
	d.err = apperror.New(409, "conversation is busy", nil)
	if _, err := app.Delete(t.Context(), "c_boss", DeleteInput{Thread: "c_other"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("idle refusal = %v, want 409", err)
	}
}

// ManagesThreads answers the tool filter's question: unknown or empty
// callers do not manage threads without an error; only a lookup failure
// is one.
func TestManagesThreads(t *testing.T) {
	app, _, _, _ := deleteSetup(t)
	for _, tc := range []struct {
		self string
		want bool
	}{
		{"c_boss", true},
		{"c_self", false},
		{"c_other", false},
		{"c_missing", false},
		{"", false},
	} {
		got, err := app.ManagesThreads(t.Context(), tc.self)
		if err != nil || got != tc.want {
			t.Fatalf("ManagesThreads(%q) = %v, %v; want %v, nil", tc.self, got, err, tc.want)
		}
	}
}
