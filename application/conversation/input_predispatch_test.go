package appconversation

import (
	"context"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// countingProviders counts Load calls per provider id — each replay
// attempt of a doomed input resolves its route once, so the count is
// the attempt count the drain made.
type countingProviders struct {
	drepo.Provider
	mu    sync.Mutex
	loads map[string]int
}

func (p *countingProviders) Load(ctx context.Context, id string) (*aggregate.Provider, error) {
	p.mu.Lock()
	p.loads[id]++
	p.mu.Unlock()
	return p.Provider.Load(ctx, id)
}

func (p *countingProviders) loadCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loads[id]
}

// #311 / ADR-0006 §5 as amended 2026-12-19: a queued owner input whose
// turn fails before dispatch — here a provider id deleted after the
// room was bound — holds failed instead of replaying on every idle.
// The drain offers nothing while the head is held; each owner send
// resumes it for exactly one more attempt; followers keep FIFO.
func TestPreDispatchFailureHoldsHeadAndOwnerSendRetriesOnce(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	providers := &countingProviders{Provider: app.deps.Providers, loads: map[string]int{}}
	app.deps.Providers = providers
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_pred", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	// The doomed acceptance: provider "gone" no longer resolves. The send
	// returns the resolve error; its record must end held, not waiting.
	res, err := app.Send(ctx, "c_pred", "gone", "m1", "doomed words", nil, webSend(), nil)
	if err == nil {
		t.Fatal("a send on a deleted provider succeeded")
	}
	if res.InputID == "" {
		t.Fatal("the failed send committed no acceptance")
	}
	status, reason := inputRecord(t, app, res.InputID)
	if status != enum.InputStatusHeld || reason != enum.InputHoldReasonFailed {
		t.Fatalf("doomed record = %s/%s, want held/failed", status, reason)
	}
	if got := providers.loadCount("gone"); got != 1 {
		t.Fatalf("resolve attempts for the held input = %d, want 1", got)
	}

	// A follower queues behind the held head and never runs ahead of it.
	if _, err := app.Enqueue(ctx, "c_pred", "gw1", "m1", "follower words", nil, appjob.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	var followerID string
	open, err := app.AcceptedInputs(ctx, "c_pred")
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range open {
		if rec.Text() == "follower words" {
			followerID = rec.InputID()
		}
	}
	if followerID == "" {
		t.Fatal("the follower acceptance is not in the open queue")
	}

	// The drain no-loop assertion: offering the head again while it is
	// held must not replay it — no job, no second resolve.
	app.drainIfPending("c_pred")
	if depth := app.QueueDepth("c_pred"); depth != 0 {
		t.Fatalf("drain posted %d jobs under a held head", depth)
	}
	if got := providers.loadCount("gone"); got != 1 {
		t.Fatalf("resolve attempts after a manual drain = %d, want still 1", got)
	}

	// The owner's next send releases the failed hold; the head retries
	// exactly once and holds again — nothing loops.
	ownerRes, err := app.Send(ctx, "c_pred", "gw1", "m1", "owner words", nil, webSend(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ownerRes.Queued {
		t.Fatal("the owner send ran while the held head still blocked the room")
	}
	waitInputState(t, app, res.InputID, enum.InputStatusHeld, enum.InputHoldReasonFailed)
	waitForWithin(t, 10*time.Second, "exactly one retry of the held head", func() bool {
		return providers.loadCount("gone") == 2
	})
	// A hot loop would keep climbing; the count must stay put.
	time.Sleep(300 * time.Millisecond)
	if got := providers.loadCount("gone"); got != 2 {
		t.Fatalf("resolve attempts after the owner send = %d, want exactly 2", got)
	}
	if s, _ := inputRecord(t, app, followerID); s != enum.InputStatusWaiting {
		t.Fatalf("follower record = %s, want still waiting behind the held head", s)
	}
	if rows := userRowsWithText(t, app, "c_pred", "follower words"); len(rows) != 0 {
		t.Fatal("the follower ran ahead of the held head")
	}

	// A second owner send retries the head exactly once more.
	if _, err := app.Send(ctx, "c_pred", "gw1", "m1", "owner again", nil, webSend(), nil); err != nil {
		t.Fatal(err)
	}
	waitForWithin(t, 10*time.Second, "the second owner send's single retry", func() bool {
		return providers.loadCount("gone") == 3
	})
	time.Sleep(300 * time.Millisecond)
	if got := providers.loadCount("gone"); got != 3 {
		t.Fatalf("resolve attempts after two owner sends = %d, want exactly 3", got)
	}
	if s, _ := inputRecord(t, app, followerID); s != enum.InputStatusWaiting {
		t.Fatalf("follower record = %s after the second send, want still waiting", s)
	}
}

// The owner's cancel of a held head is a recall: the record leaves the
// queue and the follower behind it drains normally.
func TestRecallHeldPreDispatchFailureLetsFollowerRun(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_rech", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	doomed, err := app.Send(ctx, "c_rech", "gone", "m1", "doomed words", nil, webSend(), nil)
	if err == nil {
		t.Fatal("a send on a deleted provider succeeded")
	}
	waitInputState(t, app, doomed.InputID, enum.InputStatusHeld, enum.InputHoldReasonFailed)
	follower := acceptRecord(t, app, "c_rech", "follower words", time.Now())

	if err := app.RecallAcceptedInput(ctx, "c_rech", doomed.InputID); err != nil {
		t.Fatal(err)
	}
	if s, _ := inputRecord(t, app, doomed.InputID); s != enum.InputStatusRecalled {
		t.Fatalf("recalled record = %s, want recalled", s)
	}
	waitInputState(t, app, follower, enum.InputStatusPersisted, "")
	if rows := userRowsWithText(t, app, "c_rech", "follower words"); len(rows) != 1 {
		t.Fatalf("follower lines = %d, want the one drained turn", len(rows))
	}
}

// POST /inputs takes the same path as a send: the queued acceptance's
// job fails before its claim and the same guard holds it.
func TestQueueInputPreDispatchFailureHolds(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	providers := &countingProviders{Provider: app.deps.Providers, loads: map[string]int{}}
	app.deps.Providers = providers
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_qinput", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	inputID, err := valueobject.NewID("in", "")
	if err != nil {
		t.Fatal(err)
	}
	position, created, err := app.QueueInput(ctx, "c_qinput", "gone", "m1", "queued words", nil, appjob.SendOptions{}, inputID.String())
	if err != nil {
		t.Fatal(err)
	}
	if !created || position != 1 {
		t.Fatalf("queue input = position %d created %v, want 1 true", position, created)
	}
	waitInputState(t, app, inputID.String(), enum.InputStatusHeld, enum.InputHoldReasonFailed)
	waitForWithin(t, 10*time.Second, "exactly one resolve attempt", func() bool {
		return providers.loadCount("gone") == 1
	})
	time.Sleep(300 * time.Millisecond)
	if got := providers.loadCount("gone"); got != 1 {
		t.Fatalf("resolve attempts = %d, want exactly 1 — the held head never redrains", got)
	}
}
