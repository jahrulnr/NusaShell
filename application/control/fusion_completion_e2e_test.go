package appcontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// e2eCredentials resolves bearer material the way the production seam does
// for an API-key provider fixture.
type e2eCredentials struct{}

func (e2eCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	return appprovider.Bearer{}, nil
}

// The whole defect, end to end over the real conversation store: a sidekick
// turn settles while the lead's own turn is running its wait, the wait
// returns that same report, and once the lead's turn ends nothing wakes it —
// the record its settlement parked was already marked read.
func TestSidekickWaitReadEndToEndNoWake(t *testing.T) {
	t.Run("publisher-first", func(t *testing.T) { checkSidekickWaitReadEndToEnd(t, true) })
	t.Run("wait-first", func(t *testing.T) { checkSidekickWaitReadEndToEnd(t, false) })
}

func checkSidekickWaitReadEndToEnd(t *testing.T, publisherFirst bool) {
	t.Helper()
	ctx := t.Context()

	// The lead's provider answers only when the test releases it, so its
	// turn — and with it the room's worker — stays busy for the whole wait,
	// the way a real sidekick_wait call does.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)

	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	model, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{model})

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(ctx, &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	convApp := appconversation.New(
		convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(e2eCredentials{}),
	)
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = convApp.Shutdown(shutdown)
	})

	// The sidekick room: bound to the lead, with the brief and the report a
	// settled handoff leaves behind. Its turn itself already ran — the test
	// settles it through the same hook the finished-turn listener calls.
	side, err := aggregate.NewConversation("c_side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "c_lead"); err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	brief, err := entity.NewMessage(enum.RoleUser, "add the endpoint")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(ctx, "c_side", brief); err != nil {
		t.Fatal(err)
	}
	report, err := entity.NewMessage(enum.RoleAssistant, "the endpoint is added")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(ctx, "c_side", report); err != nil {
		t.Fatal(err)
	}

	hub := wsconversation.NewHub(ctx, convApp)
	t.Cleanup(hub.Shutdown)
	app := New(ctx, convApp, hub, nil, convApp, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseFusions(nil, convApp)
	published := make(chan struct{}, 1)
	app.UseSideCompletions(func(room string, completion dservice.Completion) {
		convApp.OnCompletion(room, completion)
		published <- struct{}{}
	}, convApp.AcknowledgeCompletions)
	publish := func(fact valueobject.TurnFact) {
		t.Helper()
		app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, fact)
		select {
		case <-published:
		case <-time.After(5 * time.Second):
			t.Fatal("the sidekick settlement never reached the completion broker")
		}
	}

	// The lead's turn starts and blocks inside the provider call; Send
	// returns only when the turn ends, so it runs beside the test.
	sent := make(chan error, 1)
	go func() {
		_, err := convApp.Send(ctx, "c_lead", "gw1", "m1", "hand the endpoint off", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the lead's turn never reached the provider")
	}

	// Seal the job journal before its finished listener publishes. The wait
	// must acknowledge the same occurrence on either side of publication.
	_, seal, turnID := hub.Open("c_side", "send", valueobject.TurnOrigin{})
	seq := 1
	fact := sidekickFact(turnID, &seq)
	fact.HandoffReportID = report.ID()
	if !hub.PublishTurnFact(turnID, fact) {
		t.Fatal("the sidekick journal did not accept the finished fact")
	}
	seal(true, nil)
	if publisherFirst {
		publish(fact)
		pending, err := convs.PendingCompletions(ctx, "c_lead")
		if err != nil || len(pending) != 1 {
			t.Fatalf("pending before the wait: %v (err %v)", pending, err)
		}
	}

	// The lead's wait returns that same report — reportSeq 1 is the
	// assistant line's index in the sidekick's history — and marks the
	// parked record read.
	out, err := app.awaitReport(ctx, "c_lead", enum.RoomSidekick, "c_side", 0, time.Minute, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["reportSeq"] != seq {
		t.Fatalf("wait reportSeq = %v, want %d", out["reportSeq"], seq)
	}
	pending, err := convs.PendingCompletions(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("the delivered report's record stayed pending: %+v", pending)
	}

	// The lead's turn ends; the room goes idle. Nothing may queue behind it.
	close(release)
	if err := <-sent; err != nil {
		t.Fatalf("the lead's turn: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for convApp.TurnActive("c_lead") || convApp.QueueDepth("c_lead") > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the lead's turn never went idle")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !publisherFirst {
		publish(fact)
		if pending, err := convs.PendingCompletions(ctx, "c_lead"); err != nil || len(pending) != 0 {
			t.Fatalf("the late publisher added a read report: pending=%+v err=%v", pending, err)
		}
	}
	// The batch window and a wake turn both fit well inside this: a wrongly
	// queued wake would have rendered its record by now.
	time.Sleep(500 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("provider calls = %d, want only the original lead turn", got)
	}
	if depth := convApp.QueueDepth("c_lead"); depth != 0 {
		t.Fatalf("a wake queued behind the lead's turn: depth %d", depth)
	}
	lead, err := convs.Load(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range lead.Messages() {
		if strings.Contains(m.Content(), "Background completions") {
			t.Fatalf("a wake turn wrote a completions record the wait already delivered: %q", m.Content())
		}
	}

	// A distinct occurrence from the same sidekick still wakes the lead.
	_, seal, turnID = hub.Open("c_side", "send", valueobject.TurnOrigin{})
	fact = sidekickFact(turnID, nil)
	if !hub.PublishTurnFact(turnID, fact) {
		t.Fatal("the sidekick journal did not accept the second fact")
	}
	seal(true, nil)
	publish(fact)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pending, err := convs.PendingCompletions(ctx, "c_lead")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 && calls.Load() == 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("a new completion did not wake the lead: provider calls = %d", calls.Load())
}

// brokenOffRig is the whole defect's stage: a lead whose provider the test
// releases, and a sidekick whose provider breaks off mid-report. publish is
// the completion sink's gate — closed, records park; open, they wait — so a
// check chooses which side of the wait's acknowledgement publishes first.
type brokenOffRig struct {
	app         *App
	convApp     *appconversation.ConversationApp
	convs       *repoconversation.ConversationRepository
	hub         *wsconversation.Hub
	entered     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
	calls       *atomic.Int32
	sideCalls   *atomic.Int32
	publish     chan struct{}
}

// free opens the lead provider's gate exactly once: settleLead uses it,
// and a failing check still lets the parked handler answer so the
// server's Close does not wait on it forever.
func (r *brokenOffRig) free() {
	r.releaseOnce.Do(func() { close(r.release) })
}

func newBrokenOffRig(t *testing.T) *brokenOffRig {
	t.Helper()
	ctx := t.Context()

	// The lead's provider answers only when the test releases it, so its
	// turn — and with it the room's worker — stays busy for the whole wait.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)

	// The sidekick's provider streams one partial answer and then ends the
	// body without finish_reason or [DONE]: the adapter reports a truncated
	// upstream stream, and the turn fails with its partial text on the
	// journal — the report a broken-off run still owes the lead.
	var sideCalls atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sideCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"chatcmpl-partial\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial report that broke off\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	t.Cleanup(sidecar.Close)

	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	model, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{model})

	sideProv, err := aggregate.NewProvider("gw2", "stub-partial", sidecar.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	sideProv.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	sideProv.SetModels([]entity.Model{model})

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(ctx, &prov); err != nil {
		t.Fatal(err)
	}
	if err := providers.Save(ctx, &sideProv); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	convApp := appconversation.New(
		convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(e2eCredentials{}),
	)
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = convApp.Shutdown(shutdown)
	})

	// The sidekick room: bound to the lead, on the breaking provider, with
	// no history yet — the handoff's brief is its first line.
	side, err := aggregate.NewConversation("c_side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "c_lead"); err != nil {
		t.Fatal(err)
	}
	side.SetProviderID("gw2")
	side.SetModelID("m1")
	if err := convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}

	hub := wsconversation.NewHub(ctx, convApp)
	t.Cleanup(hub.Shutdown)
	// The job-opened turn journals through the hub like a socket-admitted
	// one, so its finished fact is what the wait and the settlement read.
	convApp.UseTurnSurface(hub)
	app := New(ctx, convApp, hub, nil, convApp, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseFusions(nil, convApp)
	publish := make(chan struct{})
	app.UseSideCompletions(func(room string, completion dservice.Completion) {
		<-publish
		convApp.OnCompletion(room, completion)
	}, convApp.AcknowledgeCompletions)
	hub.OnFinished(func(convID string, _ string, origin valueobject.TurnOrigin, _ bool, err error, fact valueobject.TurnFact) {
		app.SideSettled(convID, origin, err, fact)
	})

	rig := &brokenOffRig{
		app: app, convApp: convApp, convs: convs, hub: hub,
		entered: entered, release: release, calls: &calls, sideCalls: &sideCalls, publish: publish,
	}
	t.Cleanup(rig.free)
	return rig
}

// startLeadTurn runs the lead's send beside the test; its first provider
// call signals entered.
func (r *brokenOffRig) startLeadTurn(t *testing.T) chan error {
	t.Helper()
	sent := make(chan error, 1)
	go func() {
		_, err := r.convApp.Send(t.Context(), "c_lead", "gw1", "m1", "hand the endpoint off", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-r.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the lead's turn never reached the provider")
	}
	return sent
}

// runBrokenOffSidekick hands the brief to the sidekick through the same
// enqueue the fusion's queue uses — the acceptance record, the handoff
// frame, the room's stored binding — and waits for the turn's fact to seal.
// It answers the store facts the wait will compare against: the message
// count before the brief and the report's sequence in the sidekick's
// history.
func (r *brokenOffRig) runBrokenOffSidekick(t *testing.T) (before, reportSeq int) {
	t.Helper()
	ctx := t.Context()
	info, err := r.convs.Info(ctx, "c_side")
	if err != nil {
		t.Fatal(err)
	}
	before = info.MessageCount
	handoff := valueobject.NewHandoff(enum.HandoffFirst, "c_lead", "", "")
	if _, err := r.convApp.Enqueue(ctx, "c_side", "", "", "add the endpoint", nil, appjob.SendOptions{
		Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff: &handoff,
	}); err != nil {
		t.Fatalf("the handoff enqueue: %v", err)
	}

	// The turn must end broken-off: its journal seals with the sidekick
	// mark, which only the deferred report read can pair with a report id.
	deadline := time.Now().Add(15 * time.Second)
	for {
		fact := r.hub.LastFinishedTurn("c_side")
		if fact.HandoffTurnID != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sidekick turn never sealed a marked fact")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r.sideCalls.Load() == 0 {
		t.Fatal("the sidekick turn sealed without calling its provider")
	}

	// The report the wait will name: the domain rule over the stored
	// history, the same read both sides make.
	side, err := r.convs.Load(ctx, "c_side")
	if err != nil {
		t.Fatal(err)
	}
	idx, ok := entity.HandoffReport(side.Messages())
	if !ok {
		t.Fatal("the broken-off turn left no report in the store")
	}
	if side.Terminal() == "completed" {
		t.Fatal("the truncated stream did not fail the turn")
	}
	return before, idx
}

// settleLead releases the lead's provider call and waits for the room to
// go idle.
func (r *brokenOffRig) settleLead(t *testing.T, sent chan error) {
	t.Helper()
	r.free()
	if err := <-sent; err != nil {
		t.Fatalf("the lead's turn: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for r.convApp.TurnActive("c_lead") || r.convApp.QueueDepth("c_lead") > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the lead's turn never went idle")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The batch window and a wake turn both fit well inside this: a wrongly
	// queued wake would have rendered its record by now.
	time.Sleep(500 * time.Millisecond)
}

// awaitDone waits for one parked completion on the lead, or fails.
func (r *brokenOffRig) awaitDone(t *testing.T) []dservice.Completion {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		pending, err := r.convs.PendingCompletions(t.Context(), "c_lead")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) > 0 {
			return pending
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the broken-off sidekick turn never parked its completion")
	return nil
}

// The whole defect, end to end over the real turn path: a sidekick run
// that breaks off mid-report is named by the wait — the deferred store read
// puts the report pointer on the fact on every exit — so the occurrence the
// settlement parks is the one the wait acknowledges, in either publication
// order, and the lead is never woken for it twice.
func TestSidekickBrokenOffRunReadOnce(t *testing.T) {
	t.Run("publisher-first", func(t *testing.T) { checkBrokenOffWait(t, true) })
	t.Run("wait-first", func(t *testing.T) { checkBrokenOffWait(t, false) })
}

func checkBrokenOffWait(t *testing.T, publisherFirst bool) {
	t.Helper()
	ctx := t.Context()
	rig := newBrokenOffRig(t)
	// The completion sink's gate decides which side of the wait's
	// acknowledgement publishes first: open, the settlement cannot park its
	// record until the wait has already read the fact.
	if publisherFirst {
		close(rig.publish)
	}

	sent := rig.startLeadTurn(t)
	before, reportSeq := rig.runBrokenOffSidekick(t)

	if publisherFirst {
		pending := rig.awaitDone(t)
		if len(pending) != 1 || pending[0].Status != "failed" {
			t.Fatalf("the parked completion: %+v", pending)
		}
	}

	// The lead's wait returns the broken-off run's partial report and marks
	// the parked record read — the same occurrence, whichever side published
	// first.
	out, err := rig.app.awaitReport(ctx, "c_lead", enum.RoomSidekick, "c_side", before, time.Minute, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["reportSeq"] != reportSeq {
		t.Fatalf("wait reportSeq = %v, want %d", out["reportSeq"], reportSeq)
	}
	if !strings.Contains(fmt.Sprint(out["report"]), "partial report that broke off") {
		t.Fatalf("wait report = %v", out["report"])
	}
	pending, err := rig.convs.PendingCompletions(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("the delivered report's record stayed pending: %+v", pending)
	}
	if !publisherFirst {
		// The settlement could not park while the wait ran; once it may,
		// the record lands already read — the acknowledgement receipt
		// predates it.
		close(rig.publish)
		time.Sleep(300 * time.Millisecond)
		pending, err = rig.convs.PendingCompletions(ctx, "c_lead")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) != 0 {
			t.Fatalf("the late publisher added a read report: pending=%+v", pending)
		}
	}

	// The lead's turn ends; the room goes idle. Nothing may queue behind it.
	rig.settleLead(t, sent)
	if got := rig.calls.Load(); got != 1 {
		t.Fatalf("provider calls = %d, want only the original lead turn", got)
	}
	if depth := rig.convApp.QueueDepth("c_lead"); depth != 0 {
		t.Fatalf("a wake queued behind the lead's turn: depth %d", depth)
	}
	lead, err := rig.convs.Load(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range lead.Messages() {
		if strings.Contains(m.Content(), "Background completions") {
			t.Fatalf("a wake turn wrote a completions record the wait already delivered: %q", m.Content())
		}
	}
}

// The same broken-off run with no wait at all — the wait:false handoff —
// leaves exactly one completion: failed, naming its reportSeq, and the next
// idle moment still delivers it to the lead.
func TestSidekickBrokenOffRunUnread(t *testing.T) {
	ctx := t.Context()
	rig := newBrokenOffRig(t)
	close(rig.publish)

	sent := rig.startLeadTurn(t)
	_, reportSeq := rig.runBrokenOffSidekick(t)

	pending := rig.awaitDone(t)
	if len(pending) != 1 {
		t.Fatalf("pending completions = %+v, want exactly one", pending)
	}
	c := pending[0]
	if c.Source != "sidekick" || c.ID != "c_side" || c.Status != "failed" {
		t.Fatalf("the parked completion: %+v", c)
	}
	// The detail keeps the report pointer and adds the public reason the
	// turn failed — the lead reads the record cold.
	prefix := fmt.Sprintf("conversationId c_side, reportSeq %d", reportSeq)
	if !strings.HasPrefix(c.Detail, prefix+", ") || strings.TrimSpace(c.Detail[len(prefix)+2:]) == "" {
		t.Fatalf("completion detail = %q, want %q then the failure reason", c.Detail, prefix)
	}
	if !strings.HasPrefix(c.Occurrence, "turn:") || c.Occurrence == "turn:" {
		t.Fatalf("completion occurrence = %q, want the turn's", c.Occurrence)
	}

	// Unread, the record still earns its wake once the lead's turn ends.
	rig.settleLead(t, sent)
	deadline := time.Now().Add(10 * time.Second)
	for rig.calls.Load() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the unread completion never woke the lead: provider calls = %d", rig.calls.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	pending, err := rig.convs.PendingCompletions(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("the wake left the record pending: %+v", pending)
	}
}

// criticRig is the critic's end-to-end stage: the real conversation app,
// store, queue, and turn path, with the fusion's critic bound to a
// recording provider. requests keeps every body the critic's provider
// received, in order.
type criticRig struct {
	app     *App
	convApp *appconversation.ConversationApp
	convs   *repoconversation.ConversationRepository
	mu      sync.Mutex
	bodies  [][]byte
}

func (r *criticRig) requests() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte(nil), r.bodies...)
}

// newCriticRig wires a lead that fronts a fusion whose only exercised side
// is the critic, on criticRoom's room mode, bound to gw2/m2.
func newCriticRig(t *testing.T, room enum.CriticRoom) *criticRig {
	t.Helper()
	ctx := t.Context()

	rig := &criticRig{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rig.mu.Lock()
		rig.bodies = append(rig.bodies, raw)
		rig.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "the critique"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)

	prov, err := aggregate.NewProvider("gw2", "stub-critic", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	model, _ := entity.NewModel("m2")
	prov.SetModels([]entity.Model{model})

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(ctx, &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	convApp := appconversation.New(
		convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(e2eCredentials{}),
	)
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = convApp.Shutdown(shutdown)
	})

	leadRuntime, _ := valueobject.NewHarnessBinding("gw1", "m1")
	leadSide, _ := valueobject.NewFusionSide(leadRuntime, "", nil)
	sideRuntime, _ := valueobject.NewAgentBinding("codex", "gpt-x")
	sidekick, _ := valueobject.NewFusionSide(sideRuntime, "", nil)
	criticRuntime, err := valueobject.NewHarnessBinding("gw2", "m2")
	if err != nil {
		t.Fatal(err)
	}
	critic, err := valueobject.NewFusionSide(criticRuntime, "high", nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := aggregate.NewFusion("fusion_critic", "Critic Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(leadSide, sidekick); err != nil {
		t.Fatal(err)
	}
	f.SetCritic(critic)
	if err := f.SetCriticRoom(room); err != nil {
		t.Fatal(err)
	}

	lead, err := aggregate.NewConversation("c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := lead.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	if err := lead.SetLabel("otter"); err != nil {
		t.Fatal(err)
	}
	lead.SetTitle("Planner")
	if err := convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}

	hub := wsconversation.NewHub(ctx, convApp)
	t.Cleanup(hub.Shutdown)
	convApp.UseTurnSurface(hub)
	app := New(ctx, convApp, hub, nil, convApp, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseFusions(fakeFusions{f: f}, convApp)
	app.UseSideCompletions(convApp.OnCompletion, convApp.AcknowledgeCompletions)
	hub.OnFinished(func(convID string, _ string, origin valueobject.TurnOrigin, _ bool, err error, fact valueobject.TurnFact) {
		app.SideSettled(convID, origin, err, fact)
	})
	rig.app, rig.convApp, rig.convs = app, convApp, convs
	return rig
}

// criticRoomID is the lead's live critic room id.
func (r *criticRig) criticRoomID(t *testing.T) string {
	t.Helper()
	info, ok, err := r.convApp.SideRoom(t.Context(), "c_lead", enum.RoomCritic)
	if err != nil || !ok {
		t.Fatalf("no critic room: ok=%v err=%v", ok, err)
	}
	return info.ID
}

// requestWith returns the recorded provider body carrying needle — the
// turn request that ran that brief.
func (r *criticRig) requestWith(t *testing.T, needle string) []byte {
	t.Helper()
	for _, b := range r.requests() {
		if bytes.Contains(b, []byte(needle)) {
			return b
		}
	}
	t.Fatalf("no provider request carried %q; bodies = %d", needle, len(r.requests()))
	return nil
}

// review hands the critic a checkpointed brief and waits for its critique.
func (r *criticRig) review(t *testing.T, brief, checkpoint string) map[string]any {
	t.Helper()
	out, err := r.app.HandOff(t.Context(), "c_lead", enum.RoomCritic,
		HandoffInput{Message: brief, Checkpoint: checkpoint}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "completed" {
		t.Fatalf("review %q: %v", brief, out)
	}
	return out
}

// Two reviews on the real turn path: the room mode decides what the second
// request carries. new empties the thread first — the provider's second
// request holds nothing of the first review — while reuse keeps it, and
// the room id never changes.
func TestCriticRoomEndToEnd(t *testing.T) {
	t.Run("new", func(t *testing.T) {
		rig := newCriticRig(t, enum.CriticRoomNew)
		rig.review(t, "review the plan", "plan")
		room := rig.criticRoomID(t)
		rig.review(t, "review the result", "result")
		if got := rig.criticRoomID(t); got != room {
			t.Fatalf("the room changed: %s then %s", room, got)
		}
		second := rig.requestWith(t, "review the result")
		if bytes.Contains(second, []byte("review the plan")) {
			t.Fatal("the second request still carries the first review")
		}
		if !bytes.Contains(second, []byte("review the result")) {
			t.Fatal("the second request lacks its own brief")
		}
	})

	t.Run("reuse", func(t *testing.T) {
		rig := newCriticRig(t, enum.CriticRoomReuse)
		rig.review(t, "review the plan", "plan")
		room := rig.criticRoomID(t)
		rig.review(t, "review the result", "result")
		if got := rig.criticRoomID(t); got != room {
			t.Fatalf("the room changed: %s then %s", room, got)
		}
		second := rig.requestWith(t, "review the result")
		if !bytes.Contains(second, []byte("review the plan")) {
			t.Fatal("reuse dropped the first review from the second request")
		}
	})

	// wait:false lands the brief and returns running; critic_wait then
	// collects the same critique the blocking call would have.
	t.Run("wait false then critic_wait", func(t *testing.T) {
		rig := newCriticRig(t, enum.CriticRoomReuse)
		wait := false
		out, err := rig.app.HandOff(t.Context(), "c_lead", enum.RoomCritic,
			HandoffInput{Message: "review the plan", Checkpoint: "plan", Wait: &wait}, false)
		if err != nil {
			t.Fatal(err)
		}
		if out["status"] != "running" || out["delivery"] != "opened" {
			t.Fatalf("wait:false out = %v", out)
		}
		again, err := rig.app.AwaitHandoff(t.Context(), "c_lead", enum.RoomCritic, false)
		if err != nil {
			t.Fatal(err)
		}
		if again["status"] != "completed" {
			t.Fatalf("critic_wait = %v", again)
		}
		if critique, _ := again["critique"].(string); !strings.Contains(critique, "the critique") {
			t.Fatalf("critique = %q", critique)
		}
	})
}
