package valueobject

import (
	"fmt"
	"slices"
	"strings"
)

// ConfigSelection is one stored pick of an agent's session option: {id,
// value} in the position it must apply.
type ConfigSelection struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// Valid answers whether the pick fits what any agent option may hold: a
// non-blank id of at most 128 bytes and a value of 1–256 bytes. The ids and
// values themselves are the agent's own; only it knows which exist.
func (c ConfigSelection) Valid() error {
	if strings.TrimSpace(c.ID) == "" || len(c.ID) > 128 || c.Value == "" || len(c.Value) > 256 {
		return fmt.Errorf("invalid agent option %q", c.ID)
	}
	return nil
}

// ConfigSelections is the ordered pick list — an agent's defaults first,
// then the room's own picks, each replacing the default at its position.
// Order is what a map cannot keep: a dependent option (the effort a model
// pick materializes, for one) must apply after the pick that makes it
// real.
type ConfigSelections []ConfigSelection

// Validate answers whether every pick is valid and names its option once:
// a second pick of the same option would leave which one applies to order.
func (s ConfigSelections) Validate() error {
	seen := make(map[string]bool, len(s))
	for _, c := range s {
		if err := c.Valid(); err != nil {
			return err
		}
		if seen[c.ID] {
			return fmt.Errorf("agent option %q is picked twice", c.ID)
		}
		seen[c.ID] = true
	}
	return nil
}

// Value is the stored pick for id, when one exists.
func (s ConfigSelections) Value(id string) (string, bool) {
	i := slices.IndexFunc(s, func(c ConfigSelection) bool { return c.ID == id })
	if i < 0 {
		return "", false
	}
	return s[i].Value, true
}
