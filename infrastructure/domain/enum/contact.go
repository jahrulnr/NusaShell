package enum

// UnknownSenderRule is what a channel does with someone without a contact.
type UnknownSenderRule string

const (
	// UnknownSenderRefuse turns away a sender with no contact.
	UnknownSenderRefuse UnknownSenderRule = "refuse"
	// UnknownSenderAsk turns them away while asking the owner to add them.
	UnknownSenderAsk UnknownSenderRule = "ask"
	// UnknownSenderGuest admits them under the guest policy.
	UnknownSenderGuest UnknownSenderRule = "guest"
)

// String returns the stored rule value.
func (r UnknownSenderRule) String() string { return string(r) }

// ParseUnknownSenderRule validates a stored or input rule.
func ParseUnknownSenderRule(v string) (UnknownSenderRule, bool) {
	switch r := UnknownSenderRule(v); r {
	case UnknownSenderRefuse, UnknownSenderAsk, UnknownSenderGuest:
		return r, true
	}
	return "", false
}
