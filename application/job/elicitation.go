package job

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// OwnerAnswerTimeout is how long one elicitation waits for the owner
// before resolving itself — one number for every origin, per contract.
const OwnerAnswerTimeout = 15 * time.Minute

// Elicitations holds agents' requests for input waiting on the owner, like
// Approvals: a request lives while the turn that raised it waits. A
// non-blocking ask_owner question also lives here, but its waiter settles
// it onto a per-room inbox the turn drains at its next safe point instead
// of parking the call.
type Elicitations struct {
	mu      sync.Mutex
	pending map[string]*pendingElicitation
	// inbox queues settled non-blocking resolutions per room in settle
	// order; the turn's next hydration boundary drains it.
	inbox   map[string][]elicitationResolution
	timeout time.Duration
}

type pendingElicitation struct {
	convID string
	req    valueobject.Elicitation
	answer chan valueobject.ElicitationAnswer
	// answered is set by the first Answer: the owner and a fusion lead can
	// both answer a sidekick's request, and only the first one counts.
	answered bool
	// done closes when the owning turn ends; nil for a blocking ask, which
	// lives and dies inside its own call. withdrawn marks an offer endTurn
	// pulled: the waiter still settles it — recorded and evented — but as
	// unanswered and never injected.
	done      chan struct{}
	withdrawn bool
}

// elicitationResolution is one settled non-blocking question: the request
// it asked, the action the resolved event carries on the wire, and the
// answer record the injection line and the persisted part read.
type elicitationResolution struct {
	req    valueobject.Elicitation
	wire   string
	answer valueobject.ElicitationAnswer
}

// NewElicitations returns an empty broker that resolves an unanswered
// request at timeout; tests pass a short one.
func NewElicitations(timeout time.Duration) *Elicitations {
	return &Elicitations{pending: map[string]*pendingElicitation{}, inbox: map[string][]elicitationResolution{}, timeout: timeout}
}

// ask parks the request until the owner (or, for a sidekick, its lead)
// answers, the answer deadline passes, or the caller's context ends. The
// wire always sees one action; ResolvedBy records who produced it so a
// machine resolution never reads as the owner's refusal.
func (b *Elicitations) ask(ctx context.Context, convID string, req valueobject.Elicitation, emit event.TurnEventHandler) (valueobject.ElicitationAnswer, error) {
	req = req.WithDeadline(time.Now().Add(b.timeout))
	p := &pendingElicitation{convID: convID, req: req, answer: make(chan valueobject.ElicitationAnswer, 1)}
	b.mu.Lock()
	b.pending[req.ID()] = p
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.pending, req.ID())
		b.mu.Unlock()
	}()
	emit(event.NewElicitationEvent(req))
	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	select {
	case a := <-p.answer:
		if a.ResolvedBy == "" {
			a.ResolvedBy = "owner"
		}
		var content json.RawMessage
		if a.Action == "accept" {
			content = a.Content
		}
		emit(event.NewElicitationResolvedEvent(req, a.Action, a.ResolvedBy, content))
		return a, nil
	case <-timer.C:
		// Nobody answered in time: the request dies as a cancel the
		// transcript reads as expired — not a refusal.
		emit(event.NewElicitationResolvedEvent(req, "expired", "expired", nil))
		return valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "expired"}, nil
	case <-ctx.Done():
		// The turn died under an open request: cancel the agent's call
		// and mark it unanswered — the owner never saw a decision.
		emit(event.NewElicitationResolvedEvent(req, "unanswered", "unanswered", nil))
		return valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "unanswered"}, ctx.Err()
	}
}

// offer parks a non-blocking question: the elicitation event goes out
// immediately and the call returns at once, while one waiter goroutine
// holds the question until the owner answers, the deadline passes, the
// turn's context dies, or endTurn withdraws it. An answer or the deadline
// settling while the room has a turn appends the resolution to that
// room's inbox in settle order; the turn drains it at its next safe
// point, possibly a later turn. record persists the resolution's card —
// it runs outside the broker lock on the waiter's goroutine, so it must
// not touch the room's aggregate, only repository state — and a non-nil
// error withholds the resolved event's publication: nothing publishes
// transcript data the journal never kept.
func (b *Elicitations) offer(ctx context.Context, convID string, req valueobject.Elicitation, emit event.TurnEventHandler, record func(elicitationResolution) error) {
	req = req.WithDeadline(time.Now().Add(b.timeout))
	p := &pendingElicitation{
		convID: convID, req: req,
		answer: make(chan valueobject.ElicitationAnswer, 1),
		done:   make(chan struct{}),
	}
	b.mu.Lock()
	b.pending[req.ID()] = p
	b.mu.Unlock()
	emit(event.NewElicitationEvent(req))
	go b.waitOffer(ctx, convID, p, emit, record)
}

// waitOffer is an offer's single settler: whatever channel wakes it, the
// resolution is decided once under the broker mutex — endTurn's withdrawn
// mark outranks every other outcome, an owner answer outranks nothing but
// still loses to a withdrawal already committed. Owner answers and the
// deadline enqueue for injection; a dead turn context or a withdrawn
// question settles recorded and evented but never injected.
func (b *Elicitations) waitOffer(ctx context.Context, convID string, p *pendingElicitation, emit event.TurnEventHandler, record func(elicitationResolution) error) {
	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	var res elicitationResolution
	inject := false
	select {
	case a := <-p.answer:
		if a.ResolvedBy == "" {
			a.ResolvedBy = "owner"
		}
		var content json.RawMessage
		if a.Action == "accept" {
			content = a.Content
		}
		res = elicitationResolution{
			req:    p.req,
			wire:   a.Action,
			answer: valueobject.ElicitationAnswer{Action: a.Action, Content: content, ResolvedBy: a.ResolvedBy},
		}
		inject = true
	case <-timer.C:
		res = elicitationResolution{
			req:    p.req,
			wire:   "expired",
			answer: valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "expired"},
		}
		inject = true
	case <-ctx.Done():
		res = elicitationResolution{
			req:    p.req,
			wire:   "unanswered",
			answer: valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "unanswered"},
		}
	case <-p.done:
		res = elicitationResolution{
			req:    p.req,
			wire:   "unanswered",
			answer: valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "unanswered"},
		}
	}
	b.mu.Lock()
	if p.withdrawn {
		// endTurn committed first: whatever raced the wake, the question
		// died with its turn — recorded, evented, never injected.
		res = elicitationResolution{
			req:    p.req,
			wire:   "unanswered",
			answer: valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "unanswered"},
		}
		inject = false
	}
	delete(b.pending, p.req.ID())
	if inject {
		b.inbox[convID] = append(b.inbox[convID], res)
	}
	b.mu.Unlock()
	// The card lands before its event may publish: a record failure
	// withholds the resolution — the turn already moved on, so nothing
	// else can honestly report it.
	if record != nil {
		if err := record(res); err != nil {
			return
		}
	}
	var content json.RawMessage
	if res.wire == "accept" {
		content = res.answer.Content
	}
	emit(event.NewElicitationResolvedEvent(res.req, res.wire, res.answer.ResolvedBy, content))
}

// takeResolved drains the room's settled non-blocking resolutions in the
// order they settled — the injection order the next hydration boundary
// folds them in.
func (b *Elicitations) takeResolved(convID string) []elicitationResolution {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.inbox[convID]
	delete(b.inbox, convID)
	return out
}

// endTurn withdraws every still-unanswered non-blocking question the room
// offered: removed from pending so a late Answer hears 404, marked so its
// waiter settles unanswered, and its done channel closed exactly once so
// no waiter leaks. Settled-but-inboxed resolutions are untouched — an
// answer that beat the turn's end rides the next boundary. Blocking asks
// are not this broker's to end; their call owns them.
func (b *Elicitations) endTurn(convID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, p := range b.pending {
		if p.convID != convID || p.done == nil || p.answered || p.withdrawn {
			continue
		}
		p.withdrawn = true
		delete(b.pending, id)
		close(p.done)
	}
}

// Answer resolves a pending request. a.ResolvedBy names who answers ("" is
// the owner). 404 when nothing waits under id in that conversation; 400 for
// an unknown action or content the form refuses; 409 when another answer
// already resolved it — the owner and a fusion lead can race on a
// sidekick's request, and the loser must hear that its answer was not used.
func (b *Elicitations) Answer(convID, id string, a valueobject.ElicitationAnswer) error {
	if !a.Valid() {
		return apperror.New(400, "action must be accept, decline, or cancel", nil)
	}
	if a.Action != "accept" {
		a.Content = nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pending[id]
	if p == nil || p.convID != convID {
		return apperror.NewNotFoundError("elicitation "+id, fmt.Errorf("no pending elicitation %q in %s", id, convID))
	}
	if p.answered {
		return apperror.New(409, "elicitation "+id+" was already answered", nil)
	}
	if a.Action == "accept" {
		if err := p.req.Check(a.Content); err != nil {
			return apperror.New(400, err.Error(), err)
		}
	}
	p.answered = true
	p.answer <- a
	return nil
}

// Pending lists the requests waiting in one conversation, by id.
func (b *Elicitations) Pending(convID string) []valueobject.Elicitation {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []valueobject.Elicitation
	for _, p := range b.pending {
		if p.convID == convID {
			out = append(out, p.req)
		}
	}
	slices.SortFunc(out, func(x, y valueobject.Elicitation) int { return strings.Compare(x.ID(), y.ID()) })
	return out
}
