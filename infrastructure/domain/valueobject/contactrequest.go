package valueobject

import "time"

// ContactRequest records a sender recently turned away so the owner can
// make them a contact.
type ContactRequest struct {
	Channel    string    `json:"channel"`
	ExternalID string    `json:"externalId"`
	ChatID     string    `json:"chatId"`
	ChatName   string    `json:"chatName"`
	Name       string    `json:"name"`
	Group      bool      `json:"group"`
	FirstAt    time.Time `json:"firstAt"`
	LastAt     time.Time `json:"lastAt"`
	Count      int       `json:"count"`
}
