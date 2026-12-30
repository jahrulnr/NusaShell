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

// Fusion wait defaults: the sidekick-wait target in whole minutes, and
// whether a progress-capable client may keep waiting past that window.
const (
	FusionWaitTargetDefaultMinutes         = 5
	FusionWaitUnlimitedWithProgressDefault = true
)

// ErrFusionChanged rejects a write based on an out-of-date read.
var ErrFusionChanged = errors.New("fusion was changed elsewhere")

// ErrFusionNeedsLocal is the binding rule of a fusion with an agent on either
// side: agents run only on this machine, and the pair shares one place.
var ErrFusionNeedsLocal = errors.New("this fusion uses an agent, and agents run on this computer only; pick another model, or move the thread to this computer")

// Fusion pairs two runtimes in one thread: a lead the owner talks to, and
// one persistent sidekick the lead hands work to. A third side, the critic,
// is optional. Each side is an agent or
// a provider model, so a pair is any of agent–agent, model–agent,
// agent–model, or model–model. A room holds a fusion id, never the fusion:
// an edit reaches every room that runs it on its next turn, and the room's
// own runtime binding is the lead's.
type Fusion struct {
	id                        string
	name                      string
	description               string
	lead                      valueobject.FusionSide
	sidekick                  valueobject.FusionSide
	critic                    valueobject.FusionSide
	criticRoom                enum.CriticRoom
	waitTargetMinutes         int
	waitUnlimitedWithProgress bool
	createdAt                 time.Time
	updatedAt                 time.Time
}

// NewFusion builds a fusion; an empty id mints one.
func NewFusion(id, name string, now time.Time) (*Fusion, error) {
	vo, err := valueobject.NewID("fusion", id)
	if err != nil {
		return nil, err
	}
	f := &Fusion{id: vo.String(), createdAt: now, updatedAt: now,
		criticRoom:                enum.CriticRoomNew,
		waitTargetMinutes:         FusionWaitTargetDefaultMinutes,
		waitUnlimitedWithProgress: FusionWaitUnlimitedWithProgressDefault}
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

// SetPair sets the lead and the sidekick, each with the runtime it runs on and
// how it runs there. Both are required: a fusion with one side is a plain
// thread. The sides' options are the fusion's: every turn of either side runs
// with them, whatever its room picked.
func (f *Fusion) SetPair(lead, sidekick valueobject.FusionSide) error {
	if lead.Binding().IsZero() {
		return errors.New("a fusion needs a lead: an agent or a provider model")
	}
	if sidekick.Binding().IsZero() {
		return errors.New("a fusion needs a sidekick: an agent or a provider model")
	}
	f.lead, f.sidekick = lead, sidekick
	return nil
}

// SetCritic sets the reviewer; the zero side clears it. A critic is
// optional: with none, the fusion is its lead and sidekick alone. Any side
// admits — the same model as the sidekick included — because which model
// reviews well is the owner's call.
func (f *Fusion) SetCritic(critic valueobject.FusionSide) {
	if critic.Binding().IsZero() {
		f.critic = valueobject.FusionSide{}
		return
	}
	f.critic = critic
}

// SetCriticRoom sets what the critic keeps between two reviews.
func (f *Fusion) SetCriticRoom(room enum.CriticRoom) error {
	if _, ok := enum.ParseCriticRoom(room.String()); !ok {
		return errors.New("critic room must be new or reuse")
	}
	f.criticRoom = room
	return nil
}

// SetWaitSettings sets the sidekick-wait target in whole minutes — 1
// through 1440 — and whether a progress-capable client may keep waiting
// past that window. An out-of-range target refuses the whole call: neither
// field moves.
func (f *Fusion) SetWaitSettings(targetMinutes int, unlimitedWithProgress bool) error {
	if targetMinutes < 1 || targetMinutes > 1440 {
		return errors.New("wait target must be between 1 and 1440 minutes")
	}
	f.waitTargetMinutes, f.waitUnlimitedWithProgress = targetMinutes, unlimitedWithProgress
	return nil
}

// CheckEnvironment refuses to run the pair away from this machine when
// either side is an agent.
func (f Fusion) CheckEnvironment(env enum.Environment) error {
	if env == enum.EnvironmentLocal {
		return nil
	}
	if f.lead.Binding().Kind() == enum.RuntimeAgent || f.sidekick.Binding().Kind() == enum.RuntimeAgent {
		return ErrFusionNeedsLocal
	}
	return nil
}

// Touch records a save at now.
func (f *Fusion) Touch(now time.Time) { f.updatedAt = now }

// Restore sets the stored timestamps on hydration.
func (f *Fusion) Restore(created, updated time.Time) { f.createdAt, f.updatedAt = created, updated }

func (f Fusion) ID() string                       { return f.id }
func (f Fusion) Name() string                     { return f.name }
func (f Fusion) Description() string              { return f.description }
func (f Fusion) Lead() valueobject.FusionSide     { return f.lead }
func (f Fusion) Sidekick() valueobject.FusionSide { return f.sidekick }

// Side is the side a room of role runs in this fusion: a side room runs its
// own side, every other role the lead's. ok is false when the fusion has no
// such side — a critic the owner left out or removed.
func (f Fusion) Side(role enum.RoomRole) (side valueobject.FusionSide, ok bool) {
	switch role {
	case enum.RoomSidekick:
		side = f.sidekick
	case enum.RoomCritic:
		side = f.critic
	default:
		side = f.lead
	}
	return side, !side.Binding().IsZero()
}

// Critic is the reviewer side; ok is false when the fusion has none.
func (f Fusion) Critic() (side valueobject.FusionSide, ok bool) { return f.Side(enum.RoomCritic) }

// CriticRoom is what the critic keeps between two reviews.
func (f Fusion) CriticRoom() enum.CriticRoom { return f.criticRoom }

// ClearsRoom reports whether a room of role is emptied before each handoff.
// The sidekick always keeps its context; the critic does as the owner set.
func (f Fusion) ClearsRoom(role enum.RoomRole) bool {
	return role == enum.RoomCritic && f.criticRoom == enum.CriticRoomNew
}

func (f Fusion) WaitTargetMinutes() int          { return f.waitTargetMinutes }
func (f Fusion) WaitUnlimitedWithProgress() bool { return f.waitUnlimitedWithProgress }
func (f Fusion) CreatedAt() time.Time            { return f.createdAt }
func (f Fusion) UpdatedAt() time.Time            { return f.updatedAt }
