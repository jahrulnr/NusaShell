package agent

import (
	"context"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// alwaysAskValues are the only mode values a contact turn accepts as its
// always-ask proof: exact wire values, never a label match.
var alwaysAskValues = []string{"ask", "always-ask", "always_ask", "alwaysAsk"}

// requireAlwaysAsk proves the session's advertised mode is an always-ask
// one and pins it, before a contact turn dispatches anything. The session
// is fresh — it was opened for this turn — so the pick is applied through
// the ordinary option path and verified by re-reading what the agent
// reports. An agent that cannot name or confirm the mode fails the turn.
func (r *Runtime) requireAlwaysAsk(ctx context.Context, s *session) error {
	s.mu.Lock()
	opts := sessionOptions(s.configs, s.modes)
	s.mu.Unlock()
	var opt dservice.AgentOption
	var value string
	for _, o := range opts {
		if o.Category != "mode" {
			continue
		}
		for _, v := range alwaysAskValues {
			if o.Offers(v) {
				opt, value = o, v
				break
			}
		}
		if value != "" {
			break
		}
	}
	if value == "" {
		return apperror.NewCoded(403, "agent_always_ask_unavailable",
			"This agent can't serve contacts: it offers no always-ask mode.", nil)
	}
	if _, err := r.applyOption(ctx, s, opt.ID, value); err != nil {
		return apperror.NewCoded(403, "agent_always_ask_unavailable",
			"This agent can't serve contacts: it could not confirm its always-ask mode.", err)
	}
	s.mu.Lock()
	verify := sessionOptions(s.configs, s.modes)
	s.mu.Unlock()
	for _, o := range verify {
		if o.ID == opt.ID && o.Current == value {
			return nil
		}
	}
	return apperror.NewCoded(403, "agent_always_ask_unavailable",
		"This agent can't serve contacts: it could not confirm its always-ask mode.", nil)
}
