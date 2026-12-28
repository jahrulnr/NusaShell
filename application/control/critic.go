package appcontrol

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Critic runs one fusion critic review for the lead room it names — the
// conversation use case. Nil answers that critic reviews are unavailable.
type Critic interface {
	Critique(ctx context.Context, req appconversation.CritiqueRequest) (string, error)
}

// UseCritic wires the use case the critic tool runs its review through.
func (a *App) UseCritic(critic Critic) { a.critic = critic }

// Limits of one critic review.
const (
	// maxCriticCritique bounds the critique text a result carries, in bytes.
	maxCriticCritique = 32000
	// criticTick is how often a parked critic wait re-reads new input and the
	// clock: the review runs on its own goroutine and closes done when it
	// ends, which the wait selects on directly.
	criticTick = 500 * time.Millisecond
)

// criticReviewLimit is how long one review may run before it is cut off as
// failed — a variable so a test can prove the cap without twenty minutes.
var criticReviewLimit = 20 * time.Minute

// criticWait is the wait window and progress rule one critic wait runs with —
// waitWindow, snapshotted when the call starts like the sidekick's. A
// variable so a test can prove a window release without a minute.
var criticWait = waitWindow

// criticNoReview is the refusal of a critic call that names no fusion with a
// critic: a plain thread, a sidekick room, a deleted fusion, or a fusion the
// owner left without one.
const criticNoReview = "this fusion has no critic — the owner adds one in Settings → Fusions"

// CriticInput is the critic tool's input: the checkpoint reviewed and the
// lead's message. A call without a message waits for the review already
// running.
type CriticInput struct {
	Checkpoint string `json:"checkpoint"`
	Message    string `json:"message"`
}

// criticReview is one lead's critic review: the request a joining call must
// repeat, and once finished the answer the next joining call reads instead
// of running a second review. finished, text and err are written by the
// review's goroutine under App.mu and published by closing done.
type criticReview struct {
	key        string
	checkpoint string
	runtime    string
	done       chan struct{}
	cancel     context.CancelFunc
	finished   bool
	text       string
	err        error
}

// FusionHasCritic reports whether a room leads a fusion that has a critic:
// the fusion tool catalog hides the critic tool from every room without one.
// A room outside a fusion, a sidekick room, and a fusion deleted or
// unreadable answer false.
func (a *App) FusionHasCritic(ctx context.Context, self string) (bool, error) {
	if a.fusions == nil || strings.TrimSpace(self) == "" {
		return false, nil
	}
	info, err := a.rooms.Info(ctx, self)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	if info.FusionID == "" || info.SidekickOf != "" {
		return false, nil
	}
	f, err := a.fusions.Get(ctx, info.FusionID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	_, ok := f.Critic()
	return ok, nil
}

// sideRuntime names one fusion side the way results carry it: the agent and
// its reported model, or the provider model and its effort.
func sideRuntime(side valueobject.FusionSide) string {
	b := side.Binding()
	if b.Kind() == enum.RuntimeAgent {
		s := "agent " + b.AgentID()
		if m := b.AgentModel(); m != "" {
			s += " · model " + m
		}
		return s
	}
	s := "model " + b.ProviderID() + "/" + b.ModelID()
	if e := side.Effort(); !e.IsUnset() {
		s += " · effort " + e.String()
	}
	return s
}

// Critic asks the fusion's read-only critic for one review and waits for
// it. A call with a message starts a review at the checkpoint it names; a
// call without one, or repeating the running request, joins the review that
// runs, and an answer that finished while no call waited is read by the
// next call that would have joined it. While the review runs the call waits
// on the fusion's wait window and releases early for new input to the lead,
// both as sidekick does; ending the lead's turn cancels the review.
func (a *App) Critic(ctx context.Context, self string, in CriticInput, keepAlive bool) (result map[string]any, err error) {
	defer func(start time.Time) { a.note(self, "critic", "", start, err) }(time.Now())
	if a.fusions == nil || a.sidekicks == nil {
		return nil, apperror.New(503, "fusions are unavailable in this build", nil)
	}
	info, err := a.rooms.Info(ctx, self)
	if err != nil {
		return nil, err
	}
	var f *aggregate.Fusion
	if info.FusionID != "" && info.SidekickOf == "" {
		f, err = a.fusions.Get(ctx, info.FusionID)
		if err != nil {
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return nil, err
			}
			f = nil
		}
	}
	criticSide, hasCritic := valueobject.FusionSide{}, false
	if f != nil {
		criticSide, hasCritic = f.Critic()
	}
	if !hasCritic {
		return nil, apperror.New(400, criticNoReview, nil)
	}
	checkpoint, message := strings.TrimSpace(in.Checkpoint), strings.TrimSpace(in.Message)
	if message != "" && checkpoint != "plan" && checkpoint != "result" {
		return nil, apperror.New(400, "checkpoint is required with a message: plan or result", nil)
	}

	key := checkpoint + "\x00" + message
	a.mu.Lock()
	rev := a.critics[self]
	switch {
	case rev != nil && !rev.finished:
		// One review per lead: a call without a message, or repeating the
		// request, joins it; another message is refused until it finishes.
		if message == "" || rev.key == key {
			a.mu.Unlock()
			return a.awaitCritic(ctx, self, rev, f, keepAlive)
		}
		a.mu.Unlock()
		return nil, apperror.New(409, fmt.Sprintf("a review of the %s is still running — call critic without a message to wait for it", rev.checkpoint), nil)
	case rev != nil && rev.finished && (message == "" || rev.key == key):
		// The answer a dropped call left behind is read here, once.
		delete(a.critics, self)
		a.mu.Unlock()
		return criticAnswer(rev), nil
	case message == "":
		a.mu.Unlock()
		return nil, apperror.New(400, "there is no review to wait for — send checkpoint and message to start one", nil)
	}
	if a.critic == nil {
		a.mu.Unlock()
		return nil, apperror.New(503, "fusions are unavailable in this build", nil)
	}
	// A new review replaces any finished answer this lead still held: a
	// different message starts over from nothing.
	if a.critics == nil {
		a.critics = map[string]*criticReview{}
	}
	revCtx, cancel := context.WithTimeout(a.ctx, criticReviewLimit)
	rev = &criticReview{key: key, checkpoint: checkpoint, runtime: sideRuntime(criticSide), done: make(chan struct{}), cancel: cancel}
	a.critics[self] = rev
	a.mu.Unlock()
	go a.runCritic(revCtx, cancel, self, rev, criticSide, checkpoint, message)
	return a.awaitCritic(ctx, self, rev, f, keepAlive)
}

// runCritic runs one review on its own context — never the call's, so a
// client that drops the call leaves the review running — and publishes its
// answer for the waiting call or the next one that joins.
func (a *App) runCritic(ctx context.Context, cancel context.CancelFunc, lead string, rev *criticReview, side valueobject.FusionSide, checkpoint, message string) {
	text, err := a.critic.Critique(ctx, appconversation.CritiqueRequest{
		LeadConversationID: lead,
		Side:               side,
		Checkpoint:         checkpoint,
		Message:            message,
	})
	// The cap is the review's own outcome: a review cut off at its deadline
	// failed because it took too long, whatever the use case answered when
	// its context died.
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.New("the review took longer than 20 minutes")
	}
	a.mu.Lock()
	rev.text, rev.err, rev.finished = text, err, true
	a.mu.Unlock()
	cancel()
	close(rev.done)
}

// awaitCritic parks the lead until the review answers, the wait window ends,
// or new input reaches the lead. A call the client drops returns without
// touching the review: the review keeps running, and TurnEnded or the next
// call decides what happens to its answer.
func (a *App) awaitCritic(ctx context.Context, self string, rev *criticReview, f *aggregate.Fusion, keepAlive bool) (map[string]any, error) {
	window, unlimited := criticWait(f, keepAlive)
	start := a.sidekicks.LastArrival(self).Seq
	windowStart := time.Now()
	tick := time.NewTicker(criticTick)
	defer tick.Stop()
	for {
		select {
		case <-rev.done:
			a.mu.Lock()
			if a.critics[self] == rev {
				delete(a.critics, self)
			}
			a.mu.Unlock()
			return criticAnswer(rev), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
		if arrival := a.sidekicks.LastArrival(self); arrival.Seq > start {
			out := criticRunning(rev)
			input, _ := arrivalInput(arrival, start)
			out["released"] = "new_input"
			out["input"] = input
			out["waitedSeconds"] = int(time.Since(windowStart).Seconds())
			out["next"] = "New input from " + arrival.Source + " reached this thread. Handle it, then call critic without a message to keep waiting; the review stops if you end your turn."
			return out, nil
		}
		if elapsed := time.Since(windowStart); !unlimited && elapsed >= window {
			out := criticRunning(rev)
			out["released"] = "wait_window"
			out["waitedSeconds"] = int(elapsed.Seconds())
			out["next"] = "The critic is still working. Call critic without a message to keep waiting; the review stops if you end your turn."
			return out, nil
		}
	}
}

// criticRunning is the snapshot a released wait answers: the review still
// runs, and the lead keeps its checkpoint and runtime.
func criticRunning(rev *criticReview) map[string]any {
	return map[string]any{"status": "running", "checkpoint": rev.checkpoint, "runtime": rev.runtime}
}

// criticAnswer is a finished review's result: completed with the critique, or
// failed with the reason and what the lead does next. A failure is a result,
// not a tool error, so the lead's turn goes on.
func criticAnswer(rev *criticReview) map[string]any {
	if rev.err != nil {
		return map[string]any{
			"status": "failed", "checkpoint": rev.checkpoint, "runtime": rev.runtime,
			"error": rev.err.Error(),
			"next":  "Go on without this review and tell the owner that it did not happen, and why.",
		}
	}
	out := map[string]any{"status": "completed", "checkpoint": rev.checkpoint, "runtime": rev.runtime}
	critique := rev.text
	if cut, cutOff := cutCritique(critique, maxCriticCritique); cutOff {
		critique = cut
		out["critiqueCut"] = true
	}
	out["critique"] = critique
	return out
}

// cutCritique bounds s to n bytes without splitting a UTF-8 rune, and
// reports whether anything was left out.
func cutCritique(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// endCritic forgets a lead's critic review when the lead's turn ends: a
// running one is canceled, and an unread answer is dropped. Nothing of the
// review is stored but the tool result the lead already read.
func (a *App) endCritic(lead string) {
	a.mu.Lock()
	rev := a.critics[lead]
	if rev == nil {
		a.mu.Unlock()
		return
	}
	delete(a.critics, lead)
	finished := rev.finished
	a.mu.Unlock()
	if !finished {
		rev.cancel()
	}
}
