package valueobject

import (
	"errors"
	"strings"
)

// ContactIdentity is a person's address on one channel: a WhatsApp JID
// without its device part, a Telegram user id. Which addresses a channel
// accepts is the channel adapter's knowledge, not this type's.
type ContactIdentity struct {
	Channel    string `json:"channel"`
	ExternalID string `json:"externalId"`
}

// NewContactIdentity validates a channel address.
func NewContactIdentity(channel, externalID string) (ContactIdentity, error) {
	channel = strings.ToLower(strings.TrimSpace(channel))
	externalID = strings.TrimSpace(externalID)
	if channel == "" || strings.ContainsAny(channel, " \t\r\n") {
		return ContactIdentity{}, errors.New("contact identity channel is required and must not contain whitespace")
	}
	if externalID == "" || strings.ContainsAny(externalID, " \t\r\n") {
		return ContactIdentity{}, errors.New("contact identity external id is required and must not contain whitespace")
	}
	if len(externalID) > 256 {
		return ContactIdentity{}, errors.New("contact identity external id is at most 256 bytes")
	}
	return ContactIdentity{Channel: channel, ExternalID: externalID}, nil
}
