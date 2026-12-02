package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// Author records which runtime wrote a reply: an external agent (AgentID)
// or a provider's API model (ProviderID), and the model it ran on. A room
// can change runtime between turns, so the room's current binding says
// nothing about who wrote an earlier reply. ModelID is empty when the
// runtime did not report one. The zero value means nobody was recorded.
type Author struct {
	AgentID    string
	ProviderID string
	ModelID    string
}

func (a Author) IsZero() bool { return a == Author{} }

// Runtime is the kind that wrote the reply; the zero value reads as the
// harness, so ask IsZero first when "not recorded" matters.
func (a Author) Runtime() enum.Runtime { return enum.RuntimeOfBinding(a.AgentID, "") }

// Label names the author for a reader of the thread: the agent or
// provider, then the model; "" for the zero value.
func (a Author) Label() string {
	who := a.AgentID
	if who == "" {
		who = a.ProviderID
	}
	switch {
	case a.ModelID == "":
		return who
	case who == "":
		return a.ModelID
	}
	return who + " · " + a.ModelID
}
