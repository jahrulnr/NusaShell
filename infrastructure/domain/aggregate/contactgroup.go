package aggregate

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ContactGroup is a group the assistant may answer in: a policy ceiling and
// the admission of members who are not contacts. Enabled false is Off: the
// record keeps its ceiling, member default, brief, model, and guard, and no
// message from the group is answered.
type ContactGroup struct {
	channel, chatID, name string
	brief                 string
	model                 valueobject.ServingModel
	guard                 valueobject.GuardCheckpoints
	ceiling               valueobject.PolicyID
	memberDefault         enum.UnknownSenderRule
	enabled               bool
	configured            bool
	createdAt             time.Time
	updatedAt             time.Time
}

// NewContactGroup validates a group admission record.
func NewContactGroup(channel, chatID, name string, ceiling valueobject.PolicyID, memberDefault enum.UnknownSenderRule, now time.Time) (*ContactGroup, error) {
	channel, chatID, name = strings.TrimSpace(channel), strings.TrimSpace(chatID), strings.TrimSpace(name)
	if channel == "" || strings.ContainsAny(channel, " \t\r\n") || chatID == "" || strings.ContainsAny(chatID, " \t\r\n") {
		return nil, errors.New("contact group channel and chat id are required and must not contain whitespace")
	}
	g := &ContactGroup{channel: channel, chatID: chatID, guard: valueobject.NoGuardCheckpoints, enabled: true, createdAt: now, updatedAt: now}
	if err := g.Rename(name); err != nil {
		return nil, err
	}
	if err := g.SetCeiling(ceiling); err != nil {
		return nil, err
	}
	if err := g.SetMemberDefault(memberDefault); err != nil {
		return nil, err
	}
	return g, nil
}

// HydrateContactGroup restores a stored group, its enable flag and its
// timestamps included, so the repository reads exactly what it wrote.
func HydrateContactGroup(channel, chatID, name, brief string, model valueobject.ServingModel, guard valueobject.GuardCheckpoints, ceiling valueobject.PolicyID, memberDefault enum.UnknownSenderRule, enabled bool, configured bool, createdAt, updatedAt time.Time) (*ContactGroup, error) {
	g, err := NewContactGroup(channel, chatID, name, ceiling, memberDefault, createdAt)
	if err != nil {
		return nil, err
	}
	if err := g.SetBrief(brief); err != nil {
		return nil, err
	}
	if err := g.SetModel(model); err != nil {
		return nil, err
	}
	g.guard = guard
	g.enabled, g.updatedAt = enabled, updatedAt
	g.configured = configured
	return g, nil
}

// Channel is the channel owning the group.
func (g *ContactGroup) Channel() string { return g.channel }

// ChatID is the channel's group id.
func (g *ContactGroup) ChatID() string { return g.chatID }

// Name is the group display name.
func (g *ContactGroup) Name() string { return g.name }

// Ceiling is the highest policy the group allows.
func (g *ContactGroup) Ceiling() valueobject.PolicyID { return g.ceiling }

// Brief is the owner's brief for this group: the register its turns
// answer in. It shapes tone only.
func (g *ContactGroup) Brief() string { return g.brief }

// Model is the serving model for this group's room; the zero value means
// the Chat channels model serves it.
func (g *ContactGroup) Model() valueobject.ServingModel { return g.model }

// Guard is which checkpoints ask the guard in this group. In a group the
// group's toggles decide (ADR-0015 §2); a new group starts with every
// checkpoint off — the guard is opt-in (#127).
func (g *ContactGroup) Guard() valueobject.GuardCheckpoints { return g.guard }

// MemberDefault is the admission of members without contacts.
func (g *ContactGroup) MemberDefault() enum.UnknownSenderRule { return g.memberDefault }

// CreatedAt is when the record was created.
func (g *ContactGroup) CreatedAt() time.Time { return g.createdAt }

// UpdatedAt is when it last changed.
func (g *ContactGroup) UpdatedAt() time.Time { return g.updatedAt }

// Enabled reports whether the assistant answers in this group. False is
// Off: every message from it is refused, the owner's included.
func (g *ContactGroup) Enabled() bool { return g.enabled }

// Configured reports whether the owner ever saved this group. An imported
// default the owner never opened stays unconfigured, so unlinking its
// channel can forget it (ADR-0015 §1).
func (g *ContactGroup) Configured() bool { return g.configured }

// MarkConfigured records that the owner saved this group, bumping
// updatedAt only on the transition.
func (g *ContactGroup) MarkConfigured(now time.Time) {
	if !g.configured {
		g.configured, g.updatedAt = true, now
	}
}

// SetEnabled switches the group on or off, keeping everything it
// configures so re-enabling costs nothing.
func (g *ContactGroup) SetEnabled(on bool, now time.Time) {
	g.enabled, g.updatedAt = on, now
}

// Rename sets the display name: folded to one line and capped at 100
// runes, because the name reaches the guard prompt as the audience.
func (g *ContactGroup) Rename(name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	g.name = name
	return nil
}

// SetCeiling changes the group policy ceiling. Any syntactically valid
// policy id may ceiling a group — including owner-defined ones — except
// blocked.
func (g *ContactGroup) SetCeiling(p valueobject.PolicyID) error {
	if p == valueobject.ContactPolicyBlocked {
		return errors.New("a group ceiling cannot be blocked; use member default refuse instead")
	}
	if _, ok := valueobject.ParseContactPolicy(p.String()); !ok {
		return errors.New("unknown contact group ceiling")
	}
	g.ceiling = p
	return nil
}

// SetBrief replaces the owner's brief for this group.
func (g *ContactGroup) SetBrief(brief string) error {
	brief = strings.TrimSpace(brief)
	if utf8.RuneCountInString(brief) > contactBriefRunes {
		return errors.New("a group brief is at most 2000 characters")
	}
	g.brief = brief
	return nil
}

// SetModel replaces the serving model for this group's room. The shape is
// checked here; whether the named agent or provider exists is resolved
// when a room opens.
func (g *ContactGroup) SetModel(m valueobject.ServingModel) error {
	n, err := m.Normalized()
	if err != nil {
		return err
	}
	g.model = n
	return nil
}

// SetGuard replaces which checkpoints ask the guard in this group.
func (g *ContactGroup) SetGuard(c valueobject.GuardCheckpoints) { g.guard = c }

// SetMemberDefault changes admission of unknown members.
func (g *ContactGroup) SetMemberDefault(r enum.UnknownSenderRule) error {
	if _, ok := enum.ParseUnknownSenderRule(string(r)); !ok {
		return errors.New("unknown contact group member default")
	}
	g.memberDefault = r
	return nil
}
