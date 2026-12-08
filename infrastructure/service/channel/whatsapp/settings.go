package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Settings is the channel's stored document.
type Settings struct {
	Enabled bool `json:"enabled"`
	// IngestOnly keeps every inbound message for search and never turns
	// one into a turn: the device archives, it does not answer.
	IngestOnly bool `json:"ingestOnly"`
	// GroupPolicy is when the device answers in a group: disabled, mention
	// (an @mention, a reply, or a /command), or all.
	GroupPolicy  string `json:"groupPolicy"`
	ReadReceipts bool   `json:"readReceipts"`
	SendTyping   bool   `json:"sendTyping"`
	// RetentionDays drops kept chat messages older than this many days
	// (0 keeps them).
	RetentionDays int `json:"retentionDays"`
	// SendPacing is the least gap in seconds between two messages to the
	// same chat (0 sends at once); QueueCap bounds the messages waiting
	// for one chat.
	SendPacing int `json:"sendPacing"`
	QueueCap   int `json:"queueCap"`
}

// update is what UpdateSettings accepts: absent fields keep their value.
// Who may talk to the device is not here: contacts decide (ADR-0015).
type update struct {
	Enabled       *bool   `json:"enabled"`
	IngestOnly    *bool   `json:"ingestOnly"`
	GroupPolicy   *string `json:"groupPolicy"`
	ReadReceipts  *bool   `json:"readReceipts"`
	SendTyping    *bool   `json:"sendTyping"`
	RetentionDays *int    `json:"retentionDays"`
	SendPacing    *int    `json:"sendPacing"`
	QueueCap      *int    `json:"queueCap"`
}

func defaults() Settings {
	return Settings{Enabled: true, GroupPolicy: "mention",
		ReadReceipts: true, SendTyping: true, SendPacing: 5, QueueCap: 20}
}

// failClosed is used until settings load: off.
func failClosed() Settings {
	s := defaults()
	s.Enabled = false
	return s
}

func (s Settings) validate() error {
	switch {
	case s.GroupPolicy != "disabled" && s.GroupPolicy != "mention" && s.GroupPolicy != "all":
		return fmt.Errorf("group policy %q: expected disabled, mention, or all", s.GroupPolicy)
	case s.RetentionDays < 0 || s.RetentionDays > 3650:
		return errors.New("retention must be 0 to 3650 days")
	case s.SendPacing < 0 || s.SendPacing > 60:
		return errors.New("send pacing must be 0 to 60 seconds")
	case s.QueueCap < 1 || s.QueueCap > 200:
		return errors.New("the send queue must hold 1 to 200 messages")
	}
	return nil
}

// Routes reports whether an inbound message may become a turn. A
// read-only channel keeps the message and never answers.
func (s Settings) Routes() bool { return s.Enabled && !s.IngestOnly }

// normalizeNumber keeps the digits of a phone number or JID user part.
func normalizeNumber(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	for _, suffix := range []string{"@s.whatsapp.net", "@lid", "@g.us"} {
		v = strings.TrimSuffix(v, suffix)
	}
	if i := strings.IndexByte(v, ':'); i >= 0 {
		v = v[:i]
	}
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, v)
}

func isNotFound(err error) bool { return apperror.As(err).StatusCode() == apperror.StatusNotFound }

// load reads the stored document. A missing one is the defaults; an
// unreadable one keeps fallback rather than opening the channel.
func (c *Channel) load(ctx context.Context, fallback Settings) Settings {
	raw, err := c.settings.Get(ctx, name)
	if isNotFound(err) {
		return defaults()
	}
	if err != nil {
		c.log.Warn("could not read WhatsApp settings; keeping the previous ones", "error", err)
		return fallback
	}
	s := defaults()
	err = json.Unmarshal(raw, &s)
	if err == nil {
		err = s.validate()
	}
	if err != nil {
		c.log.Warn("WhatsApp settings are corrupt; keeping the previous ones", "error", err)
		return fallback
	}
	return s
}

// Settings returns the stored document.
func (c *Channel) Settings(context.Context) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return json.Marshal(c.cfg)
}

// UpdateSettings applies a partial change and saves it. Turning the channel
// off disconnects it; turning it on connects a paired device.
func (c *Channel) UpdateSettings(ctx context.Context, raw json.RawMessage) error {
	var u update
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&u); err != nil {
		return apperror.New(400, "invalid WhatsApp settings", err)
	}
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.mu.Lock()
	next := c.cfg
	c.mu.Unlock()
	if u.Enabled != nil {
		next.Enabled = *u.Enabled
	}
	if u.IngestOnly != nil {
		next.IngestOnly = *u.IngestOnly
	}
	if u.GroupPolicy != nil {
		next.GroupPolicy = *u.GroupPolicy
	}
	if u.ReadReceipts != nil {
		next.ReadReceipts = *u.ReadReceipts
	}
	if u.SendTyping != nil {
		next.SendTyping = *u.SendTyping
	}
	if u.RetentionDays != nil {
		next.RetentionDays = *u.RetentionDays
	}
	if u.SendPacing != nil {
		next.SendPacing = *u.SendPacing
	}
	if u.QueueCap != nil {
		next.QueueCap = *u.QueueCap
	}
	if err := next.validate(); err != nil {
		return apperror.New(400, err.Error(), nil)
	}
	doc, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := c.settings.Put(ctx, name, doc); err != nil {
		return err
	}
	c.mu.Lock()
	was := c.cfg.Enabled
	c.cfg = next
	paired := c.client != nil && c.client.Store.ID != nil
	c.mu.Unlock()
	switch {
	case was && !next.Enabled:
		return c.Disconnect()
	case !was && next.Enabled && paired:
		return c.Connect(ctx)
	}
	return nil
}
