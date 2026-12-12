package main

import (
	"log/slog"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/application/skill"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// wireSkillObserve wires the observe hook in every mode: the finished-turn
// hook is always registered, and the observer's own live mode read is the
// gate — only "observe" reaches the store. The in-memory edit evidence is
// recorded whatever the mode, so a switch to observe after boot still sees
// the rewrites that happened while it was off.
func wireSkillObserve(mode func() string, onFinished func(func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)), convs drepo.Conversation, log *slog.Logger) appjob.EditEvidence {
	ev := skill.NewEvidence()
	obs := skill.NewObserver(convs, ev, redact.String, log, mode)
	onFinished(func(convID, kind string, origin valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
		obs.Observe(convID, kind, origin, err)
	})
	return ev
}
