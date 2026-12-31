package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func continueRoom(t *testing.T) *Conversation {
	t.Helper()
	c, err := NewConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	c.SetProviderID("gw1")
	c.SetModelID("m1")
	return c
}

func continueInterrupted(t *testing.T, c *Conversation, cause enum.InterruptCause, at time.Time) {
	t.Helper()
	user, err := entity.NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(user)
	c.Interrupt(valueobject.TurnInterruption{Cause: cause, At: at})
}

func continueReplyTail(t *testing.T, c *Conversation) {
	t.Helper()
	reply, err := entity.NewMessage(enum.RoleAssistant, "partial")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetFinishReason(enum.FinishReasonInterrupted)
	c.Append(reply)
}

func continueInputTail(t *testing.T, c *Conversation) {
	t.Helper()
	user, err := entity.NewMessage(enum.RoleUser, "unanswered")
	if err != nil {
		t.Fatal(err)
	}
	user.SetUserType(enum.LLMUserTypeOrigin)
	c.Append(user)
}

// continueSystemTail appends the provenance record a turn leaves when it is
// cut before the provider answers — the turn-origin note lives on a
// system-role message after the prompt it informed.
func continueSystemTail(t *testing.T, c *Conversation) {
	t.Helper()
	note, err := entity.NewMessage(enum.RoleSystem, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(note)
}

// Every refusal reports its stable reason; the two continuable tails are
// the interrupted reply (nudge) and the unanswered input (plain resume).
func TestContinueEligibility(t *testing.T) {
	now := time.Now()
	at := now.Add(-time.Minute)
	cases := []struct {
		name     string
		setup    func(t *testing.T, c *Conversation)
		globalOn bool
		ok       bool
		nudge    bool
		reason   string
	}{
		{name: "interrupted reply nudges", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "unanswered input resumes plain", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseTransient, at)
			continueInputTail(t, c)
		}, globalOn: true, ok: true},
		{name: "owner-input tail counts", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			user, _ := entity.NewMessage(enum.RoleUser, "owner words")
			c.Append(user)
		}, globalOn: true, ok: true},
		{name: "relay tail counts", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			user, _ := entity.NewMessage(enum.RoleUser, "relayed")
			user.SetUserType(enum.LLMUserTypeRelay)
			c.Append(user)
		}, globalOn: true, ok: true},
		{name: "provenance note over unanswered input resumes", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueInputTail(t, c)
			continueSystemTail(t, c)
		}, globalOn: true, ok: true},
		{name: "provenance note over interrupted reply nudges", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
			continueSystemTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "harness tail does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			user, _ := entity.NewMessage(enum.RoleUser, "note")
			user.SetUserType(enum.LLMUserTypeHarness)
			c.Append(user)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "completed reply tail does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "done")
			reply.SetFinishReason(enum.FinishReasonStop)
			c.Append(reply)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "orphan origin call does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonInterrupted)
			call, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeOrigin)
			reply.AddToolCall(call)
			c.Append(reply)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "answered origin call nudges", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonInterrupted)
			call, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeOrigin)
			call.SetOutput("ok")
			reply.AddToolCall(call)
			c.Append(reply)
		}, globalOn: true, ok: true, nudge: true},
		{name: "tool-call step with terminal outputs resumes plain", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonToolCalls)
			call, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeOrigin)
			call.SetOutput("(interrupted by a nusashell restart)")
			call.SetFailed(true)
			reply.AddToolCall(call)
			c.Append(reply)
		}, globalOn: true, ok: true},
		{name: "tool-call step with no outputs does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonToolCalls)
			call, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeOrigin)
			reply.AddToolCall(call)
			c.Append(reply)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "tool-call step with one unanswered call does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonToolCalls)
			answered, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeOrigin)
			answered.SetOutput("ok")
			reply.AddToolCall(answered)
			orphan, _ := entity.NewToolCall("call_2", "run", "{}", enum.TooltypeOrigin)
			reply.AddToolCall(orphan)
			c.Append(reply)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "tool-call step without origin calls does not", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			reply, _ := entity.NewMessage(enum.RoleAssistant, "")
			reply.SetFinishReason(enum.FinishReasonToolCalls)
			call, _ := entity.NewToolCall("call_1", "run", "{}", enum.TooltypeDelegated)
			call.SetOutput("ok")
			reply.AddToolCall(call)
			c.Append(reply)
		}, globalOn: true, reason: ContinueReasonTail},
		{name: "no interruption", setup: func(t *testing.T, c *Conversation) {
			continueInputTail(t, c)
		}, globalOn: true, reason: ContinueReasonNoInterruption},
		{name: "attempted", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
			c.MarkContinueAttempted()
		}, globalOn: true, reason: ContinueReasonAttempted},
		{name: "user cause", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseUser, at)
			continueReplyTail(t, c)
		}, globalOn: true, reason: ContinueReasonCause},
		{name: "caller-gone cause", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseCallerGone, at)
			continueReplyTail(t, c)
		}, globalOn: true, reason: ContinueReasonCause},
		{name: "no-answer cause continues", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseNoAnswer, at)
			continueReplyTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "died cause continues", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseDied, at)
			continueReplyTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "no clock reads: a cut days old still continues", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, now.Add(-7*24*time.Hour))
			continueReplyTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "budget under the limit continues", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseDied, at)
			continueReplyTail(t, c)
			c.SetContinueChain(ContinueChainLimit - 1)
		}, globalOn: true, ok: true, nudge: true},
		{name: "budget at the limit refuses", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseDied, at)
			continueReplyTail(t, c)
			c.SetContinueChain(ContinueChainLimit)
		}, globalOn: true, reason: ContinueReasonBudget},
		{name: "budget over the limit refuses", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseTransient, at)
			continueReplyTail(t, c)
			c.SetContinueChain(ContinueChainLimit + 3)
		}, globalOn: true, reason: ContinueReasonBudget},
		{name: "permission off", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
			c.SetAutoContinue(enum.AutoContinueOff)
		}, globalOn: true, reason: ContinueReasonPermission},
		{name: "inherit follows global off", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
		}, globalOn: false, reason: ContinueReasonPermission},
		{name: "inherit follows global on", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
		}, globalOn: true, ok: true, nudge: true},
		{name: "room on overrides global off", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, at)
			continueReplyTail(t, c)
			c.SetAutoContinue(enum.AutoContinueOn)
		}, globalOn: false, ok: true, nudge: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := continueRoom(t)
			tc.setup(t, c)
			v := c.ContinueEligibility(tc.globalOn)
			if v.OK != tc.ok || v.Nudge != tc.nudge || (!tc.ok && v.Reason != tc.reason) {
				t.Fatalf("verdict = %+v, want ok=%v nudge=%v reason=%q", v, tc.ok, tc.nudge, tc.reason)
			}
		})
	}
}

// Agent and studio rooms are never eligible, whatever the tail looks like.
func TestContinueEligibilityRuntime(t *testing.T) {
	now := time.Now()
	at := now.Add(-time.Minute)

	agent, err := NewConversation("a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.BindAgent("fake"); err != nil {
		t.Fatal(err)
	}
	continueInterrupted(t, agent, enum.InterruptCauseRestart, at)
	continueReplyTail(t, agent)
	if v := agent.ContinueEligibility(true); v.OK || v.Reason != ContinueReasonRuntime {
		t.Fatalf("agent room verdict = %+v", v)
	}

	studio, err := NewConversation("s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := studio.SetStudio(enum.ModelTypeImage); err != nil {
		t.Fatal(err)
	}
	continueInterrupted(t, studio, enum.InterruptCauseRestart, at)
	continueReplyTail(t, studio)
	if v := studio.ContinueEligibility(true); v.OK || v.Reason != ContinueReasonRuntime {
		t.Fatalf("studio room verdict = %+v", v)
	}
}

// MarkContinueAttempted spends the one attempt and stays spent.
func TestMarkContinueAttempted(t *testing.T) {
	c := continueRoom(t)
	continueInterrupted(t, c, enum.InterruptCauseRestart, time.Now().Add(-time.Minute))
	continueReplyTail(t, c)
	c.MarkContinueAttempted()
	i, ok := c.Interruption()
	if !ok || !i.Attempted {
		t.Fatalf("interruption = %+v ok=%v", i, ok)
	}
	if v := c.ContinueEligibility(true); v.OK || v.Reason != ContinueReasonAttempted {
		t.Fatalf("verdict after attempt = %+v", v)
	}
	if c.ContinueChain() != 1 {
		t.Fatalf("chain after one attempt = %d, want 1", c.ContinueChain())
	}
	// No interruption: marking is a no-op, not a panic.
	empty := continueRoom(t)
	empty.MarkContinueAttempted()
	if empty.ContinueChain() != 0 {
		t.Fatalf("chain without interruption = %d, want 0", empty.ContinueChain())
	}
}

// The chain budget survives a continuable interruption overwriting the
// record — that survival is the crash-loop protection — and resets when the
// chain breaks: a completed or failed outcome, or a cut the owner or a
// leaving caller caused.
func TestContinueChainResetSemantics(t *testing.T) {
	at := time.Now().Add(-time.Minute)

	t.Run("continuable interruptions preserve the chain", func(t *testing.T) {
		for _, cause := range []enum.InterruptCause{enum.InterruptCauseRestart, enum.InterruptCauseDied, enum.InterruptCauseTransient, enum.InterruptCauseNoAnswer} {
			c := continueRoom(t)
			c.SetContinueChain(4)
			c.Interrupt(valueobject.TurnInterruption{Cause: cause, At: at})
			if c.ContinueChain() != 4 {
				t.Fatalf("chain after %s interruption = %d, want 4", cause, c.ContinueChain())
			}
		}
	})

	t.Run("owner and caller-gone interruptions reset the chain", func(t *testing.T) {
		for _, cause := range []enum.InterruptCause{enum.InterruptCauseUser, enum.InterruptCauseCallerGone} {
			c := continueRoom(t)
			c.SetContinueChain(4)
			c.Interrupt(valueobject.TurnInterruption{Cause: cause, At: at})
			if c.ContinueChain() != 0 {
				t.Fatalf("chain after %s interruption = %d, want 0", cause, c.ContinueChain())
			}
		}
	})

	t.Run("completed resets the chain", func(t *testing.T) {
		c := continueRoom(t)
		c.SetContinueChain(4)
		c.SetTerminal("completed")
		if c.ContinueChain() != 0 {
			t.Fatalf("chain after completed = %d, want 0", c.ContinueChain())
		}
	})

	t.Run("failed resets the chain", func(t *testing.T) {
		c := continueRoom(t)
		c.SetContinueChain(4)
		c.Fail(valueobject.TurnFailure{Status: 500, Message: "boom", At: at})
		if c.ContinueChain() != 0 {
			t.Fatalf("chain after failure = %d, want 0", c.ContinueChain())
		}
	})

	t.Run("running keeps the chain", func(t *testing.T) {
		c := continueRoom(t)
		c.SetContinueChain(4)
		c.SetTerminal("running")
		if c.ContinueChain() != 4 {
			t.Fatalf("chain after running = %d, want 4", c.ContinueChain())
		}
	})
}
