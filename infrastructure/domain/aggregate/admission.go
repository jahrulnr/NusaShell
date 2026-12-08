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
	// RefuseUnknown refuses a sender with no contact.
	RefuseUnknown AdmissionReason = "unknown_sender"
	// RefuseGroupNotAdded refuses a group with no group record.
	RefuseGroupNotAdded AdmissionReason = "group_not_added"
	// RefuseAmbiguous refuses identities that name more than one contact.
	RefuseAmbiguous AdmissionReason = "ambiguous_identity"
)

// Admission is the guard decision for one sender. Access carries the
// effective grant set resolved for an admitted sender; it stays zero on a
// refusal.
type Admission struct {
	Admit    bool
	Reason   AdmissionReason
	Contact  *Contact
	Owner    bool
	AskOwner bool
	Access   valueobject.AccessRules
}

// AdmitSender decides whether a message may become a turn. In a group, a
// group record must exist — for the owner too.
func AdmitSender(sender *Contact, inGroup bool, group *ContactGroup, unknown enum.UnknownSenderRule) Admission {
	if inGroup && group == nil {
		return Admission{Reason: RefuseGroupNotAdded}
	}
	if sender != nil && sender.Policy() == valueobject.ContactPolicyBlocked {
		return Admission{Reason: RefuseBlocked, Contact: sender}
	}
	if sender != nil {
		return Admission{Admit: true, Reason: AdmitContact, Contact: sender, Owner: sender.Owner()}
	}
	rule := unknown
	if inGroup {
		rule = group.MemberDefault()
	}
	switch rule {
	case enum.UnknownSenderGuest:
		return Admission{Admit: true, Reason: AdmitGuest}
	case enum.UnknownSenderAsk:
		return Admission{Reason: RefuseUnknown, AskOwner: true}
	default:
		return Admission{Reason: RefuseUnknown}
	}
}
