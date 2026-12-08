package job

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func mustElicitation(t *testing.T) valueobject.Elicitation {
	t.Helper()
	e, err := valueobject.NewElicitation("eli_1", "form", "Pick one",
		json.RawMessage(`{"type":"object","properties":{"env":{"type":"string","enum":["dev","prod"]}},"required":["env"]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// resolvedEvents collects the delta of every elicitation_resolved event.
func resolvedEvents() (event.TurnEventHandler, *[]string) {
	var deltas []string
	return func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			deltas = append(deltas, ev.Delta())
		}
	}, &deltas
}

// The owner's answer passes through with the owner recorded as its source.
func TestElicitationAskOwnerAnswer(t *testing.T) {
	b := NewElicitations(time.Minute)
	emit, deltas := resolvedEvents()
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, err := b.ask(t.Context(), "c1", mustElicitation(t), emit)
		if err != nil {
			t.Errorf("ask: %v", err)
		}
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err != nil {
		t.Fatal(err)
	}
	a := <-done
	if a.Action != "accept" || a.ResolvedBy != "owner" {
		t.Fatalf("answer = %+v, want accept/owner", a)
	}
	if len(*deltas) != 1 || (*deltas)[0] != "accept" {
		t.Fatalf("resolved events = %v", *deltas)
	}
}

// The resolved event carries the accepted answer's content — the live
// card and the transcript show what was chosen — while a machine
// resolution carries none.
func TestElicitationResolvedCarriesAnswerContent(t *testing.T) {
	b := NewElicitations(time.Minute)
	var contents []string
	emit := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			contents = append(contents, string(ev.ElicitationAnswer()))
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.ask(t.Context(), "c1", mustElicitation(t), emit)
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err != nil {
		t.Fatal(err)
	}
	<-done
	if len(contents) != 1 || contents[0] != `{"env":"dev"}` {
		t.Fatalf("resolved contents = %v, want the accepted content", contents)
	}

	// A decline resolves without content even if one were smuggled past
	// the answer path.
	b2 := NewElicitations(20 * time.Millisecond)
	contents = nil
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		_, _ = b2.ask(t.Context(), "c1", mustElicitation(t), emit)
	}()
	<-done2
	if len(contents) != 1 || contents[0] != "" {
		t.Fatalf("expired resolved contents = %v, want none", contents)
	}
}

// The answer deadline resolves the request itself: the agent gets cancel,
// the transcript reads expired, and nobody answered.
func TestElicitationDeadlineExpiresAsCancel(t *testing.T) {
	b := NewElicitations(20 * time.Millisecond)
	emit, deltas := resolvedEvents()
	a, err := b.ask(t.Context(), "c1", mustElicitation(t), emit)
	if err != nil {
		t.Fatalf("an expiry is not the caller's error: %v", err)
	}
	if a.Action != "cancel" || a.ResolvedBy != "expired" {
		t.Fatalf("expired answer = %+v, want cancel/expired", a)
	}
	if len(*deltas) != 1 || (*deltas)[0] != "expired" {
		t.Fatalf("resolved events = %v, want one marked expired", *deltas)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err == nil {
		t.Fatal("an answer after the deadline resolved")
	}
}

// A dying turn cancels the request; unanswered is recorded, and the caller
// keeps the context's error.
func TestElicitationTurnEndCancelsAsUnanswered(t *testing.T) {
	b := NewElicitations(time.Minute)
	emit, deltas := resolvedEvents()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var a valueobject.ElicitationAnswer
	var err error
	go func() {
		defer close(done)
		a, err = b.ask(ctx, "c1", mustElicitation(t), emit)
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if !errors.Is(err, context.Canceled) || a.Action != "cancel" || a.ResolvedBy != "unanswered" {
		t.Fatalf("ctx-done answer = %+v, %v — want cancel/unanswered + ctx err", a, err)
	}
	if len(*deltas) != 1 || (*deltas)[0] != "unanswered" {
		t.Fatalf("resolved events = %v, want one unanswered mark", *deltas)
	}
}

// Pending reports the stamped deadline so a card can count down.
func TestElicitationPendingCarriesDeadline(t *testing.T) {
	b := NewElicitations(15 * time.Minute)
	emit := func(event.TurnEvent) {}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = b.ask(t.Context(), "c1", mustElicitation(t), emit) }()
	var dl time.Time
	for dl.IsZero() {
		for _, e := range b.Pending("c1") {
			dl = e.Deadline()
		}
		time.Sleep(time.Millisecond)
	}
	if until := time.Until(dl); until < 14*time.Minute || until > 15*time.Minute {
		t.Fatalf("deadline in %v — want ~15m", until)
	}
	_ = b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"})
	<-done
}

// The broker still refuses an answer for a request nothing waits on.
func TestElicitationAnswerUnknownIs404(t *testing.T) {
	b := NewElicitations(time.Minute)
	err := b.Answer("c1", "eli_ghost", valueobject.ElicitationAnswer{Action: "decline"})
	if err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("Answer(ghost) = %v, want 404", err)
	}
}

// A fusion lead can answer its sidekick's request: the answer is recorded as
// the lead's, on the result and on the resolved event, and the owner's later
// answer to the same request is refused as already answered — the loser of
// the race learns its answer was not used.
func TestElicitationLeadAnswerIsRecordedAsTheLeadsAndWinsOnce(t *testing.T) {
	b := NewElicitations(time.Minute)
	var by []string
	emit := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			by = append(by, ev.ResolvedBy())
		}
	}
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, _ := b.ask(t.Context(), "c1", mustElicitation(t), emit)
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`), ResolvedBy: "lead"}); err != nil {
		t.Fatal(err)
	}
	err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"})
	if code := apperror.As(err).StatusCode(); code != 409 && code != 404 {
		t.Fatalf("a second answer = %v, want 409 (or 404 once the request closed)", err)
	}
	a := <-done
	if a.Action != "accept" || a.ResolvedBy != "lead" || string(a.Content) != `{"env":"dev"}` {
		t.Fatalf("answer = %+v, want the lead's accept", a)
	}
	if len(by) != 1 || by[0] != "lead" {
		t.Fatalf("resolved by = %v, want [lead]", by)
	}
}

// While the request is still open, a second answer is 409, not a silent
// success the caller would mistake for its own.
func TestElicitationSecondAnswerWhileOpenIs409(t *testing.T) {
	b := NewElicitations(time.Minute)
	b.mu.Lock()
	b.pending["eli_1"] = &pendingElicitation{convID: "c1", req: mustElicitation(t), answer: make(chan valueobject.ElicitationAnswer, 1)}
	b.mu.Unlock()
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline", ResolvedBy: "lead"}); err != nil {
		t.Fatal(err)
	}
	err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second answer = %v, want 409", err)
	}
}
