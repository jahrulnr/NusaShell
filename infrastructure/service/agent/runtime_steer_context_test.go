package agent

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// An agent that takes mid-turn prompts but not _session/steering cannot
// be trusted with app context: its mid-turn request is fire-and-forget —
// answered only when the turn ends — so a steer carrying the completion
// snapshot declines before any delivery callback or wire request, leaving
// the caller's yield/follow-up path to send it as the next prompt. The
// same agent still takes an empty-context steer exactly as before.
func TestMidTurnSteerWithAppContextIsDeclined(t *testing.T) {
	rt, in := setup(t, "steer-hold")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_MIDTURN": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	convID := in.Conversation.ID()
	done := make(chan error, 1)
	go func() { done <- rt.Prompt(ctx, in, nil, nil) }()
	// steer-hold keeps the turn live for four seconds.
	time.Sleep(400 * time.Millisecond)

	delivered := 0
	appContext := entity.ReminderText(entity.RecordReminder("completions", "Background completions the room has not read yet."))
	input := valueobject.UserInput{Text: "also this"}
	// A canceled context declines the same way — no callback, no request.
	cctx, ccancel := context.WithCancel(ctx)
	ccancel()
	if rt.Steer(cctx, convID, input, nil, appContext, func() { delivered++ }) {
		t.Fatal("a canceled steer carrying app context was taken")
	}
	if rt.Steer(ctx, convID, input, nil, appContext, func() { delivered++ }) {
		t.Fatal("a mid-turn-only agent took a steer carrying app context")
	}
	if delivered != 0 {
		t.Fatalf("delivered ran %d times for a declined steer", delivered)
	}
	if line := lineWith(readTrace(t, trace), "steer "); line != "" {
		t.Fatalf("the declined steer reached the wire: %q", line)
	}

	// The declined steer left the turn intact: an empty-context steer
	// still takes the mid-turn path — delivered fires and the async
	// prompt reaches the agent.
	if !rt.Steer(ctx, convID, input, nil, "", func() { delivered++ }) {
		t.Fatal("the same agent refused an empty-context steer")
	}
	deadline := time.Now().Add(3 * time.Second)
	for lineWith(readTrace(t, trace), "steer ") == "" {
		if time.Now().After(deadline) {
			t.Fatal("the empty-context mid-turn prompt never reached the agent")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if delivered != 1 {
		t.Fatalf("delivered ran %d times, want 1 for the accepted steer", delivered)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
