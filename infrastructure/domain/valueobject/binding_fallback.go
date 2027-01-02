package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// BindingEndpoint is one runtime binding in a fallback record. A harness
// endpoint names provider+model; an agent endpoint names agent. No endpoint
// substitutes across those kinds.
type BindingEndpoint struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// BindingFallbackPreview is the projection-only promise that a configured
// same-kind role would cover one interactive send. It is not a rebinding.
type BindingFallbackPreview struct {
	Role       string `json:"role"`
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// BindingFallbackNotice is the durable provenance of one turn that did not
// run on the runtime it would have: a configured role stood in because the
// room's stored binding no longer resolved, or a combo's next member took
// over (Combo). A combo's line names no role and no binding status; the
// reason of each member passed over is in Combo.
type BindingFallbackNotice struct {
	Reason enum.BindingStatus `json:"reason,omitempty"`
	Role   string             `json:"role,omitempty"`
	From   BindingEndpoint    `json:"from"`
	To     BindingEndpoint    `json:"to"`
	Combo  *ComboSwitch       `json:"combo,omitempty"`
}
