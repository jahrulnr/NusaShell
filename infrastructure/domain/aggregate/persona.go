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

// DefaultPersonaID is the persona a room runs when it names none, or when
// the one it named was deleted: the general-purpose assistant.
const DefaultPersonaID = "default"

// BuiltinPersonaIDs are the personas every installation has. The owner may
// rewrite them and reset them to how they ship, never delete them.
var BuiltinPersonaIDs = []string{DefaultPersonaID, "agent", "creator", "researcher"}

// Limits of what a persona holds. The instructions ride every turn of every
// room that runs the persona, so they are bounded like the owner profile.
const (
	PersonaNameMax         = 40
	PersonaDescriptionMax  = 160
	PersonaInstructionsMax = 16 * 1024
)

// PersonaIcons are the glyphs a persona may show. A closed set: the client
// draws each one, so a name outside it has nothing to draw.
var PersonaIcons = []string{"spark", "code", "palette", "flask", "book", "compass", "bot", "user", "globe", "terminal", "pencil", "image", "video", "shield", "layers", "message"}

var (
	// ErrPersonaBuiltin refuses deleting a persona every installation has;
	// it can only be reset to how it ships.
	ErrPersonaBuiltin = errors.New("a built-in persona cannot be deleted; reset it instead")
	// ErrPersonaNotBuiltin refuses resetting a persona the owner made: it has
	// no shipped form to return to.
	ErrPersonaNotBuiltin = errors.New("only a built-in persona can be reset")
	// ErrPersonaChanged rejects a write based on an out-of-date read.
	ErrPersonaChanged = errors.New("persona was changed elsewhere")
)

// Persona is how a room's assistant approaches its work: standing
// instructions added to every turn, and optionally the model and effort a
// room switches to when the owner picks it. A room holds a persona id, never
// the persona: an edit reaches every room that runs it on its next turn.
type Persona struct {
	id           string
	name         string
	icon         string
	description  string
	instructions string
	builtin      bool
	// learnedStyle opts the persona into the learned style block; the
	// shipped default persona has it on, every other builtin and
	// owner-made persona off.
	learnedStyle bool
	// binding is the model the persona suggests; zero = keep the room's.
	binding valueobject.RuntimeBinding
	// effort and upstream ride a provider binding only; unset = keep the
	// room's.
	effort   enum.Effort
	upstream string
	// options are the agent's session options (its mode, effort, …) an agent
	// binding brings, in apply order; a provider binding has none.
	options   valueobject.ConfigSelections
	createdAt time.Time
	updatedAt time.Time
}

// NewPersona builds a persona. An empty id mints one for an owner-made
// persona; a built-in id marks it built-in.
func NewPersona(id, name string, now time.Time) (*Persona, error) {
	vo, err := valueobject.NewID("persona", id)
	if err != nil {
		return nil, err
	}
	p := &Persona{id: vo.String(), builtin: slices.Contains(BuiltinPersonaIDs, vo.String()), icon: "spark", createdAt: now, updatedAt: now}
	if err := p.Rename(name); err != nil {
		return nil, err
	}
	return p, nil
}

// Rename sets the display name: one line, 1–PersonaNameMax characters.
func (p *Persona) Rename(name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return errors.New("a persona needs a name")
	}
	if utf8.RuneCountInString(name) > PersonaNameMax {
		return errors.New("a persona name is at most 40 characters")
	}
	p.name = name
	return nil
}

// SetIcon picks the glyph; "" keeps the default one.
func (p *Persona) SetIcon(icon string) error {
	if icon == "" {
		icon = "spark"
	}
	if !slices.Contains(PersonaIcons, icon) {
		return errors.New("unknown persona icon " + icon)
	}
	p.icon = icon
	return nil
}

// SetDescription sets the one-line summary the picker shows.
func (p *Persona) SetDescription(d string) error {
	d = strings.Join(strings.Fields(d), " ")
	if utf8.RuneCountInString(d) > PersonaDescriptionMax {
		return errors.New("a persona description is at most 160 characters")
	}
	p.description = d
	return nil
}

// SetInstructions sets the standing instructions; "" leaves the assistant as
// it is (the Default persona ships that way).
func (p *Persona) SetInstructions(text string) error {
	text = strings.TrimSpace(text)
	if len(text) > PersonaInstructionsMax {
		return errors.New("persona instructions are at most 16 KB")
	}
	p.instructions = text
	return nil
}

// SetDefaults sets the model the persona suggests and the picks that ride
// it: a provider model takes a reasoning effort and an aggregator upstream,
// an agent takes its own session options (mode, effort, …) — each runtime
// only its own, as a room does. A zero binding suggests none and carries
// nothing: a pick without a model would land on whatever the room runs.
func (p *Persona) SetDefaults(b valueobject.RuntimeBinding, effort enum.Effort, upstream string, options valueobject.ConfigSelections) error {
	upstream = strings.TrimSpace(upstream)
	if effort.IsUnset() {
		effort = ""
	}
	if b.IsZero() {
		p.binding, p.effort, p.upstream, p.options = b, "", "", nil
		return nil
	}
	if b.Kind() == enum.RuntimeAgent {
		if effort != "" || upstream != "" {
			return errors.New("an agent takes no reasoning effort or upstream; pick its session options instead")
		}
		if err := options.Validate(); err != nil {
			return err
		}
	} else if len(options) > 0 {
		return errors.New("a provider model takes no agent options")
	}
	if len(options) == 0 {
		options = nil
	}
	options = slices.Clone(options)
	p.binding, p.effort, p.upstream, p.options = b, effort, upstream, options
	return nil
}

// SetLearnedStyle opts the persona into or out of the learned style
// block the nightly pass maintains.
func (p *Persona) SetLearnedStyle(on bool) { p.learnedStyle = on }

// Deletable answers whether the owner may remove the persona.
func (p Persona) Deletable() error {
	if p.builtin {
		return ErrPersonaBuiltin
	}
	return nil
}

// Resettable answers whether the persona has a shipped form to return to.
func (p Persona) Resettable() error {
	if !p.builtin {
		return ErrPersonaNotBuiltin
	}
	return nil
}

// Touch records a save at now.
func (p *Persona) Touch(now time.Time) { p.updatedAt = now }

// Restore sets the stored timestamps on hydration.
func (p *Persona) Restore(created, updated time.Time) { p.createdAt, p.updatedAt = created, updated }

// Prompt is the persona as the model reads it: its name and instructions,
// or "" when it adds nothing.
func (p Persona) Prompt() string {
	if p.instructions == "" {
		return ""
	}
	return "# Persona: " + p.name + "\n\nThe owner picked this persona for the thread. Follow it alongside the instructions above; it never overrides safety, tool permissions, or the owner's own message.\n\n" + p.instructions
}

func (p Persona) ID() string                                 { return p.id }
func (p Persona) Name() string                               { return p.name }
func (p Persona) Icon() string                               { return p.icon }
func (p Persona) Description() string                        { return p.description }
func (p Persona) Instructions() string                       { return p.instructions }
func (p Persona) Builtin() bool                              { return p.builtin }
func (p Persona) LearnedStyle() bool                         { return p.learnedStyle }
func (p Persona) Binding() valueobject.RuntimeBinding        { return p.binding }
func (p Persona) Effort() enum.Effort                        { return p.effort }
func (p Persona) Upstream() string                           { return p.upstream }
func (p Persona) AgentOptions() valueobject.ConfigSelections { return slices.Clone(p.options) }
func (p Persona) CreatedAt() time.Time                       { return p.createdAt }
func (p Persona) UpdatedAt() time.Time                       { return p.updatedAt }
