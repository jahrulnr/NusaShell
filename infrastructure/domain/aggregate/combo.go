package aggregate

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Limits of what a combo holds. The member limit bounds how many failed calls
// one turn can pay for, not how many models an owner has.
const (
	ComboNameMax        = 40
	ComboDescriptionMax = 160
	ComboMembersMax     = 20
)

// ErrComboChanged rejects a write based on an out-of-date read.
var ErrComboChanged = errors.New("combo was changed elsewhere")

// Combo is an ordered list of models that stand in for each other: a turn
// starts with the member the mode picks, and the next member takes over when
// it cannot answer (ADR-0028). A thread holds the combo's id, never the
// combo, so an edit reaches it on its next turn.
type Combo struct {
	id          string
	name        string
	description string
	mode        enum.ComboMode
	// members are runtimes with how they run there: a provider model with
	// its effort, or an agent with its session options — what a fusion side
	// is.
	members   []valueobject.FusionSide
	createdAt time.Time
	updatedAt time.Time
}

// NewCombo builds a combo; an empty id mints one.
func NewCombo(id, name string, now time.Time) (*Combo, error) {
	vo, err := valueobject.NewID("combo", id)
	if err != nil {
		return nil, err
	}
	c := &Combo{id: vo.String(), mode: enum.ComboOrdered, createdAt: now, updatedAt: now}
	if err := c.Rename(name); err != nil {
		return nil, err
	}
	return c, nil
}

// Rename sets the display name: one line, 1–ComboNameMax characters.
func (c *Combo) Rename(name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return errors.New("a combo needs a name")
	}
	if utf8.RuneCountInString(name) > ComboNameMax {
		return errors.New("a combo name is at most 40 characters")
	}
	c.name = name
	return nil
}

// SetDescription sets the one-line summary the picker shows.
func (c *Combo) SetDescription(d string) error {
	d = strings.Join(strings.Fields(d), " ")
	if utf8.RuneCountInString(d) > ComboDescriptionMax {
		return errors.New("a combo description is at most 160 characters")
	}
	c.description = d
	return nil
}

// SetMode sets which member a turn starts with.
func (c *Combo) SetMode(mode enum.ComboMode) error {
	if _, ok := enum.ParseComboMode(mode.String()); !ok {
		return errors.New("combo mode must be ordered, round_robin, or random")
	}
	c.mode = mode
	return nil
}

// SetMembers sets the list, first to last. One member is allowed: an owner
// adds the second later. A combo is never a member, and neither is the same
// model twice — asking it again would fail the same way.
func (c *Combo) SetMembers(members []valueobject.FusionSide) error {
	if len(members) == 0 {
		return errors.New("a combo needs at least one model")
	}
	if len(members) > ComboMembersMax {
		return errors.New("a combo holds at most 20 models")
	}
	seen := make(map[valueobject.BindingEndpoint]bool, len(members))
	for _, m := range members {
		b := m.Binding()
		if b.IsZero() {
			return errors.New("every combo member needs an agent or a provider model")
		}
		if b.Combo() != "" {
			return errors.New("a combo cannot hold another combo; add its models instead")
		}
		if seen[b.Endpoint()] {
			return errors.New("a combo lists each model once")
		}
		seen[b.Endpoint()] = true
	}
	c.members = slices.Clone(members)
	return nil
}

// Touch records a save at now.
func (c *Combo) Touch(now time.Time) { c.updatedAt = now }

// Restore sets the stored timestamps on hydration.
func (c *Combo) Restore(created, updated time.Time) { c.createdAt, c.updatedAt = created, updated }

func (c Combo) ID() string                        { return c.id }
func (c Combo) Name() string                      { return c.name }
func (c Combo) Description() string               { return c.description }
func (c Combo) Mode() enum.ComboMode              { return c.mode }
func (c Combo) Members() []valueobject.FusionSide { return slices.Clone(c.members) }
func (c Combo) CreatedAt() time.Time              { return c.createdAt }
func (c Combo) UpdatedAt() time.Time              { return c.updatedAt }

// Member is the member that runs on b; ok is false when the combo no longer
// lists it.
func (c Combo) Member(b valueobject.RuntimeBinding) (valueobject.FusionSide, bool) {
	i := slices.IndexFunc(c.members, func(m valueobject.FusionSide) bool { return m.Binding().Endpoint() == b.Endpoint() })
	if i < 0 {
		return valueobject.FusionSide{}, false
	}
	return c.members[i], true
}
