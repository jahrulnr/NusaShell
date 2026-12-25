package appconversation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// fakeModelCalls is the telemetry sink the guarantee tests read: every
// settled attempt records one row, so a utility call's purpose is asserted
// on the same ledger the usage pages read.
type fakeModelCalls struct {
	mu   sync.Mutex
	rows []valueobject.ModelCall
}

func (f *fakeModelCalls) Record(_ context.Context, c valueobject.ModelCall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, c)
	return nil
}

func (f *fakeModelCalls) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}

func (f *fakeModelCalls) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}

func (f *fakeModelCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *fakeModelCalls) recorded() []valueobject.ModelCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]valueobject.ModelCall(nil), f.rows...)
}

// guaranteeFixture wires the same real JSONL repos and stub upstreams as
// fixture, plus a second provider — the room's gw1 and the utility gw2 —
// and a telemetry sink, so a test can count which upstream each call
// reached and what the recorded row claims.
func guaranteeFixture(t *testing.T, roomHits, utilHits *atomic.Int32) (*ConversationApp, *fakeModelCalls) {
	t.Helper()
	return guaranteeFixtureHandlers(t, countingHandler(roomHits), countingHandler(utilHits))
}

// guaranteeFixtureHandlers is guaranteeFixture with the two stub upstreams'
// handlers chosen by the test.
func guaranteeFixtureHandlers(t *testing.T, roomHandler, utilHandler http.HandlerFunc) (*ConversationApp, *fakeModelCalls) {
	t.Helper()
	roomSrv := httptest.NewServer(roomHandler)
	t.Cleanup(roomSrv.Close)
	utilSrv := httptest.NewServer(utilHandler)
	t.Cleanup(utilSrv.Close)

	provRoom, err := aggregate.NewProvider("gw1", "stub", roomSrv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	provRoom.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	provRoom.DisableStream()
	m1, _ := entity.NewModel("m1")
	provRoom.SetModels([]entity.Model{m1})

	provUtil, err := aggregate.NewProvider("gw2", "stub2", utilSrv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	provUtil.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	provUtil.DisableStream()
	m2, _ := entity.NewModel("m2")
	provUtil.SetModels([]entity.Model{m2})

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	for _, p := range []*aggregate.Provider{&provRoom, &provUtil} {
		if err := providers.Save(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	calls := &fakeModelCalls{}
	app := New(
		repoconversation.NewConversationRepository(t.TempDir()),
		providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{Calls: calls})},
		}},
		config.NewConfig(),
		nil,
		"",
		nil,
		nil,
		WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app, calls
}

// The guarantee the presets exist for: with no utility model assigned —
// models.utility empty, which is what serve wires when it is — Utility is
// a 409 before any provider is resolved. Neither the room's provider nor
// any other is called, and no model_calls row appears.
func TestUtilityWithoutAssignmentNeverReachesAProvider(t *testing.T) {
	var roomHits, utilHits atomic.Int32
	app, calls := guaranteeFixture(t, &roomHits, &utilHits)
	ctx := t.Context()

	_, err := app.Utility(ctx, "room", "system", "user")
	ae, ok := errors.AsType[apperror.IAppError](err)
	if !ok || ae.StatusCode() != 409 {
		t.Fatalf("Utility without an assignment = %v, want the 409", err)
	}
	if _, _, err := app.UtilityWindow(ctx); err == nil {
		t.Fatal("UtilityWindow without an assignment answered nil error")
	} else if ae, ok := errors.AsType[apperror.IAppError](err); !ok || ae.StatusCode() != 409 {
		t.Fatalf("UtilityWindow = %v, want the same 409", err)
	}
	if roomHits.Load() != 0 || utilHits.Load() != 0 {
		t.Fatalf("provider calls: room %d, utility %d — an unassigned utility must call nothing", roomHits.Load(), utilHits.Load())
	}
	if rows := calls.recorded(); len(rows) != 0 {
		t.Fatalf("model_calls rows = %d, want 0 — nothing was asked", len(rows))
	}
}

// Assigned, the utility call reaches exactly the provider models.utility
// names — gw2 here — and never the room's gw1. The recorded row proves the
// call carried purpose=utility through the same telemetry every model
// call does.
func TestUtilityReachesOnlyTheAssignedProvider(t *testing.T) {
	var roomHits, utilHits atomic.Int32
	app, calls := guaranteeFixture(t, &roomHits, &utilHits)
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw2", Model: "m2"} })

	got, err := app.Utility(t.Context(), "room", "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "pong" {
		t.Fatalf("Utility answer = %q, want pong", got)
	}
	if roomHits.Load() != 0 {
		t.Fatalf("the room's provider was called %d times — utility never falls back to it", roomHits.Load())
	}
	if utilHits.Load() != 1 {
		t.Fatalf("utility provider calls = %d, want exactly 1", utilHits.Load())
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Purpose != enum.CallPurposeUtility || row.RuntimeID != "gw2" || row.Model != "m2" || row.Failed {
		t.Fatalf("recorded call = purpose %q runtime %q model %q failed %v — want utility/gw2/m2 ok", row.Purpose, row.RuntimeID, row.Model, row.Failed)
	}
}

// lengthHandler answers every request with an answer cut at the model's
// output limit — finish_reason "length" — and counts the hits.
func lengthHandler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "partial"},
				"finish_reason": "length",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
}

// An answer the model cut at its output limit is a failure, not text: the
// provider path's Utility and GenerateUsage both answer the 502, and the
// usage the call reported still comes back for the caller's books.
func TestUtilityProviderLengthFinishIs502(t *testing.T) {
	var roomHits, utilHits atomic.Int32
	app, _ := guaranteeFixtureHandlers(t, countingHandler(&roomHits), lengthHandler(&utilHits))
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw2", Model: "m2"} })

	if _, err := app.Utility(t.Context(), "room", "system", "user"); apperror.As(err).StatusCode() != 502 {
		t.Fatalf("Utility on a cut answer = %v, want 502", err)
	}
	text, usage, err := app.GenerateUsage(t.Context(), "room", "gw2", "m2", "system", "user")
	if apperror.As(err).StatusCode() != 502 {
		t.Fatalf("GenerateUsage on a cut answer = %v, want 502", err)
	}
	if text != "" {
		t.Fatalf("GenerateUsage returned text %q on a cut answer", text)
	}
	if usage.Total() != 15 {
		t.Fatalf("usage = %+v, want the reported 15 total tokens", usage)
	}
	if utilHits.Load() != 2 {
		t.Fatalf("utility provider calls = %d, want 2", utilHits.Load())
	}
}

// Utility calls carry no conversation of their own: an empty convID works
// on the provider path and still lands its telemetry row.
func TestUtilityProviderEmptyConversationID(t *testing.T) {
	var roomHits, utilHits atomic.Int32
	app, calls := guaranteeFixture(t, &roomHits, &utilHits)
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw2", Model: "m2"} })

	got, err := app.Utility(t.Context(), "", "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "pong" {
		t.Fatalf("Utility answer = %q, want pong", got)
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	if rows[0].Purpose != enum.CallPurposeUtility || rows[0].Failed || rows[0].ConversationID != "" {
		t.Fatalf("recorded call = %+v, want one ok utility row with no conversation", rows[0])
	}
}
