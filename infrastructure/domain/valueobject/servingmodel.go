package valueobject

import (
	"errors"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ServingModel names what serves a contact's or a group's chat: an agent,
// or a provider and one of its models. The zero value is "not set".
type ServingModel struct {
	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// IsZero reports whether no serving model is set.
func (m ServingModel) IsZero() bool {
	return m.Agent == "" && m.Provider == "" && m.Model == ""
}

// Kind is the runtime kind this serving model runs on: an agent id is an
// ACP agent, a provider and model pair is the harness speaking through
// that provider. An unset or half-set value has no kind.
func (m ServingModel) Kind() enum.Runtime {
	switch {
	case m.Agent != "":
		return enum.RuntimeAgent
	case m.Provider != "" && m.Model != "":
		return enum.RuntimeHarness
	default:
		return ""
	}
}

// Normalized trims every field and checks the shape: an agent xor a
// provider+model pair. The zero value is valid and means "not set".
func (m ServingModel) Normalized() (ServingModel, error) {
	m.Agent = strings.TrimSpace(m.Agent)
	m.Provider = strings.TrimSpace(m.Provider)
	m.Model = strings.TrimSpace(m.Model)
	switch {
	case m.Agent != "" && m.Provider != "":
		return ServingModel{}, errors.New("a serving model is an agent or a provider and model, not both")
	case m.Provider == "" && m.Model != "":
		return ServingModel{}, errors.New("a serving model with a model also needs its provider")
	case m.Provider != "" && m.Model == "":
		return ServingModel{}, errors.New("a serving model with a provider also needs its model")
	}
	if m.Agent != "" && m.Model != "" {
		return ServingModel{}, errors.New("a serving model with an agent takes no model")
	}
	return m, nil
}
