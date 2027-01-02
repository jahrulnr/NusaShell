package job

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
)

// cacheSvc answers the turn and reports the provider's cache accounting —
// the counters runTurn's idle-compaction defer reads.
type cacheSvc struct {
	cacheRead  int
	cacheWrite int
}

func (s *cacheSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	u, err := valueobject.NewUsage(0, s.cacheRead, s.cacheWrite, 0)
	if err != nil {
		return tr, err
	}
	tr.Usage = tr.Usage.Add(u)
	return tr, nil
}

// slowCacheSvc holds the call open so a test can tell a clock that starts
// at the request from one that starts when it returns.
type slowCacheSvc struct {
	cacheSvc
	delay   time.Duration
	entered time.Time // when the call began
}

func (s *slowCacheSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, token, accountID string, m entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.entered = time.Now()
	select {
	case <-ctx.Done():
		return tr, ctx.Err()
	case <-time.After(s.delay):
	}
	return s.cacheSvc.Send(ctx, conv, prov, token, accountID, m, h)
}

// cacheWarmRoom builds a Deps with a real conversation store and a room
// holding messages user seeds plus room — enough live tail for the fold
// checks the defer runs.
func cacheWarmRoom(t *testing.T, cfg config.ConversationConfig, seeds int) (Deps, *aggregate.Conversation) {
	t.Helper()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      cfg,
	}
	conv, _ := aggregate.NewConversation("room")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for range seeds {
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
		IdleCompact:          "on",
		IdleCompactMinTokens: 1,
	}
}

// A turn whose call read and wrote cache, on a foldable room over the
// token floor, reports the warm cache once: expiresAt is the last call's
// start plus the lifetime it declared — the zero Model declares none, so
// the default five minutes.
func TestRunTurnReportsWarmCache(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	var gotConv string
	var gotExpiry time.Time
	calls := 0
	d.CacheWarm = func(convID string, warm WarmCache) {
		calls++
		gotConv, gotExpiry = convID, warm.ExpiresAt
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

// Providers count the cache lifetime from the request, not its end: a call
// that takes 60ms must not push expiresAt 60ms later. The clock starts before
// the call does, however long the turn took to get there.
func TestRunTurnCacheExpiryCountsFromCallStart(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	var gotExpiry time.Time
	d.CacheWarm = func(_ string, warm WarmCache) { gotExpiry = warm.ExpiresAt }
	svc := &slowCacheSvc{cacheSvc: cacheSvc{cacheRead: 100, cacheWrite: 50}, delay: 60 * time.Millisecond}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		svc, nil, nil, valueobject.TurnOrigin{})
	if err != nil {
		t.Fatal(err)
	}
	lifetime := entity.DefaultPromptCacheLifetime
	if gotExpiry.After(svc.entered.Add(lifetime)) {
		t.Fatalf("expiresAt %v is later than call start + %v: the clock counted from the call's end", gotExpiry, lifetime)
	}
}

// The expiry follows the ttl the request carried: a messages model whose own
// cache_control asks for 1h reports call start + 1h, not the default 5m the
// model alone would have resolved to.
func TestRunTurnCacheExpiryFollowsTheSentTTL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"done"}],"stop_reason":"end_turn",`+
			`"usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":100}}`)
	}))
	defer srv.Close()
	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleMessages)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk"))
	prov.DisableStream() // the scripted answer is one JSON body
	model, err := entity.NewModel("claude-opus-5-6")
	if err != nil {
		t.Fatal(err)
	}
	model.SetOptionalContent("messages.cache_control", `{"type":"ephemeral","ttl":"1h"}`)
	prov.SetModels([]entity.Model{model})

	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	var gotExpiry time.Time
	d.CacheWarm = func(_ string, warm WarmCache) { gotExpiry = warm.ExpiresAt }
	before := time.Now()
	err = d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, &prov, model,
		textmessages.New(coretext.Options{}), nil, nil, valueobject.TurnOrigin{})
	after := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	lifetime := time.Hour
	if gotExpiry.Before(before.Add(lifetime)) || gotExpiry.After(after.Add(lifetime)) {
		t.Fatalf("expiresAt %v outside [%v, %v], want call start + %v", gotExpiry, before.Add(lifetime), after.Add(lifetime), lifetime)
	}
}

// A call that moved no cache tokens leaves nothing worth folding for.
func TestRunTurnSkipsColdCache(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 3)
	calls := 0
	d.CacheWarm = func(string, WarmCache) { calls++ }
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
	d.CacheWarm = func(string, WarmCache) { calls++ }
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
	d.CacheWarm = func(string, WarmCache) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("idle_compact off must not arm a fold, calls = %d", calls)
	}
}

// never arms one.
// History too short to fold is not worth the summary either.
func TestRunTurnSkipsUnfoldableRoom(t *testing.T) {
	d, conv := cacheWarmRoom(t, warmCacheConfig(), 1)
	calls := 0
	d.CacheWarm = func(string, WarmCache) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{},
		&cacheSvc{cacheRead: 100}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("unfoldable history must not arm an idle fold, calls = %d", calls)
	}
}
