package job

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// gateSvc answers "done" until fail is set — then every call dies with a
// clean 5xx, the shape a provider outage leaves a turn in: no partial
// reply, a failed outcome the durable hold reads.
type gateSvc struct {
	mu   sync.Mutex
	fail bool
}

func (s *gateSvc) setFail(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = v
}

func (s *gateSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	s.mu.Lock()
	fail := s.fail
	s.mu.Unlock()
	if fail {
		return entity.TextReply{}, apperror.New(500, "upstream exploded", nil)
	}
	var tr entity.TextReply
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		return tr, err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// boundQuestionRoom seeds a harness room already bound to gw1/m1 and
// holding one owner question — the state a room reaches after its first
// successful turn, so every later job resolves the same route. The
// workspace stands in for the folder a real room works in: an automation
// dispatch refuses a room that has none.
func boundQuestionRoom(t *testing.T, convs drepo.Conversation, convID, text string) *aggregate.Conversation {
	t.Helper()
	conv := seedRoom(t, convs, convID, text)
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	conv.SetWorkspace(t.TempDir())
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

// harnessRecoveryDeps wires the harness turn surface on dir's real
// repository — the room's files are the state a restart reopens.
func harnessRecoveryDeps(t *testing.T, dir string, svc dservice.TextModelService) (Deps, *repoconversation.ConversationRepository) {
	t.Helper()
	d := hydrationDeps(t, svc)
	repo := repoconversation.NewConversationRepository(dir)
	d.Convs = repo
	return d, repo
}

// agentRecoveryDeps is the same seam for an agent-bound room.
func agentRecoveryDeps(t *testing.T, dir string, rt dservice.AgentRuntime) (Deps, *repoconversation.ConversationRepository) {
	t.Helper()
	d := honestDeps(t, rt)
	repo := repoconversation.NewConversationRepository(dir)
	d.Convs = repo
	return d, repo
}

// reopenDeps is the same process image over the same room files: a fresh
// repository — and with it a fresh completions adapter — on dir, everything
// else carried over. rt swaps the agent runtime for its second half.
func reopenDeps(d Deps, dir string, rt dservice.AgentRuntime) (Deps, *repoconversation.ConversationRepository) {
	repo := repoconversation.NewConversationRepository(dir)
	d2 := d
	d2.Convs = repo
	d2.Completions = &fileCompletions{repo: repo}
	if rt != nil {
		d2.AgentRuntime = rt
	}
	return d2, repo
}

// recoverySend runs one Send job — the owner's submit — with the given
// turn origin and answers its error.
func recoverySend(t *testing.T, d Deps, convID, text string, kind enum.TurnOriginKind, provider, model string) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ProviderID: provider, ModelID: model, Message: text,
		Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: kind}}}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	return j.Execute(t.Context())
}

// nonOwnerSend runs the automation dispatch a scheduled job would post —
// a real non-owner turn: it is answered, but it is nobody's owner
// carrier, so it neither reads held completions nor releases the hold.
func nonOwnerSend(t *testing.T, d Deps, convID, text, provider, model string) error {
	t.Helper()
	disp := valueobject.NewAutomationDispatch("auto-1", "nightly")
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ProviderID: provider, ModelID: model, Message: text,
		Opts: SendOptions{
			Origin:   valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation},
			Dispatch: &disp,
		}}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	return j.Execute(t.Context())
}

// recoveryResume runs one Resume job with the given turn origin — web is
// the owner's explicit Continue, continue is the harness's own retry.
func recoveryResume(t *testing.T, d Deps, convID string, kind enum.TurnOriginKind) error {
	t.Helper()
	j := &Resume{Deps: d, Ctx: t.Context(),
		ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: kind}}}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	return j.Execute(t.Context())
}

// storedPending is what a restarted process finds waiting in the room.
func storedPending(t *testing.T, dir, convID string) []dservice.Completion {
	t.Helper()
	list, err := repoconversation.NewConversationRepository(dir).PendingCompletions(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// requireCompletionDelivered asserts the owner recovery's contract: every
// named occurrence reached history exactly once as a system reminder, the
// nothing waiting, and the hold released.
func requireCompletionDelivered(t *testing.T, d Deps, dir, convID string, occurrences ...string) {
	t.Helper()
	loaded, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, occ := range occurrences {
		if got := completionReminderCount(t, loaded, occ); got != 1 {
			t.Errorf("reminder count for %s = %d, want exactly 1", occ, got)
		}
	}
	if got := storedPending(t, dir, convID); len(got) != 0 {
		t.Errorf("pending after recovery = %+v, want drained", got)
	}
	info, err := d.Convs.Info(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if info.CompletionWakeHeld() {
		t.Error("the owner recovery left the completion hold standing")
	}
}

// requireHoldKept asserts a non-owner turn left the hold, the parked
// records, and the reminder count exactly where they were: held
// completions are not a machine turn's to read or spend.
func requireHoldKept(t *testing.T, d Deps, dir, convID string, pending int, needle string) {
	t.Helper()
	info, err := d.Convs.Info(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Error("a non-owner turn released the completion hold")
	}
	if got := storedPending(t, dir, convID); len(got) != pending {
		t.Errorf("pending = %d, want %d — the non-owner turn spent a held record", len(got), pending)
	}
	loaded, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if got := completionReminderCount(t, loaded, needle); got != 0 {
		t.Errorf("reminder count for %s = %d, want 0 — held completions are not a machine turn's to read", needle, got)
	}
}

// A 5xx turn failure holds the room's completions for the owner; a
// non-owner turn that succeeds beside them releases nothing; and the
// owner's own "Continue" — a fresh send, not a resume — delivers every
// held record once and clears the hold. Harness runtime.
func TestOwnerSendRecoversHeldCompletionHarness(t *testing.T) {
	dir := t.TempDir()
	svc := &gateSvc{}
	d1, repo1 := harnessRecoveryDeps(t, dir, svc)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-recover-harness"
	boundQuestionRoom(t, repo1, convID, "owner question")

	// The owner's turn dies on a 5xx: durable hold, failed outcome.
	svc.setFail(true)
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "gw1", "m1"); err == nil {
		t.Fatal("the failing provider turn reported success")
	}
	svc.setFail(false)
	info, err := repo1.Info(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("a 5xx failure did not set the durable hold")
	}

	// A finish parks while the hold stands.
	c1 := crashCompletion("turn:t_rec1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	// A separate non-owner turn succeeds and is answered — the hold and
	// the parked record must both survive it untouched.
	if err := nonOwnerSend(t, d1, convID, "status?", "gw1", "m1"); err != nil {
		t.Fatal(err)
	}
	requireHoldKept(t, d1, dir, convID, 1, "reportSeq 1")

	// Reopen — what a restarted process sees — and a distinct later
	// occurrence parks beside the held one.
	d2, repo2 := reopenDeps(d1, dir, nil)
	c2 := crashCompletion("turn:t_rec2", "2")
	if _, err := repo2.SaveCompletions(t.Context(), convID, []dservice.Completion{c2}); err != nil {
		t.Fatal(err)
	}

	// The owner's own Continue is a fresh send: it carries every held
	// record once, leaves nothing waiting, and releases the hold.
	if err := recoverySend(t, d2, convID, "Continue", enum.TurnOriginWeb, "gw1", "m1"); err != nil {
		t.Fatal(err)
	}
	requireCompletionDelivered(t, d2, dir, convID, "reportSeq 1", "reportSeq 2")
}

// The same recovery on an agent room: the owner's Continue reaches the
// agent as its own new input — never as the already-answered non-owner
// prompt — with the held completions riding its context once.
func TestOwnerSendRecoversHeldCompletionAgent(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-recover-agent"
	agentRoom(t, d1, convID, "hello")

	var nonOwnerAnswer string
	rt1.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			nonOwnerAnswer = p.Completions()
		}
		if len(p.Inputs) == 1 && p.Inputs[0].Content() == "work" {
			// The owner's turn dies on the agent's first prompt.
			return apperror.New(500, "agent exploded", nil)
		}
		replyDone(t, p)
		return nil
	}

	// The owner's turn dies on a 5xx: durable hold, failed outcome.
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "", ""); err == nil {
		t.Fatal("the failing agent turn reported success")
	}
	info, err := repo1.Info(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("a 5xx failure did not set the durable hold")
	}

	c1 := crashCompletion("turn:t_recA1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	// A separate non-owner turn succeeds and is answered — and is offered
	// none of the held records.
	nonOwnerAnswer = ""
	if err := nonOwnerSend(t, d1, convID, "status?", "", ""); err != nil {
		t.Fatal(err)
	}
	requireHoldKept(t, d1, dir, convID, 1, "reportSeq 1")
	if nonOwnerAnswer != "" {
		t.Errorf("non-owner prompt completions = %q, want empty — held records are not its to read", nonOwnerAnswer)
	}

	// Reopen, park a distinct later occurrence, and send the owner's
	// Continue: the agent's new input is "Continue" alone — the answered
	// non-owner prompt is never resent as its input.
	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2, repo2 := reopenDeps(d1, dir, rt2)
	c2 := crashCompletion("turn:t_recA2", "2")
	if _, err := repo2.SaveCompletions(t.Context(), convID, []dservice.Completion{c2}); err != nil {
		t.Fatal(err)
	}
	var gotInputs []string
	var gotCompletions string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		for _, in := range p.Inputs {
			gotInputs = append(gotInputs, in.Content())
		}
		if p.Completions != nil {
			gotCompletions = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := recoverySend(t, d2, convID, "Continue", enum.TurnOriginWeb, "", ""); err != nil {
		t.Fatal(err)
	}
	if len(gotInputs) != 1 || gotInputs[0] != "Continue" {
		t.Errorf("agent prompt inputs = %q, want exactly [\"Continue\"] — the answered non-owner prompt must not be resent", gotInputs)
	}
	for _, occ := range []string{"reportSeq 1", "reportSeq 2"} {
		if !strings.Contains(gotCompletions, occ) {
			t.Errorf("agent prompt completions = %q, want held occurrence %s", gotCompletions, occ)
		}
	}
	requireCompletionDelivered(t, d2, dir, convID, "reportSeq 1", "reportSeq 2")
}

// An owner Resume on an actually failed turn is the other honest carrier:
// it reads the held completions its owner-carrier status earns and
// releases the hold on success. Harness runtime.
func TestOwnerResumeDeliversHeldCompletionHarness(t *testing.T) {
	dir := t.TempDir()
	svc := &gateSvc{}
	d1, repo1 := harnessRecoveryDeps(t, dir, svc)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-resume-harness"
	boundQuestionRoom(t, repo1, convID, "owner question")

	svc.setFail(true)
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "gw1", "m1"); err == nil {
		t.Fatal("the failing provider turn reported success")
	}
	svc.setFail(false)
	c1 := crashCompletion("turn:t_res1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	// Reopen, then the owner's explicit resume — web origin, the same
	// carrier a send would be.
	d2, _ := reopenDeps(d1, dir, nil)
	if err := recoveryResume(t, d2, convID, enum.TurnOriginWeb); err != nil {
		t.Fatal(err)
	}
	requireCompletionDelivered(t, d2, dir, convID, "reportSeq 1")
}

// The agent resume resends the failed turn's own unanswered owner input —
// never a later answered line — and carries the held completions once.
func TestOwnerResumeDeliversHeldCompletionAgent(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-resume-agent"
	agentRoom(t, d1, convID, "hello")

	rt1.promptFn = func(p dservice.AgentPrompt) error {
		if len(p.Inputs) == 1 && p.Inputs[0].Content() == "work" {
			return apperror.New(500, "agent exploded", nil)
		}
		replyDone(t, p)
		return nil
	}
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "", ""); err == nil {
		t.Fatal("the failing agent turn reported success")
	}
	c1 := crashCompletion("turn:t_resA1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2, _ := reopenDeps(d1, dir, rt2)
	var gotInputs []string
	var gotCompletions string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		for _, in := range p.Inputs {
			gotInputs = append(gotInputs, in.Content())
		}
		if p.Completions != nil {
			gotCompletions = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := recoveryResume(t, d2, convID, enum.TurnOriginWeb); err != nil {
		t.Fatal(err)
	}
	if len(gotInputs) != 1 || gotInputs[0] != "work" {
		t.Errorf("agent resume inputs = %q, want exactly [\"work\"] — the failed turn's own unanswered prompt", gotInputs)
	}
	if !strings.Contains(gotCompletions, "reportSeq 1") {
		t.Errorf("agent resume completions = %q, want the held occurrence", gotCompletions)
	}
	requireCompletionDelivered(t, d2, dir, convID, "reportSeq 1")
}

// A completed room whose last input was answered refuses a repeated
// resume with 409 — even with a deliverable completion parked, the gate
// precedes every turn: the owner sends instead.
func TestCompletedAnsweredRoomResumeRefused(t *testing.T) {
	dir := t.TempDir()
	svc := &gateSvc{}
	d1, repo1 := harnessRecoveryDeps(t, dir, svc)
	convID := "room-resume-409"
	boundQuestionRoom(t, repo1, convID, "owner question")

	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "gw1", "m1"); err != nil {
		t.Fatal(err)
	}
	// A completion parks unheld — the room completed cleanly, so nothing
	// holds it for the owner; it is simply unread.
	c1 := crashCompletion("turn:t_409", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	err := recoveryResume(t, d1, convID, enum.TurnOriginWeb)
	if err == nil {
		t.Fatal("a repeated resume on a completed+answered room succeeded")
	}
	if got := apperror.As(err).StatusCode(); got != 409 {
		t.Fatalf("resume error status = %d, want 409", got)
	}
	if got := storedPending(t, dir, convID); len(got) != 1 {
		t.Errorf("pending after the refused resume = %+v, want the parked record untouched", got)
	}
}

// The harness's own continuation — TurnOriginContinue, a machine start —
// runs the retried turn without owner-carrier status: it reads none of
// the held completions and its success releases nothing.
func TestMachineResumeKeepsCompletionHoldHarness(t *testing.T) {
	dir := t.TempDir()
	svc := &gateSvc{}
	d1, repo1 := harnessRecoveryDeps(t, dir, svc)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-machine-resume"
	boundQuestionRoom(t, repo1, convID, "owner question")

	svc.setFail(true)
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "gw1", "m1"); err == nil {
		t.Fatal("the failing provider turn reported success")
	}
	svc.setFail(false)
	c1 := crashCompletion("turn:t_mach1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	d2, _ := reopenDeps(d1, dir, nil)
	if err := recoveryResume(t, d2, convID, enum.TurnOriginContinue); err != nil {
		t.Fatal(err)
	}
	requireHoldKept(t, d2, dir, convID, 1, "reportSeq 1")
}

// Same contract on the agent runtime: a machine resume resends the
// unanswered owner line but carries no held completions and clears no
// hold.
func TestMachineResumeKeepsCompletionHoldAgent(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-machine-resume-agent"
	agentRoom(t, d1, convID, "hello")

	rt1.promptFn = func(p dservice.AgentPrompt) error {
		if len(p.Inputs) == 1 && p.Inputs[0].Content() == "work" {
			return apperror.New(500, "agent exploded", nil)
		}
		replyDone(t, p)
		return nil
	}
	if err := recoverySend(t, d1, convID, "work", enum.TurnOriginWeb, "", ""); err == nil {
		t.Fatal("the failing agent turn reported success")
	}
	c1 := crashCompletion("turn:t_machA1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2, _ := reopenDeps(d1, dir, rt2)
	var gotCompletions string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			gotCompletions = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := recoveryResume(t, d2, convID, enum.TurnOriginContinue); err != nil {
		t.Fatal(err)
	}
	if gotCompletions != "" {
		t.Errorf("machine resume completions = %q, want empty — held records are not its to read", gotCompletions)
	}
	requireHoldKept(t, d2, dir, convID, 1, "reportSeq 1")
}

// A failed agent turn whose transcript ends in assistant output still has
// a resumable owner input: Resume skips the trailing partial — in
// production it carries the folded steer as a part — and the receipted
// reminder lines to re-answer the last owner line, delivers the held
// completion once, and never re-sends a reminder whose receipts already
// committed.
func TestOwnerResumeAfterSteerFoldFailureDeliversHeldCompletion(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-resume-steerfold"
	conv, _ := agentRoom(t, d1, convID, "hello")

	// The failed turn's input and tail as the runtime leaves them: the
	// owner's "work" line, the completion-only reminder the accepted steer
	// carried (receipted — already delivered), and the interrupted partial
	// the dead prompt stamped last.
	work, err := entity.NewMessage(enum.RoleUser, "work")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(work)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, work); err != nil {
		t.Fatal(err)
	}
	delivered := crashCompletion("turn:t_fold1", "1")
	appendReminderLine(t, d1, conv,
		entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions([]dservice.Completion{delivered}))),
		completionReceipts([]dservice.Completion{delivered}), true)
	partial, err := entity.NewMessage(enum.RoleAssistant, "partial answer")
	if err != nil {
		t.Fatal(err)
	}
	partial.SetFinishReason(enum.FinishReasonInterrupted)
	conv.Append(partial)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, partial); err != nil {
		t.Fatal(err)
	}
	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := repo1.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	// The finish that landed after the failure waits on the hold.
	held := crashCompletion("turn:t_fold2", "2")
	if _, err := repo1.SaveCompletions(t.Context(), convID, []dservice.Completion{held}); err != nil {
		t.Fatal(err)
	}

	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2, _ := reopenDeps(d1, dir, rt2)
	var gotInputs []string
	var gotCompletions string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		for _, in := range p.Inputs {
			gotInputs = append(gotInputs, in.Content())
		}
		if p.Completions != nil {
			gotCompletions = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := recoveryResume(t, d2, convID, enum.TurnOriginWeb); err != nil {
		t.Fatal(err)
	}
	if len(gotInputs) != 1 || gotInputs[0] != "work" {
		t.Errorf("agent resume inputs = %q, want exactly [\"work\"] — the failed turn's last owner line", gotInputs)
	}
	for _, in := range gotInputs {
		if strings.Contains(in, "reportSeq 1") {
			t.Errorf("resume re-sent the receipted completion reminder: %q", in)
		}
	}
	if !strings.Contains(gotCompletions, "reportSeq 2") {
		t.Errorf("agent resume completions = %q, want the held occurrence", gotCompletions)
	}
	requireCompletionDelivered(t, d2, dir, convID, "reportSeq 2")
}

// The same gate fix without the steer: a failed turn that left only a
// trailing partial assistant reply still resumes the last owner line.
func TestOwnerResumeAfterPartialAssistantReply(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	d1.Completions = &fileCompletions{repo: repo1}
	convID := "room-resume-partial"
	conv, _ := agentRoom(t, d1, convID, "hello")

	work, err := entity.NewMessage(enum.RoleUser, "work")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(work)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, work); err != nil {
		t.Fatal(err)
	}
	partial, err := entity.NewMessage(enum.RoleAssistant, "thinking out loud")
	if err != nil {
		t.Fatal(err)
	}
	partial.SetFinishReason(enum.FinishReasonInterrupted)
	conv.Append(partial)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, partial); err != nil {
		t.Fatal(err)
	}
	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := repo1.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2, _ := reopenDeps(d1, dir, rt2)
	var gotInputs []string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		for _, in := range p.Inputs {
			gotInputs = append(gotInputs, in.Content())
		}
		replyDone(t, p)
		return nil
	}
	if err := recoveryResume(t, d2, convID, enum.TurnOriginWeb); err != nil {
		t.Fatal(err)
	}
	if len(gotInputs) != 1 || gotInputs[0] != "work" {
		t.Errorf("agent resume inputs = %q, want exactly [\"work\"]", gotInputs)
	}
}

// An answered turn is not resumable even when a later wake's preflight
// failure flipped the room's recorded outcome to failed: the trailing
// assistant line is a completed answer — finish reason stop — not the
// interrupted partial a dead attempt leaves, so Resume refuses with the
// same 409 and the provider is never called. Reproduces the review
// finding: settlePreflightOutcome flips a completed room to failed when
// an accepted completion wake dies before its turn starts, and resume
// must not re-answer the prompt that already got its reply.
func TestResumeRefusesAnsweredTurnAfterOutcomeFlip(t *testing.T) {
	dir := t.TempDir()
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1, repo1 := agentRecoveryDeps(t, dir, rt1)
	convID := "room-resume-answered"
	conv, _ := agentRoom(t, d1, convID, "hello")

	// The answered turn as it completed: the owner's "work" line and the
	// assistant's finished reply.
	work, err := entity.NewMessage(enum.RoleUser, "work")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(work)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, work); err != nil {
		t.Fatal(err)
	}
	answer, err := entity.NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	answer.SetFinishReason(enum.FinishReasonStop)
	conv.Append(answer)
	if _, err := d1.Convs.AppendMessage(t.Context(), convID, answer); err != nil {
		t.Fatal(err)
	}

	// The completion wake's preflight 5xx then flipped the recorded
	// outcome — terminal failed, no new input after the answer.
	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := repo1.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	called := false
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		called = true
		replyDone(t, p)
		return nil
	}
	d2, _ := reopenDeps(d1, dir, rt2)
	err = recoveryResume(t, d2, convID, enum.TurnOriginWeb)
	if err == nil {
		t.Fatal("resume re-answered a turn that already has its answer")
	}
	if got := apperror.As(err).StatusCode(); got != 409 {
		t.Fatalf("resume error status = %d, want 409", got)
	}
	if called {
		t.Error("the provider was called for an already-answered turn")
	}
}

// No resumable owner input: a transcript of harness reminders — with or
// without a trailing assistant partial — still refuses Resume with the
// same 409 and never calls the provider.
func TestResumeWithoutOwnerInputStillRefused(t *testing.T) {
	for _, withAssistant := range []bool{false, true} {
		name := "reminders only"
		if withAssistant {
			name = "reminders and partial"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			rt := &steerCompRT{steered: make(chan struct{}, 4)}
			d, repo := agentRecoveryDeps(t, dir, rt)
			convID := "room-resume-noinput-" + name
			conv, err := aggregate.NewConversation(convID)
			if err != nil {
				t.Fatal(err)
			}
			if err := conv.BindAgent("claude"); err != nil {
				t.Fatal(err)
			}
			conv.SetWorkspace(t.TempDir())
			if err := repo.Save(t.Context(), conv); err != nil {
				t.Fatal(err)
			}
			appendReminderLine(t, d, conv,
				entity.ReminderText(entity.RecordReminder("origin", "turn origin: automation")), nil, false)
			if withAssistant {
				partial, err := entity.NewMessage(enum.RoleAssistant, "partial")
				if err != nil {
					t.Fatal(err)
				}
				partial.SetFinishReason(enum.FinishReasonInterrupted)
				conv.Append(partial)
				if _, err := d.Convs.AppendMessage(t.Context(), convID, partial); err != nil {
					t.Fatal(err)
				}
			}
			conv.Fail(valueobject.TurnFailure{Status: 500})
			if err := repo.SaveOutcome(t.Context(), conv); err != nil {
				t.Fatal(err)
			}

			err = recoveryResume(t, d, convID, enum.TurnOriginWeb)
			if err == nil {
				t.Fatal("resume on a room with no owner input succeeded")
			}
			if got := apperror.As(err).StatusCode(); got != 409 {
				t.Fatalf("resume error status = %d, want 409", got)
			}
		})
	}
}
