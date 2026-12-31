package appcontrol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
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

// An accepted wait:false handoff whose side turn dies before runtime
// dispatch — here the fusion's sidekick binding names a provider the
// installation does not have, so bindSide repoints the room and resolve
// refuses — still owes the lead exactly one failed completion, with the
// reason reachable. The finished fact must already carry its
// HandoffTurnID: the job marks it once the accepted handoff's identity
// is known, before resolution can fail.
func TestSidekickHandoffFailingBeforeDispatchReportsOnce(t *testing.T) {
	ctx := t.Context()

	// The lead's provider only serves a wake turn: the handoff itself is
	// wait:false, so nothing calls it unless the completion arrives.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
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

	// The fusion's sidekick runs on a provider that does not exist: the
	// side room's next turn rebinds to it and dies at resolve, before any
	// runtime dispatch. The id is unique so the test can prove the reason
	// reaches the lead.
	leadRuntime, _ := valueobject.NewHarnessBinding("gw1", "m1")
	leadSide, _ := valueobject.NewFusionSide(leadRuntime, "", nil)
	sideRuntime, err := valueobject.NewHarnessBinding("gw-vanished-549", "m1")
	if err != nil {
		t.Fatal(err)
	}
	sidekick, err := valueobject.NewFusionSide(sideRuntime, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := aggregate.NewFusion("fusion_missing", "Missing Side", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(leadSide, sidekick); err != nil {
		t.Fatal(err)
	}
	fusions := fakeFusions{f: f}

	convApp := appconversation.New(
		convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(e2eCredentials{}),
		appconversation.WithFusions(fusions),
	)
	t.Cleanup(func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = convApp.Shutdown(shutdown)
	})

	// The lead fronts the fusion; the side room already exists — a second
	// handoff takes the queue path, which is the accepted wait:false case.
	lead, err := aggregate.NewConversation("c_lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := lead.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	lead.SetProviderID("gw1")
	lead.SetModelID("m1")
	if err := convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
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

	hub := wsconversation.NewHub(ctx, convApp)
	t.Cleanup(hub.Shutdown)
	convApp.UseTurnSurface(hub)
	app := New(ctx, convApp, hub, nil, convApp, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseFusions(fusions, convApp)
	app.UseSideCompletions(convApp.OnCompletion, convApp.AcknowledgeCompletions)
	var sideErr atomic.Value
	hub.OnFinished(func(convID string, _ string, origin valueobject.TurnOrigin, _ bool, err error, fact valueobject.TurnFact) {
		if convID == "c_side" && err != nil {
			sideErr.Store(err.Error())
		}
		app.SideSettled(convID, origin, err, fact)
	})

	// The handoff is accepted: wait:false answers running once the brief
	// landed, and the side's turn starts on it.
	wait := false
	out, err := app.HandOff(ctx, "c_lead", enum.RoomSidekick,
		HandoffInput{Message: "add the endpoint", Wait: &wait}, false)
	if err != nil {
		t.Fatalf("the wait:false handoff was refused: %v", err)
	}
	if out["status"] != "running" {
		t.Fatalf("wait:false status = %v, want running", out["status"])
	}

	// The side turn must actually die before dispatch — the failure this
	// case is about, not a handoff that never ran. The sealed journal fact
	// is the turn-end signal; its resolution still reading intended proves
	// the turn never reached the dispatch mark.
	deadline := time.Now().Add(10 * time.Second)
	for {
		fact := hub.LastFinishedTurn("c_side")
		if fact.Resolution != "" {
			break
		}
		if time.Now().After(deadline) {
			info, ierr := convs.Info(ctx, "c_side")
			t.Fatalf("the side turn never sealed: info=%+v infoErr=%v turnActive=%v queue=%d",
				info, ierr, convApp.TurnActive("c_side"), convApp.QueueDepth("c_side"))
		}
		time.Sleep(20 * time.Millisecond)
	}
	fact := hub.LastFinishedTurn("c_side")
	if fact.Resolution != enum.TurnFactIntended {
		t.Fatalf("the side turn reached dispatch (resolution=%q) — this case needs the pre-dispatch failure", fact.Resolution)
	}
	if fact.HandoffTurnID == "" {
		t.Fatal("the accepted handoff's fact carries no turn mark — the settlement cannot name it")
	}

	// Exactly one failed completion reaches the lead, and its detail is
	// non-empty: the reason the handoff died is accessible to the room
	// that asked for it.
	deadline = time.Now().Add(5 * time.Second)
	var pending []dservice.Completion
	for time.Now().Before(deadline) {
		pending, err = convs.PendingCompletions(ctx, "c_lead")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("pending completions on the lead = %+v, want exactly one failed record", pending)
	}
	c := pending[0]
	if c.Source != "sidekick" || c.ID != "c_side" || c.Status != "failed" {
		t.Fatalf("the parked completion: %+v", c)
	}
	if strings.TrimSpace(c.Detail) == "" {
		t.Fatalf("the failed completion carries no accessible reason: %+v", c)
	}
	// "Accessible reason" means someone holding the completion can learn
	// why the handoff died: the missing provider's id must appear in the
	// completion's own detail or in the side room's failure record. The
	// parked record proves the settlement ran, so the turn's own error —
	// captured on the same hook — is already stored here.
	sideRoom, err := convs.Load(ctx, "c_side")
	if err != nil {
		t.Fatal(err)
	}
	sideFailure, sideFailed := sideRoom.Failure()
	t.Logf("side room terminal=%q failure=%+v turnErr=%v", sideRoom.Terminal(), sideFailure, sideErr.Load())
	if msg, _ := sideErr.Load().(string); !strings.Contains(msg, "gw-vanished-549") {
		t.Fatalf("the side turn died on %q, not the missing provider binding — wrong pre-dispatch failure", msg)
	}
	inDetail := strings.Contains(c.Detail, "gw-vanished-549")
	inRoom := sideFailed && strings.Contains(sideFailure.Message, "gw-vanished-549")
	if !inDetail && !inRoom {
		t.Fatalf("the failure reason is not accessible: detail=%q roomFailure=%+v (ok=%v)", c.Detail, sideFailure, sideFailed)
	}

	// The record is the delivery: the lead's wake reads it and the room
	// goes back to quiet with nothing left pending.
	deadline = time.Now().Add(10 * time.Second)
	for {
		left, perr := convs.PendingCompletions(ctx, "c_lead")
		if calls.Load() >= 1 && perr == nil && len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the failed completion never reached the lead: provider calls = %d", calls.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	lead, err = convs.Load(ctx, "c_lead")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range lead.Messages() {
		if strings.Contains(m.Content(), "Background completions") && strings.Contains(m.Content(), "sidekick c_side") {
			found = true
		}
	}
	if !found {
		t.Fatal("the lead's history holds no completion record naming the failed sidekick")
	}
}
