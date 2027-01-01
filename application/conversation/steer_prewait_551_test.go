package appconversation_test

// #551 regression coverage, real-broker half: every turn id, mailbox, and
// arrival below is the production path — hub.Open transport turns named
// through SendOptions.LiveTurn, bindSteering's mailbox, AcceptSteer's
// named-turn delivery, noteArrival's record, and the control app's public
// HandOff/AwaitHandoff waits. Nothing about turn identity is mocked. The
// fake-arrival half of the same contract lives in
// application/control/fusion_prewait_551_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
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
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// prewaitCredentials resolves bearer material for the API-key provider
// fixtures, the way the production seam does.
type prewaitCredentials struct{}

func (prewaitCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	return appprovider.Bearer{}, nil
}

// prewaitFusions serves the one fusion the rig's lead room names.
type prewaitFusions struct {
	drepo.Fusion
	f *aggregate.Fusion
}

func (r prewaitFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	if r.f == nil || r.f.ID() != id {
		return nil, apperror.NewNotFoundError("fusion "+id, nil)
	}
	return r.f, nil
}

// prewaitGate parks one provider call: entered fires when a request
// carrying the marker reaches the handler, release lets it answer.
type prewaitGate struct {
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (g *prewaitGate) release() { g.once.Do(func() { close(g.gate) }) }

// prewaitRig is the whole #551 stage over real seams: a real
// ConversationApp as rooms/queue/steers/arrival broker, the websocket hub
// as the turn surface, and the control app's public handoff and wait
// paths. The lead provider parks a call whose request names a registered
// marker until the test releases that marker's gate; the side provider
// parks every call until the rig ends, so a side room's turn — and the
// wait's busy signal — outlasts every assertion.
type prewaitRig struct {
	convApp *appconversation.ConversationApp
	hub     *wsconversation.Hub
	control *appcontrol.App

	mu        sync.Mutex
	leadGates map[string]*prewaitGate
	releases  []func()
	sideGate  chan struct{}
	turnSeals []func(bool, error)
	sendDone  []chan error
}

func newPrewaitRig(t *testing.T) *prewaitRig {
	t.Helper()
	ctx := t.Context()
	rig := &prewaitRig{
		leadGates: map[string]*prewaitGate{},
		sideGate:  make(chan struct{}),
	}

	pong := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
	// The lead's provider: a request parks on the gate of the marker it
	// carries. A later turn's request replays earlier turns' text, so the
	// gate is the one whose marker sits LAST in the body — the newest
	// input — not whichever the map happens to visit first. Requests that
	// name no marker (title calls, anything else) answer at once.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := string(body)
		rig.mu.Lock()
		var gate *prewaitGate
		at := -1
		for marker, g := range rig.leadGates {
			if i := strings.LastIndex(text, marker); i > at {
				at, gate = i, g
			}
		}
		rig.mu.Unlock()
		if gate != nil {
			select {
			case gate.entered <- struct{}{}:
			default:
			}
			select {
			case <-gate.gate:
			case <-r.Context().Done():
				return
			}
		}
		pong(w)
	}))
	t.Cleanup(srv.Close)
	// The side's provider: every call parks until the rig ends.
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-rig.sideGate:
		case <-r.Context().Done():
			return
		}
		pong(w)
	}))
	t.Cleanup(sidecar.Close)

	newProvider := func(id, name, url string) aggregate.Provider {
		prov, err := aggregate.NewProvider(id, name, url, enum.StyleCompletion)
		if err != nil {
			t.Fatal(err)
		}
		prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
		prov.DisableStream()
		model, _ := entity.NewModel("m1")
		prov.SetModels([]entity.Model{model})
		return prov
	}
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	for _, p := range []aggregate.Provider{
		newProvider("gw1", "stub-lead", srv.URL),
		newProvider("gw2", "stub-side", sidecar.URL),
	} {
		if err := providers.Save(ctx, &p); err != nil {
			t.Fatal(err)
		}
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	rig.convApp = appconversation.New(
		convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(prewaitCredentials{}),
	)
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rig.convApp.Shutdown(shutdown)
	})
	rig.hub = wsconversation.NewHub(ctx, rig.convApp)
	t.Cleanup(rig.hub.Shutdown)
	// Job-opened turns journal through the hub like socket-admitted ones,
	// so a side room's running turn is what the wait's busy check sees.
	rig.convApp.UseTurnSurface(rig.hub)

	// The fusion the lead room names: a sidekick and a critic, both bound
	// to the gated side provider through their rooms' stored binding.
	f, err := aggregate.NewFusion("fusion_prewait", "PreWait", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leadRuntime, _ := valueobject.NewHarnessBinding("gw1", "m1")
	lead, _ := valueobject.NewFusionSide(leadRuntime, "", nil)
	sideRuntime, _ := valueobject.NewHarnessBinding("gw2", "m1")
	sidekick, _ := valueobject.NewFusionSide(sideRuntime, "", nil)
	if err := f.SetPair(lead, sidekick); err != nil {
		t.Fatal(err)
	}
	critic, _ := valueobject.NewFusionSide(sideRuntime, "high", nil)
	f.SetCritic(critic)

	leadConv, err := aggregate.NewConversation("c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := leadConv.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	leadConv.SetProviderID("gw1")
	leadConv.SetModelID("m1")
	if err := convs.Save(ctx, leadConv); err != nil {
		t.Fatal(err)
	}
	for _, mark := range []struct {
		id   string
		role enum.RoomRole
	}{
		{"c_sidekick", enum.RoomSidekick},
		{"c_critic", enum.RoomCritic},
	} {
		side, err := aggregate.NewConversation(mark.id)
		if err != nil {
			t.Fatal(err)
		}
		if err := side.SetSideOf(mark.role, "c_lead"); err != nil {
			t.Fatal(err)
		}
		side.SetProviderID("gw2")
		side.SetModelID("m1")
		if err := convs.Save(ctx, side); err != nil {
			t.Fatal(err)
		}
	}

	rig.control = appcontrol.New(ctx, rig.convApp, rig.hub, nil, rig.convApp, rig.convApp, nil, nil, nil, nil, nil, nil, nil, nil)
	rig.control.UseFusions(prewaitFusions{f: f}, rig.convApp)

	t.Cleanup(func() { rig.finish() })
	return rig
}

// gateLeadCall parks the lead provider's next request carrying marker —
// the turn's own text — until release runs; finish releases whatever the
// test left parked.
func (r *prewaitRig) gateLeadCall(marker string) *prewaitGate {
	g := &prewaitGate{entered: make(chan struct{}, 1), gate: make(chan struct{})}
	r.mu.Lock()
	r.leadGates[marker] = g
	r.releases = append(r.releases, g.release)
	r.mu.Unlock()
	return g
}

func (r *prewaitRig) waitGate(t *testing.T, g *prewaitGate, what string) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s never reached the lead provider", what)
	}
}

// startSide hands the side room of convID a brief through the same
// enqueue the fusion's queue uses and waits until its turn is live —
// the busy side every wait below parks on.
func (r *prewaitRig) startSide(t *testing.T, convID string) {
	t.Helper()
	handoff := valueobject.NewHandoff(enum.HandoffFirst, "c_lead", "", "")
	if _, err := r.convApp.Enqueue(t.Context(), convID, "", "", "side brief for "+convID, nil, appjob.SendOptions{
		Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff: &handoff,
	}); err != nil {
		t.Fatalf("the side handoff enqueue: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !r.hub.Busy(convID) {
		if time.Now().After(deadline) {
			t.Fatalf("the %s turn never went live", convID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startLeadTurn opens a real hub transport turn on c_lead and runs its
// send beside the test; the returned id is the LiveTurn the turn's
// mailbox binds under — the identity a steer names and a per-turn input
// cursor keys on.
func (r *prewaitRig) startLeadTurn(t *testing.T, text string) (string, chan error) {
	t.Helper()
	handler, seal, id := r.hub.Open("c_lead", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	done := make(chan error, 1)
	go func() {
		// Background, not t.Context(): the test's context dies before
		// cleanups run, and a turn parked on its gate should drain through
		// finish's releases rather than report a cancellation.
		_, err := r.convApp.Send(context.Background(), "c_lead", "gw1", "m1", text, nil, appjob.SendOptions{LiveTurn: id}, handler)
		done <- err
	}()
	r.mu.Lock()
	r.turnSeals = append(r.turnSeals, seal)
	r.sendDone = append(r.sendDone, done)
	r.mu.Unlock()
	return id, done
}

// finish releases every parked provider call, lets the sends and queued
// turns drain, seals the hub journals, and leaves shutdown to the app's
// own cleanup — so a failing assertion never leaves a gated turn holding
// the suite.
func (r *prewaitRig) finish() {
	r.mu.Lock()
	releases := append([]func(){}, r.releases...)
	seals := append([]func(bool, error){}, r.turnSeals...)
	done := append([]chan error{}, r.sendDone...)
	r.mu.Unlock()
	for _, release := range releases {
		release()
	}
	select {
	case <-r.sideGate:
	default:
		close(r.sideGate)
	}
	deadline := time.Now().Add(15 * time.Second)
	for _, d := range done {
		select {
		case <-d:
		case <-time.After(time.Until(deadline)):
		}
	}
	for _, seal := range seals {
		seal(true, nil)
	}
}

func prewaitSteerInput(text, inputID string) valueobject.UserInput {
	return valueobject.UserInput{Text: text, InputID: inputID}
}

func prewaitCheckRelease(t *testing.T, out map[string]any, err error, role enum.RoomRole, preview string) {
	t.Helper()
	if err != nil {
		t.Fatalf("the %s wait never released on the pre-wait steer: %v", role, err)
	}
	if out["released"] != "new_input" || out["status"] != "running" {
		t.Fatalf("out = %v, want released new_input while the %s still works", out, role)
	}
	input, ok := out["input"].(map[string]any)
	if !ok || input["via"] != "steer" || input["preview"] != preview {
		t.Fatalf("input = %v, want the pre-wait steer named", out["input"])
	}
}

// A steer accepted into the lead's ACTIVE turn before the blocking wait
// call must release that wait as new_input — over the real broker, where
// noteArrival records it while awaitReport's snapshot already ran.
func TestPreWaitSteerIntoRunningLeadTurnReleasesWait(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			rig := newPrewaitRig(t)
			rig.startSide(t, "c_"+role.String())
			text := "prewait marker wait " + role.String()
			gate := rig.gateLeadCall(text)
			turnA, _ := rig.startLeadTurn(t, text)
			rig.waitGate(t, gate, "the "+role.String()+" lead turn")
			if _, ok, err := rig.convApp.AcceptSteer(t.Context(), "c_lead", turnA, prewaitSteerInput("steer before the wait", "req-pre")); err != nil || !ok {
				t.Fatal("the steer into the lead's running turn was refused")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := rig.control.AwaitHandoff(ctx, "c_lead", role, false)
			prewaitCheckRelease(t, out, err, role, "steer before the wait")
		})
	}
}

// The same contract on the handoff call itself: sidekick folds a brief
// into its busy room and waits; the critic's idle room takes the queued
// brief and the wait parks on the fresh turn. Either way the pre-wait
// steer must release the call.
func TestPreWaitSteerIntoRunningLeadTurnReleasesHandOff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			rig := newPrewaitRig(t)
			if role.FoldsBriefs() {
				rig.startSide(t, "c_"+role.String())
			}
			text := "prewait marker handoff " + role.String()
			gate := rig.gateLeadCall(text)
			turnA, _ := rig.startLeadTurn(t, text)
			rig.waitGate(t, gate, "the "+role.String()+" lead turn")
			if _, ok, err := rig.convApp.AcceptSteer(t.Context(), "c_lead", turnA, prewaitSteerInput("steer before the handoff", "req-pre")); err != nil || !ok {
				t.Fatal("the steer into the lead's running turn was refused")
			}
			in := appcontrol.HandoffInput{Message: "redirect the " + role.String()}
			if role.TakesCheckpoint() {
				in.Checkpoint = "plan"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := rig.control.HandOff(ctx, "c_lead", role, in, false)
			prewaitCheckRelease(t, out, err, role, "steer before the handoff")
		})
	}
}

// A steer directed at QUEUED turn B while turn A runs must not release
// A's wait; once B begins, B's wait must release for that same steer.
// Turn identity here is the real one: hub.Open turn ids bound through
// LiveTurn, the room worker's FIFO deciding which turn runs, and
// AcceptSteer naming B's mailbox exactly.
func TestPreWaitSteerToQueuedTurnReleasesOnlyItsOwnWait(t *testing.T) {
	rig := newPrewaitRig(t)
	rig.startSide(t, "c_sidekick")

	gateA := rig.gateLeadCall("prewait marker turn A")
	_, doneA := rig.startLeadTurn(t, "prewait marker turn A waits on the sidekick")
	rig.waitGate(t, gateA, "turn A")

	gateB := rig.gateLeadCall("prewait marker turn B")
	turnB, _ := rig.startLeadTurn(t, "prewait marker turn B takes over")
	// Turn B is queued behind A on the room's worker — its send is parked,
	// its mailbox bound, and its steer can already be accepted.
	deadline := time.Now().Add(10 * time.Second)
	for rig.convApp.QueueDepth("c_lead") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("turn B never queued behind turn A")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok, err := rig.convApp.AcceptSteer(t.Context(), "c_lead", turnB, prewaitSteerInput("steer for turn B", "req-b")); err != nil || !ok {
		t.Fatal("the steer into queued turn B was refused")
	}

	// Turn A's wait must not see input accepted into turn B.
	waitA, stopA := context.WithTimeout(t.Context(), 3*time.Second)
	defer stopA()
	if _, err := rig.control.AwaitHandoff(waitA, "c_lead", enum.RoomSidekick, false); err == nil {
		t.Fatal("turn A's wait released on a steer accepted into queued turn B")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("turn A's wait ended for another reason: %v", err)
	}

	// Turn A ends; turn B's job starts and parks inside its provider call.
	gateA.release()
	select {
	case err := <-doneA:
		if err != nil {
			t.Fatalf("turn A: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("turn A never finished")
	}
	rig.waitGate(t, gateB, "turn B")

	// Turn B's wait must release for the steer its own turn accepted.
	waitB, stopB := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopB()
	out, err := rig.control.AwaitHandoff(waitB, "c_lead", enum.RoomSidekick, false)
	prewaitCheckRelease(t, out, err, enum.RoomSidekick, "steer for turn B")
}

// One accepted input releases one wait: the next wait must not report the
// same steer again, and a later accepted steer must release the wait
// after it — atomic consumption, at the real boundary.
func TestPreWaitSteerConsumedOnceAcrossWaits(t *testing.T) {
	rig := newPrewaitRig(t)
	rig.startSide(t, "c_sidekick")
	gate := rig.gateLeadCall("prewait marker consume")
	turnA, _ := rig.startLeadTurn(t, "prewait marker consume waits on the sidekick")
	rig.waitGate(t, gate, "the lead turn")

	if _, ok, err := rig.convApp.AcceptSteer(t.Context(), "c_lead", turnA, prewaitSteerInput("first steer", "req-one")); err != nil || !ok {
		t.Fatal("the first steer into the lead's running turn was refused")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := rig.control.AwaitHandoff(ctx, "c_lead", enum.RoomSidekick, false)
	prewaitCheckRelease(t, out, err, enum.RoomSidekick, "first steer")

	short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop()
	if _, err := rig.control.AwaitHandoff(short, "c_lead", enum.RoomSidekick, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the second wait released on the same input again: %v", err)
	}

	if _, ok, err := rig.convApp.AcceptSteer(t.Context(), "c_lead", turnA, prewaitSteerInput("second steer", "req-two")); err != nil || !ok {
		t.Fatal("the second steer into the lead's running turn was refused")
	}
	out, err = rig.control.AwaitHandoff(ctx, "c_lead", enum.RoomSidekick, false)
	prewaitCheckRelease(t, out, err, enum.RoomSidekick, "second steer")
	input, _ := out["input"].(map[string]any)
	// The named id is the durable acceptance's, not the caller's request
	// id — acceptSteerInput rewrites InputID before the mailbox sees it.
	// What matters is that the LATER steer is the one named.
	if input["preview"] != "second steer" || input["inputId"] == "" {
		t.Fatalf("input = %v, want the later steer named", out["input"])
	}
}
