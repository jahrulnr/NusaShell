package valueobject

import "slices"

// ConfigSelection is one stored pick of an agent's session option: {id,
// value} in the position it must apply.
type ConfigSelection struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// ConfigSelections is the ordered pick list — an agent's defaults first,
// then the room's own picks, each replacing the default at its position.
// Order is what a map cannot keep: a dependent option (the effort a model
// pick materializes, for one) must apply after the pick that makes it
// real.
type ConfigSelections []ConfigSelection

// Value is the stored pick for id, when one exists.
func (s ConfigSelections) Value(id string) (string, bool) {
	i := slices.IndexFunc(s, func(c ConfigSelection) bool { return c.ID == id })
	if i < 0 {
		return "", false
	}
	return s[i].Value, true
}
