package valueobject

import (
	"errors"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ComboProviderID is the provider id a route names to run a model combo: the
// model id beside it is the combo's. Every place that stores a provider and a
// model stores a combo this way. No provider may take the id.
const ComboProviderID = "combo"

// NewComboBinding builds the route that runs a combo.
func NewComboBinding(comboID string) (RuntimeBinding, error) {
	return NewHarnessBinding(ComboProviderID, comboID)
}

// Combo is the id of the combo the route names, "" when it names a model, an
// agent, or a media model.
func (b RuntimeBinding) Combo() string {
	if b.kind != enum.RuntimeHarness {
		return ""
	}
	return ComboOf(b.providerID, b.modelID)
}

// ComboOf is the combo a stored provider and model pair names, "" when the
// pair is a real model.
func ComboOf(providerID, modelID string) string {
	if providerID != ComboProviderID {
		return ""
	}
	return modelID
}

// ComboPass is a member that did not answer a turn, and why.
type ComboPass struct {
	BindingEndpoint
	Reason enum.ComboReason `json:"reason"`
}

// ComboSwitch is the record of a turn that did not run on the combo member it
// would have started with.
type ComboSwitch struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Passed are the members asked or skipped before the one that took over,
	// in order.
	Passed []ComboPass `json:"passed"`
}

// Validate refuses a stored record that names no combo, no member passed
// over, or a reason this version does not know.
func (s ComboSwitch) Validate() error {
	if s.ID == "" || len(s.Passed) == 0 {
		return errors.New("a combo switch needs the combo and the members passed over")
	}
	if slices.ContainsFunc(s.Passed, func(p ComboPass) bool {
		_, ok := enum.ParseComboReason(p.Reason.String())
		return !ok
	}) {
		return errors.New("unknown combo reason")
	}
	return nil
}

// Endpoint names the runtime the binding is, as a fallback record stores it.
func (b RuntimeBinding) Endpoint() BindingEndpoint {
	if b.kind == enum.RuntimeAgent {
		return BindingEndpoint{AgentID: b.agentID, ModelID: b.agentModel}
	}
	return BindingEndpoint{ProviderID: b.providerID, ModelID: b.modelID}
}
