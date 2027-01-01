package service

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ComboPlace is what the place a turn runs in allows a combo's members. It is
// built from the environment, the room, and the project; the members never
// ask which environment it is.
type ComboPlace struct {
	// Agents: an external agent can run here.
	Agents bool
	// LocalModelsOnly: the project keeps model calls on this computer
	// (ADR-0021).
	LocalModelsOnly bool
}

// ComboMemberFacts is what the catalogs say about one member. Provider and
// agent records are read by the caller.
type ComboMemberFacts struct {
	// Provider is nil when the provider no longer exists or cannot be read.
	Provider *aggregate.Provider
	// AgentExists is asked for an agent member only.
	AgentExists bool
}

// ComboMemberVerdict answers whether a member may run in a place: "" when it
// may, else why not. It is the one rule (ADR-0028): the picker's marks, the
// check at save, the start of a turn, and every switch read it.
func ComboMemberVerdict(place ComboPlace, member valueobject.RuntimeBinding, facts ComboMemberFacts) enum.ComboReason {
	if member.Kind() == enum.RuntimeAgent {
		switch {
		case !facts.AgentExists:
			return enum.ComboMissingAgent
		case place.LocalModelsOnly:
			return enum.ComboNotLocal
		case !place.Agents:
			return enum.ComboAgentPlace
		}
		return ""
	}
	if facts.Provider == nil {
		return enum.ComboMissingProvider
	}
	model, ok := facts.Provider.Model(member.ModelID())
	if !ok {
		return enum.ComboMissingModel
	}
	if place.LocalModelsOnly && ModelLocalVerdict(facts.Provider, model, false) != LocalModelOK {
		return enum.ComboNotLocal
	}
	return ""
}
