package service

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var (
	// ErrPlanUsageUnsupported: the subject is not one whose plan usage can be read.
	ErrPlanUsageUnsupported = errors.New("plan usage is not available for this subject")
	// ErrPlanUsageSignedOut: the agent's CLI or API provider has no sign-in on this host.
	ErrPlanUsageSignedOut = errors.New("agent is not signed in")
	// ErrPlanUsageExpired: a sign-in exists but its token or key is expired or refused (401/403);
	// the agent's own CLI refreshes it the next time it runs.
	ErrPlanUsageExpired = errors.New("sign-in expired or refused")
)

// PlanUsageSource reads plan usage from an agent's own CLI sign-in, a
// configured API provider, or a provider's stored ChatGPT account sign-in.
// Aggregates arrive with their secret material resolved; key carries the
// provider's resolved credential for the call, and token/accountID carry the
// ChatGPT sign-in's bearer material. ReadBalance serves the billing-based
// API keys: endpoint selects the provider's balance protocol and key is its
// bearer credential.
type PlanUsageSource interface {
	ReadAgent(ctx context.Context, agent *aggregate.Agent) (valueobject.PlanUsage, error)
	ReadProvider(ctx context.Context, provider *aggregate.Provider, key string) (valueobject.PlanUsage, error)
	ReadChatGPT(ctx context.Context, token string, accountID string) (valueobject.PlanUsage, error)
	ReadBalance(ctx context.Context, endpoint string, key string) (valueobject.PlanUsage, error)
}

// AgentQuotaSource asks an agent for its own plan usage over its protocol.
// It sends no prompt, so it spends none of the plan it reports.
type AgentQuotaSource interface {
	Quota(ctx context.Context, agent *aggregate.Agent) (valueobject.PlanUsage, error)
}

// FaviconSource fetches the site icon for a provider endpoint. The endpoint
// is the configured API base; the adapter owns how its origin or parent
// domain is probed.
type FaviconSource interface {
	Fetch(ctx context.Context, endpoint string) (valueobject.Icon, error)
}
