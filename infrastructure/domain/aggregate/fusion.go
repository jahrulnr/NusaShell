package aggregate

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Limits of what a fusion holds.
const (
	FusionNameMax        = 40
	FusionDescriptionMax = 160
)

// ErrFusionChanged rejects a write based on an out-of-date read.
var ErrFusionChanged = errors.New("fusion was changed elsewhere")

// Fusion pairs two runtimes in one thread: a lead the owner talks to, and
// one persistent sidekick the lead hands work to. Each side is an agent or
// a provider model, so a pair is any of agent–agent, model–agent,
// agent–model, or model–model. A room holds a fusion id, never the fusion:
// an edit reaches every room that runs it on its next turn, and the room's
// own runtime binding is the lead's.
type Fusion struct {
	id          string
	name        string
	description string
	lead        valueobject.RuntimeBinding
	sidekick    valueobject.RuntimeBinding
	// sidekickEffort rides a provider sidekick only; unset = the model's
	// configured effort.
	sidekickEffort enum.Effort
	createdAt      time.Time
	updatedAt      time.Time
}

// NewFusion builds a fusion; an empty id mints one.
func NewFusion(id, name string, now time.Time) (*Fusion, error) {
	vo, err := valueobject.NewID("fusion", id)
	if err != nil {
		return nil, err
	}
	f := &Fusion{id: vo.String(), createdAt: now, updatedAt: now}
	if err := f.Rename(name); err != nil {
		return nil, err
	}
	return f, nil
}

// Rename sets the display name: one line, 1–FusionNameMax characters.
func (f *Fusion) Rename(name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return errors.New("a fusion needs a name")
	}
	if utf8.RuneCountInString(name) > FusionNameMax {
		return errors.New("a fusion name is at most 40 characters")
	}
	f.name = name
	return nil
}

// SetDescription sets the one-line summary the picker shows.
func (f *Fusion) SetDescription(d string) error {
	d = strings.Join(strings.Fields(d), " ")
	if utf8.RuneCountInString(d) > FusionDescriptionMax {
		return errors.New("a fusion description is at most 160 characters")
	}
	f.description = d
	return nil
}

// SetPair sets the lead and the sidekick. Both are required: a fusion with
// one side is a plain thread. A reasoning effort rides a provider sidekick
// only — an agent carries its own among its session options.
func (f *Fusion) SetPair(lead, sidekick valueobject.RuntimeBinding, sidekickEffort enum.Effort) error {
	if lead.IsZero() {
		return errors.New("a fusion needs a lead: an agent or a provider model")
	}
	if sidekick.IsZero() {
		return errors.New("a fusion needs a sidekick: an agent or a provider model")
	}
	if sidekickEffort.IsUnset() {
		sidekickEffort = ""
	}
	if sidekickEffort != "" && sidekick.Kind() == enum.RuntimeAgent {
		return errors.New("an agent sidekick takes no reasoning effort; it keeps its own session options")
	}
	f.lead, f.sidekick, f.sidekickEffort = lead, sidekick, sidekickEffort
	return nil
}

// Touch records a save at now.
func (f *Fusion) Touch(now time.Time) { f.updatedAt = now }

// Restore sets the stored timestamps on hydration.
func (f *Fusion) Restore(created, updated time.Time) { f.createdAt, f.updatedAt = created, updated }

func (f Fusion) ID() string                           { return f.id }
func (f Fusion) Name() string                         { return f.name }
func (f Fusion) Description() string                  { return f.description }
func (f Fusion) Lead() valueobject.RuntimeBinding     { return f.lead }
func (f Fusion) Sidekick() valueobject.RuntimeBinding { return f.sidekick }
func (f Fusion) SidekickEffort() enum.Effort          { return f.sidekickEffort }
func (f Fusion) CreatedAt() time.Time                 { return f.createdAt }
func (f Fusion) UpdatedAt() time.Time                 { return f.updatedAt }
