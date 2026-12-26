package aggregate

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// AdmissionReason classifies the admission decision for diagnostics.
type AdmissionReason string

const (
	// AdmitContact admits a known contact.
	AdmitContact AdmissionReason = "contact"
	// AdmitGuest admits an unknown sender as a guest.
	AdmitGuest AdmissionReason = "guest"
	// RefuseBlocked refuses a blocked contact.
	RefuseBlocked AdmissionReason = "blocked"
	// RefuseOff refuses a direct message from a contact that is Off on the
	// channel, or everywhere. Off is
	// not Blocked: the record keeps its configuration, and the person is
	// simply not answered — no stranger rule, no owner prompt, no request.
	RefuseOff AdmissionReason = "contact_off"
	// RefuseUnknown refuses a sender with no contact.
	RefuseUnknown AdmissionReason = "unknown_sender"
	// RefuseGroupNotAdded refuses a group with no group record.
	RefuseGroupNotAdded AdmissionReason = "group_not_added"
	// RefuseGroupOff refuses every message from a group that is Off.
	RefuseGroupOff AdmissionReason = "group_off"
	// RefuseAmbiguous refuses identities that name more than one contact.
	RefuseAmbiguous AdmissionReason = "ambiguous_identity"
)

// Admission is the guard decision for one sender. Access carries the
// effective grant set resolved for an admitted sender; it stays zero on a
// refusal. Group is the group record whenever the sender wrote in a group
// that has one, admitted or not: in a group the group's brief and model
// serve the room, never the sender's (ADR-0015 §2).
type Admission struct {
	Admit    bool
	Reason   AdmissionReason
	Contact  *Contact
	Group    *ContactGroup
	Owner    bool
	AskOwner bool
	Access   valueobject.AccessRules
}

// ServingModel is the model that serves this admitted chat before the
// Chat channels default (ADR-0015 §5): the group's in a group — never the
// sender's — and the contact's in a direct chat. Zero when none is set or
// when Access does not allow its runtime kind.
func (a Admission) ServingModel() valueobject.ServingModel {
	var m valueobject.ServingModel
	switch {
	case a.Group != nil:
		m = a.Group.Model()
	case a.Contact != nil:
		m = a.Contact.Model()
	default:
		return valueobject.ServingModel{}
	}
	if m.IsZero() || !a.Access.AllowsRuntime(m.Kind()) {
		return valueobject.ServingModel{}
	}
	return m
}

// Brief is the register brief for this chat: the group's in a group, the
// contact's in a direct chat (zero for a guest without a contact). It
// shapes tone only — admission and access never read it.
func (a Admission) Brief() valueobject.ContactBrief {
	switch {
	case a.Group != nil:
		return valueobject.ContactBrief{Group: true, Name: a.Group.Name(), Register: a.Group.Brief()}
	case a.Contact != nil:
		return valueobject.ContactBrief{Name: a.Contact.Name(), Register: a.Contact.Brief()}
	default:
		return valueobject.ContactBrief{}
	}
}

// AdmitSender decides whether a message may become a turn. In a group, a
// group record must exist — for the owner too — and a group that is Off
// answers nobody. Blocked refuses a person everywhere; Off on this channel
// refuses their direct messages while leaving them an ordinary member in a
// group, where the group's member default decides — the owner included
// (ADR-0015 §1).
func AdmitSender(channel string, sender *Contact, inGroup bool, group *ContactGroup, unknown enum.UnknownSenderRule) Admission {
	if inGroup && group == nil {
		return Admission{Reason: RefuseGroupNotAdded}
	}
	base := Admission{Group: group}
	if inGroup && !group.Enabled() {
		return Admission{Reason: RefuseGroupOff}
	}
	if sender != nil && sender.Policy() == valueobject.ContactPolicyBlocked {
		base.Reason = RefuseBlocked
		base.Contact = sender
		return base
	}
	if sender != nil && !sender.AnswersOn(channel) {
		if !inGroup {
			base.Reason = RefuseOff
			base.Contact = sender
			return base
		}
		// In a group an Off contact is a member without a contact: the
		// group's own rule admits or refuses them, and their configuration
		// never reaches the turn.
		sender = nil
	}
	if sender != nil {
		base.Admit = true
		base.Reason = AdmitContact
		base.Contact = sender
		base.Owner = sender.Owner()
		return base
	}
	rule := unknown
	if inGroup {
		rule = group.MemberDefault()
	}
	switch rule {
	case enum.UnknownSenderGuest:
		base.Admit = true
		base.Reason = AdmitGuest
	case enum.UnknownSenderAsk:
		base.Reason = RefuseUnknown
		base.AskOwner = true
	default:
		base.Reason = RefuseUnknown
	}
	return base
}
