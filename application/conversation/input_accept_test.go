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

	appjob "github.com/jahrulnr/nusashell/application/job"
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
// refuses and the queued acceptance must hold — not redrain.
type tightenedContacts struct {
	allow atomic.Bool
}

func (c *tightenedContacts) AuthorizeTurn(context.Context, valueobject.ChatSource) (aggregate.Admission, error) {
	if !c.allow.Load() {
		return aggregate.Admission{Admit: false, Reason: aggregate.RefuseBlocked}, nil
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
