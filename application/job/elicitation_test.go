package job

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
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
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("an answer after the deadline resolved = %v, want 404", err)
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
// the race learns its answer was not used, even after the waiter has gone.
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
	a := <-done
	if a.Action != "accept" || a.ResolvedBy != "lead" || string(a.Content) != `{"env":"dev"}` {
		t.Fatalf("answer = %+v, want the lead's accept", a)
	}
	if len(by) != 1 || by[0] != "lead" {
		t.Fatalf("resolved by = %v, want [lead]", by)
	}
	// The waiter has fully returned: the request is no longer pending, yet
	// the owner's late answer must still hear 409 — never 404.
	err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("owner answer after the lead's = %v, want 409", err)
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

// The owner answering first wins the same way the lead does: once the
// waiter has fully returned, the lead's late answer still hears 409 — and
// the remembered record is scoped to its room, so the same id in another
// conversation stays a plain 404 and reveals nothing.
func TestElicitationOwnerAnswerIsRememberedForLateAnswers(t *testing.T) {
	b := NewElicitations(time.Minute)
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, _ := b.ask(t.Context(), "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err != nil {
		t.Fatal(err)
	}
	<-done
	err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"prod"}`), ResolvedBy: "lead"})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("lead answer after the owner's = %v, want 409", err)
	}
	if err := b.Answer("c2", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("another room's same id = %v, want 404", err)
	}
}

// The remembered answer dies with the request's own deadline: inside the
// window a late answer hears 409, past it the record is gone and the same
// answer is a plain 404.
func TestElicitationAnsweredRecordExpiresAtDeadline(t *testing.T) {
	b := NewElicitations(50 * time.Millisecond)
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, _ := b.ask(t.Context(), "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	<-done
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("answer inside the window = %v, want 409", err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("answer past the deadline = %v, want 404", err)
	}
}

// A refused answer leaves the request open: content the form rejects is a
// 400, the pending entry stays, and a valid answer still resolves it.
func TestElicitationFailedValidationKeepsRequestOpen(t *testing.T) {
	b := NewElicitations(time.Minute)
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, _ := b.ask(t.Context(), "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"mars"}`)})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("invalid content = %v, want 400", err)
	}
	if len(b.Pending("c1")) != 1 {
		t.Fatal("a refused answer closed the request")
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err != nil {
		t.Fatal(err)
	}
	a := <-done
	if a.Action != "accept" {
		t.Fatalf("answer = %+v, want accept", a)
	}
}

// Answers racing one open request: exactly one is accepted and every
// loser hears 409 — the broker lock makes first answer win observable.
func TestElicitationConcurrentAnswersOneWins(t *testing.T) {
	b := NewElicitations(time.Minute)
	done := make(chan valueobject.ElicitationAnswer, 1)
	go func() {
		a, _ := b.ask(t.Context(), "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- a
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	const n = 8
	results := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline", ResolvedBy: "lead"})
		}()
	}
	wg.Wait()
	close(results)
	var accepted, conflicts int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case apperror.As(err).StatusCode() == 409:
			conflicts++
		default:
			t.Fatalf("unexpected answer error: %v", err)
		}
	}
	if accepted != 1 || conflicts != n-1 {
		t.Fatalf("accepted=%d conflicts=%d, want 1 and %d", accepted, conflicts, n-1)
	}
	<-done
}

// An answer accepted before the settle wins over the wake that raced it:
// with the answer already buffered and the context cancelled, whichever
// select case fires, the mutex inspection finds the accepted answer and
// the request resolves as answered — never unanswered.
func TestAskAcceptedAnswerBeatsCancel(t *testing.T) {
	b := NewElicitations(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	type result struct {
		a   valueobject.ElicitationAnswer
		err error
	}
	done := make(chan result, 1)
	go func() {
		a, err := b.ask(ctx, "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- result{a, err}
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"env":"dev"}`)}); err != nil {
		t.Fatal(err)
	}
	cancel()
	r := <-done
	if r.err != nil || r.a.Action != "accept" || r.a.ResolvedBy != "owner" {
		t.Fatalf("settle = %+v, %v — want the accepted answer, not the cancel", r.a, r.err)
	}
}

// A cancellation that finds no accepted answer settles unanswered and
// closes the request under the same mutex: a later Answer is a plain 404,
// never a success against a dead request.
func TestAskCancelWithoutAnswerStaysClosed(t *testing.T) {
	b := NewElicitations(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := b.ask(ctx, "c1", mustElicitation(t), func(event.TurnEvent) {})
		done <- err
	}()
	for len(b.Pending("c1")) == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("ask error = %v, want context.Canceled", err)
	}
	if len(b.Pending("c1")) != 0 {
		t.Fatal("a cancelled request stayed pending")
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("answer after the cancel = %v, want 404", err)
	}
}

// The offer path settles the same way: an answer accepted before the
// cancellation wins the resolution and is remembered for 409s.
func TestOfferAcceptedAnswerBeatsCancel(t *testing.T) {
	broker := NewElicitations(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	recorded := make(chan elicitationResolution, 1)
	req, err := valueobject.NewQuestionElicitation("eli_o2", "Pick?", enum.AnswerTypeFreeText, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	broker.offer(ctx, "room", req, func(event.TurnEvent) {}, func(res elicitationResolution) error {
		recorded <- res
		return nil
	})
	for len(broker.Pending("room")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := broker.Answer("room", "eli_o2", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"custom":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	cancel()
	res := <-recorded
	if res.wire != "accept" || res.answer.Action != "accept" {
		t.Fatalf("settled resolution = %+v, want the accepted answer", res)
	}
	if got := broker.takeResolved("room"); len(got) != 1 || got[0].wire != "accept" {
		t.Fatalf("inbox = %+v, want the accepted resolution injected", got)
	}
	if err := broker.Answer("room", "eli_o2", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("answer after the offer settled = %v, want 409", err)
	}
}

// An offer cancelled with no accepted answer settles unanswered, injects
// nothing, and closes the request: a later Answer is a plain 404.
func TestOfferCancelWithoutAnswerStaysClosed(t *testing.T) {
	broker := NewElicitations(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	recorded := make(chan elicitationResolution, 1)
	req, err := valueobject.NewQuestionElicitation("eli_o3", "Pick?", enum.AnswerTypeFreeText, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	broker.offer(ctx, "room", req, func(event.TurnEvent) {}, func(res elicitationResolution) error {
		recorded <- res
		return nil
	})
	for len(broker.Pending("room")) == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	res := <-recorded
	if res.wire != "unanswered" {
		t.Fatalf("settled resolution = %+v, want unanswered", res)
	}
	if got := broker.takeResolved("room"); len(got) != 0 {
		t.Fatalf("inbox = %+v, want nothing injected", got)
	}
	if err := broker.Answer("room", "eli_o3", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("answer after the cancel = %v, want 404", err)
	}
}

// The Answer lookup enforces the saved deadline itself: a retained record
// at or beyond it is removed and answers 404 even while its AfterFunc has
// not run yet; one still inside the window answers 409.
func TestElicitationAnsweredLookupEnforcesDeadline(t *testing.T) {
	b := NewElicitations(time.Minute)
	b.mu.Lock()
	expired := elicitationKey{convID: "c1", id: "eli_old"}
	b.answered[expired] = &answeredElicitation{deadline: time.Now().Add(-time.Second)}
	live := elicitationKey{convID: "c1", id: "eli_1"}
	b.answered[live] = &answeredElicitation{deadline: time.Now().Add(time.Minute)}
	b.mu.Unlock()
	if err := b.Answer("c1", "eli_old", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("expired retained record = %v, want 404", err)
	}
	b.mu.Lock()
	_, kept := b.answered[expired]
	b.mu.Unlock()
	if kept {
		t.Fatal("the expired record was not removed by the lookup")
	}
	if err := b.Answer("c1", "eli_1", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("live retained record = %v, want 409", err)
	}
}

// A non-blocking question's answer is remembered the same way: once the
// offer's waiter has settled it into the room's inbox, a later answer
// hears 409 rather than 404.
func TestElicitationOfferAnswerIsRemembered(t *testing.T) {
	broker := NewElicitations(time.Minute)
	emit := func(event.TurnEvent) {}
	recorded := make(chan elicitationResolution, 1)
	req, err := valueobject.NewQuestionElicitation("eli_o", "Pick?", enum.AnswerTypeFreeText, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	broker.offer(t.Context(), "room", req, emit, func(res elicitationResolution) error {
		recorded <- res
		return nil
	})
	for len(broker.Pending("room")) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err := broker.Answer("room", "eli_o", valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"custom":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	res := <-recorded
	if res.wire != "accept" {
		t.Fatalf("settled resolution = %+v, want accept", res)
	}
	// record runs after the waiter released the pending entry — the
	// retained record is what answers 409 now.
	if err := broker.Answer("room", "eli_o", valueobject.ElicitationAnswer{Action: "decline"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("answer after the offer settled = %v, want 409", err)
	}
}
