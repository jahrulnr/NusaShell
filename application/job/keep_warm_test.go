package job

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomodelcall "github.com/jahrulnr/nusashell/infrastructure/repository/modelcall"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	textresponses "github.com/jahrulnr/nusashell/infrastructure/service/core/text/responses"
	"github.com/jahrulnr/nusashell/migration"
)

// pingProbeSvc is a programmable TextModelService for the keep-alive
// tests: send answers what one call reported, the way a real adapter does,
// and the ping applies it onto its own RequestCopy — never onto the room.
type pingProbeSvc struct {
	calls int
	send  func(ctx context.Context, conv *aggregate.Conversation, onEvent event.TurnEventHandler) (entity.TextReply, error)
}

func (s *pingProbeSvc) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	s.calls++
	if s.send != nil {
		return s.send(ctx, conv, onEvent)
	}
	return entity.TextReply{}, nil
}

// usageOf builds one call's token delta, the usage a real adapter answers
// on entity.TextReply.
func usageOf(t *testing.T, input, read, write, output int) valueobject.Usage {
	t.Helper()
	u, err := valueobject.NewUsage(input, read, write, output)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// savePingProvider persists a provider whose catalog carries models, the
// way resolveProvider's reload inside a ping finds it.
func savePingProvider(t *testing.T, id, endpoint string, style enum.Style, models ...entity.Model) (*aggregate.Provider, drepo.Provider) {
	t.Helper()
	prov, err := aggregate.NewProvider(id, "stub", endpoint, style)
	if err != nil {
		t.Fatal(err)
	}
	// Unary keeps the scripted JSON replies honest: the default stream
	// mode would demand SSE frames. The flag persists through the repo,
	// so the ping's re-resolved provider answers the same way.
	prov.DisableStream()
	prov.SetModels(models)
	repo := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := repo.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	return &prov, repo
}

// pingModel is a catalog model whose rate card pays for nine keep-alive
// reads — CachePings > 0 so runTurn offers the ping at all.
func pingModel(t *testing.T, id string) entity.Model {
	t.Helper()
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	pricing, err := valueobject.NewPricing(1, 1, 0.1, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	m.SetPricing(pricing)
	return m
}

// pingDeps wires the Deps cachePing resolves through: the provider repo,
// a conversation store it must never touch, and the credentials seam.
func pingDeps(t *testing.T, providers drepo.Provider) Deps {
	t.Helper()
	return Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:     repoconversation.NewConversationRepository(t.TempDir()),
		Providers: providers,
	}
}

// cachePingDriver binds the svc under the style resolveProvider will ask
// for — the ping's Send uses the adapter it was built with; the resolved
// pair only proves the provider and model still exist.
func cachePingDriver(style enum.Style, svc dservice.TextModelService) EnvironmentBundle {
	return EnvironmentBundle{Services: map[enum.Style]dservice.TextModelService{style: svc}}
}

// pingRequest is the room as the last call left it — what runTurn hands
// cachePing, built here for tests that call it directly.
func pingRequest(t *testing.T, conv *aggregate.Conversation) *aggregate.Conversation {
	t.Helper()
	return conv.RequestCopy(len(conv.Messages()), conv.Tools())
}

// roomFiles snapshots every byte under root — the proof a ping leaves the
// stored room untouched.
func roomFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = b
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// cachePingOutcomes exercises the ping's verdict table against a fake
// adapter: the usage decides success, the Send error only when the cache
// was not read.
func TestCachePingOutcomes(t *testing.T) {
	model := pingModel(t, "m1")
	newRoom := func(t *testing.T) *aggregate.Conversation {
		conv, err := aggregate.NewConversation("room")
		if err != nil {
			t.Fatal(err)
		}
		m, err := entity.NewMessage(enum.RoleUser, "hi")
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(m)
		return conv
	}

	t.Run("full read answers the new expiry", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Usage: usageOf(t, 0, 1000, 0, 16)}, nil
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		before := time.Now()
		expiresAt, err := ping(t.Context())
		if err != nil {
			t.Fatalf("ping = %v", err)
		}
		want := entity.Model{}.PromptCacheLifetime("", prov.Endpoint(), false)
		if expiresAt.Before(before.Add(want)) || expiresAt.After(time.Now().Add(want)) {
			t.Fatalf("expiresAt %v not ~start+%v", expiresAt, want)
		}
		if svc.calls != 1 {
			t.Fatalf("Send calls = %d, want 1", svc.calls)
		}
	})

	t.Run("the expiry follows the ttl the ping sent", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Usage: usageOf(t, 0, 1000, 0, 16), CacheTTL: enum.PromptCacheTTL1h}, nil
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		before := time.Now()
		expiresAt, err := ping(t.Context())
		if err != nil {
			t.Fatalf("ping = %v", err)
		}
		want := time.Hour
		if expiresAt.Before(before.Add(want)) || expiresAt.After(time.Now().Add(want)) {
			t.Fatalf("expiresAt %v not ~start+%v", expiresAt, want)
		}
	})

	t.Run("a refusal the copy inherited keeps the declared token out", func(t *testing.T) {
		declared := model
		declared.SetPromptCacheDeclared([]string{"1h"})
		svc := &pingProbeSvc{send: func(_ context.Context, conv *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			if !conv.PromptCacheRejected() {
				t.Error("the ping copy did not inherit the room's refusal")
			}
			return entity.TextReply{Usage: usageOf(t, 0, 1000, 0, 16)}, nil
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, declared)
		d := pingDeps(t, repo)
		room := newRoom(t)
		room.MarkPromptCacheRejected()
		ping := d.cachePing(t.Context(), "room", pingRequest(t, room), cachePingDriver(enum.StyleCompletion, svc), prov, declared, svc)
		before := time.Now()
		expiresAt, err := ping(t.Context())
		if err != nil {
			t.Fatalf("ping = %v", err)
		}
		want := entity.DefaultPromptCacheLifetime
		if expiresAt.Before(before.Add(want)) || expiresAt.After(time.Now().Add(want)) {
			t.Fatalf("expiresAt %v not ~start+%v — the inherited refusal must drop the declared 1h", expiresAt, want)
		}
	})

	t.Run("no cache read is an error", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Usage: usageOf(t, 1000, 0, 0, 16)}, nil
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		if _, err := ping(t.Context()); err == nil || !strings.Contains(err.Error(), "did not read") {
			t.Fatalf("ping err = %v, want the no-read verdict", err)
		}
	})

	t.Run("a tenth of the prompt read is an error", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Usage: usageOf(t, 900, 100, 0, 16)}, nil // prompt 1000, read 100
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		if _, err := ping(t.Context()); err == nil {
			t.Fatal("a read under half the prompt must not count as warm")
		}
	})

	t.Run("send error with a full read still succeeds", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Usage: usageOf(t, 0, 1000, 0, 16)}, errors.New("stream broke after usage")
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		if _, err := ping(t.Context()); err != nil {
			t.Fatalf("usage says the cache was read — the Send error must not decide: %v", err)
		}
	})

	t.Run("the attempt lands on neither the room nor its request", func(t *testing.T) {
		message, err := entity.NewMessage(enum.RoleAssistant, "ping")
		if err != nil {
			t.Fatal(err)
		}
		svc := &pingProbeSvc{send: func(_ context.Context, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
			return entity.TextReply{Message: &message, Usage: usageOf(t, 0, 1000, 0, 16), PromptCacheRejected: true}, nil
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		room := newRoom(t)
		request := pingRequest(t, room)
		ping := d.cachePing(t.Context(), "room", request, cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		if _, err := ping(t.Context()); err != nil {
			t.Fatalf("ping = %v", err)
		}
		if msgs := room.Messages(); len(msgs) != 1 || room.Usage() != (valueobject.Usage{}) || room.PromptCacheRejected() {
			t.Fatalf("the ping wrote onto the room: %d messages, usage %+v, refused %v", len(msgs), room.Usage(), room.PromptCacheRejected())
		}
		// The request the ping copied from stays the room's snapshot too.
		if msgs := request.Messages(); len(msgs) != 1 || request.Usage() != (valueobject.Usage{}) || request.PromptCacheRejected() {
			t.Fatalf("the ping wrote onto the request it was given: %d messages, usage %+v, refused %v", len(msgs), request.Usage(), request.PromptCacheRejected())
		}
	})

	t.Run("deleted provider ends the keep-alive before any send", func(t *testing.T) {
		svc := &pingProbeSvc{}
		prov, _ := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repoprovider.NewProviderRepository(t.TempDir(), nil)) // nothing saved
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		if _, err := ping(t.Context()); err == nil {
			t.Fatal("a gone provider must end the keep-alive")
		}
		if svc.calls != 0 {
			t.Fatalf("Send ran %d times for a deleted provider", svc.calls)
		}
	})

	t.Run("moved endpoint ends the keep-alive before any send", func(t *testing.T) {
		svc := &pingProbeSvc{}
		_, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		moved, err := aggregate.NewProvider("gw1", "stub", "http://other.test", enum.StyleCompletion)
		if err != nil {
			t.Fatal(err)
		}
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), &moved, model, svc)
		if _, err := ping(t.Context()); err == nil || !strings.Contains(err.Error(), "endpoint changed") {
			t.Fatalf("ping err = %v, want endpoint changed", err)
		}
		if svc.calls != 0 {
			t.Fatalf("Send ran %d times for a moved endpoint", svc.calls)
		}
	})

	t.Run("output past the byte cap cancels the call", func(t *testing.T) {
		svc := &pingProbeSvc{send: func(ctx context.Context, _ *aggregate.Conversation, onEvent event.TurnEventHandler) (entity.TextReply, error) {
			onEvent(event.NewDeltaEvent(strings.Repeat("x", cachePingMaxOutputBytes+1)))
			return entity.TextReply{}, ctx.Err()
		}}
		prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
		d := pingDeps(t, repo)
		ping := d.cachePing(t.Context(), "room", pingRequest(t, newRoom(t)), cachePingDriver(enum.StyleCompletion, svc), prov, model, svc)
		_, err := ping(t.Context())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ping err = %v, want the canceled call", err)
		}
	})
}

// warmSvc scripts the provider calls the WarmCache reporting tests need:
// every live call appends an assistant line and a cache delta so the warm
// report fires; a call on any other conversation is the compaction
// scratch and gets a plain handoff. canPing makes it a CachePinger.
type warmSvc struct {
	live       *aggregate.Conversation
	calls      int
	scratch    int
	cacheRead  int
	cacheWrite int
	canPing    bool
	toolCalls  int // the first N live calls ask for the "ping" tool
	failCall   int // 1-based live call that returns a non-retryable error; 0 = none
}

func (s *warmSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if s.live != nil && conv != s.live {
		s.scratch++
		m, _ := entity.NewMessage(enum.RoleAssistant, "handoff: earlier turns summarized")
		tr.Message = &m
		return tr, nil
	}
	s.calls++
	if s.calls == s.failCall {
		return tr, apperror.New(401, "provider rejected the key", errors.New("dead credential"))
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	if s.calls <= s.toolCalls {
		tc, err := entity.NewToolCall("call_1", "ping", `{}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	}
	tr.Message = &m
	u, err := valueobject.NewUsage(0, s.cacheRead, s.cacheWrite, 16)
	if err != nil {
		return tr, err
	}
	tr.Usage = tr.Usage.Add(u)
	return tr, nil
}

func (s *warmSvc) CanPingCache(*aggregate.Provider, entity.Model) bool { return s.canPing }

// warmReportFixture builds the Deps a runTurn warm report needs: the
// provider pair persisted for the ping's re-resolve, a real conversation
// store, and a room with enough live history to fold.
func warmReportFixture(t *testing.T, cfg config.ConversationConfig) (Deps, *aggregate.Conversation, *aggregate.Provider, entity.Model) {
	t.Helper()
	model := pingModel(t, "m1")
	prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
	d := Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Providers:   repo,
		Config:      cfg,
	}
	conv := snapRoom(t, d, 0, 4)
	return d, conv, prov, model
}

// warmConfig is the keep-alive-friendly baseline: fold armed, ping armed,
// history comfortably over the token floor.
func warmConfig() config.ConversationConfig {
	return config.ConversationConfig{
		MaxTurnStep:          4,
		CompactKeepTail:      2,
		IdleCompact:          "on",
		IdleCompactMinTokens: 1,
		CacheKeepAlive:       "on",
	}
}

// With idle compaction off the fold is not armed, but a keep-alive-on
// room still reports its warm cache — the ping is the whole point.
func TestWarmCacheOffersPingWithoutFold(t *testing.T) {
	cfg := warmConfig()
	cfg.IdleCompact = "off"
	d, conv, prov, model := warmReportFixture(t, cfg)
	svc := &warmSvc{live: conv, canPing: true, cacheRead: 100, cacheWrite: 50}
	var warm WarmCache
	calls := 0
	d.CacheWarm = func(_ string, w WarmCache) { calls++; warm = w }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if warm.Ping == nil {
		t.Fatal("keep-alive on with a repeatable last request must offer the ping")
	}
	if warm.Foldable {
		t.Fatal("idle_compact off must leave Foldable false")
	}
	if warm.MaxPings != 9 {
		t.Fatalf("MaxPings = %d, want the rate card's 9", warm.MaxPings)
	}
}

// With both off there is nothing worth reporting — no fold, no ping.
func TestWarmCacheSkippedWhenBothOff(t *testing.T) {
	cfg := warmConfig()
	cfg.IdleCompact = "off"
	cfg.CacheKeepAlive = "off"
	d, conv, prov, model := warmReportFixture(t, cfg)
	svc := &warmSvc{live: conv, canPing: true, cacheRead: 100}
	calls := 0
	d.CacheWarm = func(string, WarmCache) { calls++ }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("both off must not report a warm cache, calls = %d", calls)
	}
}

// Keep-alive off leaves the fold as the only warm-cache consumer.
func TestWarmCachePingNilWhenKeepAliveOff(t *testing.T) {
	cfg := warmConfig()
	cfg.CacheKeepAlive = "off"
	d, conv, prov, model := warmReportFixture(t, cfg)
	svc := &warmSvc{live: conv, canPing: true, cacheRead: 100}
	var warm WarmCache
	calls := 0
	d.CacheWarm = func(_ string, w WarmCache) { calls++; warm = w }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if warm.Ping != nil {
		t.Fatal("cache_keep_alive off must leave Ping nil")
	}
	if !warm.Foldable {
		t.Fatal("idle_compact on over foldable history must leave Foldable true")
	}
}

// A turn whose last act was a fold has no request left worth repeating:
// the fold rewrote the prefix the cache was keyed on.
func TestWarmCachePingNilAfterEndFold(t *testing.T) {
	cfg := warmConfig()
	// The tool's image is withheld at the cap while the history is exactly
	// keepTail long, so the fold waits for the message the last call appends
	// and runs after that call.
	cfg.CompactKeepTail = 4
	model := pingModel(t, "m1")
	model.SetMaxImages(4)
	prov, repo := savePingProvider(t, "gw1", "http://provider.test", enum.StyleCompletion, model)
	d := Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Providers:   repo,
		Config:      cfg,
	}
	conv := snapRoom(t, d, 4, 2)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"ping": snapTool{images: 1, name: "ping"}}}
	svc := &warmSvc{live: conv, canPing: true, cacheRead: 100, toolCalls: 1}
	var warm WarmCache
	calls := 0
	d.CacheWarm = func(_ string, w WarmCache) { calls++; warm = w }
	if err := d.runTurn(t.Context(), "room", conv, driver, prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if svc.scratch != 1 {
		t.Fatalf("folds = %d, want the one after the last call", svc.scratch)
	}
	if warm.Ping != nil {
		t.Fatal("a turn that folded after its last call must not offer a ping")
	}
}

// The last call's failure leaves nothing repeatable even though an
// earlier call left the cache warm.
func TestWarmCachePingNilAfterFailedLastCall(t *testing.T) {
	d, conv, prov, model := warmReportFixture(t, warmConfig())
	svc := &warmSvc{live: conv, canPing: true, cacheRead: 100, toolCalls: 1, failCall: 2}
	var warm WarmCache
	calls := 0
	d.CacheWarm = func(_ string, w WarmCache) { calls++; warm = w }
	err := d.runTurn(t.Context(), "room", conv, pingDriver(t), prov, model, svc, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("the failed last call must surface")
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if warm.Ping != nil {
		t.Fatal("a failed last call must not offer a ping")
	}
}

// wireStyle describes one real adapter's request/response shapes for the
// keep-alive wire proof: the cap field its body carries, and the reply a
// scripted call index returns.
type wireStyle struct {
	style    enum.Style
	newSvc   func(calls drepo.ModelCalls) dservice.TextModelService
	capField string
	// respond writes the reply for request index i (0 = the turn's first
	// call, which must ask for the ping tool so a second turn call exists).
	respond func(i int, w http.ResponseWriter)
}

var completionWire = wireStyle{
	style: enum.StyleCompletion,
	newSvc: func(calls drepo.ModelCalls) dservice.TextModelService {
		return textcompletion.New(coretext.Options{Calls: calls})
	},
	// max_completion_tokens is the field the ping's small cap replaces.
	capField: "max_completion_tokens",
	respond: func(i int, w http.ResponseWriter) {
		msg := map[string]any{"role": "assistant", "content": "done"}
		finish := "stop"
		if i == 0 {
			msg = map[string]any{
				"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{
					"id": "call_1", "type": "function",
					"function": map[string]any{"name": "ping", "arguments": "{}"},
				}},
			}
			finish = "tool_calls"
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-x", "object": "chat.completion", "model": "m1",
			"choices": []any{map[string]any{
				"index": 0, "message": msg, "finish_reason": finish,
			}},
			"usage": map[string]any{
				"prompt_tokens": 1000, "completion_tokens": 16, "total_tokens": 1016,
				"prompt_tokens_details": map[string]any{"cached_tokens": 900},
			},
		})
	},
}

var messagesWire = wireStyle{
	style: enum.StyleMessages,
	newSvc: func(calls drepo.ModelCalls) dservice.TextModelService {
		return textmessages.New(coretext.Options{Calls: calls})
	},
	// max_tokens is the field the ping's small cap replaces.
	capField: "max_tokens",
	respond: func(i int, w http.ResponseWriter) {
		content := []any{map[string]any{"type": "text", "text": "done"}}
		stop := "end_turn"
		if i == 0 {
			content = []any{map[string]any{
				"type": "tool_use", "id": "toolu_1", "name": "ping", "input": map[string]any{},
			}}
			stop = "tool_use"
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_x", "type": "message", "role": "assistant",
			"content": content, "stop_reason": stop,
			"usage": map[string]any{
				// input_tokens is the UNCACHED share on this wire — the
				// cache read rides beside it, so a warm prefix reads as
				// mostly cached.
				"input_tokens": 100, "output_tokens": 16,
				"cache_read_input_tokens": 900, "cache_creation_input_tokens": 0,
			},
		})
	},
}

// The keep-alive ping resends the room's last request — the one that
// follows the tool call, so it is not the turn's first — with only the
// output cap changed. Proved on the wire: the ping's body equals the last
// turn call's body once the cap field is deleted.
func TestKeepAlivePingResendsLastRequest(t *testing.T) {
	for _, wire := range []wireStyle{completionWire, messagesWire} {
		t.Run(wire.style.String(), func(t *testing.T) {
			var bodies [][]byte
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				bodies = append(bodies, raw)
				wire.respond(calls, w)
				calls++
			}))
			t.Cleanup(srv.Close)

			model := pingModel(t, "m1")
			prov, providers := savePingProvider(t, "gw1", srv.URL, wire.style, model)
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			callRepo := repomodelcall.New(db)
			svc := wire.newSvc(callRepo)

			convsDir := t.TempDir()
			d := Deps{
				Credentials: testCredentials{}, Heads: NewRoomHeads(),
				SummaryTool: mustSummaryTool(t),
				Convs:       repoconversation.NewConversationRepository(convsDir),
				Providers:   providers,
				Config:      warmConfig(),
			}
			conv := seedRoom(t, d.Convs, "room", "hi")
			driver := pingDriver(t)
			driver.Services = map[enum.Style]dservice.TextModelService{wire.style: svc}

			var warm WarmCache
			warmCalls := 0
			d.CacheWarm = func(_ string, w WarmCache) { warmCalls++; warm = w }
			if err := d.runTurn(t.Context(), "room", conv, driver, prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
				t.Fatal(err)
			}
			if warmCalls != 1 || warm.Ping == nil {
				t.Fatalf("warm report = %d calls, Ping nil=%v — the turn must offer the ping", warmCalls, warm.Ping == nil)
			}

			// The stored room is the ping's whole boundary: snapshot every
			// byte, run the ping, and require them identical afterwards.
			before := roomFiles(t, convsDir)
			if _, err := warm.Ping(t.Context()); err != nil {
				t.Fatalf("ping = %v", err)
			}
			after := roomFiles(t, convsDir)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("the ping touched the stored room")
			}

			// Three requests hit the wire: the turn's tool-call ask, the
			// turn's answer, and the ping. The ping's body is the last
			// turn call's body minus the output cap.
			if len(bodies) != 3 {
				t.Fatalf("wire requests = %d, want 3", len(bodies))
			}
			var lastTurn, pingBody map[string]any
			if err := json.Unmarshal(bodies[1], &lastTurn); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(bodies[2], &pingBody); err != nil {
				t.Fatal(err)
			}
			delete(lastTurn, wire.capField)
			delete(pingBody, wire.capField)
			if !reflect.DeepEqual(lastTurn, pingBody) {
				lastJSON, _ := json.MarshalIndent(lastTurn, "", "  ")
				pingJSON, _ := json.MarshalIndent(pingBody, "", "  ")
				t.Fatalf("ping body differs from the last turn request:\nlast: %s\nping: %s", lastJSON, pingJSON)
			}

			// One model_calls row per send, and the ping's carries the
			// keepalive purpose against the same room.
			rows, err := callRepo.List(t.Context(), drepo.ModelCallQuery{Limit: 200})
			if err != nil {
				t.Fatal(err)
			}
			var purposes []enum.CallPurpose
			for _, row := range rows {
				purposes = append(purposes, row.Purpose)
			}
			want := []enum.CallPurpose{enum.CallPurposeKeepAlive, enum.CallPurposeTurn, enum.CallPurposeTurn}
			if !reflect.DeepEqual(purposes, want) {
				t.Fatalf("model_calls purposes = %v, want %v", purposes, want)
			}
			if rows[0].ConversationID != "room" {
				t.Fatalf("keepalive row conversation = %q, want room", rows[0].ConversationID)
			}
		})
	}
}

// rewriteTo retargets every request at the test server while leaving the
// URL the adapter built — scheme, host, path — visible to the code under
// test. The ChatGPT-plan endpoint is the thing CanPingCache reads; its
// address is not reachable from a test.
type rewriteTo struct {
	target *url.URL
	base   http.RoundTripper
}

func (t rewriteTo) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme = t.target.Scheme
	r.URL.Host = t.target.Host
	return t.base.RoundTrip(r)
}

// The ChatGPT-plan Responses backend takes no output cap, so its request
// can never be repeated cheaply: the warm report offers the fold but no
// ping, end to end through the real adapter.
func TestWarmCachePingNilOnChatGPTBackend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "done"}},
			}},
			"usage": map[string]any{
				"input_tokens": 1000, "output_tokens": 16,
				"input_tokens_details": map[string]any{"cached_tokens": 900},
			},
		})
	}))
	t.Cleanup(srv.Close)
	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	model := pingModel(t, "gpt-5")
	prov, err := aggregate.NewProvider("gw1", "stub", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	prov.DisableStream()
	prov.SetModels([]entity.Model{model})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	svc := textresponses.New(coretext.Options{
		Client: &http.Client{Transport: rewriteTo{target: srvURL, base: http.DefaultTransport}},
	})

	cfg := warmConfig()
	d := Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Providers:   providers,
		Config:      cfg,
	}
	conv := snapRoom(t, d, 0, 4)
	var warm WarmCache
	calls := 0
	d.CacheWarm = func(_ string, w WarmCache) { calls++; warm = w }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, &prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("CacheWarm calls = %d, want 1", calls)
	}
	if warm.Ping != nil {
		t.Fatal("the ChatGPT-plan backend takes no output cap — no ping may be offered")
	}
}
