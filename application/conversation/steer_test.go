package appconversation

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// gatedTool blocks in Execute until released — the deterministic window
// in which a steer is delivered mid-turn.
type gatedTool struct {
	entered chan struct{}
	release chan struct{}
}

func (g *gatedTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("gated", "blocks until released", nil, true, enum.ToolPermissionAgent)
	return s
}

func (g *gatedTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	// Buffered and non-blocking: a turn that runs the tool twice — a resume
	// finishing the call an interrupted send left behind — must not panic on
	// a second close, and the first entry is the one the test waits for.
	select {
	case g.entered <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
		return dservice.ToolResult{Text: "tool output"}, nil
	case <-ctx.Done():
		return dservice.ToolResult{}, ctx.Err()
	}
}

// gatedScriptSvc demands the gated tool on call 1 and records the last
// two message contents call 2 sees — the folded steer and the context
// record that trails it.
type gatedScriptSvc struct {
	calls    atomic.Int32
	lastSeen string
	prevSeen string
}

func (s *gatedScriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	var m entity.Message
	if s.calls.Add(1) == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "need a tool")
		tc, err := entity.NewToolCall("call_1", "gated", "{}", enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		msgs := conv.Messages()
		s.lastSeen = msgs[len(msgs)-1].Content()
		s.prevSeen = msgs[len(msgs)-2].Content()
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	tr.Message = &m
	return tr, nil
}

// gatedStack wires a room bound to the scripted provider and the gated
// tool — the send parks inside the tool until released, giving steer
// and recall a live turn to act on.
func gatedStack(t *testing.T) (*ConversationApp, *repoconversation.ConversationRepository, *gatedTool, *gatedScriptSvc) {
	t.Helper()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	tool := &gatedTool{entered: entered, release: release}
	svc := &gatedScriptSvc{}
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
			Tools:    map[string]dservice.Tool{"gated": tool},
		}},
		config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	// A follow-up turn may outlive the test body; its worker stops before the
	// data directory goes.
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	seed, _ := aggregate.NewConversation("room")
	seed.SetTools([]valueobject.ToolSchema{tool.Schema()})
	seed.SetProviderID("gw1")
	seed.SetModelID("m1")
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	return app, convs, tool, svc
}

// Steer delivered while a tool call runs folds into history ahead of
// the next provider call — the room's worker relays it to the job.
func TestSteerFoldsIntoRunningTurn(t *testing.T) {
	app, convs, tool, svc := gatedStack(t)

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	<-tool.entered // the tool call is mid-execution — the turn is live

	if err := app.Steer(t.Context(), "room", "also check X"); err != nil {
		t.Fatal(err)
	}
	close(tool.release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	// user / assistant+gated call / folded steer / assistant done — the
	// committed head carries the workspace section, so no pin record
	// trails the editable line anymore.
	if len(msgs) != 4 || msgs[2].Role() != enum.RoleUser || msgs[2].Content() != "also check X" {
		t.Fatalf("steer did not fold into history: %d msgs", len(msgs))
	}
	if svc.prevSeen != "need a tool" || svc.lastSeen != "also check X" {
		t.Fatalf("second provider call saw prev=%q last=%q, want the tool turn then the steer", svc.prevSeen, svc.lastSeen)
	}
}

// Recall takes the pending steer back before the fold — the turn never
// sees it and nothing lands in history.
func TestRecallSteer(t *testing.T) {
	app, convs, tool, svc := gatedStack(t)

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	<-tool.entered

	if err := app.Steer(t.Context(), "room", "take this back"); err != nil {
		t.Fatal(err)
	}
	got, ok := app.RecallSteer("room")
	if !ok || got != "take this back" {
		t.Fatalf("recall = %q,%v", got, ok)
	}
	close(tool.release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Messages()) != 3 {
		t.Fatalf("recalled steer entered history: %d msgs", len(conv.Messages()))
	}
	if svc.lastSeen != "need a tool" {
		t.Fatalf("recalled steer reached the model: last=%q", svc.lastSeen)
	}
	if _, ok := app.RecallSteer("room"); ok {
		t.Fatal("nothing pending must report no recall")
	}
}

// parkedSvc blocks its first provider call until released and ignores
// cancellation — a call already in flight when the owner preempts the turn.
// The second call answers and records the tail it saw.
type parkedSvc struct {
	entered  chan struct{}
	release  chan struct{}
	calls    atomic.Int32
	lastSeen string
}

func (s *parkedSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if s.calls.Add(1) == 1 {
		select {
		case s.entered <- struct{}{}:
		default:
		}
		<-s.release
		m, _ := entity.NewMessage(enum.RoleAssistant, "first answer")
		m.SetFinishReason(enum.FinishReasonStop)
		tr.Message = &m
		return tr, nil
	}
	msgs := conv.Messages()
	s.lastSeen = msgs[len(msgs)-1].Content()
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// parkedStack wires a room whose provider call parks until released — the
// window in which a preempting resume waits behind the turn it cut.
func parkedStack(t *testing.T) (*ConversationApp, *repoconversation.ConversationRepository, *parkedSvc) {
	t.Helper()
	svc := &parkedSvc{entered: make(chan struct{}, 1), release: make(chan struct{})}
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		}},
		config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	// A follow-up turn may outlive the test body; its worker stops before the
	// data directory goes.
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	seed, _ := aggregate.NewConversation("room")
	seed.SetProviderID("gw1")
	seed.SetModelID("m1")
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-svc.release:
		default:
			close(svc.release)
		}
	})
	return app, convs, svc
}

// A resume the transport named is steerable before it runs: the app binds its
// mailbox to that turn id, so a steer naming the turn lands on the resume —
// not on the job the worker is still unwinding, and not on the room queue.
func TestResumeTurnBindsItsMailboxBeforeItRuns(t *testing.T) {
	app, convs, svc := parkedStack(t)

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	<-svc.entered // the send is inside its provider call: the worker is busy

	resumed := make(chan error, 1)
	go func() {
		resumed <- app.Resume(t.Context(), "room", "gw1", "m1", appjob.SendOptions{LiveTurn: "t_resume"}, nil)
	}()
	// The binding is written before the job is posted, so it exists while the
	// resume still waits behind the send it preempted. Without it a steer
	// naming the turn falls through to the worker's running job — the
	// unwinding send — and is refused, which is the composer's "Add to queue"
	// only.
	waitFor(t, "the resume's mailbox binding", func() bool {
		box, _ := app.steeringFor("room", "t_resume")
		return box != nil
	})
	receipt, ok, err := app.AcceptSteer(t.Context(), "room", "t_resume", valueobject.UserInput{Text: "also X", InputID: "st-1"})
	if err != nil || !ok || receipt == nil {
		t.Fatal("the queued resume refused a steer naming its turn")
	}

	close(svc.release)
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the preempted send reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the preempted send never finished")
	}
	select {
	case err := <-resumed:
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the resume never finished")
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	folded := false
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Content() == "also X" {
			folded = true
		}
	}
	if !folded {
		t.Fatalf("the steer never folded into the resumed turn: %d msgs", len(conv.Messages()))
	}
	if svc.lastSeen != "also X" {
		t.Fatalf("the resumed provider call saw %q, want the folded steer", svc.lastSeen)
	}
}

// A turn-named mailbox can outlive its job in the transport binding. Once the
// job has sealed it, that binding is a dead turn: exact-turn input falls back
// to the room queue unchanged instead of being acked into memory nobody reads.
func TestSealedBoundSteeringFallsBackInsteadOfBuffering(t *testing.T) {
	app, _ := fixture(t, okHandler)
	box := appjob.NewSteeringInput()
	release := app.bindSteering("room", "turn-stale", box)
	defer release()

	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "go", nil, appjob.SendOptions{Steering: box}, nil); err != nil {
		t.Fatal(err)
	}
	if open, _ := box.Available(0); open {
		t.Fatal("the completed turn's mailbox did not seal")
	}
	arrivals := app.LastArrival("room").Seq

	if receipt, ok, err := app.AcceptSteer(t.Context(), "room", "turn-stale", valueobject.UserInput{Text: "late exact", InputID: "st-exact"}); err != nil || ok || receipt != nil {
		t.Fatalf("sealed exact-turn steer accepted receipt=%v ok=%v err=%v", receipt, ok, err)
	}
	taken, record, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{Text: "late room", InputID: "st-room"})
	if err != nil {
		t.Fatalf("sealed steer produced an error instead of fallback: %v", err)
	}
	if taken || record != nil {
		t.Fatalf("sealed steer taken=%v record=%v, want fallback", taken, record)
	}
	if box.RecallID("st-exact") || box.RecallID("st-room") {
		t.Fatal("a refused steer was buffered in the sealed mailbox")
	}
	if got := app.LastArrival("room").Seq; got != arrivals {
		t.Fatalf("refused steers counted as arrivals: before=%d after=%d", arrivals, got)
	}
}

// With no running turn there is nothing to steer into — 404, and an
// empty steer is rejected at the boundary.
func TestSteerNothingRunning(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if err := app.Steer(t.Context(), "room", "hi"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("steer with no worker → %v, want 404", err)
	}
	if err := app.Steer(t.Context(), "room", "   "); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty steer → %v, want 400", err)
	}
	if _, ok := app.RecallSteer("room"); ok {
		t.Fatal("recall on an idle room must report nothing")
	}
}
