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
		window   time.Duration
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
		{name: "window edge inside", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, now.Add(-60*time.Minute))
			continueReplyTail(t, c)
		}, globalOn: true, window: time.Hour, ok: true, nudge: true},
		{name: "window passed", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, now.Add(-61*time.Minute))
			continueReplyTail(t, c)
		}, globalOn: true, window: time.Hour, reason: ContinueReasonWindow},
		{name: "shorter window refuses an older cut", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseRestart, now.Add(-6*time.Minute))
			continueReplyTail(t, c)
		}, globalOn: true, window: 5 * time.Minute, reason: ContinueReasonWindow},
		{name: "longer window keeps a cut that passed the default", setup: func(t *testing.T, c *Conversation) {
			continueInterrupted(t, c, enum.InterruptCauseTransient, now.Add(-20*time.Minute))
			continueReplyTail(t, c)
		}, globalOn: true, window: 30 * time.Minute, ok: true, nudge: true},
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
			window := tc.window
			if window == 0 {
				window = time.Hour
			}
			v := c.ContinueEligibility(now, tc.globalOn, window)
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
	if v := agent.ContinueEligibility(now, true, time.Hour); v.OK || v.Reason != ContinueReasonRuntime {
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
	if v := studio.ContinueEligibility(now, true, time.Hour); v.OK || v.Reason != ContinueReasonRuntime {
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
	if v := c.ContinueEligibility(time.Now(), true, time.Hour); v.OK || v.Reason != ContinueReasonAttempted {
		t.Fatalf("verdict after attempt = %+v", v)
	}
	// No interruption: marking is a no-op, not a panic.
	empty := continueRoom(t)
	empty.MarkContinueAttempted()
}
