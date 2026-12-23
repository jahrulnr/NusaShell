package job

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// A hold describes the attempt that failed. Any new turn — the same agent, or
// a provider the owner switched to — supersedes it.
func TestStartOutcomeClearsAgentHold(t *testing.T) {
	resetAgentHonesty()
	t.Cleanup(resetAgentHonesty)
	conv, err := aggregate.NewConversation("c_hold")
	if err != nil {
		t.Fatal(err)
	}
	NoteAgentHold(conv.ID(), AgentHold{Class: "quota_exhausted", Retry: "none"})
	d := Deps{Convs: &outcomeOnly{}}
	if err := d.startOutcome(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	if _, held := CurrentAgentHold(conv.ID()); held {
		t.Fatal("the previous attempt's hold survived a new turn")
	}
}

type outcomeOnly struct{ drepo.Conversation }

func (outcomeOnly) SaveOutcome(context.Context, *aggregate.Conversation) error { return nil }
