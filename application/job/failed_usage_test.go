package job

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// billedRefusal adds the usage a provider reported for a reply the checks
// refused and fails without appending — the shape the text adapters produce
// now that usage lands before the verdict. usage lists each attempt's
// counters; succeedOn is the 1-based attempt that answers instead.
type billedRefusal struct {
	calls     int32
	usage     []valueobject.Usage
	succeedOn int32
}

func (s *billedRefusal) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	n := atomic.AddInt32(&s.calls, 1)
	if int(n)-1 < len(s.usage) {
		tr.Usage = tr.Usage.Add(s.usage[n-1])
	}
	if n == s.succeedOn {
		m, _ := entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
		tr.Message = &m
		return tr, nil
	}
	return tr, apperror.New(502, "empty answer", nil)
}

func billedDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
}

// A refused attempt was billed all the same: when a retry succeeds, the
// stored room's usage is the sum of every attempt's reported counters.
func TestFailedAttemptUsageCountsTowardStoredRoom(t *testing.T) {
	d := billedDeps(t)
	conv := seedRoom(t, d.Convs, "room", "hi")
	u1, err := valueobject.NewUsage(100, 900, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := valueobject.NewUsage(200, 800, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	svc := &billedRefusal{usage: []valueobject.Usage{u1, u2}, succeedOn: 2}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if want := u1.Add(u2); loaded.Usage() != want {
		t.Fatalf("stored usage = %+v, want %+v", loaded.Usage(), want)
	}
	// The turn's own measurement counts the answered attempt alone: the
	// refused one added no generated output to attribute.
	assistants := storedAssistants(t, d.Convs, "room")
	stats := assistants[len(assistants)-1].TurnStats()
	if stats.OutputTokens != u2.OutputTokens() {
		t.Fatalf("closing reply outputTokens = %d, want the answered attempt's %d", stats.OutputTokens, u2.OutputTokens())
	}
}

// When every attempt is refused, the stored room still carries the sum of
// all reported usage and the turn is recorded as failed.
func TestFailedTurnUsageIsTheSumOfAttempts(t *testing.T) {
	d := billedDeps(t)
	conv := seedRoom(t, d.Convs, "room", "hi")
	var usage []valueobject.Usage
	var want valueobject.Usage
	for i, n := range []int{100, 200, 300} {
		u, err := valueobject.NewUsage(n, 900-i*100, 0, 16*(i+1))
		if err != nil {
			t.Fatal(err)
		}
		usage = append(usage, u)
		want = want.Add(u)
	}
	svc := &billedRefusal{usage: usage}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("exhausted retries must fail the turn")
	}
	if wantCalls := int32(1 + len(sendRetryBackoff)); svc.calls != wantCalls {
		t.Fatalf("calls = %d, want %d", svc.calls, wantCalls)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Usage() != want {
		t.Fatalf("stored usage = %+v, want %+v", loaded.Usage(), want)
	}
	if _, ok := loaded.Failure(); !ok {
		t.Fatal("stored room carries no failure record")
	}
}
