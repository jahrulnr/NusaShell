package config

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
)

// ChatsConfig tunes where linked chats keep their own files. Every chat's
// room works in its own folder under Workspace, so two chats never read
// or write each other's files.
type ChatsConfig struct {
	// Workspace is the root each chat's own folder sits under. A leading
	// "~" is the owner's home directory.
	Workspace string `json:"workspace" default:"~/nusashell/chats"`
	// Telegram and WhatsApp point the chat adapters at another server — a
	// test double such as FakeChannels. They are process settings for
	// development and tests, read once at startup; Settings never shows
	// them. Left empty, the adapters talk to the real services.
	Telegram ChatsTelegramConfig `json:"telegram"`
	WhatsApp ChatsWhatsAppConfig `json:"whatsapp"`
}

// ChatsTelegramConfig redirects the Telegram adapter's Bot API calls.
type ChatsTelegramConfig struct {
	// APIBase is the Bot API root, e.g. "http://127.0.0.1:11120". It serves
	// both /bot<token>/<method> and /file/bot<token>/<path>. Empty is
	// https://api.telegram.org.
	APIBase string `json:"api_base"`
}

// ChatsWhatsAppConfig redirects every WhatsApp connection of the process.
type ChatsWhatsAppConfig struct {
	// Endpoint is a fake WhatsApp server's "host:port". When set, every
	// WhatsApp connection of this process — websocket, pre-login and media —
	// dials it over plain TCP, and the process can no longer reach real
	// WhatsApp.
	Endpoint string `json:"endpoint"`
	// RootKey is the fake server's certificate root public key, 64 hex
	// characters; required with Endpoint. FakeChannels serves it at
	// GET /_fakechannels/whatsapp/server.
	RootKey string `json:"root_key"`
}

func (c *ChatsConfig) Normalize() {
	c.Workspace = strings.TrimSpace(c.Workspace)
	c.Telegram.APIBase = strings.TrimRight(strings.TrimSpace(c.Telegram.APIBase), "/")
	c.WhatsApp.Endpoint = strings.TrimSpace(c.WhatsApp.Endpoint)
	c.WhatsApp.RootKey = strings.TrimSpace(c.WhatsApp.RootKey)
	ApplyDefaults(c)
}

func (c ChatsConfig) validate() error {
	if w := c.Workspace; w != "~" && !strings.HasPrefix(w, "~/") && !filepath.IsAbs(w) {
		return fmt.Errorf("chats.workspace must be an absolute path or start with ~/, got %q", w)
	}
	if apiBase := c.Telegram.APIBase; apiBase != "" {
		u, err := url.Parse(apiBase)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("chats.telegram.api_base must be an absolute http(s) URL, got %q", apiBase)
		}
	}
	wa := c.WhatsApp
	if wa.Endpoint == "" {
		if wa.RootKey != "" {
			return fmt.Errorf("chats.whatsapp.root_key requires chats.whatsapp.endpoint, got %q", wa.RootKey)
		}
		return nil
	}
	if _, port, err := net.SplitHostPort(wa.Endpoint); err != nil || port == "" {
		return fmt.Errorf("chats.whatsapp.endpoint must be host:port, got %q", wa.Endpoint)
	}
	if _, err := wa.RootKeyBytes(); err != nil {
		return err
	}
	return nil
}

// RootKeyBytes decodes the configured certificate root public key.
func (c ChatsWhatsAppConfig) RootKeyBytes() ([32]byte, error) {
	var key [32]byte
	raw, err := hex.DecodeString(c.RootKey)
	if err != nil || len(raw) != 32 {
		return key, fmt.Errorf("chats.whatsapp.root_key must be 64 hex characters, got %q", c.RootKey)
	}
	copy(key[:], raw)
	return key, nil
}

// WorkspaceDir resolves the workspace to an absolute path, expanding "~"
// against the owner's home directory.
func (c ChatsConfig) WorkspaceDir() (string, error) {
	return expandWorkspace("chats.workspace", c.Workspace)
}
