package appchannel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// turnFact is the channel fact the running call's turn would report
// progress under: its chat source and the room's default routing.
func turnFact(r *fakeRunner) valueobject.ChannelTurnFact {
	return valueobject.ChannelTurnFact{Source: *r.calls[len(r.calls)-1].chat, Routing: valueobject.DefaultRouting()}
}

// waitProgressSent blocks until the room's progress worker landed one
// send.
func waitProgressSent(t *testing.T, a *App, convID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.mu.Lock()
		st := a.progress[convID]
		sent := st != nil && st.last != ""
		a.mu.Unlock()
		if sent {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the progress update was never sent")
		}
		time.Sleep(time.Millisecond)
	}
}

// progressDone blocks until the room's progress worker has left: its done
// channel closing is the only sign it is gone.
func progressDone(t *testing.T, a *App, convID string) {
	t.Helper()
	a.mu.Lock()
	st := a.progress[convID]
	a.mu.Unlock()
	if st == nil {
		t.Fatal("the room has no progress state")
	}
	select {
	case <-st.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the progress worker did not leave")
	}
}

// With the channel's replies rule on final — the default — a progress
// update the turn reported mid-answer is dropped: the chat gets only the
// reply the turn closed with.
func TestChannelProgressFinalSettingSendsOnlyTheReply(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() { app.Progress(convID, turnFact(runner), "one") }
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q", got, want)
	}
}

// With replies on progress the chat gets what the assistant said before
// it went on working, then the final reply — in that order.
func TestChannelProgressSettingSendsUpdatesThenReply(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() { app.Progress(convID, turnFact(runner), "one") }
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: one", "42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q", got, want)
	}
}

// Every update is a message of its own, however quickly they follow each
// other, and the reply is still last.
func TestChannelProgressSendsEachStretchAlone(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() {
		app.Progress(convID, turnFact(runner), "one")
		app.Progress(convID, turnFact(runner), "two")
		app.Progress(convID, turnFact(runner), "three")
	}
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: one", "42: two", "42: three", "42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q", got, want)
	}
}

// An update reaches the chat while the turn is still running, not at its end.
func TestChannelProgressArrivesWhileTheTurnRuns(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() {
		app.Progress(convID, turnFact(runner), "one")
		waitProgressSent(t, app, convID)
		if got, want := ch.take(), []string{"42: one"}; !equalStrings(got, want) {
			t.Errorf("sent during the turn = %q, want %q", got, want)
		}
	}
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent after the turn = %q, want %q", got, want)
	}
}

// A chat unlinked while its turn runs gets no further update — and no
// reply either, since the reply's own link check fails the same way. The
// first update lands before the unlink; the second comes after it, so its
// send re-reads the link and drops.
func TestChannelProgressUnlinkedChatGetsNoUpdate(t *testing.T) {
	app, ch, runner, _, repo := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()
	chat, _ := valueobject.NewChatRef("telegram", "42", "")

	runner.during = func() {
		app.Progress(convID, turnFact(runner), "sent")
		waitProgressSent(t, app, convID)
		if err := repo.Delete(ctx, chat); err != nil {
			t.Errorf("unlink: %v", err)
		}
		app.Progress(convID, turnFact(runner), "one")
	}
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: sent"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want only the update that beat the unlink", got)
	}
}

// A sender whose admission no longer resolves mid-turn gets no further
// update; the reply itself still goes — text delivery re-checks access,
// not admission.
func TestChannelProgressRefusedSenderGetsNoUpdate(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() {
		app.Progress(convID, turnFact(runner), "one")
		waitProgressSent(t, app, convID)
		app.contacts.(*fakeContacts).refuse = true
		app.Progress(convID, turnFact(runner), "two")
	}
	app.process(ctx, msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: one", "42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q", got, want)
	}
}

func TestProgressDropsTokenOnlyStretch(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()
	f := turnFact(runner)
	app.Progress(convID, f, "working")
	waitProgressSent(t, app, convID)
	app.Progress(convID, f, valueobject.NoReply)
	if got := ch.take(); len(got) != 1 || got[0] != "42: working" {
		t.Fatalf("sent %q, want only the earlier stretch", got)
	}
}

// A turn the room's queue drains delivers through TurnFinished: its
// progress still lands before the reply it carried.
func TestChannelProgressQueueDrainedTurn(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyTrusted)
	app.Progress(convID, valueobject.ChannelTurnFact{Source: src, Routing: valueobject.DefaultRouting()}, "one")
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}, false, nil,
		valueobject.TurnFact{Channel: &valueobject.ChannelTurnFact{
			Source: src, Access: p.Rules(), Routing: valueobject.DefaultRouting(), ReplyID: "m1", ReplyText: "the reply",
		}})
	if got, want := ch.take(), []string{"42: one", "42: the reply"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q", got, want)
	}
}

// When the last update already is the reply verbatim, the origin chat is
// not sent it twice — a mirrored chat still gets it.
func TestChannelProgressReplyMatchingLastUpdate(t *testing.T) {
	app, ch, runner, rooms, repo := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	linkChat(t, repo, "43", convID)
	rooms.mu.Lock()
	info := rooms.infos[convID]
	info.Routing = &valueobject.Routing{ReplyToOrigin: true, MirrorFinal: true, NotifyApprovals: false}
	rooms.infos[convID] = info
	rooms.mu.Unlock()

	// The reply to "same" is "reply to same" — reported as progress first.
	runner.during = func() {
		app.Progress(convID, turnFact(runner), "reply to same")
		waitProgressSent(t, app, convID)
	}
	app.process(ctx, msg("42", "2", "same"))
	got := ch.take()
	count := func(want string) int {
		n := 0
		for _, s := range got {
			if s == want {
				n++
			}
		}
		return n
	}
	if count("42: reply to same") != 1 || count("43: reply to same") != 1 || len(got) != 2 {
		t.Fatalf("sent = %q, want one progress to 42 and one reply to the mirror 43", got)
	}
}

// The app's context ending — shutdown — retires the room's progress
// worker for good: updates reported after that queue nowhere, a later
// Progress starts no second worker (which would close done twice), and
// finishProgress still returns at once.
func TestChannelProgressWorkerLeavesOnAppShutdown(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	actx, cancel := context.WithCancel(context.Background())
	app.Start(actx)
	t.Cleanup(app.Stop)

	app.process(context.Background(), msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.during = func() {
		app.Progress(convID, turnFact(runner), "one")
		waitProgressSent(t, app, convID)
		cancel()
		progressDone(t, app, convID)
		app.Progress(convID, turnFact(runner), "two")
		app.Progress(convID, turnFact(runner), "three")
		done := make(chan struct{})
		go func() {
			app.finishProgress(convID)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("finishProgress hung after the worker left")
		}
	}
	app.process(context.Background(), msg("42", "2", "again"))
	if got, want := ch.take(), []string{"42: one", "42: reply to again"}; !equalStrings(got, want) {
		t.Fatalf("sent = %q, want %q — updates queued after the worker left are never sent", got, want)
	}
}

// A turn that fails still sends the progress it was holding, then the
// error line — the update never outlives its turn's end.
func TestChannelProgressFailedTurnSendsUpdatesThenError(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	app.contacts.(*fakeContacts).replies = enum.ChannelRepliesProgress
	ctx := context.Background()
	app.process(ctx, msg("42", "1", "hello"))
	convID := runner.calls[0].convID
	ch.take()

	runner.fail = errors.New("boom")
	runner.during = func() {
		app.Progress(convID, turnFact(runner), "one")
		waitProgressSent(t, app, convID)
		app.Progress(convID, turnFact(runner), "two")
	}
	done := make(chan struct{})
	go func() {
		app.process(ctx, msg("42", "2", "again"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the failed turn's end did not come")
	}
	got := ch.take()
	if len(got) != 3 || got[0] != "42: one" || got[1] != "42: two" {
		t.Fatalf("sent = %q, want the two updates first", got)
	}
	if want := "42: That did not go through:"; len(got[2]) < len(want) || got[2][:len(want)] != want {
		t.Fatalf("last sent = %q, want the error line", got[2])
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
