package appconversation

import (
	"context"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appjob "github.com/jahrulnr/nusashell/application/job"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// durableFixtureAt is fixtureAt plus the durable acceptance queue
// (ADR-0006): app.db sits beside the conversation tree, so a second app
// over the same dir is a restart with the queue intact.
func durableFixtureAt(t *testing.T, dir string, handler http.HandlerFunc) (*ConversationApp, *aggregate.Provider, func()) {
	t.Helper()
	app, prov := fixtureAt(t, dir, handler, nil)
	db, err := store.Open(context.Background(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	closeDB := func() { _ = db.Close() }
	t.Cleanup(closeDB)
	WithInputs(repoinputqueue.New(db))(app)
	return app, prov, closeDB
}

// A send's acceptance is committed before its ack: once Send returns, the
// record is persisted and the canonical user line carries the same
// inputId — including for a room the send itself opened, where the job
// commits the record once Save has minted the generation.
func TestSendCommitsAndPersistsAcceptance(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	res, err := app.Send(ctx, "", "gw1", "m1", "hello queue", nil, appjob.SendOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := userRowsWithText(t, app, res.ConversationID, "hello queue")
	if len(rows) != 1 {
		t.Fatalf("user rows = %d, want one", len(rows))
	}
	inputID := rows[0].InputID()
	if inputID == "" {
		t.Fatal("the committed user line carries no inputId")
	}
	rec, err := app.deps.Inputs.Get(ctx, inputID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted {
		t.Fatalf("record status = %s, want persisted", rec.Status())
	}
	if rec.RoomID() != res.ConversationID {
		t.Fatalf("record room = %s, want %s", rec.RoomID(), res.ConversationID)
	}
	// Persisted is terminal: the body is dropped, the payload hash stays
	// for dedupe — ADR-0006 §3 tombstones.
	if rec.Text() != "" || rec.Payload() != "" || rec.PayloadHash() == "" {
		t.Fatalf("persisted record kept body text=%q payload=%q hash=%q", rec.Text(), rec.Payload(), rec.PayloadHash())
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, res.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.RoomGeneration() != gen {
		t.Fatalf("record generation %q, want the room's %q", rec.RoomGeneration(), gen)
	}
}

// An enqueued send's ack is the queue position — honest only because the
// waiting record is already committed. The turn claims and persists it
// when it runs, and the room still writes exactly one line.
func TestEnqueueCommitsWaitingThenPersists(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_q", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	hold := newWedgeJob()
	app.post("c_q", hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	position, err := app.Enqueue(ctx, "c_q", "", "", "queued words", nil, appjob.SendOptions{})
	if err != nil || position == 0 {
		t.Fatalf("enqueue = %d, %v; want it waiting", position, err)
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_q")
	if err != nil {
		t.Fatal(err)
	}
	open, err := app.deps.Inputs.Queue(ctx, "c_q", gen, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Status() != enum.InputStatusWaiting || open[0].Text() != "queued words" {
		t.Fatalf("open inputs = %+v, want one waiting \"queued words\"", open)
	}
	inputID := open[0].InputID()
	close(hold.release)
	// waitIdle can pass in the gap between the worker dequeuing the job
	// and the turn claiming its gate; the record's own status is the
	// honest signal that the turn consumed the acceptance.
	waitForWithin(t, 20*time.Second, "the acceptance persisting", func() bool {
		rec, err := app.deps.Inputs.Get(ctx, inputID)
		return err == nil && rec.Status() == enum.InputStatusPersisted
	})
	if rows := userRowsWithText(t, app, "c_q", "queued words"); len(rows) != 1 || rows[0].InputID() != inputID {
		t.Fatalf("the turn's line = %+v, want one carrying %s", rows, inputID)
	}
}

// A storage failure is a refusal before anything is posted: the room
// keeps its earlier state, no job queues, no record lands — the draft
// never left the caller.
func TestAcceptanceFailureRefusesBeforePost(t *testing.T) {
	app, _, closeDB := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_refuse", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	closeDB() // the acceptance store is gone; every durable write fails
	if _, err := app.Send(ctx, "c_refuse", "gw1", "m1", "never stored", nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("send over a dead store reported success")
	}
	if depth := app.QueueDepth("c_refuse"); depth != 0 {
		t.Fatalf("a refused send queued %d jobs", depth)
	}
	if rows := userRowsWithText(t, app, "c_refuse", "never stored"); len(rows) != 0 {
		t.Fatalf("a refused send wrote %d rows", len(rows))
	}
}

// The waiting record is the restart promise: a second app over the same
// tree sees it, because the queue lives in the store, not the worker.
func TestWaitingRecordSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_surv", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	hold := newWedgeJob()
	app.post("c_surv", hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	if _, err := app.Enqueue(ctx, "c_surv", "", "", "must outlive the process", nil, appjob.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	// The restart: same dir, same app.db — the in-memory queue is gone.
	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	gen, err := restarted.deps.Convs.RoomGeneration(ctx, "c_surv")
	if err != nil {
		t.Fatal(err)
	}
	open, err := restarted.deps.Inputs.Queue(ctx, "c_surv", gen, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Text() != "must outlive the process" || open[0].Status() != enum.InputStatusWaiting {
		t.Fatalf("after reopen the queue = %+v, want the one waiting input", open)
	}
	inputID := open[0].InputID()
	close(hold.release)
	// The process that accepted it still runs the turn: the record it
	// committed is the one that persists.
	waitForWithin(t, 20*time.Second, "the survived acceptance persisting", func() bool {
		rec, err := app.deps.Inputs.Get(ctx, inputID)
		return err == nil && rec.Status() == enum.InputStatusPersisted
	})
}

// tightenedContacts stands in for the contact use case whose grant
// tightened after the acceptance committed: while allow holds the sender
// admits with the owner's rules; once it drops, the turn's re-resolution
// refuses with channel_access — the sender is still a contact, but this room
// is outside what they may use — and the queued acceptance must hold, not
// redrain.
type tightenedContacts struct {
	allow atomic.Bool
}

func (c *tightenedContacts) AuthorizeTurn(context.Context, valueobject.ChatSource) (aggregate.Admission, error) {
	if !c.allow.Load() {
		return aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "this contact cannot use this room", nil)
	}
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	return aggregate.Admission{Admit: true, Reason: aggregate.AdmitContact, Access: p.Rules()}, nil
}

func (c *tightenedContacts) ClaimTurn(context.Context, valueobject.ChatSource, aggregate.Admission) error {
	return nil
}

func (c *tightenedContacts) SpeakerBriefs(context.Context, []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	return map[string]valueobject.SpeakerNote{}, nil
}

// An enqueued channel turn the live policy now refuses holds its own
// acceptance — text kept, FIFO place kept — before the worker can drain
// it again, and no provider is ever called for it.
func TestQueuedChannelTurnHeldOnTighterPolicy(t *testing.T) {
	var calls atomic.Int32
	app, _, _ := durableFixtureAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		okHandler(w, r)
	})
	contacts := &tightenedContacts{}
	contacts.allow.Store(true)
	WithContacts(contacts)(app)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_pol", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	hold := newWedgeJob()
	app.post("c_pol", hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	chat := &valueobject.ChatSource{
		Channel: "telegram",
		Actor: &valueobject.ChannelActor{
			ChatID:     "topic-1",
			Thread:     "7",
			Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "u1"}},
		},
	}
	opts := appjob.SendOptions{
		Chat:   chat,
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"},
	}
	if _, err := app.Enqueue(ctx, "c_pol", "", "", "contact words", nil, opts); err != nil {
		t.Fatal(err)
	}
	// The contact's grant tightened while the acceptance waited.
	contacts.allow.Store(false)
	close(hold.release)
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_pol")
	if err != nil {
		t.Fatal(err)
	}
	var inputID string
	waitForWithin(t, 20*time.Second, "the refused channel turn holding its acceptance", func() bool {
		open, err := app.deps.Inputs.Queue(ctx, "c_pol", gen, time.Now())
		if err != nil {
			return false
		}
		for _, rec := range open {
			if rec.Text() == "contact words" {
				inputID = rec.InputID()
				return rec.Status() == enum.InputStatusHeld && rec.HoldReason() == enum.InputHoldReasonFailed
			}
		}
		return false
	})
	if inputID == "" {
		t.Fatal("the channel acceptance vanished instead of holding")
	}
	rec, err := app.deps.Inputs.Get(ctx, inputID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Text() != "contact words" {
		t.Fatalf("held record lost its text: %q", rec.Text())
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("provider calls = %d, want only the seed's — the refused turn never dispatched", got)
	}
	// The held head blocks the room's FIFO: the worker does not drain it
	// again, and no second attempt reaches the provider.
	time.Sleep(300 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("provider calls after settle = %d, want 1", got)
	}
}

// refusedSenderContacts admits everybody with the owner's rules except the
// Telegram user "u1" while off holds: the contact use case's own refusal of a
// sender turned Off, blocked, or removed after the acceptance committed.
type refusedSenderContacts struct {
	tightenedContacts
	off atomic.Bool
}

func (c *refusedSenderContacts) AuthorizeTurn(_ context.Context, source valueobject.ChatSource) (aggregate.Admission, error) {
	if c.off.Load() && source.Actor.Identities[0].ExternalID == "u1" {
		return aggregate.Admission{}, apperror.NewCoded(403, appcontact.CodeSenderRefused, "channel contact is no longer admitted", nil)
	}
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	return aggregate.Admission{Admit: true, Reason: aggregate.AdmitContact, Access: p.Rules()}, nil
}

// refusedSenderRoom is an idle group room with one answered seed turn, whose
// fixture counts every model call.
func refusedSenderRoom(t *testing.T, convID string) (*ConversationApp, *refusedSenderContacts, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	app, _, _ := durableFixtureAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		okHandler(w, r)
	})
	contacts := &refusedSenderContacts{}
	WithContacts(contacts)(app)
	web := appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
	if _, err := app.Send(t.Context(), convID, "gw1", "m1", "seed", nil, web, nil); err != nil {
		t.Fatal(err)
	}
	return app, contacts, calls
}

// enqueueFrom queues one group message from a Telegram user and answers its
// acceptance's id.
func enqueueFrom(t *testing.T, app *ConversationApp, convID, user string) string {
	t.Helper()
	opts := appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"},
		Chat: &valueobject.ChatSource{Channel: "telegram", Actor: &valueobject.ChannelActor{
			ChatID: "g", Group: true, Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: user}},
		}},
	}
	return enqueueInput(t, app, convID, "words from "+user, opts)
}

func enqueueInput(t *testing.T, app *ConversationApp, convID, text string, opts appjob.SendOptions) string {
	t.Helper()
	ctx := t.Context()
	if _, err := app.Enqueue(ctx, convID, "", "", text, nil, opts); err != nil {
		t.Fatal(err)
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	open, err := app.deps.Inputs.Queue(ctx, convID, gen, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range open {
		if rec.Text() == text {
			return rec.InputID()
		}
	}
	t.Fatalf("%q is not in the queue: %+v", text, open)
	return ""
}

// A sender turned Off while their message waited leaves the queue, and the
// next person's message runs with no owner action: a group is never stuck
// behind somebody the owner turned away.
func TestRefusedSenderLeavesTheQueueAndTheNextRuns(t *testing.T) {
	app, contacts, calls := refusedSenderRoom(t, "c_ref")
	release := holdRoom(t, app, "c_ref")
	first, second := enqueueFrom(t, app, "c_ref", "u1"), enqueueFrom(t, app, "c_ref", "u2")
	contacts.off.Store(true)
	release()
	waitInputState(t, app, second, enum.InputStatusPersisted, "")
	waitInputState(t, app, first, enum.InputStatusRecalled, "")
	waitIdle(t, app, "c_ref")
	if got := calls.Load(); got != 2 {
		t.Fatalf("model calls = %d, want the seed's and u2's", got)
	}
	if rows := userRowsWithText(t, app, "c_ref", "words from u1"); len(rows) != 0 {
		t.Fatalf("the refused message reached the history: %+v", rows)
	}
	if rows := userRowsWithText(t, app, "c_ref", "words from u2"); len(rows) != 1 {
		t.Fatalf("u2's lines = %d, want 1", len(rows))
	}
}

// The refusal is not the room's failure: nothing is stored that would hold
// the rest, so the owner's own queued message runs behind it.
func TestRefusedSenderDoesNotHoldTheOwnersMessage(t *testing.T) {
	app, contacts, calls := refusedSenderRoom(t, "c_own")
	release := holdRoom(t, app, "c_own")
	refused := enqueueFrom(t, app, "c_own", "u1")
	contacts.off.Store(true)
	owner := enqueueInput(t, app, "c_own", "owner words", appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}})
	release()
	waitInputState(t, app, owner, enum.InputStatusPersisted, "")
	waitInputState(t, app, refused, enum.InputStatusRecalled, "")
	waitIdle(t, app, "c_own")
	if got := calls.Load(); got != 2 {
		t.Fatalf("model calls = %d, want the seed's and the owner's", got)
	}
}

// Turning the sender On again answers what they write next, never the
// message that was refused; the refusal leaves no failure on the room.
func TestRefusedMessageStaysGoneWhenTheSenderIsOnAgain(t *testing.T) {
	app, contacts, calls := refusedSenderRoom(t, "c_back")
	release := holdRoom(t, app, "c_back")
	refused := enqueueFrom(t, app, "c_back", "u1")
	contacts.off.Store(true)
	release()
	waitInputState(t, app, refused, enum.InputStatusRecalled, "")
	waitIdle(t, app, "c_back")
	conv, err := app.deps.Convs.Load(t.Context(), "c_back")
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := conv.Failure(); ok {
		t.Fatalf("the refusal left a failure on the room: %+v", f)
	}
	contacts.off.Store(false)
	release = holdRoom(t, app, "c_back")
	next := enqueueInput(t, app, "c_back", "owner words", appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}})
	release()
	waitInputState(t, app, next, enum.InputStatusPersisted, "")
	waitIdle(t, app, "c_back")
	if got := recordStatus(t, app, refused); got != enum.InputStatusRecalled {
		t.Fatalf("the refused message is %s after the sender came back", got)
	}
	if rows := userRowsWithText(t, app, "c_back", "words from u1"); len(rows) != 0 {
		t.Fatalf("the refused message came back: %+v", rows)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("model calls = %d, want the seed's and the owner's", got)
	}
}
