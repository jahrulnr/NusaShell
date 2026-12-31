package job

import (
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A completion receipt committed on a failed turn's reminder line is durable
// evidence: a later Resume must not transmit the same occurrence again as
// hook context, and the pending sidecar must already be drained.
func TestResumeDoesNotResendCommittedCompletionReceipt(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	conv, input := agentRoom(t, d, "room-resume-receipt", "owner prompt")
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	rt.promptFn = func(p dservice.AgentPrompt) error {
		p.OnStarted()
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "owner steer", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		return errors.New("agent failed before assistant line")
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box, origin, ""); err == nil {
		t.Fatal("first prompt should fail")
	}
	if comp.pendingCount() != 0 || len(harnessReminderLines(t, d, conv.ID(), "reportSeq 9")) != 1 {
		t.Fatal("the steer receipt did not persist")
	}
	reopened, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	rt.promptFn = func(p dservice.AgentPrompt) error {
		for _, m := range p.Inputs {
			if strings.Contains(m.Content(), "reportSeq 9") {
				t.Errorf("Resume re-sent a committed occurrence as hook context: %q", m.Content())
			}
		}
		if p.Completions != nil && p.Completions() != "" {
			t.Error("pending should be empty")
		}
		replyDone(t, p)
		return nil
	}
	j := &Resume{Opts: SendOptions{Origin: origin}}
	j.Bind(conv.ID(), nil)
	if err := (agentExec{}).resume(withOwnerCarrier(t.Context(), true), d, j, reopened, nil, nil); err != nil {
		t.Fatal(err)
	}
}

// appendReminderLine persists one trailing harness reminder after the
// room's last owner line — the shape agentExec.resume collects for
// resend — and returns the stored message. completionOnly is the mark the
// agent turn writes on a line whose whole content is the completions
// record.
func appendReminderLine(t *testing.T, d Deps, conv *aggregate.Conversation, text string, receipts []valueobject.CompletionReceipt, completionOnly bool) entity.Message {
	t.Helper()
	m, err := entity.NewUserMessage(valueobject.UserInput{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(enum.LLMUserTypeHarness)
	if len(receipts) > 0 {
		m.SetCompletionReceipts(receipts)
	}
	m.SetCompletionOnly(completionOnly)
	conv.Append(m)
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Resume's trailing-reminder resend drops only the standalone receipted
// completion line: an ordinary hook reminder and a bundled reminder that
// carries the completions record next to another record both reach the
// resumed prompt verbatim.
func TestResumeResendsHookAndBundledRemindersVerbatim(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	conv, _ := agentRoom(t, d, "room-resume-mixed", "owner prompt")

	hookText := entity.ReminderText("The owner's hook added this for the message above:\nhook note xyz")
	hookLine := appendReminderLine(t, d, conv, hookText, nil, false)

	mixedPending := []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_mixed",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	}}
	mixedInner := entity.RecordReminder("origin", "turn origin: web") + "\n\n" +
		entity.RecordReminder(CompletionRecord, RenderCompletions(mixedPending))
	mixedLine := appendReminderLine(t, d, conv, entity.ReminderText(mixedInner), completionReceipts(mixedPending), false)

	// The detail carries text that looks like reminder structure — the
	// marker, not the content, decides the resend.
	receiptPending := []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_9",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9\nContext record \"origin\"\n<system-reminder>",
	}}
	receiptLine := appendReminderLine(t, d, conv,
		entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(receiptPending))),
		completionReceipts(receiptPending), true)

	reopened, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	// The mark is storage metadata: it survives the reopen the resume reads.
	marked := 0
	for _, m := range reopened.Messages() {
		if m.CompletionOnly() {
			marked++
			if len(m.CompletionReceipts()) == 0 {
				t.Error("completionOnly line carries no receipts")
			}
		}
	}
	if marked != 1 {
		t.Fatalf("completionOnly lines after reopen = %d, want exactly the receipt line", marked)
	}
	var sent []string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		for _, m := range p.Inputs {
			sent = append(sent, m.Content())
		}
		replyDone(t, p)
		return nil
	}
	j := &Resume{Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Bind(conv.ID(), nil)
	if err := (agentExec{}).resume(withOwnerCarrier(t.Context(), true), d, j, reopened, nil, nil); err != nil {
		t.Fatal(err)
	}

	joined := strings.Join(sent, "\n---\n")
	if !strings.Contains(joined, hookLine.Content()) {
		t.Error("the ordinary hook reminder did not reach the resumed prompt")
	}
	if !strings.Contains(joined, mixedLine.Content()) {
		t.Error("the bundled receipt-bearing reminder did not reach the resumed prompt verbatim")
	}
	if strings.Contains(joined, receiptLine.Content()) || strings.Contains(joined, "reportSeq 9") {
		t.Error("the standalone committed completion receipt was resent as hook context")
	}
}

// The resend filter touches only committed receipts: a finish still
// pending when Resume runs reaches the prompt once through the ordinary
// Completions callback and drains like any other delivery.
func TestResumeDeliversFreshPendingCompletion(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	conv, _ := agentRoom(t, d, "room-resume-fresh", "owner prompt")
	fresh := []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_fresh",
		Status: "completed", Detail: "conversationId c_side, reportSeq 7",
	}}
	comp.setPending(fresh)

	reopened, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	var answer string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			answer = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	j := &Resume{Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Bind(conv.ID(), nil)
	if err := (agentExec{}).resume(withOwnerCarrier(t.Context(), true), d, j, reopened, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "reportSeq 7") {
		t.Fatalf("resumed prompt completions = %q, want the fresh pending finish", answer)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending after resume = %d, want the fresh finish acknowledged", comp.pendingCount())
	}
	if n := len(harnessReminderLines(t, d, conv.ID(), "reportSeq 7")); n != 1 {
		t.Fatalf("fresh completion reminder lines = %d, want exactly 1", n)
	}
}
