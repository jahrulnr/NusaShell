package appconversation

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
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
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	toolsummary "github.com/jahrulnr/nusashell/infrastructure/service/tool/summary"
)

// isFoldRequest reports whether conv is the compaction scratch: its
// history carries the handoff instruction, a message no live room ever
// holds. The tool catalog cannot tell the two apart — the summary schema
// rides every room's surface so the turn and the fold send the same
// tools array.
func isFoldRequest(conv *aggregate.Conversation) bool {
	for _, m := range conv.Messages() {
		if strings.Contains(m.Content(), "[CONTEXT THRESHOLD REACHED]") {
			return true
		}
	}
	return false
}

// compactSvc answers the scratch dialogue (the conv carrying the handoff
// instruction) with the checkpoint call, and any other conversation
// normally.
type compactSvc struct{ calls atomic.Int32 }

type environmentCompactSvc struct {
	compactSvc
	scratchEnvironment enum.Environment
	scratchWorkspace   string
}

func (s *environmentCompactSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, model entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	if isFoldRequest(conv) {
		s.scratchEnvironment = conv.Environment()
		s.scratchWorkspace = conv.Workspace()
	}
	return s.compactSvc.Send(ctx, conv, prov, "", "", model, onEvent)
}

// The checkpoint keeps reaching the model as context: its own provenance
// changes what the UI draws, not how the turn is built.
func TestCompactionCheckpointStaysInThePrompt(t *testing.T) {
	svc := &promptSvc{}
	app, _ := compactApp(t, svc, 64_060)
	ctx := t.Context()
	for _, content := range []string{"first", "second"} {
		if _, err := app.Send(ctx, "room", "gw1", "m1", content, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Send(ctx, "room", "gw1", "m1", "third", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	seen := svc.roomPrompt()
	var checkpoint bool
	for _, m := range seen {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeCompaction && strings.Contains(m.Content(), "CHECKPOINT") {
			checkpoint = true
		}
	}
	if !checkpoint {
		t.Fatalf("the turn's prompt lost the checkpoint: %+v", seen)
	}
}

// promptSvc records the messages of the room's own requests — the scratch
// dialogue the fold runs on is a different conversation.
type promptSvc struct {
	compactSvc
	mu   sync.Mutex
	room []entity.Message
}

func (s *promptSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, model entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	if conv.ID() == "room" {
		s.mu.Lock()
		s.room = slices.Clone(conv.Messages())
		s.mu.Unlock()
	}
	return s.compactSvc.Send(ctx, conv, prov, "", "", model, onEvent)
}

func (s *promptSvc) roomPrompt() []entity.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.room
}

func TestManualCompactKeepsEnvironmentAndWorkspace(t *testing.T) {
	local := &compactSvc{}
	app, convs := compactApp(t, local, 0)
	remote := &environmentCompactSvc{}
	app.deps.Docker = func(context.Context, string) (appjob.EnvironmentDriver, error) {
		return appjob.EnvironmentBundle{
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: remote},
			WorkspaceStore: virtualWorkspace{},
		}, nil
	}
	for _, content := range []string{"first", "second"} {
		opts := appjob.SendOptions{}
		if content == "first" {
			opts.Environment, opts.EnvironmentTargetID = enum.EnvironmentDocker, "dkr_1"
			opts.Workspace = "/remote/project"
		}
		if _, err := app.Send(t.Context(), "remote-room", "gw1", "m1", content, nil, opts, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Compact(t.Context(), "remote-room"); err != nil {
		t.Fatal(err)
	}
	if local.calls.Load() != 0 || remote.scratchEnvironment != enum.EnvironmentDocker || remote.scratchWorkspace != "/remote/project" {
		t.Fatalf("compaction crossed drivers: local=%d scratch=%q %q", local.calls.Load(), remote.scratchEnvironment, remote.scratchWorkspace)
	}
	loaded, err := convs.Load(t.Context(), "remote-room")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Environment() != enum.EnvironmentDocker || loaded.Workspace() != "/remote/project" {
		t.Fatalf("compacted binding = %q %q", loaded.Environment(), loaded.Workspace())
	}
}

func (s *compactSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls.Add(1)
	if isFoldRequest(conv) {
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, err := entity.NewToolCall("sum_1", toolsummary.ToolName, `{"text":"CHECKPOINT: earlier turns summarized"}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		return tr, nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// billedFoldSvc answers the fold's first attempt with an empty message and
// usage, then the checkpoint on the second — both attempts bill. The room's
// ordinary turns answer plainly.
type billedFoldSvc struct {
	compactSvc
	folds atomic.Int32
	usage []valueobject.Usage
}

func (s *billedFoldSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, model entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	if !isFoldRequest(conv) {
		return s.compactSvc.Send(ctx, conv, prov, "", "", model, h)
	}
	n := int(s.folds.Add(1))
	u := s.usage[min(n-1, len(s.usage)-1)]
	if n == 1 {
		m, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			return entity.TextReply{}, err
		}
		return entity.TextReply{Message: &m, Usage: u}, nil
	}
	reply, err := s.compactSvc.Send(ctx, conv, prov, "", "", model, h)
	reply.Usage = reply.Usage.Add(u)
	return reply, err
}

// Every fold attempt bills, and each attempt's usage enters the room once
// when the fold commits: the refused attempt's counters and the answered
// checkpoint's, no more.
func TestCompactionUsageIsAppliedOncePerAttempt(t *testing.T) {
	first, err := valueobject.NewUsage(100, 900, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	second, err := valueobject.NewUsage(200, 800, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	svc := &billedFoldSvc{usage: []valueobject.Usage{first, second}}
	app, convs := compactApp(t, svc, 0)
	for _, content := range []string{"first", "second"} {
		if _, err := app.Send(t.Context(), "room", "gw1", "m1", content, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Compact(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	if got := svc.folds.Load(); got != 2 {
		t.Fatalf("fold attempts = %d, want the refused attempt and the checkpoint", got)
	}
	loaded, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if want := first.Add(second); loaded.Usage() != want {
		t.Fatalf("stored usage = %+v, want %+v", loaded.Usage(), want)
	}
}

// overflowSvc answers the first real call normally, 413s on the second —
// the provider's own verdict that our estimate missed — then serves the
// scratch dialogue and the retry.
type overflowSvc struct {
	inner      compactSvc
	realCalls  atomic.Int32
	sawCompact atomic.Bool
}

func (s *overflowSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, m entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if isFoldRequest(conv) {
		s.sawCompact.Store(true)
		return s.inner.Send(ctx, conv, prov, "", "", m, h)
	}
	if s.realCalls.Add(1) == 2 {
		return tr, apperror.New(413, "context overflow", nil)
	}
	return s.inner.Send(ctx, conv, prov, "", "", m, h)
}

func compactApp(t *testing.T, svc dservice.TextModelService, contextWindow int) (*ConversationApp, drepo.Conversation) {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", "http://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk"))
	m, _ := entity.NewModel("m1")
	m.SetContextWindow(contextWindow)
	prov.SetModels([]entity.Model{m})
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	cfg := config.NewConfig()
	cfg.Conversation.CompactKeepTail = 2 // small tail keeps the test history tiny
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		}}, cfg, nil, "", nil, mustSummaryTool(t), WithCredentials(testCredentials{}))
	// Every worker stops — its last job and its OnIdle chain included —
	// before the data directory goes: t.TempDir registered its removal
	// earlier, so it runs after this. Without it an idle fold still in
	// its storage phase writes meta.json.tmp-* into a deleted tree.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app, convs
}

// mustSummaryTool builds the injected compaction contract for test Deps.
func mustSummaryTool(t *testing.T) dservice.Tool {
	t.Helper()
	tool, err := toolsummary.NewSummaryTool()
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestManualCompactAllowsAnotherFoldWhileTailExceedsKeep(t *testing.T) {
	svc := &compactSvc{}
	app, convs := compactApp(t, svc, 0)
	for _, content := range []string{"first", "second"} {
		if _, err := app.Send(t.Context(), "room", "gw1", "m1", content, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if available, err := app.CanCompact(t.Context(), "room"); err != nil || !available {
		t.Fatalf("expected foldable history, available=%v err=%v", available, err)
	}
	if err := app.Compact(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	// The checkpoint plus the kept tail is still longer than keep-tail,
	// so a second explicit fold is a real compaction, not an error.
	if available, err := app.CanCompact(t.Context(), "room"); err != nil || !available {
		t.Fatalf("tail still longer than keep-tail must stay foldable, available=%v err=%v", available, err)
	}
	if err := app.Compact(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	info, err := convs.Info(t.Context(), "room")
	if err != nil || info.SealedSegments != 2 {
		t.Fatalf("second compact sealed segments: %+v %v", info, err)
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "third", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if available, err := app.CanCompact(t.Context(), "room"); err != nil || !available {
		t.Fatalf("new history must permit another compact, available=%v err=%v", available, err)
	}
}

// Proactive: the estimate crosses the window share → the prefix seals
// and the turn answers on the compacted tail.
func TestSendCompactsOverflow(t *testing.T) {
	svc := &compactSvc{}
	// 64_060 total → 60 input allowance → budget 54 at 90% — same headroom as the old 60×90% test.
	app, convs := compactApp(t, svc, 64_060)

	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// Second send: 3 live messages > keepTail 2 → compaction must run.
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "second", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || !strings.Contains(msgs[0].Content(), "CHECKPOINT") {
		t.Fatalf("head must be the continue checkpoint with its own provenance: %+v", msgs[0])
	}
	// It is still no owner words: the transcript never offers to rewrite it.
	if msgs[0].Editable() {
		t.Fatal("the checkpoint must not be editable")
	}
	if conv.Last().Content() != "done" {
		t.Fatalf("compacted turn must still answer: %+v", msgs)
	}
	info, err := convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.SealedSegments != 1 {
		t.Fatalf("prefix must seal exactly once: %+v", info)
	}
}

// deadEndSvc always 413s the real conversation — the provider that means
// it. The scratch dialogue still gets served.
type deadEndSvc struct {
	inner      compactSvc
	sawCompact atomic.Bool
}

func (s *deadEndSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, m entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if isFoldRequest(conv) {
		s.sawCompact.Store(true)
		return s.inner.Send(ctx, conv, prov, "", "", m, h)
	}
	return tr, apperror.New(413, "context overflow", nil)
}

// Termination: a conversation the provider can never fit must not
// compact-loop — exactly one fold, then the 413 propagates.
func TestSend413DoesNotLoop(t *testing.T) {
	svc := &deadEndSvc{}
	app, convs := compactApp(t, svc, 0)

	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "one", nil, appjob.SendOptions{}, nil); err == nil || apperror.As(err).StatusCode() != 413 {
		t.Fatalf("a lone message is unfoldable — 413 must propagate: %v", err)
	}
	if svc.sawCompact.Load() {
		t.Fatal("no compaction may run on a single message")
	}
	// Each failed send leaves one user line — sends two and three stay at
	// or under keepTail, the fourth crosses it → exactly one fold, then
	// the retried call still 413s and must surface, not re-compact.
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "two", nil, appjob.SendOptions{}, nil); err == nil || apperror.As(err).StatusCode() != 413 {
		t.Fatalf("persistent overflow must surface the provider's 413: %v", err)
	}
	if svc.sawCompact.Load() {
		t.Fatal("two user lines must stay under keepTail — no compaction yet")
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "three", nil, appjob.SendOptions{}, nil); err == nil || apperror.As(err).StatusCode() != 413 {
		t.Fatalf("persistent overflow must surface the provider's 413: %v", err)
	}
	if !svc.sawCompact.Load() {
		t.Fatal("the third send must force exactly one compaction")
	}
	// Fourth send: the history crosses keepTail again → one more fold —
	// each turn folds at most once, never loop-compacts within a turn.
	_, err := app.Send(t.Context(), "room", "gw1", "m1", "four", nil, appjob.SendOptions{}, nil)
	if err == nil || apperror.As(err).StatusCode() != 413 {
		t.Fatalf("persistent overflow must surface the provider's 413: %v", err)
	}
	info, _ := convs.Info(t.Context(), "room")
	if info.SealedSegments != 2 {
		t.Fatalf("one segment per failed send may seal — no compact loop: %+v", info)
	}
}

// Reactive: the estimate fails open but the provider reports overflow —
// one forced compaction, then the retry succeeds.
func TestSendCompactsOn413(t *testing.T) {
	svc := &overflowSvc{}
	app, convs := compactApp(t, svc, 0) // unknown window → proactive budget is high; this path tests 413

	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if svc.sawCompact.Load() {
		t.Fatal("compaction must not run on a first overflow-free send")
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "second", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if !svc.sawCompact.Load() {
		t.Fatal("413 must force exactly one compaction")
	}
	conv, _ := convs.Load(t.Context(), "room")
	if conv.Last().Content() != "done" {
		t.Fatalf("retry after compaction must answer: %+v", conv.Messages())
	}
	info, _ := convs.Info(t.Context(), "room")
	if info.SealedSegments != 1 {
		t.Fatalf("sealed: %+v", info)
	}
}

func TestCompactTellsWhatItSealed(t *testing.T) {
	app, _ := compactApp(t, &compactSvc{}, 0)
	var calls int
	var sealed []entity.Message
	app.OnCompacted(func(convID string, msgs []entity.Message) {
		calls++
		sealed = msgs
	})
	for _, content := range []string{"first", "second"} {
		if _, err := app.Send(t.Context(), "room", "gw1", "m1", content, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Compact(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(sealed) == 0 || sealed[0].Content() != "first" {
		t.Fatalf("calls=%d sealed=%d", calls, len(sealed))
	}
}

func TestFailedCompactTellsNothing(t *testing.T) {
	app, _ := compactApp(t, &compactSvc{}, 0)
	called := false
	app.OnCompacted(func(string, []entity.Message) { called = true })
	if err := app.Compact(t.Context(), "nothing-here"); err == nil {
		t.Fatal("compacting an empty room succeeded")
	}
	if called {
		t.Fatal("a failed compaction was announced")
	}
}
