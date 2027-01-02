package job

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// Tests stub the backoff to keep the package fast — the loop's
// attempt counting, not its wall-clock pacing, is what matters here.
func init() {
	sendRetryBackoff = []time.Duration{time.Millisecond, time.Millisecond}
}

// flakySvc fails its first scripted calls with the given status before
// answering — the attempt count proves the retry loop engaged.
type flakySvc struct {
	calls    int32
	fails    int32
	status   int
	upstream bool
}

func (s *flakySvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if atomic.AddInt32(&s.calls, 1) <= s.fails {
		if s.upstream {
			return tr, apperror.FromStatus(s.status, "provider request timed out", errors.New("provider HTTP response"))
		}
		return tr, apperror.New(s.status, "upstream unreachable", errors.New("dial failed"))
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// A transient 5xx clears on its own: the turn retries inside the same
// call and completes — the user never sees the blip.
func TestRunTurnRetriesTransientUpstreamFailure(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 2, status: 502}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if want := int32(1 + len(sendRetryBackoff)); svc.calls != want {
		t.Fatalf("calls = %d, want %d (1 attempt + %d retries)", svc.calls, want, len(sendRetryBackoff))
	}
	if last := conv.Last(); last == nil || last.Content() != "done" {
		t.Fatalf("reply = %+v", conv.Last())
	}
}

// Each retry pause is announced on the turn's stream before it starts — a
// provider asking for quiet reads as a pause, not as a stalled reply.
func TestRunTurnAnnouncesRetryWait(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 2, status: 503}
	var waits []enum.TurnStatus
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			waits = append(waits, e.Status())
		}
	}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if len(waits) != len(sendRetryBackoff) {
		t.Fatalf("retry_wait announcements = %d, want one per retry (%d)", len(waits), len(sendRetryBackoff))
	}
	for _, s := range waits {
		if s != enum.TurnStatusRetryWait {
			t.Fatalf("status = %q, want %q", s, enum.TurnStatusRetryWait)
		}
	}
}

// Client statuses never clear on their own — one call and out.
func TestRunTurnNoRetryOnClientError(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 9, status: 400}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("a definitive provider error must fail the turn")
	}
	if svc.calls != 1 {
		t.Fatalf("calls = %d, want 1 — client errors are not retried", svc.calls)
	}
}

// A provider that stays down exhausts the bounded retries and the turn
// fails — the backlog never stalls on it.
func TestRunTurnRetryExhaustion(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 9, status: 503}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("exhausted retries must fail the turn")
	}
	if want := int32(1 + len(sendRetryBackoff)); svc.calls != want {
		t.Fatalf("calls = %d, want %d", svc.calls, want)
	}
	// Exhaustion is a turn outcome, not an answer: history still ends on the
	// user line, while the failure survives the same reload a Retry button does.
	if got := assistantLines(conv.Messages()); len(got) != 0 {
		t.Fatalf("in-memory assistants = %d, want none", len(got))
	}
	failure, ok := conv.Failure()
	if !ok || failure.Status != 503 || failure.Message != "upstream unreachable" || failure.At.IsZero() {
		t.Fatalf("in-memory failure = %+v, %v", failure, ok)
	}
	loaded, lerr := d.Convs.Load(t.Context(), "room")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if got := assistantLines(loaded.Messages()); len(got) != 0 {
		t.Fatalf("stored assistants = %d, want none", len(got))
	}
	failure, ok = loaded.Failure()
	if !ok || failure.Status != 503 || failure.Message != "upstream unreachable" || failure.At.IsZero() {
		t.Fatalf("stored failure = %+v, %v", failure, ok)
	}
}

// assistantLines lists the assistant messages in a history — what a retry
// cycle must leave at most one of.
func assistantLines(msgs []entity.Message) []entity.Message {
	var out []entity.Message
	for _, m := range msgs {
		if m.Role() == enum.RoleAssistant {
			out = append(out, m)
		}
	}
	return out
}

// scriptProbe answers the connectivity script in order, then keeps the last
// answer. It lets a turn prove the offline wait without touching the network.
type scriptProbe struct {
	calls        int32
	online       []bool
	resolveCalls int32
	resolves     []bool
}

func (p *scriptProbe) Online(context.Context, string) bool {
	call := atomic.AddInt32(&p.calls, 1)
	idx := int(call) - 1
	if idx >= len(p.online) {
		idx = len(p.online) - 1
	}
	return p.online[idx]
}

func (p *scriptProbe) EndpointResolves(context.Context, string) bool {
	call := atomic.AddInt32(&p.resolveCalls, 1)
	idx := int(call) - 1
	if idx >= len(p.resolves) {
		idx = len(p.resolves) - 1
	}
	return p.resolves[idx]
}

func shrinkOffline(t *testing.T, poll, cap time.Duration) {
	t.Helper()
	prevPoll, prevCap := offlinePoll, offlineCap
	offlinePoll, offlineCap = poll, cap
	t.Cleanup(func() { offlinePoll, offlineCap = prevPoll, prevCap })
}

// Offline once is not a retry: the turn waits, announces the wait once, and
// then takes the same provider attempt again when connectivity returns.
func TestRunTurnWaitsOfflineThenRetries(t *testing.T) {
	shrinkOffline(t, time.Millisecond, 20*time.Millisecond)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Network:     &scriptProbe{online: []bool{false, true}},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 1, status: 503}
	var statuses []enum.TurnStatus
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			statuses = append(statuses, e.Status())
		}
	}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 2 {
		t.Fatalf("calls = %d, want the failed attempt plus its immediate retry", svc.calls)
	}
	offline := 0
	for _, status := range statuses {
		if status == enum.TurnStatusOffline {
			offline++
		}
		if status == enum.TurnStatusRetryWait {
			t.Fatal("an offline wait must not consume or announce a provider retry")
		}
	}
	if offline != 1 {
		t.Fatalf("offline announcements = %d, want 1", offline)
	}
}

// A temporary endpoint DNS failure waits for resolution to return without
// consuming either bounded provider retry; it then immediately resumes.
func TestRunTurnWaitsForDNSRecoveryThenRetries(t *testing.T) {
	shrinkOffline(t, time.Millisecond, 20*time.Millisecond)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Network:     &scriptProbe{online: []bool{true}, resolves: []bool{false, true}},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &scriptedFailureSvc{
		first: apperror.NewCoded(502, "dns_timeout", "provider DNS lookup timed out", context.DeadlineExceeded),
	}
	var offline, retryWait int
	onEvent := func(e event.TurnEvent) {
		if e.Kind() != enum.TurnEventStatus {
			return
		}
		switch e.Status() {
		case enum.TurnStatusOffline:
			offline++
		case enum.TurnStatusRetryWait:
			retryWait++
		}
	}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 2 || offline != 1 || retryWait != 0 {
		t.Fatalf("provider calls=%d offline=%d retry_wait=%d, want 2, 1, 0", svc.calls, offline, retryWait)
	}
}

func TestRunTurnDoesNotWaitForMissingProviderDNSName(t *testing.T) {
	shrinkOffline(t, time.Millisecond, 20*time.Millisecond)
	probe := &scriptProbe{online: []bool{false}, resolves: []bool{false}}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Network:     probe,
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &scriptedFailureSvc{
		first: apperror.NewCoded(502, "dns_not_found", "provider DNS name does not exist", nil),
	}
	var offline, retryWait int
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			switch e.Status() {
			case enum.TurnStatusOffline:
				offline++
			case enum.TurnStatusRetryWait:
				retryWait++
			}
		}
	}, nil, valueobject.TurnOrigin{})
	if err == nil || apperror.As(err).Code() != "dns_not_found" {
		t.Fatalf("missing provider DNS name = %v, want terminal dns_not_found failure", err)
	}
	if svc.calls != 1 || offline != 0 || retryWait != 0 || atomic.LoadInt32(&probe.calls) != 0 || atomic.LoadInt32(&probe.resolveCalls) != 0 {
		t.Fatalf("calls=%d offline=%d retry_wait=%d network probes=%d endpoint lookups=%d; want terminal failure without retry or outage wait", svc.calls, offline, retryWait, probe.calls, probe.resolveCalls)
	}
}

func TestRunTurnUpstream408RetriesAndCanExhaustAsFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails int32
		want  int32
		ok    bool
	}{
		{name: "recovers", fails: 1, want: 2, ok: true},
		{name: "exhausts", fails: 9, want: int32(1 + len(sendRetryBackoff))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
				SummaryTool: mustSummaryTool(t),
				Convs:       repoconversation.NewConversationRepository(t.TempDir()),
				Config:      config.ConversationConfig{MaxTurnStep: 4},
			}
			conv := seedRoom(t, d.Convs, "room", "hi")
			svc := &flakySvc{fails: tc.fails, status: 408, upstream: true}
			err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
			if svc.calls != tc.want {
				t.Fatalf("provider calls = %d, want %d", svc.calls, tc.want)
			}
			if tc.ok {
				if err != nil || conv.Last() == nil || conv.Last().Content() != "done" {
					t.Fatalf("recovered turn = %v, tail=%+v", err, conv.Last())
				}
				return
			}
			if err == nil || apperror.As(err).StatusCode() != 408 || apperror.As(err).IsUpstream() == false {
				t.Fatalf("exhausted provider 408 = %v, want upstream 408 failure", err)
			}
			failure, ok := conv.Failure()
			if !ok || failure.Status != 408 {
				t.Fatalf("stored failure = %+v, %v; want terminal failed outcome", failure, ok)
			}
			if interruption, interrupted := conv.Interruption(); interrupted {
				t.Fatalf("upstream 408 stored interruption %+v; want terminal failure without auto-continue cause", interruption)
			}
		})
	}
}

type scriptedFailureSvc struct {
	calls int
	first error
}

func (s *scriptedFailureSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 {
		return tr, s.first
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// The offline cap ends the wait as its own stable failure, in memory and in
// the record a reloaded client reads.
func TestRunTurnOfflineCapFailsWithOfflineCode(t *testing.T) {
	shrinkOffline(t, time.Millisecond, 2*time.Millisecond)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Network:     &scriptProbe{online: []bool{false}},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, &flakySvc{fails: 9, status: 503}, nil, nil, valueobject.TurnOrigin{})
	if apperror.As(err).Code() != "offline" || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("offline cap error = %v code %q", err, apperror.As(err).Code())
	}
	failure, ok := conv.Failure()
	if !ok || failure.Code != "offline" || failure.Message != "no internet connection" {
		t.Fatalf("failure = %+v, %v", failure, ok)
	}
	loaded, lerr := d.Convs.Load(t.Context(), "room")
	if lerr != nil {
		t.Fatal(lerr)
	}
	failure, ok = loaded.Failure()
	if !ok || failure.Code != "offline" {
		t.Fatalf("stored failure = %+v, %v", failure, ok)
	}
}

// The stop button is stronger than the offline wait: cancellation ends the
// turn immediately instead of sitting out the cap.
func TestRunTurnCancelDuringOfflineWait(t *testing.T) {
	shrinkOffline(t, 20*time.Millisecond, time.Minute)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Network:     &scriptProbe{online: []bool{false}},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	ctx, cancel := context.WithCancel(t.Context())
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus && e.Status() == enum.TurnStatusOffline {
			cancel()
		}
	}
	err := d.runTurn(ctx, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, &flakySvc{fails: 9, status: 503}, onEvent, nil, valueobject.TurnOrigin{})
	if apperror.As(err).StatusCode() != 408 {
		t.Fatalf("cancel during offline wait = %v (status %d), want 408", err, apperror.As(err).StatusCode())
	}
}

// emitThenFailSvc streams a delta, then fails mid-read — output already
// reached the client, so a retry would duplicate it on the wire.
type emitThenFailSvc struct {
	calls  int32
	status int
}

func (s *emitThenFailSvc) Send(_ context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, emit event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	atomic.AddInt32(&s.calls, 1)
	emit(event.NewDeltaEvent("partial"))
	return tr, apperror.New(s.status, "upstream stream broken", errors.New("mid-read failure"))
}

// streamThenRecoverSvc streams deltas and fails transiently on its first
// call, then streams its own deltas and commits an answer.
type streamThenRecoverSvc struct {
	calls int32
}

func (s *streamThenRecoverSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, emit event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if atomic.AddInt32(&s.calls, 1) == 1 {
		emit(event.NewDeltaEvent("failed segment"))
		return tr, apperror.New(502, "upstream stream broken", errors.New("mid-read failure"))
	}
	emit(event.NewDeltaEvent("answer"))
	m, _ := entity.NewMessage(enum.RoleAssistant, "the answer")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// A transient failure after durable output does not retry: the journal
// already holds what the owner watched, so a second provider call would
// double it. One request, no retry_wait, the 502 surfaces, and the first
// attempt's partial lands as the interrupted reply — reasoning-only
// output counts the same way.
func TestRunTurnStreamedReplyBlocksRetry(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &streamThenRecoverSvc{}
	var waits, deltas int
	onEvent := func(e event.TurnEvent) {
		switch e.Kind() {
		case enum.TurnEventStatus:
			if e.Status() == enum.TurnStatusRetryWait {
				waits++
			}
		case enum.TurnEventDelta:
			deltas++
		}
	}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("the failed attempt's error must surface")
	}
	if apperror.As(err).StatusCode() != 502 {
		t.Fatalf("error = %v, want the upstream 502", err)
	}
	if svc.calls != 1 {
		t.Fatalf("calls = %d, want 1 — a journaled reply blocks retry", svc.calls)
	}
	if waits != 0 {
		t.Fatalf("retry_wait announcements = %d, want 0", waits)
	}
	if deltas != 1 {
		t.Fatalf("deltas emitted = %d, want only the first attempt's", deltas)
	}

	loaded, lerr := d.Convs.Load(t.Context(), "room")
	if lerr != nil {
		t.Fatal(lerr)
	}
	assistants := assistantLines(loaded.Messages())
	if len(assistants) != 1 {
		t.Fatalf("assistant messages = %d, want 1 — the partial attempt", len(assistants))
	}
	if m := assistants[0]; m.Content() != "failed segment" || m.FinishReason() != enum.FinishReasonInterrupted {
		t.Fatalf("assistant message = %q/%q, want the first attempt's partial", m.Content(), m.FinishReason())
	}
}

// commitThenFailSvc commits an assistant message, then fails transiently —
// the call left a message behind, so replaying it would double the reply.
type commitThenFailSvc struct {
	calls  int32
	status int
}

func (s *commitThenFailSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	atomic.AddInt32(&s.calls, 1)
	m, _ := entity.NewMessage(enum.RoleAssistant, "committed")
	tr.Message = &m
	return tr, apperror.New(s.status, "upstream failed after commit", errors.New("late failure"))
}

// A call that already appended a message is not retried, however transient
// the failure: that message is the turn's outcome, and the error surfaces
// instead of a second attempt.
func TestRunTurnNoRetryAfterAppendedMessage(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &commitThenFailSvc{status: 502}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("a failure after an appended message must fail the turn")
	}
	if svc.calls != 1 {
		t.Fatalf("calls = %d, want 1 — an appended message blocks retry", svc.calls)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := assistantLines(loaded.Messages()); len(got) != 0 {
		t.Fatalf("stored assistants = %d, want none — the failed call persisted nothing", len(got))
	}
}

// The text a failed stream already showed the owner survives the failure
// as an interrupted reply, in memory and on disk — the journaled partial
// commits on the first failure, since durable output already ends the
// retries. Without it a Retry regenerates the answer and the partial the
// reader watched vanishes.
func TestRunTurnKeepsStreamedTextOnFailure(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &emitThenFailSvc{status: 502}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("a mid-stream failure must fail the turn")
	}
	if svc.calls != 1 {
		t.Fatalf("calls = %d, want 1 — the journaled partial ends retries on the first failure", svc.calls)
	}
	check := func(label string, c *aggregate.Conversation) {
		t.Helper()
		last := c.Last()
		if last == nil || last.Role() != enum.RoleAssistant || last.Content() != "partial" {
			t.Fatalf("%s: tail = %+v, want the streamed partial reply", label, last)
		}
		if last.FinishReason() != enum.FinishReasonInterrupted {
			t.Fatalf("%s: finish = %q, want interrupted", label, last.FinishReason())
		}
	}
	check("in memory", conv)
	reloaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	check("reloaded", reloaded)
}

// A 413 after emitted output can't compact-and-retry either — the
// delta already crossed the wire, so the overflow error propagates.
func TestRunTurn413AfterEmittedDeltaPropagates(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv, _ := aggregate.NewConversation("room")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	// A tail longer than keepTail arms the compact-retry branch —
	// only the emitted delta stands between it and the fold.
	for _, seed := range []struct {
		role enum.Role
		text string
	}{
		{enum.RoleUser, "hi"},
		{enum.RoleAssistant, "first answer"},
		{enum.RoleUser, "follow-up"},
		{enum.RoleAssistant, "second answer"},
		{enum.RoleUser, "again"},
	} {
		m, _ := entity.NewMessage(seed.role, seed.text)
		conv.Append(m)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
			t.Fatal(err)
		}
	}
	svc := &emitThenFailSvc{status: 413}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
	if apperror.As(err).StatusCode() != 413 {
		t.Fatalf("post-delta 413 must propagate, got %v", err)
	}
	if svc.calls != 1 {
		t.Fatalf("compact-retry fired despite the emitted delta: calls=%d", svc.calls)
	}
}

// A 429 carrying Retry-After is an instruction, not a hint we may ignore:
// the next attempt must wait at least that long. The fixed sendRetryBackoff
// (1ms in tests) must not fire first and hammer a provider that asked for
// quiet.
type retryAfterSvc struct {
	calls int32
}

type retryAfterError struct {
	err   error
	delay time.Duration
}

func (e retryAfterError) Error() string             { return e.err.Error() }
func (e retryAfterError) Unwrap() error             { return e.err }
func (e retryAfterError) RetryAfter() time.Duration { return e.delay }

func (s *retryAfterSvc) Send(_ context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	atomic.AddInt32(&s.calls, 1)
	return tr, retryAfterError{err: apperror.New(429, "rate limited", errors.New("too many requests")), delay: 5 * time.Second}
}

func TestRunTurnHonorsRetryAfter(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &retryAfterSvc{}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := d.runTurn(ctx, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
	if apperror.As(err).StatusCode() != 408 {
		t.Fatalf("retry-after wait must end as a canceled turn, got %v", err)
	}
	if svc.calls != 1 {
		t.Fatalf("calls = %d, want 1 — Retry-After forbids an early retry", svc.calls)
	}
}

// conversation.slow_down paces every model call: the pause is announced with
// its length, and a retry waits at least as long as a first call.
func TestRunTurnSlowDownPacesEveryCall(t *testing.T) {
	const pause = 20 * time.Millisecond
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, SlowDown: config.Duration(pause)},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{fails: 1, status: 503}
	var statuses []enum.TurnStatus
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			statuses = append(statuses, e.Status())
			if e.Wait() != pause {
				t.Errorf("%s wait = %v, want %v", e.Status(), e.Wait(), pause)
			}
		}
	}
	started := time.Now()
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	want := []enum.TurnStatus{enum.TurnStatusSlowDown, enum.TurnStatusRetryWait}
	if !slices.Equal(statuses, want) {
		t.Fatalf("statuses = %v, want %v", statuses, want)
	}
	if elapsed := time.Since(started); elapsed < 2*pause {
		t.Fatalf("turn took %v, want at least %v", elapsed, 2*pause)
	}
}

// A stop during the pause ends the turn without calling the provider.
func TestRunTurnSlowDownStops(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, SlowDown: config.Duration(time.Minute)},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			cancel()
		}
	}
	err := d.runTurn(ctx, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	if apperror.As(err).StatusCode() != 408 || svc.calls != 0 {
		t.Fatalf("err = %v, calls = %d, want a 408 and no call", err, svc.calls)
	}
}

// A running turn follows the live setting: clearing it ends the pause already
// under way, and the next call is not paced.
func TestRunTurnSlowDownFollowsLiveSetting(t *testing.T) {
	var live atomic.Int64
	live.Store(int64(time.Minute))
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SlowDown:    func() time.Duration { return time.Duration(live.Load()) },
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &flakySvc{}
	var waits []time.Duration
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventStatus {
			waits = append(waits, e.Wait())
			live.Store(0)
		}
	}
	started := time.Now()
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second || svc.calls != 1 {
		t.Fatalf("elapsed = %v, calls = %d, want the pause cut short", elapsed, svc.calls)
	}
	if want := []time.Duration{time.Minute, 0}; !slices.Equal(waits, want) {
		t.Fatalf("announced waits = %v, want %v", waits, want)
	}
}
