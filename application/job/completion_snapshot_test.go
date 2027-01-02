package job

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// arrivalCompletions is the pending-completion store a turn-start race
// test drives: reads answer the live pending list, and injectAt/inject
// land records just before the read that many times — the deterministic
// stand-in for "a completion arrives after the turn went running but
// before the first provider boundary reads the store". Acknowledged
// occurrences leave the pending list, the way the real store drops them.
type arrivalCompletions struct {
	pending  []dservice.Completion
	cleared  [][]string
	reads    int
	injectAt int
	inject   []dservice.Completion
}

func (s *arrivalCompletions) PendingCompletions(string) []dservice.Completion {
	s.reads++
	if s.reads == s.injectAt && len(s.inject) > 0 {
		s.pending = append(s.pending, s.inject...)
		s.inject = nil
	}
	return s.pending
}

func (s *arrivalCompletions) AcknowledgeCompletions(_ string, list []dservice.Completion) {
	keys := make([]string, 0, len(list))
	acked := map[string]bool{}
	for _, c := range list {
		keys = append(keys, c.Key())
		acked[c.Key()] = true
	}
	s.cleared = append(s.cleared, keys)
	keep := s.pending[:0]
	for _, c := range s.pending {
		if !acked[c.Key()] {
			keep = append(keep, c)
		}
	}
	s.pending = keep
}

func (s *arrivalCompletions) WakeDone(string, []dservice.Completion) {}

// snapshotSvc records each call's replayed history like headRecordingSvc
// and fails every call while fail is set — the race test needs to see
// exactly what the doomed first provider call carried.
type snapshotSvc struct {
	headRecordingSvc
	fail bool
}

func (s *snapshotSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, key, accountID string, model entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	reply, err := s.headRecordingSvc.Send(ctx, conv, prov, key, accountID, model, onEvent)
	if s.fail {
		return entity.TextReply{}, apperror.New(500, "upstream unavailable", errors.New("server_error"))
	}
	return reply, err
}

// A completion that lands after the turn went running but before the
// first provider boundary is not the first call's to spend: the boundary
// delivers only what the turn-start snapshot saw, so the record survives
// the 500 the first call meets. It stays pending — nothing acknowledges
// it, no wake is owed — until the owner's next turn, whose own snapshot
// picks it up and delivers it exactly once.
func TestFirstBoundarySpendsOnlyTheTurnStartSnapshot(t *testing.T) {
	completions := &arrivalCompletions{
		// Read 1 is the turn-start snapshot; read 2 is the first
		// boundary's pending read. The arrival lands between them.
		injectAt: 2,
		inject: []dservice.Completion{{
			Source: "sidekick", ID: "c_side", Occurrence: "turn:t_late",
			Status: "completed", Detail: "conversationId c_side, reportSeq 9",
		}},
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Completions: completions,
	}
	conv := seedRoom(t, d.Convs, "race", "hi")
	svc := &snapshotSvc{fail: true}

	appendUser := func(text string) {
		t.Helper()
		u, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(u)
		if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), u); err != nil {
			t.Fatal(err)
		}
	}

	// Turn 1: the completion arrives inside the snapshot→boundary
	// window; every provider attempt fails.
	appendUser("work")
	if err := d.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("the failing provider calls did not fail the turn")
	}
	turnOneCalls := len(svc.calls)
	if turnOneCalls == 0 {
		t.Fatal("the first turn made no provider call")
	}
	for i, call := range svc.calls {
		for _, m := range call.msgs {
			if strings.Contains(m, "c_side") {
				t.Fatalf("call %d carried the late completion %q — the first boundary spent it", i, m)
			}
		}
	}
	if len(completions.cleared) != 0 {
		t.Fatalf("cleared = %v, want nothing — the late record was never rendered", completions.cleared)
	}
	if len(completions.pending) != 1 {
		t.Fatalf("pending after the failed turn = %+v, want the late record kept", completions.pending)
	}

	// Turn 2 — the owner's continue: its snapshot sees the record, the
	// first boundary renders it once, and the store clears exactly it.
	svc.fail = false
	appendUser("continue")
	if err := d.runTurn(withOwnerCarrier(t.Context(), true), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	var reminders int
	for _, call := range svc.calls[turnOneCalls:] {
		for _, m := range call.msgs {
			if strings.Contains(m, "c_side") {
				reminders++
			}
		}
	}
	if reminders != 1 {
		t.Fatalf("the continue turn carried the completion %d times, want exactly 1", reminders)
	}
	totalCleared := 0
	for _, keys := range completions.cleared {
		totalCleared += len(keys)
	}
	if totalCleared != 1 || completions.cleared[len(completions.cleared)-1][0] != "sidekick\x00c_side\x00turn:t_late" {
		t.Fatalf("cleared = %v, want one acknowledgement of the late occurrence", completions.cleared)
	}
	if len(completions.pending) != 0 {
		t.Fatalf("pending after the continue = %+v, want empty", completions.pending)
	}
}

// The other half of the first-boundary rule: an accepted owner steer that
// folds there carries every completion still pending — including one that
// landed after the turn-start snapshot — as the reminder on the same
// provider call as the owner's words. Exactly one render, one
// acknowledgement, nothing left for a wake.
func TestFirstBoundaryOwnerSteerCarriesLateCompletion(t *testing.T) {
	completions := &arrivalCompletions{
		// Read 1 is the turn-start snapshot (empty); read 2 is the first
		// boundary's pending read — the arrival lands between them, and
		// only the folded owner steer lets the boundary spend it.
		injectAt: 2,
		inject: []dservice.Completion{{
			Source: "sidekick", ID: "c_side", Occurrence: "turn:t_late",
			Status: "completed", Detail: "conversationId c_side, reportSeq 9",
		}},
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Completions: completions,
	}
	conv := seedRoom(t, d.Convs, "race", "hi")
	svc := &headRecordingSvc{}

	steers := NewSteeringInput()
	if _, err := steers.SubmitBefore(valueobject.UserInput{Text: "also check the edges", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
		t.Fatal(err)
	}

	appendUser := func(text string) {
		t.Helper()
		u, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(u)
		if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), u); err != nil {
			t.Fatal(err)
		}
	}
	appendUser("work")
	if err := d.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, steers, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	var reminders int
	for i, call := range svc.calls {
		for _, m := range call.msgs {
			if strings.Contains(m, "c_side") {
				reminders++
				if i != 0 {
					t.Fatalf("call %d carried the completion — it belonged to the first boundary's steer", i)
				}
			}
		}
	}
	if reminders != 1 {
		t.Fatalf("the steered first call carried the completion %d times, want exactly 1", reminders)
	}
	if len(completions.cleared) != 1 || completions.cleared[0][0] != "sidekick\x00c_side\x00turn:t_late" {
		t.Fatalf("cleared = %v, want one acknowledgement of the late occurrence", completions.cleared)
	}
	if len(completions.pending) != 0 {
		t.Fatalf("pending after the steered turn = %+v, want empty", completions.pending)
	}
}

// A confined turn is never a completion carrier: its replay hides every
// reminder, so even a turn marked as the owner's own act neither reads the
// held records nor releases the hold — they stay pending for a turn that
// can show them.
func TestConfinedTurnLeavesHeldCompletionsPending(t *testing.T) {
	comp := &safeCompletions{}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Completions: comp,
	}
	dir := t.TempDir()
	conv := seedRoom(t, d.Convs, "room-held-confined", "hi")
	conv.SetWorkspace(dir)
	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	comp.setPending(steerCompPending)

	svc := &headRecordingSvc{}
	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:  []string{dir},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := withOwnerCarrier(dservice.WithContactAccess(t.Context(), rules), true)
	if err := d.runTurn(ctx, conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc,
		nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	for _, call := range svc.calls {
		for _, m := range call.msgs {
			if strings.Contains(m, "c_side") || strings.Contains(m, "reportSeq 9") {
				t.Fatalf("the confined turn replayed the held completion %q", m)
			}
		}
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the held record kept", comp.pendingCount())
	}
	if comp.clearCount() != 0 {
		t.Fatalf("cleared = %v, want nothing acknowledged", comp.cleared)
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("the confined turn released a hold it could never show")
	}
}
