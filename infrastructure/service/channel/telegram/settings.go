package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Settings is the channel's stored document. The token is not in it.
type Settings struct {
	Enabled bool `json:"enabled"`
	// GroupPolicy is when the bot answers in a group: disabled, mention
	// (an @mention, a reply to the bot, or a /command), or all.
	GroupPolicy string `json:"groupPolicy"`
}

// view is what Settings() returns: the document plus token state.
type view struct {
	Settings
	TokenSet    bool   `json:"tokenSet"`
	BotUsername string `json:"botUsername,omitempty"`
}

// update is what UpdateSettings accepts. Token: absent keeps it, "" removes
// it, a value replaces it. Who may talk to the bot is not here: contacts
// decide (ADR-0015).
type update struct {
	Enabled     *bool   `json:"enabled"`
	GroupPolicy *string `json:"groupPolicy"`
	Token       *string `json:"token"`
}

func defaults() Settings {
	return Settings{Enabled: true, GroupPolicy: "mention"}
}

// failClosed is used until settings load: off.
func failClosed() Settings {
	s := defaults()
	s.Enabled = false
	return s
}

var tokenRe = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{20,}$`)

func (s Settings) validate() error {
	switch {
	case s.GroupPolicy != "disabled" && s.GroupPolicy != "mention" && s.GroupPolicy != "all":
		return fmt.Errorf("group policy %q: expected disabled, mention, or all", s.GroupPolicy)
	}
	return nil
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
		c.log.Warn("could not read Telegram settings; keeping the previous ones", "error", err)
		return fallback
	}
	s := defaults()
	err = json.Unmarshal(raw, &s)
	if err == nil {
		err = s.validate()
	}
	if err != nil {
		c.log.Warn("Telegram settings are corrupt; keeping the previous ones", "error", err)
		return fallback
	}
	return s
}

func (c *Channel) token(ctx context.Context) (string, error) {
	v, err := c.secrets.Get(ctx, drepo.ChannelSecretKey(name, "token"))
	if isNotFound(err) {
		return "", nil
	}
	return v, err
}

// Settings returns the document with token state, never the token.
func (c *Channel) Settings(ctx context.Context) (json.RawMessage, error) {
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	v := view{Settings: c.cfg, TokenSet: token != ""}
	if c.me != nil {
		v.BotUsername = c.me.Username
	}
	c.mu.Unlock()
	return json.Marshal(v)
}

// UpdateSettings applies a partial change, saves it, and reconnects when
// the token or the enabled switch changed.
func (c *Channel) UpdateSettings(ctx context.Context, raw json.RawMessage) error {
	var u update
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&u); err != nil {
		return apperror.New(400, "invalid Telegram settings", err)
	}
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.mu.Lock()
	next := c.cfg
	c.mu.Unlock()
	if u.Enabled != nil {
		next.Enabled = *u.Enabled
	}
	if u.GroupPolicy != nil {
		next.GroupPolicy = *u.GroupPolicy
	}
	if err := next.validate(); err != nil {
		return apperror.New(400, err.Error(), nil)
	}
	tokenChanged := false
	if u.Token != nil {
		t := strings.TrimSpace(*u.Token)
		switch {
		case t == "":
			if err := c.secrets.Delete(ctx, drepo.ChannelSecretKey(name, "token")); err != nil && !isNotFound(err) {
				return err
			}
		case !tokenRe.MatchString(t):
			return apperror.New(400, "that does not look like a bot token from @BotFather (digits:letters)", nil)
		default:
			if err := c.secrets.Set(ctx, drepo.ChannelSecretKey(name, "token"), t); err != nil {
				return err
			}
		}
		tokenChanged = true
	}
	doc, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := c.settings.Put(ctx, name, doc); err != nil {
		return err
	}
	c.mu.Lock()
	wasEnabled := c.cfg.Enabled
	c.cfg = next
	c.mu.Unlock()
	switch {
	case !next.Enabled:
		_ = c.Stop()
		c.setState("disabled", "Enable Telegram to connect.")
	case tokenChanged || !wasEnabled:
		if t, _ := c.token(ctx); t == "" {
			_ = c.Stop()
			c.setState("unconfigured", "Add a bot token from @BotFather to connect.")
		} else {
			return c.Connect(ctx)
		}
	}
	return nil
}

const offsetKey = name + ".offset"

func (c *Channel) loadOffset(ctx context.Context) int64 {
	raw, err := c.settings.Get(ctx, offsetKey)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64)
	return n
}

func (c *Channel) saveOffset(offset int64) {
	_ = c.settings.Put(context.Background(), offsetKey, json.RawMessage(strconv.FormatInt(offset, 10)))
}
