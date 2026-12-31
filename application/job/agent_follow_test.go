package job

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// followStub is an AgentRuntime that takes no mid-turn steer — Steer
// always refuses — and records the input each Prompt call carried, so a
// test can count the follow-up prompts a run of pending steering became.
type followStub struct {
	dservice.AgentRuntime
	mu      sync.Mutex
	inputs  []entity.Message
	prompts [][]entity.Message
}

func (s *followStub) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *followStub) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	s.mu.Lock()
	if len(p.Inputs) > 0 {
		s.inputs = append(s.inputs, p.Inputs[0])
	}
	s.prompts = append(s.prompts, append([]entity.Message(nil), p.Inputs...))
	s.mu.Unlock()
	if p.OnStarted != nil {
		p.OnStarted()
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "ack "+p.Inputs[0].Content())
	if err != nil {
		return err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
	return nil
}

func (s *followStub) Steer(context.Context, string, valueobject.UserInput, *entity.Message, string, func()) bool {
	return false
}

// Yield has no running turn to stop: Prompt returns at once.
func (s *followStub) Yield(context.Context, string) bool { return false }

func (s *followStub) promptInputs() []entity.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]entity.Message(nil), s.inputs...)
}

func (s *followStub) promptRuns() [][]entity.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]entity.Message(nil), s.prompts...)
}

// followQueue answers durable claims: the ids in withdrawn report the
// acceptance gone (the owner recalled it), everything else claims fine.
type followQueue struct {
	drepo.InputQueue
	withdrawn map[string]bool
}

func (q followQueue) Claim(_ context.Context, inputID, _ string, _ time.Time) (entity.AcceptedInput, error) {
	if q.withdrawn[inputID] {
		return entity.AcceptedInput{}, fmt.Errorf("%w: recalled", entity.ErrInputTransition)
	}
	return entity.AcceptedInput{}, nil
}

func (q followQueue) MarkPersisted(context.Context, string, time.Time) error { return nil }

func (q followQueue) ReleaseClaim(context.Context, string, string) error { return nil }

func followRoom(t *testing.T, d Deps, convID string, steers *SteeringInput, inputs ...valueobject.UserInput) (*aggregate.Conversation, entity.Message) {
	t.Helper()
	// Channel-sourced inputs must pass the turn's fold gate; admit them all.
	steers.bindGate(func(valueobject.UserInput) bool { return true })
	for _, in := range inputs {
		if _, err := steers.SubmitBefore(in, 0, nil); err != nil {
			t.Fatalf("submit %q: %v", in.Text, err)
		}
	}
	conv, input := agentRoom(t, d, convID, "go")
	return conv, input
}

func followRun(t *testing.T, d Deps, conv *aggregate.Conversation, input entity.Message, steers *SteeringInput) {
	t.Helper()
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, steers, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
}

func storedUserLines(t *testing.T, d Deps, convID string) []entity.Message {
	t.Helper()
	loaded, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []entity.Message
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleUser {
			out = append(out, m)
		}
	}
	return out
}

// Two channel contacts waiting behind a turn the agent cannot steer
// mid-turn become two follow-up prompts — never one merged line. Each
// stored user line carries its own sender's chat.
func TestAgentFollowUpSplitsSenders(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	chatA := chatOf("telegram", false, "a1", false)
	chatB := chatOf("telegram", false, "b2", false)
	steers := NewSteeringInput()
	conv, input := followRoom(t, d, "room-follow-split", steers,
		valueobject.UserInput{Text: "a words", Chat: chatA, Origin: enum.TurnOriginChannel},
		valueobject.UserInput{Text: "b words", Chat: chatB, Origin: enum.TurnOriginChannel},
	)
	followRun(t, d, conv, input, steers)

	prompts := stub.promptInputs()
	if len(prompts) != 3 {
		t.Fatalf("prompts = %d, want the turn plus two follow-ups", len(prompts))
	}
	lines := storedUserLines(t, d, conv.ID())
	if len(lines) != 3 {
		t.Fatalf("stored user lines = %d, want 3", len(lines))
	}
	var aLine, bLine *entity.Message
	for i := range lines {
		m := &lines[i]
		switch m.Content() {
		case "a words":
			aLine = m
		case "b words":
			bLine = m
		}
	}
	if aLine == nil || bLine == nil {
		t.Fatalf("follow-up lines missing: %+v", lines)
	}
	if got := aLine.Chat(); !got.Set() || got.Actor == nil || got.Actor.ChatID != "a1" {
		t.Fatalf("contact A's line lost its chat: %+v", got)
	}
	if got := bLine.Chat(); !got.Set() || got.Actor == nil || got.Actor.ChatID != "b2" {
		t.Fatalf("contact B's line lost its chat: %+v", got)
	}
	if aLine.Origin() != enum.TurnOriginChannel || bLine.Origin() != enum.TurnOriginChannel {
		t.Fatalf("follow-up origins = %q/%q, want channel", aLine.Origin(), bLine.Origin())
	}
}

// The same contact's two messages are one sender's run: one follow-up
// prompt, one stored line carrying that contact's chat.
func TestAgentFollowUpSameSenderJoins(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	chat := chatOf("whatsapp", true, "owner1", false)
	steers := NewSteeringInput()
	conv, input := followRoom(t, d, "room-follow-join", steers,
		valueobject.UserInput{Text: "first", Chat: chat, Origin: enum.TurnOriginChannel},
		valueobject.UserInput{Text: "second", Chat: chat, Origin: enum.TurnOriginChannel},
	)
	followRun(t, d, conv, input, steers)

	if prompts := stub.promptInputs(); len(prompts) != 2 {
		t.Fatalf("prompts = %d, want the turn plus one follow-up", len(prompts))
	}
	lines := storedUserLines(t, d, conv.ID())
	if len(lines) != 2 {
		t.Fatalf("stored user lines = %d, want 2", len(lines))
	}
	joined := lines[1]
	if joined.Content() != "first\n\nsecond" {
		t.Fatalf("joined line = %q", joined.Content())
	}
	if got := joined.Chat(); !got.Set() || got.Actor == nil || got.Actor.ChatID != "owner1" {
		t.Fatalf("joined line lost its chat: %+v", got)
	}
}

// A run whose every durable acceptance was withdrawn is skipped whole:
// the next sender's run still gets its follow-up prompt and its line.
func TestAgentFollowUpWithdrawnRunYieldsToNext(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	d.Inputs = followQueue{withdrawn: map[string]bool{"in-a1": true, "in-a2": true}}
	chatA := chatOf("telegram", false, "a1", false)
	chatB := chatOf("telegram", false, "b2", false)
	steers := NewSteeringInput()
	conv, input := followRoom(t, d, "room-follow-withdrawn", steers,
		valueobject.UserInput{Text: "a one", InputID: "in-a1", Chat: chatA, Origin: enum.TurnOriginChannel},
		valueobject.UserInput{Text: "a two", InputID: "in-a2", Chat: chatA, Origin: enum.TurnOriginChannel},
		valueobject.UserInput{Text: "b words", InputID: "in-b1", Chat: chatB, Origin: enum.TurnOriginChannel},
	)
	followRun(t, d, conv, input, steers)

	if prompts := stub.promptInputs(); len(prompts) != 2 {
		t.Fatalf("prompts = %d, want the turn plus B's follow-up only", len(prompts))
	}
	lines := storedUserLines(t, d, conv.ID())
	if len(lines) != 2 {
		t.Fatalf("stored user lines = %d, want the prompt and B's line", len(lines))
	}
	last := lines[1]
	if last.Content() != "b words" {
		t.Fatalf("follow-up line = %q, want only B's words", last.Content())
	}
	if got := last.Chat(); !got.Set() || got.Actor == nil || got.Actor.ChatID != "b2" {
		t.Fatalf("B's line lost its chat: %+v", got)
	}
}
