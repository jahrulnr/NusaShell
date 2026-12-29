package job

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// How the previous turn was cut reaches the prompt after it — through a
// rate-limited attempt too — and is gone from the turn after that.
func TestAgentTurnCarriesHowThePreviousOneWasCut(t *testing.T) {
	shortenBackoff(t, 0)
	stub := &promptStub{}
	var cuts []*valueobject.TurnInterruption
	stub.fn = func(p dservice.AgentPrompt, n int, _ event.TurnEventHandler) error {
		cuts = append(cuts, p.Interrupted)
		if n == 0 {
			return rateLimited("slow down", 0)
		}
		return nil
	}
	d := honestDeps(t, stub)
	conv, input := agentRoom(t, d, "room-cut", "lanjut")
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: time.Now()})
	for range 2 {
		if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
			valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(cuts) != 3 {
		t.Fatalf("prompt calls = %d, want the attempt, its retry, and the next turn", len(cuts))
	}
	for i, cut := range cuts[:2] {
		if cut == nil || cut.Cause != enum.InterruptCauseRestart {
			t.Fatalf("attempt %d carried %+v, want the restart", i, cut)
		}
	}
	if cuts[2] != nil {
		t.Fatalf("the next turn still carried %+v", cuts[2])
	}
}
