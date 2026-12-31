package job

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// fileCompletions adapts a room's real completions sidecar to the job port,
// so the tests exercise the actual completions.json on disk. skipAck stands
// in for the process dying — or the acknowledgement write failing — in the
// window after the reminder line's durable append and before the sidecar
// record drops: the call is simply never made, exactly as a stopped process
// leaves it.
type fileCompletions struct {
	repo    *repoconversation.ConversationRepository
	skipAck atomic.Bool
}

func (f *fileCompletions) PendingCompletions(convID string) []dservice.Completion {
	list, err := f.repo.PendingCompletions(context.Background(), convID)
	if err != nil {
		return nil
	}
	return list
}

func (f *fileCompletions) AcknowledgeCompletions(convID string, list []dservice.Completion) {
	if f.skipAck.Load() {
		return
	}
	_ = f.repo.AcknowledgeCompletions(context.Background(), convID, list)
}

func (f *fileCompletions) WakeDone(string, []dservice.Completion) {}

// crashCompletion is one parked finish with a unique report pointer, so a
// reminder body names exactly one occurrence.
func crashCompletion(occurrence, reportSeq string) dservice.Completion {
	return dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: occurrence,
		Status: "completed", Detail: "conversationId c_side, reportSeq " + reportSeq,
	}
}

// completionReminderCount counts the reminder blocks across conv's stored
// history that carry needle — one per delivery of that occurrence, whether
// the reminder rode a provider boundary's bundled message or an agent
// turn's own harness line.
func completionReminderCount(t *testing.T, conv *aggregate.Conversation, needle string) int {
	t.Helper()
	n := 0
	for _, block := range reminderBlocks(conv) {
		if strings.Contains(block, needle) {
			n++
		}
	}
	return n
}

// reopenRoom loads the room fresh — what a restarted process sees — and
// appends one owner line as the next turn's input.
func reopenRoom(t *testing.T, d Deps, convID, text string) (*aggregate.Conversation, entity.Message) {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), convID, user); err != nil {
		t.Fatal(err)
	}
	return conv, user
}

// rawPending reads the sidecar straight off disk. A repository
// PendingCompletions call would reconcile the receipts the crashed turn
// already committed and answer empty — the raw file is the only view of
// what the missing acknowledgement actually left behind.
func rawPending(t *testing.T, dir, convID string) []valueobject.Completion {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, convID, "completions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var book struct {
		Pending []valueobject.Completion `json:"pending"`
	}
	if err := json.Unmarshal(raw, &book); err != nil {
		t.Fatal(err)
	}
	return book.Pending
}

// The crash window: a provider turn's step boundary persists the harness
// reminder and only then acknowledges the sidecar. A process that dies —
// or an acknowledgement that fails — between the two leaves the occurrence
// pending even though the room's history already shows it. The next turn's
// pending read must not append it to a second reminder; a distinct
// occurrence still delivers exactly once.
func TestProviderReminderAckCrashDoesNotDuplicate(t *testing.T) {
	dir := t.TempDir()
	repo1 := repoconversation.NewConversationRepository(dir)
	comp1 := &fileCompletions{repo: repo1}
	svc1 := &headRecordingSvc{}
	d1 := Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repo1,
		Completions: comp1,
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, repo1, "room-ack-crash", "hi")
	c1 := crashCompletion("turn:t_crash1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}
	work, err := entity.NewMessage(enum.RoleUser, "work")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(work)
	if _, err := repo1.AppendMessage(t.Context(), conv.ID(), work); err != nil {
		t.Fatal(err)
	}

	// The reminder's append succeeds; the acknowledgement never lands.
	comp1.skipAck.Store(true)
	if err := d1.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc1, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := completionReminderCount(t, conv, "reportSeq 1"); got != 1 {
		t.Fatalf("first turn reminder count for occurrence 1 = %d, want 1", got)
	}
	if got := rawPending(t, dir, conv.ID()); len(got) != 1 {
		t.Fatalf("raw pending after the crashed ack = %+v, want the unacknowledged occurrence still parked on disk", got)
	}
	comp1.skipAck.Store(false)

	// A distinct occurrence parks beside it, then the room reopens.
	c2 := crashCompletion("turn:t_crash2", "2")
	if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c2}); err != nil {
		t.Fatal(err)
	}
	repo2 := repoconversation.NewConversationRepository(dir)
	comp2 := &fileCompletions{repo: repo2}
	d2 := Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repo2,
		Completions: comp2,
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv2 := sendOn(t, t.Context(), d2, conv.ID(), "continue", EnvironmentBundle{}, &headRecordingSvc{})

	if got := completionReminderCount(t, conv2, "reportSeq 1"); got != 1 {
		t.Errorf("occurrence 1 reminder count after reopen = %d, want exactly 1 — the crashed ack re-delivered it", got)
	}
	if got := completionReminderCount(t, conv2, "reportSeq 2"); got != 1 {
		t.Errorf("occurrence 2 reminder count after reopen = %d, want exactly 1", got)
	}
}

// The same window on the agent path's own reminder: the prompt rendered
// the occurrence, the turn saved, the harness line appended — and the
// acknowledgement died with the process. Reopening and retrying the
// pending read must not append the occurrence to a second reminder.
func TestAgentPromptReminderAckCrashDoesNotDuplicate(t *testing.T) {
	dir := t.TempDir()
	repo1 := repoconversation.NewConversationRepository(dir)
	comp1 := &fileCompletions{repo: repo1}
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1 := honestDeps(t, rt1)
	d1.Convs = repo1
	d1.Completions = comp1
	conv, input := agentRoom(t, d1, "room-acp-ack-crash", "hello")
	c1 := crashCompletion("turn:t_acp1", "1")
	if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c1}); err != nil {
		t.Fatal(err)
	}

	var answer1 string
	rt1.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			answer1 = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	comp1.skipAck.Store(true)
	if err := d1.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer1, "reportSeq 1") {
		t.Fatalf("first prompt completions = %q, want the parked occurrence", answer1)
	}
	if got := rawPending(t, dir, conv.ID()); len(got) != 1 {
		t.Fatalf("raw pending after the crashed ack = %+v, want the unacknowledged occurrence still parked on disk", got)
	}
	comp1.skipAck.Store(false)

	c2 := crashCompletion("turn:t_acp2", "2")
	if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c2}); err != nil {
		t.Fatal(err)
	}
	repo2 := repoconversation.NewConversationRepository(dir)
	comp2 := &fileCompletions{repo: repo2}
	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2 := honestDeps(t, rt2)
	d2.Convs = repo2
	d2.Completions = comp2
	conv2, input2 := reopenRoom(t, d2, conv.ID(), "continue")
	var answer2 string
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			answer2 = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := d2.runAgentTurn(t.Context(), conv2.ID(), conv2, nil, input2, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	// The still-pending sidecar record must not re-render: the reminder
	// already in history is its delivery, so the retry carries only the
	// distinct occurrence.
	if strings.Contains(answer2, "reportSeq 1") {
		t.Errorf("second prompt completions = %q, want no re-render of the already-reminded occurrence 1", answer2)
	}
	if !strings.Contains(answer2, "reportSeq 2") {
		t.Errorf("second prompt completions = %q, want the distinct occurrence 2", answer2)
	}

	loaded, err := d2.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := completionReminderCount(t, loaded, "reportSeq 1"); got != 1 {
		t.Errorf("occurrence 1 reminder count after reopen = %d, want exactly 1 — the crashed ack re-delivered it", got)
	}
	if got := completionReminderCount(t, loaded, "reportSeq 2"); got != 1 {
		t.Errorf("occurrence 2 reminder count after reopen = %d, want exactly 1", got)
	}
}

// The accepted-steer carrier has the same window: the snapshot the steer
// carried becomes a harness reminder and an acknowledgement — a crash
// between them leaves the occurrence pending, and the next turn's pending
// read must not append it to a second reminder.
func TestAgentSteerReminderAckCrashDoesNotDuplicate(t *testing.T) {
	dir := t.TempDir()
	repo1 := repoconversation.NewConversationRepository(dir)
	comp1 := &fileCompletions{repo: repo1}
	rt1 := &steerCompRT{steered: make(chan struct{}, 4)}
	d1 := honestDeps(t, rt1)
	d1.Convs = repo1
	d1.Completions = comp1
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d1, "room-steer-ack-crash", "hello")
	c1 := crashCompletion("turn:t_steer1", "1")

	rt1.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		// The finish lands mid-turn; the accepted owner steer carries it.
		if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c1}); err != nil {
			return err
		}
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
			return err
		}
		rt1.waitSteered(t)
		replyDone(t, p)
		return nil
	}
	comp1.skipAck.Store(true)
	if err := d1.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}
	calls := rt1.steerCalls()
	if len(calls) != 1 || !strings.Contains(calls[0].appContext, "reportSeq 1") {
		t.Fatalf("steer calls = %+v, want the accepted steer carrying occurrence 1", calls)
	}
	if got := rawPending(t, dir, conv.ID()); len(got) != 1 {
		t.Fatalf("raw pending after the crashed ack = %+v, want the unacknowledged occurrence still parked on disk", got)
	}
	comp1.skipAck.Store(false)

	// A distinct occurrence parks beside the crashed one, then the room
	// reopens — the retry must deliver it exactly once while the crashed
	// occurrence's already-persisted reminder stands as its delivery.
	c2 := crashCompletion("turn:t_steer2", "2")
	if _, err := repo1.SaveCompletions(t.Context(), conv.ID(), []dservice.Completion{c2}); err != nil {
		t.Fatal(err)
	}
	repo2 := repoconversation.NewConversationRepository(dir)
	comp2 := &fileCompletions{repo: repo2}
	rt2 := &steerCompRT{steered: make(chan struct{}, 4)}
	d2 := honestDeps(t, rt2)
	d2.Convs = repo2
	d2.Completions = comp2
	conv2, input2 := reopenRoom(t, d2, conv.ID(), "continue")
	rt2.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := d2.runAgentTurn(t.Context(), conv2.ID(), conv2, nil, input2, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	loaded, err := d2.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := completionReminderCount(t, loaded, "reportSeq 1"); got != 1 {
		t.Errorf("occurrence 1 reminder count after reopen = %d, want exactly 1 — the crashed ack re-delivered it", got)
	}
	if got := completionReminderCount(t, loaded, "reportSeq 2"); got != 1 {
		t.Errorf("occurrence 2 reminder count after reopen = %d, want exactly 1", got)
	}
}

// wakeScriptedCompletions scripts the pending read across a wake's two
// moments: the entry read succeeds, every read the dispatched turn makes
// fails (nil, as the app layer answers a failed read), and
// acknowledgements are recorded. heal restores reads.
type wakeScriptedCompletions struct {
	mu      sync.Mutex
	pending []dservice.Completion
	calls   int
	healed  bool
	acked   []dservice.Completion
}

func (f *wakeScriptedCompletions) PendingCompletions(string) []dservice.Completion {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls == 1 || f.healed {
		return append([]dservice.Completion(nil), f.pending...)
	}
	return nil
}

func (f *wakeScriptedCompletions) AcknowledgeCompletions(_ string, list []dservice.Completion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked = append(f.acked, list...)
}

func (f *wakeScriptedCompletions) WakeDone(string, []dservice.Completion) {}

func (f *wakeScriptedCompletions) heal() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.healed = true
}

// The wake's entry snapshot is not proof the turn rendered anything: the
// pending read can succeed at dispatch and fail at hydration, leaving a
// successful turn that showed the model nothing. The blanket
// acknowledgement that used to follow must not spend the stale snapshot —
// the occurrence stays pending until a read actually delivers it.
func TestWakeDoesNotAckSnapshotItNeverRendered(t *testing.T) {
	comp := &wakeScriptedCompletions{pending: []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_wake",
		Status: "completed", Detail: "conversationId c_side, reportSeq 1",
	}}}
	d := hydrationDeps(t, &headRecordingSvc{})
	d.Completions = comp
	conv, err := aggregate.NewConversation("room-wake")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	w := &Wake{Deps: d, Ctx: t.Context()}
	w.Bind("room-wake", nil)
	if err := w.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}

	if len(comp.acked) != 0 {
		t.Fatalf("wake acknowledged %+v — the turn rendered no reminder for them", comp.acked)
	}
	loaded, err := d.Convs.Load(t.Context(), "room-wake")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if len(m.CompletionReceipts()) != 0 {
			t.Fatalf("a receipt committed without a rendered reminder: %+v", m.CompletionReceipts())
		}
	}
	if lines := harnessReminderLines(t, d, "room-wake", "reportSeq 1"); len(lines) != 0 {
		t.Fatalf("the failed read still produced %d reminder lines", len(lines))
	}

	// Reads recover: the occurrence the stale snapshot named is still there.
	comp.heal()
	if got := comp.PendingCompletions("room-wake"); len(got) != 1 || got[0].Occurrence != "turn:t_wake" {
		t.Fatalf("pending after reads recover = %+v, want the unacknowledged occurrence", got)
	}
}
