package valueobject

import (
	"errors"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// FusionSide is one side of a fusion: the runtime it runs on and how it runs
// there. A provider model side takes a reasoning effort (unset = the model's
// configured one); an agent side takes its session options (mode, effort, …).
// Each runtime takes only its own, as a persona's defaults do, and the fusion
// owns these settings: every turn of the side's rooms runs with them.
type FusionSide struct {
	binding RuntimeBinding
	effort  enum.Effort
	options ConfigSelections
}

// NewFusionSide builds a side. An agent side may name its model in the
// composite form some agents expose (base[reasoning_effort=max]): the picks
// in the brackets become the side's options, the base model stays the
// binding's, and an explicit option of the same id wins over a bracket pick.
func NewFusionSide(b RuntimeBinding, effort enum.Effort, options ConfigSelections) (FusionSide, error) {
	if b.IsZero() {
		return FusionSide{}, errors.New("a fusion side needs a runtime: an agent or a provider model")
	}
	if effort.IsUnset() {
		effort = ""
	}
	if b.Kind() == enum.RuntimeAgent {
		if effort != "" {
			return FusionSide{}, errors.New("an agent side takes no reasoning effort; pick its session options instead")
		}
		if base, picks := ParseAgentModelID(b.AgentModel()); len(picks) > 0 {
			merged := slices.Clone(picks)
			for _, o := range options {
				if i := slices.IndexFunc(merged, func(s ConfigSelection) bool { return s.ID == o.ID }); i >= 0 {
					merged[i] = o
				} else {
					merged = append(merged, o)
				}
			}
			options = merged
			nb, err := NewAgentBinding(b.AgentID(), base)
			if err != nil {
				return FusionSide{}, err
			}
			b = nb
		}
		if err := options.Validate(); err != nil {
			return FusionSide{}, err
		}
	} else if len(options) > 0 {
		return FusionSide{}, errors.New("a provider model side takes no agent options")
	}
	if len(options) == 0 {
		options = nil
	}
	return FusionSide{binding: b, effort: effort, options: slices.Clone(options)}, nil
}

// Binding is the runtime the side runs on.
func (s FusionSide) Binding() RuntimeBinding { return s.binding }

// Effort is the reasoning effort a provider model side runs with; unset when
// the model's configured one applies.
func (s FusionSide) Effort() enum.Effort { return s.effort }

// Options are the session options an agent side runs with, in apply order.
func (s FusionSide) Options() ConfigSelections { return slices.Clone(s.options) }
