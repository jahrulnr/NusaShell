package enum

// ComboReason says why a combo's member did not answer a turn: it cannot run
// where the turn runs, or it was asked and failed. The web UI words each one.
type ComboReason string

const (
	ComboMissingProvider ComboReason = "missing_provider"
	ComboMissingModel    ComboReason = "missing_model"
	ComboMissingAgent    ComboReason = "missing_agent"
	// ComboAgentPlace: the place cannot run agents.
	ComboAgentPlace ComboReason = "agent_place"
	// ComboNotAllowed: the contact who wrote may not use this runtime.
	ComboNotAllowed ComboReason = "not_allowed"
	// ComboNotLocal: the project keeps model calls on this computer.
	ComboNotLocal    ComboReason = "not_local"
	ComboRateLimited ComboReason = "rate_limited"
	ComboQuota       ComboReason = "quota"
	ComboCredential  ComboReason = "credential"
	// ComboUnreachable: no connection to the provider.
	ComboUnreachable ComboReason = "unreachable"
	ComboTimeout     ComboReason = "timeout"
	// ComboRefused: the provider would not take the request or blocked the
	// answer.
	ComboRefused ComboReason = "refused"
	ComboFailed  ComboReason = "failed"
	// ComboBrokeOff: the answer stopped after some of it was shown.
	ComboBrokeOff ComboReason = "broke_off"
	// ComboTooLong and ComboNoImages put a member behind the ones that can
	// take the turn as it is; they never remove it.
	ComboTooLong  ComboReason = "too_long"
	ComboNoImages ComboReason = "no_images"
)

func (r ComboReason) String() string { return string(r) }

// ParseComboReason reads a stored reason; anything else is not one.
func ParseComboReason(v string) (ComboReason, bool) {
	switch r := ComboReason(v); r {
	case ComboMissingProvider, ComboMissingModel, ComboMissingAgent, ComboAgentPlace, ComboNotAllowed, ComboNotLocal,
		ComboRateLimited, ComboQuota, ComboCredential, ComboUnreachable, ComboTimeout,
		ComboRefused, ComboFailed, ComboBrokeOff, ComboTooLong, ComboNoImages:
		return r, true
	}
	return "", false
}

// Static reports whether the reason comes from where the turn runs rather
// than from anything that went wrong. The picker already shows it, so the
// thread does not repeat it each turn.
func (r ComboReason) Static() bool {
	return r == ComboAgentPlace || r == ComboNotAllowed || r == ComboNotLocal
}

// Missing reports whether the member no longer exists.
func (r ComboReason) Missing() bool {
	return r == ComboMissingProvider || r == ComboMissingModel || r == ComboMissingAgent
}

// Provider reports whether the reason holds for every model of the same
// provider: a refused sign-in, or no connection.
func (r ComboReason) Provider() bool { return r == ComboCredential || r == ComboUnreachable }
