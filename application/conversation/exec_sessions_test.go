package appconversation

import (
	"context"
	"errors"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// fakeExecTerms is the TerminalSessions double: canned live rows and a
// scripted stop error.
type fakeExecTerms struct {
	dservice.TerminalSessions
	live      []dservice.LiveExecSession
	stopErr   error
	stopped   []int
	stopRoom  string
	stoppedBy dservice.StopActor
}

func (f *fakeExecTerms) Live(string) []dservice.LiveExecSession { return f.live }
func (f *fakeExecTerms) TerminateAll()                          {}
func (f *fakeExecTerms) TerminateConversation(string)           {}
func (f *fakeExecTerms) Stop(convID string, id int, by dservice.StopActor) error {
	f.stoppedBy = by
	f.stopRoom = convID
	f.stopped = append(f.stopped, id)
	return f.stopErr
}

// The owner surface reads the room's live sessions and stops one by id;
// the room must exist, a gone session is a 404, and a failed kill a 500.
func TestExecSessionsSurface(t *testing.T) {
	ctx := context.Background()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	conv, err := aggregate.NewConversation("c_room")
	if err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	terms := &fakeExecTerms{live: []dservice.LiveExecSession{
		{ID: 42, Label: "control tests", StartedAt: time.Now()},
	}}
	app := &ConversationApp{deps: appjob.Deps{Convs: convs, Terminals: terms}}

	items, err := app.LiveExecSessions(ctx, "c_room")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Label != "control tests" {
		t.Fatalf("live = %+v", items)
	}
	if _, err := app.LiveExecSessions(ctx, "c_ghost"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown room list = %v", err)
	}

	if err := app.StopExecSession(ctx, "c_room", 42); err != nil {
		t.Fatal(err)
	}
	if terms.stoppedBy != dservice.StoppedByUser {
		t.Fatalf("the owner's stop was made in the name of %q", terms.stoppedBy)
	}
	if terms.stopRoom != "c_room" || len(terms.stopped) != 1 || terms.stopped[0] != 42 {
		t.Fatalf("stop reached %s %v", terms.stopRoom, terms.stopped)
	}
	if _, err := app.LiveExecSessions(ctx, "c_ghost"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown room stop = %v", err)
	}

	terms.stopErr = dservice.ErrTerminalSessionGone
	if err := app.StopExecSession(ctx, "c_room", 42); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("gone stop = %v", err)
	}
	terms.stopErr = errors.New("kill refused")
	if err := app.StopExecSession(ctx, "c_room", 42); apperror.As(err).StatusCode() != 500 {
		t.Fatalf("failed kill = %v", err)
	}
}
