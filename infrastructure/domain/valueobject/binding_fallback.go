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

// BindingFallbackNotice is the durable provenance of one turn that ran on a
// configured role because the room's stored binding no longer resolved.
type BindingFallbackNotice struct {
	Reason enum.BindingStatus `json:"reason"`
	Role   string             `json:"role"`
	From   BindingEndpoint    `json:"from"`
	To     BindingEndpoint    `json:"to"`
}
