package appconversation

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// These tests pin the #309 contract: a send override that fails to resolve
// never rewrites the room's durable binding, a successful override commits
// like any turn, and a parked or idle-applied pick keeps its pending-generation
// semantics across the failure. The failed send's durable acceptance record is
// a separate concern (its redrain loop is ticket #311), so the durable-path
// test recalls the record it leaves rather than exercising the loop.

func webSendOpts() appjob.SendOptions {
	return appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
}

// catalogModels replaces gw1's model list and saves it: a parked pick is
// validated against the provider's catalog when it arrives, so the picks a
// test parks must name models the provider actually offers.
func catalogModels(t *testing.T, app *ConversationApp, prov *aggregate.Provider, ids ...string) {
	t.Helper()
	models := make([]entity.Model, 0, len(ids))
	for _, id := range ids {
		m, err := entity.NewModel(id)
		if err != nil {
			t.Fatal(err)
		}
		models = append(models, m)
	}
	prov.SetModels(models)
	if err := app.deps.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
}

// providerGate records the model id of every completion request upstream and
// can hold the turn inside the provider call — the busy window a pick parks
// in. Once free is closed every later request passes.
type providerGate struct {
	mu      sync.Mutex
	models  []string
	hold    atomic.Bool
	entered chan struct{}
	free    chan struct{}
	once    sync.Once
}

func newProviderGate() *providerGate {
	return &providerGate{entered: make(chan struct{}), free: make(chan struct{})}
}

func (g *providerGate) handler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	g.mu.Lock()
	g.models = append(g.models, body.Model)
	g.mu.Unlock()
	if g.hold.Load() {
		g.once.Do(func() { close(g.entered) })
		<-g.free
	}
	okHandler(w, r)
}

func (g *providerGate) lastModel() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.models) == 0 {
		return ""
	}
	return g.models[len(g.models)-1]
}

func (g *providerGate) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.models)
}

// holdTurn posts a send and holds it inside the provider call until the
// returned release runs — the room's busy window, taken through the real turn
// path so a pick taken meanwhile parks exactly as it does for an owner.
func holdTurn(t *testing.T, app *ConversationApp, gate *providerGate, convID string) (release func()) {
	t.Helper()
	gate.hold.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), convID, "", "", "hold on", nil, webSendOpts(), nil)
		done <- err
	}()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the held turn never reached the provider")
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			close(gate.free)
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("the held turn failed: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Error("the held turn never finished after it was released")
			}
		})
	}
}

// A send override naming a provider that does not exist fails before the room
// is touched: the durable binding survives in the live repository and in a
// fresh repository over the same tree — the restart's view. The failed send's
// acceptance record is recalled so the room goes quiet; what the record itself
// does next is #311's scope, not this contract's.
func TestFailedOverrideKeepsBindingAcrossRepositoryReload(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()

	if _, err := app.Send(ctx, "room", "gw1", "m1", "first", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	res, err := app.Send(ctx, "room", "gw-typo", "m1", "bad", nil, webSendOpts(), nil)
	if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("send with unknown provider override = %v, want 404", err)
	}
	if res.UserMessagePersisted {
		t.Fatal("a send that never resolved must not persist its user line")
	}
	if res.InputID == "" {
		t.Fatal("the durable composition recorded no acceptance for the failed send")
	}
	if err := app.deps.Inputs.Recall(ctx, res.InputID, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec, err := app.deps.Inputs.Get(ctx, res.InputID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("failed send's record = %s, want recalled", rec.Status())
	}
	waitIdle(t, app, "room")

	conv, err := app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m1" {
		t.Fatalf("binding after failed override = %s/%s, want gw1/m1", conv.ProviderID(), conv.ModelID())
	}
	fresh := repoconversation.NewConversationRepository(dir)
	conv, err = fresh.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m1" {
		t.Fatalf("binding after repository reload = %s/%s, want gw1/m1", conv.ProviderID(), conv.ModelID())
	}
}

// The same refusal for a model the bound provider does not offer: resolution
// fails before the room's binding is ever written, so gw1/m1 survives.
func TestFailedOverrideMissingModelKeepsBinding(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()

	if _, err := app.Send(ctx, "room", "gw1", "m1", "first", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	res, err := app.Send(ctx, "room", "gw1", "m-typo", "bad", nil, webSendOpts(), nil)
	if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("send with unknown model override = %v, want 404", err)
	}
	if res.UserMessagePersisted {
		t.Fatal("a send that never resolved must not persist its user line")
	}
	conv, err := app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m1" {
		t.Fatalf("binding after failed override = %s/%s, want gw1/m1", conv.ProviderID(), conv.ModelID())
	}
}

// A valid override commits like any successful turn — the room keeps the
// route it ran. A later override that cannot resolve is a deliberate pick,
// not a dead binding: the configured role fallback must not answer it. Were
// it to fire, the turn would succeed on gw-fallback and leave a notice —
// the error and the empty notice list are the proof it did not.
func TestSuccessfulOverrideCommitsAndFailedOverrideDoesNotFallBack(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app, _, _, _ := fallbackFixture(t, role)
	ctx := t.Context()

	if _, err := app.Send(ctx, "room", "gw-old", "m-old", "first", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "room", "gw-fallback", "m-fallback", "second", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw-fallback" || conv.ModelID() != "m-fallback" {
		t.Fatalf("committed override = %s/%s, want gw-fallback/m-fallback", conv.ProviderID(), conv.ModelID())
	}

	res, err := app.Send(ctx, "room", "gw-typo", "mx", "third", nil, webSendOpts(), nil)
	if err == nil {
		t.Fatal("failed override returned success — the role fallback answered it")
	}
	if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("failed override = %v, want 404", err)
	}
	if res.UserMessagePersisted {
		t.Fatal("a send that never resolved must not persist its user line")
	}
	conv, err = app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw-fallback" || conv.ModelID() != "m-fallback" {
		t.Fatalf("binding after failed override = %s/%s, want gw-fallback/m-fallback", conv.ProviderID(), conv.ModelID())
	}
	msgs, err := app.History(ctx, "room", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(fallbackNotices(msgs)); n != 0 {
		t.Fatalf("fallback notices = %d, want none — a deliberate failed override must not fall back", n)
	}
}

// A pick parked while a turn runs is the next turn's runtime. A send whose
// override cannot resolve applies that pick in memory, then fails before the
// room is saved — the pick must still be parked for the turn after, and the
// persisted binding must not have moved.
func TestFailedSendLeavesParkedSelectionForNextTurn(t *testing.T) {
	gate := newProviderGate()
	app, prov := fixtureAt(t, t.TempDir(), gate.handler, nil)
	catalogModels(t, app, prov, "m1", "m2", "m3")
	ctx := t.Context()

	if _, err := app.Send(ctx, "room", "gw1", "m1", "first", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	release := holdTurn(t, app, gate, "room")
	defer release()

	parked, err := pickWhileBusy(t, "a turn ran", func() (bool, error) {
		return app.Annotate(ctx, "room", Annotation{Runtime: harnessBinding(t, "gw1", "m2")})
	})
	if err != nil || !parked {
		t.Fatalf("first pick = parked %v, %v — want it taken for the next turn", parked, err)
	}
	// The newer pick replaces the parked generation's runtime fields whole.
	parked, err = pickWhileBusy(t, "a turn ran", func() (bool, error) {
		return app.Annotate(ctx, "room", Annotation{Runtime: harnessBinding(t, "gw1", "m3")})
	})
	if err != nil || !parked {
		t.Fatalf("second pick = parked %v, %v", parked, err)
	}
	sel, ok, err := app.Pending(ctx, "room")
	if err != nil || !ok || sel.ProviderID() != "gw1" || sel.ModelID() != "m3" {
		t.Fatalf("pending = %+v, %v, %v — want the last pick gw1/m3", sel, ok, err)
	}

	release()
	waitIdle(t, app, "room")

	// The failed send resolves nothing: it must not spend the parked pick
	// nor move the persisted binding.
	if _, err := app.Send(ctx, "room", "gw-typo", "mx", "bad", nil, webSendOpts(), nil); err == nil {
		t.Fatal("send with unknown provider override succeeded")
	}
	sel, ok, err = app.Pending(ctx, "room")
	if err != nil || !ok || sel.ModelID() != "m3" {
		t.Fatalf("pending after failed send = %+v, %v, %v — the parked pick must survive", sel, ok, err)
	}
	conv, err := app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m1" {
		t.Fatalf("binding after failed send = %s/%s, want gw1/m1", conv.ProviderID(), conv.ModelID())
	}

	// The turn after runs the pick the failed send left parked — and only
	// then does the file clear.
	if _, err := app.Send(ctx, "room", "", "", "next", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	conv, err = app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m3" {
		t.Fatalf("binding after the next turn = %s/%s, want gw1/m3", conv.ProviderID(), conv.ModelID())
	}
	if got := gate.lastModel(); got != "m3" {
		t.Fatalf("last provider request model = %q, want m3 — the parked pick never ran", got)
	}
	if n := gate.count(); n != 3 {
		t.Fatalf("upstream requests = %d, want 3 — the failed send must never reach the provider", n)
	}
	if _, ok, _ := app.Pending(ctx, "room"); ok {
		t.Fatal("the applied pick still waits")
	}
}

// An idle pick applies at once and supersedes the parked generation it covers;
// a failed send afterwards must not resurrect the older pick nor move the
// binding the idle pick wrote.
func TestFailedSendLeavesIdlePickOverParkedGeneration(t *testing.T) {
	gate := newProviderGate()
	app, prov := fixtureAt(t, t.TempDir(), gate.handler, nil)
	catalogModels(t, app, prov, "m1", "m2", "m3")
	ctx := t.Context()

	if _, err := app.Send(ctx, "room", "gw1", "m1", "first", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	release := holdTurn(t, app, gate, "room")
	defer release()

	parked, err := pickWhileBusy(t, "a turn ran", func() (bool, error) {
		return app.Annotate(ctx, "room", Annotation{Runtime: harnessBinding(t, "gw1", "m2")})
	})
	if err != nil || !parked {
		t.Fatalf("busy pick = parked %v, %v", parked, err)
	}
	release()
	waitIdle(t, app, "room")

	// Idle now: the explicit pick is the room's value and the parked
	// generation's runtime fields are superseded.
	parked, err = app.Annotate(ctx, "room", Annotation{Runtime: harnessBinding(t, "gw1", "m3")})
	if err != nil {
		t.Fatal(err)
	}
	if parked {
		t.Fatal("an idle pick is the room's value now — nothing may park it")
	}
	if _, ok, _ := app.Pending(ctx, "room"); ok {
		t.Fatal("the superseded generation still waits")
	}
	conv, err := app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m3" {
		t.Fatalf("binding after idle pick = %s/%s, want gw1/m3", conv.ProviderID(), conv.ModelID())
	}

	if _, err := app.Send(ctx, "room", "gw-typo", "mx", "bad", nil, webSendOpts(), nil); err == nil {
		t.Fatal("send with unknown provider override succeeded")
	}
	conv, err = app.deps.Convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ProviderID() != "gw1" || conv.ModelID() != "m3" {
		t.Fatalf("binding after failed send = %s/%s, want gw1/m3", conv.ProviderID(), conv.ModelID())
	}
	if _, ok, _ := app.Pending(ctx, "room"); ok {
		t.Fatal("the failed send resurrected a superseded pick")
	}

	if _, err := app.Send(ctx, "room", "", "", "next", nil, webSendOpts(), nil); err != nil {
		t.Fatal(err)
	}
	if got := gate.lastModel(); got != "m3" {
		t.Fatalf("last provider request model = %q, want m3 — the stale parked pick won", got)
	}
}
