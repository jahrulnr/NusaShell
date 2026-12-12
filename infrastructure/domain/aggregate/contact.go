package aggregate

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Contact is one person the assistant may know, across their channel
// identities. Enabled false is Off: the record and everything it configures
// stay, but the assistant does not answer the person (ADR-0015 §1) — Off is
// not Blocked, which refuses them everywhere.
type Contact struct {
	id, name, notes string
	brief           string
	model           valueobject.ServingModel
	policy          valueobject.PolicyID
	override        valueobject.AccessOverride
	identities      []valueobject.ContactIdentity
	enabled         bool
	configured      bool
	createdAt       time.Time
	updatedAt       time.Time
}

// NewContact builds an enabled contact, minting its id when id is empty.
func NewContact(id, name string, policy valueobject.PolicyID, ids []valueobject.ContactIdentity, now time.Time) (*Contact, error) {
	vo, err := valueobject.NewID("contact", id)
	if err != nil {
		return nil, err
	}
	return hydrateContact(vo.String(), name, "", "", valueobject.ServingModel{}, policy, valueobject.AccessOverride{}, ids, true, false, now, now)
}

// HydrateContact validates a stored contact without minting its id. The
// owner is always enabled: the record that says otherwise is corrupted,
// and the owner's permanent place does not depend on a column.
func HydrateContact(id, name, notes, brief string, model valueobject.ServingModel, policy valueobject.PolicyID, override valueobject.AccessOverride, ids []valueobject.ContactIdentity, enabled bool, configured bool, createdAt, updatedAt time.Time) (*Contact, error) {
	if err := valueobject.ValidID(id); err != nil {
		return nil, err
	}
	if policy == valueobject.ContactPolicyOwner {
		enabled = true
	}
	return hydrateContact(id, name, notes, brief, model, policy, override, ids, enabled, configured, createdAt, updatedAt)
}

func hydrateContact(id, name, notes, brief string, model valueobject.ServingModel, policy valueobject.PolicyID, override valueobject.AccessOverride, ids []valueobject.ContactIdentity, enabled bool, configured bool, createdAt, updatedAt time.Time) (*Contact, error) {
	c := &Contact{id: id, enabled: enabled, configured: configured, createdAt: createdAt, updatedAt: updatedAt}
	if err := c.Rename(name, updatedAt); err != nil {
		return nil, err
	}
	if err := c.SetNotes(notes, updatedAt); err != nil {
		return nil, err
	}
	if err := c.SetBrief(brief, updatedAt); err != nil {
		return nil, err
	}
	if err := c.SetModel(model, updatedAt); err != nil {
		return nil, err
	}
	if err := c.SetAccess(policy, override, updatedAt); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if id.Channel == "" || id.ExternalID == "" {
			return nil, errors.New("a contact identity needs a channel and an external id")
		}
		if !slices.ContainsFunc(c.identities, func(x valueobject.ContactIdentity) bool { return sameIdentity(x, id) }) {
			c.identities = append(c.identities, id)
		}
	}
	return c, nil
}

// ID is the contact id.
func (c *Contact) ID() string { return c.id }

// Name is the display name.
func (c *Contact) Name() string { return c.name }

// Notes are the owner's notes.
func (c *Contact) Notes() string { return c.notes }

// Brief is the owner's brief about this contact: who they are to the
// owner, and the register to answer them in. It shapes tone only.
func (c *Contact) Brief() string { return c.brief }

// Model is the serving model for this contact's direct chats; the zero
// value means the Chat channels model serves them.
func (c *Contact) Model() valueobject.ServingModel { return c.model }

// Policy is the contact's access policy id.
func (c *Contact) Policy() valueobject.PolicyID { return c.policy }

// AccessOverride is the contact's per-field deviation from its policy.
func (c *Contact) AccessOverride() valueobject.AccessOverride { return c.override.Clone() }

// Identities are the channel addresses held by the contact.
func (c *Contact) Identities() []valueobject.ContactIdentity { return slices.Clone(c.identities) }

// CreatedAt is when the contact was created.
func (c *Contact) CreatedAt() time.Time { return c.createdAt }

// UpdatedAt is when it last changed.
func (c *Contact) UpdatedAt() time.Time { return c.updatedAt }

// Owner reports whether this is the owner contact.
func (c *Contact) Owner() bool { return c.policy == valueobject.ContactPolicyOwner }

// Enabled reports whether the assistant answers this person. False is Off:
// a direct message is refused and, in a group, the person counts as a
// member without a contact.
func (c *Contact) Enabled() bool { return c.enabled }

// Configured reports whether the owner ever saved this contact. An imported
// default the owner never opened stays unconfigured, so unlinking its
// channel can forget it (ADR-0015 §1).
func (c *Contact) Configured() bool { return c.configured }

// MarkConfigured records that the owner saved this contact, bumping
// updatedAt only on the transition.
func (c *Contact) MarkConfigured(now time.Time) {
	if !c.configured {
		c.configured, c.updatedAt = true, now
	}
}

// SetEnabled switches the contact on or off. Off keeps the record — policy,
// override, brief, model, identities, guard — so re-enabling costs nothing.
// The owner can never be turned off: their place is not a decision.
func (c *Contact) SetEnabled(on bool, now time.Time) error {
	if !on && c.Owner() {
		return errors.New("the owner contact cannot be turned off")
	}
	c.enabled, c.updatedAt = on, now
	return nil
}

// Rename sets the display name.
func (c *Contact) Rename(name string, now time.Time) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return errors.New("a contact name is required, at most 120 characters")
	}
	c.name, c.updatedAt = name, now
	return nil
}

// SetNotes replaces the owner's notes.
func (c *Contact) SetNotes(notes string, now time.Time) error {
	if utf8.RuneCountInString(notes) > 4000 {
		return errors.New("contact notes are at most 4000 characters")
	}
	c.notes, c.updatedAt = notes, now
	return nil
}

// contactBriefRunes bounds a brief: long enough for relation, language,
// and register; short enough to stay a brief.
const contactBriefRunes = 2000

// SetBrief replaces the owner's brief about this contact.
func (c *Contact) SetBrief(brief string, now time.Time) error {
	brief = strings.TrimSpace(brief)
	if utf8.RuneCountInString(brief) > contactBriefRunes {
		return errors.New("a contact brief is at most 2000 characters")
	}
	c.brief, c.updatedAt = brief, now
	return nil
}

// SetModel replaces the serving model for this contact's direct chats.
// The shape is checked here; whether the named agent or provider exists
// is resolved when a room opens.
func (c *Contact) SetModel(m valueobject.ServingModel, now time.Time) error {
	n, err := m.Normalized()
	if err != nil {
		return err
	}
	c.model, c.updatedAt = n, now
	return nil
}

// SetAccess changes the policy and the per-field override. The override is
// checked against the new policy — for example the owner memory scope
// survives only on the owner policy. The owner keeps the owner policy: a
// contact that may be demoted is not the owner, and Blocked is a decision
// about someone else.
func (c *Contact) SetAccess(p valueobject.PolicyID, override valueobject.AccessOverride, now time.Time) error {
	if _, ok := valueobject.ParseContactPolicy(p.String()); !ok {
		return errors.New("unknown contact policy")
	}
	if c.Owner() && p != valueobject.ContactPolicyOwner {
		return errors.New("the owner contact keeps the owner policy")
	}
	if err := override.Apply(valueobject.AccessRules{}).Validate(p); err != nil {
		return err
	}
	c.policy, c.override, c.updatedAt = p, override.Clone(), now
	return nil
}

func sameIdentity(a, b valueobject.ContactIdentity) bool {
	return a.Channel == b.Channel && a.ExternalID == b.ExternalID
}

// AddIdentities adds the identities not already held and reports them.
func (c *Contact) AddIdentities(now time.Time, ids ...valueobject.ContactIdentity) []valueobject.ContactIdentity {
	var added []valueobject.ContactIdentity
	for _, id := range ids {
		held := slices.ContainsFunc(c.identities, func(x valueobject.ContactIdentity) bool { return sameIdentity(x, id) }) ||
			slices.ContainsFunc(added, func(x valueobject.ContactIdentity) bool { return sameIdentity(x, id) })
		if !held {
			added = append(added, id)
		}
	}
	if len(added) > 0 {
		c.identities = append(c.identities, added...)
		c.updatedAt = now
	}
	return added
}

// RemoveIdentity removes one held identity.
func (c *Contact) RemoveIdentity(id valueobject.ContactIdentity, now time.Time) bool {
	n := len(c.identities)
	c.identities = slices.DeleteFunc(c.identities, func(x valueobject.ContactIdentity) bool { return sameIdentity(x, id) })
	if len(c.identities) != n {
		c.updatedAt = now
		return true
	}
	return false
}

// Absorb moves from's identities into c. c keeps its own name, notes,
// brief, model, and policy.
func (c *Contact) Absorb(from *Contact, now time.Time) error {
	if from == nil || c.id == from.id {
		return errors.New("a contact cannot be merged into itself")
	}
	if from.Owner() {
		return errors.New("the owner contact is merged into, never away")
	}
	c.AddIdentities(now, from.identities...)
	from.identities = nil
	from.updatedAt = now
	return nil
}
