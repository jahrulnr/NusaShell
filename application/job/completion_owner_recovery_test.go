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
// repository — and with it a fresh sidecar adapter — on dir, everything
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

// requireCompletionDelivered asserts the owner recovery's contract: every
// named occurrence reached history exactly once as a system reminder, the
// sidecar drained, and the hold released.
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
	if got := rawPending(t, dir, convID); len(got) != 0 {
		t.Errorf("sidecar pending after recovery = %+v, want drained", got)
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
	if got := rawPending(t, dir, convID); len(got) != pending {
		t.Errorf("sidecar pending = %d, want %d — the non-owner turn spent a held record", len(got), pending)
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
	// record once, drains the sidecar, and releases the hold.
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
	if got := rawPending(t, dir, convID); len(got) != 1 {
		t.Errorf("sidecar pending after the refused resume = %+v, want the parked record untouched", got)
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
