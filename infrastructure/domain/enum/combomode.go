package enum

// ComboMode says which member of a model combo a turn starts with. Whoever
// starts, the rest of the list stands behind it in the listed order.
type ComboMode string

const (
	// ComboOrdered starts every turn with the first member.
	ComboOrdered ComboMode = "ordered"
	// ComboRoundRobin starts each turn with the member after the last
	// turn's starter.
	ComboRoundRobin ComboMode = "round_robin"
	// ComboRandom starts each turn with any member.
	ComboRandom ComboMode = "random"
)

func (m ComboMode) String() string { return string(m) }

// ParseComboMode reads a stored or submitted mode; anything else is not one.
func ParseComboMode(v string) (ComboMode, bool) {
	switch m := ComboMode(v); m {
	case ComboOrdered, ComboRoundRobin, ComboRandom:
		return m, true
	}
	return "", false
}
