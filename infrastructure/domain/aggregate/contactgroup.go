package aggregate

import (
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ContactGroup is a group the assistant may answer in: a policy ceiling and
// the admission of members who are not contacts.
type ContactGroup struct {
	channel, chatID, name string
	ceiling               valueobject.PolicyID
	memberDefault         enum.UnknownSenderRule
	createdAt             time.Time
}

// NewContactGroup validates a group admission record.
func NewContactGroup(channel, chatID, name string, ceiling valueobject.PolicyID, memberDefault enum.UnknownSenderRule, now time.Time) (*ContactGroup, error) {
	channel, chatID, name = strings.TrimSpace(channel), strings.TrimSpace(chatID), strings.TrimSpace(name)
	if channel == "" || strings.ContainsAny(channel, " \t\r\n") || chatID == "" || strings.ContainsAny(chatID, " \t\r\n") {
		return nil, errors.New("contact group channel and chat id are required and must not contain whitespace")
	}
	g := &ContactGroup{channel: channel, chatID: chatID, createdAt: now}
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

// Channel is the channel owning the group.
func (g *ContactGroup) Channel() string { return g.channel }

// ChatID is the channel's group id.
func (g *ContactGroup) ChatID() string { return g.chatID }

// Name is the group display name.
func (g *ContactGroup) Name() string { return g.name }

// Ceiling is the highest policy the group allows.
func (g *ContactGroup) Ceiling() valueobject.PolicyID { return g.ceiling }

// MemberDefault is the admission of members without contacts.
func (g *ContactGroup) MemberDefault() enum.UnknownSenderRule { return g.memberDefault }

// CreatedAt is when the record was created.
func (g *ContactGroup) CreatedAt() time.Time { return g.createdAt }

// Rename sets the display name.
func (g *ContactGroup) Rename(name string) error {
	g.name = strings.TrimSpace(name)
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

// SetMemberDefault changes admission of unknown members.
func (g *ContactGroup) SetMemberDefault(r enum.UnknownSenderRule) error {
	if _, ok := enum.ParseUnknownSenderRule(string(r)); !ok {
		return errors.New("unknown contact group member default")
	}
	g.memberDefault = r
	return nil
}
