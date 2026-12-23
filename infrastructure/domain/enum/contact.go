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

// ChannelIntake is what a channel does with a message that arrives while its
// room's turn runs (ADR-0015 §7).
type ChannelIntake string

const (
	// ChannelIntakeQueue makes every message its own durable input, run in order.
	ChannelIntakeQueue ChannelIntake = "queue"
	// ChannelIntakeSteer lets an eligible plain-text message fold into the running turn.
	ChannelIntakeSteer ChannelIntake = "steer"
)

// String returns the stored intake value.
func (i ChannelIntake) String() string { return string(i) }

// ParseChannelIntake validates a stored or input intake mode.
func ParseChannelIntake(v string) (ChannelIntake, bool) {
	switch i := ChannelIntake(v); i {
	case ChannelIntakeQueue, ChannelIntakeSteer:
		return i, true
	}
	return "", false
}

// ChannelReplies is what a chat gets back from a turn it started (ADR-0015 §9).
type ChannelReplies string

const (
	// ChannelRepliesFinal sends only the text the turn closes with.
	ChannelRepliesFinal ChannelReplies = "final"
	// ChannelRepliesProgress also sends what the assistant says while it works.
	ChannelRepliesProgress ChannelReplies = "progress"
)

// String returns the stored replies value.
func (r ChannelReplies) String() string { return string(r) }

// ParseChannelReplies validates a stored or input replies mode.
func ParseChannelReplies(v string) (ChannelReplies, bool) {
	switch r := ChannelReplies(v); r {
	case ChannelRepliesFinal, ChannelRepliesProgress:
		return r, true
	}
	return "", false
}
