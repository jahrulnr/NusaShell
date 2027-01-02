package repoconversation

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// decodeOutcome reads how a room's last turn ended from its record: at most
// one of a failure and an interruption. Load hydrates from it and every
// metadata projection answers from it, so the two cannot tell one record
// apart. An interruption cause this build does not know is an error with no
// outcome: Load refuses the room, a projection shows the terminal word alone.
//
// A stored running is a turn the process died under without its teardown — a
// planned shutdown records its own interrupted outcome — so it reads as the
// died cause at the record's last write, and no boot-time write is needed. A
// live turn stores the same word: a caller that can see live turns must check
// for one before it reads this as an interruption.
func decodeOutcome(meta metaRecord) (*valueobject.TurnFailure, *valueobject.TurnInterruption, error) {
	switch {
	case meta.Terminal == "failed" && meta.Failure != nil:
		f := meta.Failure
		return &valueobject.TurnFailure{Status: f.Status, Code: f.Code, Message: f.Message, At: f.At, AfterText: f.AfterText}, nil, nil
	case meta.Terminal == "running":
		return nil, &valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: meta.UpdatedAt}, nil
	case meta.Terminal == "interrupted" && meta.Interruption != nil:
		cause, ok := enum.ParseInterruptCause(meta.Interruption.Cause)
		if !ok {
			return nil, nil, fmt.Errorf("unknown interruption cause %q", meta.Interruption.Cause)
		}
		return nil, &valueobject.TurnInterruption{Cause: cause, At: meta.Interruption.At, Attempted: meta.Interruption.Attempted, CaughtUp: enum.ParseCatchUp(meta.Interruption.CaughtUp)}, nil
	}
	return nil, nil, nil
}
