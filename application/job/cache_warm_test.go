package job

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// cacheSvc answers the turn and reports the provider's cache accounting —
// the counters runTurn's idle-compaction defer reads.
type cacheSvc struct {
	cacheRead  int
	cacheWrite int
}

func (s *cacheSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) error {
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	conv.Append(m)
	u, err := valueobject.NewUsage(0, s.cacheRead, s.cacheWrite, 0)
	if err != nil {
		return err
	}
	conv.AddUsage(u)
	return nil
}

// cacheWarmRoom builds a Deps with a real conversation store and a room
// holding messages user seeds plus room — enough live tail for the fold
// checks the defer runs.
func cacheWarmRoom(t *testing.T, cfg config.ConversationConfig, seeds int) (Deps, *aggregate.Conversation) {
	t.Helper()
	d := Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      cfg,
	}
	conv, _ := aggregate.NewConversation("room")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < seeds; i++ {
		m, _ := entity.NewMessage(enum.RoleUser, "seed")
		conv.Append(m)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
			t.Fatal(err)
		}
	}
	return d, conv
}

func warmCacheConfig() config.ConversationConfig {
	return config.ConversationConfig{
		MaxTurnStep:          4,
		CompactKeepTail:      2,
		IdleCompactMinTokens: 1,
	}
}

// A turn whose call read and wrote cache, on a foldable room over the
// token floor, reports the warm cache once: expiresAt is the last call's
// end plus the lifetime it declared — the zero Model declares none, so
// the default five minutes.
func TestRunTurnReportsWarmCache(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	var gotConv string
	var gotExpiry time.Time
	calls := 0
	d.CacheWarm = func(convID string, expiresAt time.Time) {
		calls++
		gotConv, gotExpiry = convID, expiresAt
	}
	before := time.Now()
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100, cacheWrite: 50}, nil, nil, valueobject.TurnOrigin{})
	after := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if gotConv != "room" {
		t.Fatalf("CacheWarm conv = %q, want room", gotConv)
	}
	lifetime := entity.DefaultPromptCacheLifetime
	if gotExpiry.Before(before.Add(lifetime)) || gotExpiry.After(after.Add(lifetime)) {
		t.Fatalf("expiresAt %v outside [%v, %v]", gotExpiry, before.Add(lifetime), after.Add(lifetime))
	}
}

// A call that moved no cache tokens leaves nothing worth folding for.
func TestRunTurnSkipsColdCache(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	calls := 0
	d.CacheWarm = func(string, time.Time) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("cold cache must not arm an idle fold, calls = %d", calls)
	}
}

// Below the configured floor the re-cache costs more than the summary.
func TestRunTurnSkipsBelowTokenFloor(t *testing.T) {
	cfg := warmCacheConfig()
	cfg.IdleCompactMinTokens = 1 << 30
	d, conv := cacheWarmRoom(t, cfg, 3)
	calls := 0
	d.CacheWarm = func(string, time.Time) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("under-floor context must not arm an idle fold, calls = %d", calls)
	}
}

// The owner's off switch wins over a warm cache.
func TestRunTurnSkipsWhenIdleCompactOff(t *testing.T) {
	cfg := warmCacheConfig()
	cfg.IdleCompact = "off"
	d, conv := cacheWarmRoom(t, cfg, 3)
	calls := 0
	d.CacheWarm = func(string, time.Time) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("idle_compact off must not arm a fold, calls = %d", calls)
	}
}

// A worker room's parent owns the fold decision — the ephemeral room
// never arms one.
func TestRunTurnSkipsWorkerRoom(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	if err := conv.SetWorker("parent", "group", enum.WorkerEnvelopeRead, false); err != nil {
		t.Fatal(err)
	}
	calls := 0
	d.CacheWarm = func(string, time.Time) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("worker room must not arm an idle fold, calls = %d", calls)
	}
}

// History too short to fold is not worth the summary either.
func TestRunTurnSkipsUnfoldableRoom(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 1)
	calls := 0
	d.CacheWarm = func(string, time.Time) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("unfoldable history must not arm an idle fold, calls = %d", calls)
	}
}
