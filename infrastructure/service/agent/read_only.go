package agent

import (
	"context"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// readOnlyModeValues are the mode values a critic's review session accepts,
// in the order it tries them: the most read-only offering first. Matched
// against the offered choices' exact wire values, never a label.
var readOnlyModeValues = []string{"read-only", "readonly", "plan", "ask"}

// readOnlyTakes reports whether a critic's review session applies a pick for
// the option: the model, and how hard it thinks. Every other pick is left out,
// because an agent names its own settings and one of them may lift the
// permission checks the review depends on.
func (r *Runtime) readOnlyTakes(s *session, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if modelID, _, _ := modelOption(s.configs); id == "model" || id == modelID {
		return true
	}
	for _, o := range sessionOptions(s.configs, s.modes) {
		if o.ID == id {
			return o.Category == "thought_level"
		}
	}
	return false
}

// requireReadOnly proves the session offers a read-only mode and pins it,
// before a critic's prompt is dispatched and after every other setting. The
// pick is applied through the ordinary option path, whatever mode the side's
// options named, and verified by re-reading what the agent reports. An agent that cannot name or confirm
// the mode fails the turn before the prompt is sent.
func (r *Runtime) requireReadOnly(ctx context.Context, s *session) error {
	s.mu.Lock()
	opts := sessionOptions(s.configs, s.modes)
	s.mu.Unlock()
	var opt dservice.AgentOption
	var value string
	for _, want := range readOnlyModeValues {
		for _, o := range opts {
			if o.Category != "mode" {
				continue
			}
			for _, choice := range o.Choices {
				if strings.EqualFold(choice.Value, want) {
					opt, value = o, choice.Value
					break
				}
			}
			if value != "" {
				break
			}
		}
		if value != "" {
			break
		}
	}
	if value == "" {
		return apperror.NewCoded(409, "agent_read_only_unavailable",
			"This agent cannot be a critic: it offers no read-only mode.", nil)
	}
	if _, err := r.applyOption(ctx, s, opt.ID, value); err != nil {
		return apperror.NewCoded(409, "agent_read_only_unavailable",
			"This agent cannot be a critic: it could not confirm its read-only mode.", err)
	}
	s.mu.Lock()
	verify := sessionOptions(s.configs, s.modes)
	s.mu.Unlock()
	for _, o := range verify {
		if o.ID == opt.ID && o.Current == value {
			s.mu.Lock()
			s.readOnly = true
			s.mu.Unlock()
			return nil
		}
	}
	return apperror.NewCoded(409, "agent_read_only_unavailable",
		"This agent cannot be a critic: it could not confirm its read-only mode.", nil)
}
