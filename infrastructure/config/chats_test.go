package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A chat workspace nobody set is the default under the owner's home.
func TestChatsWorkspaceDefault(t *testing.T) {
	c := NewConfig()
	if c.Chats.Workspace != "~/nusashell/chats" {
		t.Fatalf("default chats.workspace = %q", c.Chats.Workspace)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := c.Chats.WorkspaceDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "nusashell", "chats"); dir != want {
		t.Fatalf("WorkspaceDir = %q, want %q", dir, want)
	}
}

func TestChatsWorkspaceDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ workspace, want string }{
		{"~/nusashell/chats", filepath.Join(home, "nusashell", "chats")},
		{"~", home},
		{"/var/lib/nusashell/chats", "/var/lib/nusashell/chats"},
		{"/var/lib/../lib/chats", "/var/lib/chats"},
	}
	for _, tc := range cases {
		got, err := ChatsConfig{Workspace: tc.workspace}.WorkspaceDir()
		if err != nil {
			t.Fatalf("%q: %v", tc.workspace, err)
		}
		if got != tc.want {
			t.Errorf("%q = %q, want %q", tc.workspace, got, tc.want)
		}
	}
}

// The document's chats section reaches the same validation boss's does —
// through the config constructor, so a missing call to it fails here.
func TestChatsWorkspaceValidation(t *testing.T) {
	for _, w := range []string{"chats", "nusashell/chats", "./chats", "~owner/chats"} {
		raw := []byte(`{"chats":{"workspace":"` + w + `"}}`)
		if _, err := Validate(raw); err == nil {
			t.Errorf("relative chats.workspace %q accepted", w)
		}
		if err := (ChatsConfig{Workspace: w}).validate(); err == nil || !strings.Contains(err.Error(), "chats.workspace must be") {
			t.Errorf("relative chats.workspace %q: error %v does not name the setting", w, err)
		}
	}
	for _, w := range []string{"~", "~/chats", "/srv/chats"} {
		raw := []byte(`{"chats":{"workspace":"` + w + `"}}`)
		if _, err := Validate(raw); err != nil {
			t.Errorf("valid chats.workspace %q refused: %v", w, err)
		}
	}
	// An omitted section takes the default, and an empty one does too.
	for _, raw := range []string{`{}`, `{"chats":{}}`, `{"chats":{"workspace":""}}`} {
		c, err := Validate([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if c.Chats.Workspace != "~/nusashell/chats" {
			t.Errorf("%s: chats.workspace = %q, want the default", raw, c.Chats.Workspace)
		}
	}
	// Whitespace around a path is trimmed rather than making it relative.
	c, err := Validate([]byte(`{"chats":{"workspace":"  /srv/chats  "}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Chats.Workspace != "/srv/chats" {
		t.Fatalf("trimmed chats.workspace = %q", c.Chats.Workspace)
	}
}

// The fake-server settings are process settings: empty means the real
// services, a set value must be well-formed, and the pair is validated
// together — a root key without an endpoint, or an endpoint without a
// root key, redirects nothing and fails loudly instead.
func TestChatsFakeServerSettings(t *testing.T) {
	rootKey := strings.Repeat("ab", 32)
	valid := []struct {
		name string
		raw  string
		want ChatsConfig
	}{
		{"empty sections", `{"chats":{}}`, ChatsConfig{Workspace: "~/nusashell/chats"}},
		{"telegram api base", `{"chats":{"telegram":{"api_base":" http://127.0.0.1:11120/ "}}}`,
			ChatsConfig{Workspace: "~/nusashell/chats", Telegram: ChatsTelegramConfig{APIBase: "http://127.0.0.1:11120"}}},
		{"https api base", `{"chats":{"telegram":{"api_base":"https://bot.example.com"}}}`,
			ChatsConfig{Workspace: "~/nusashell/chats", Telegram: ChatsTelegramConfig{APIBase: "https://bot.example.com"}}},
		{"whatsapp endpoint and root key", `{"chats":{"whatsapp":{"endpoint":" 127.0.0.1:11120 ","root_key":" ` + rootKey + ` "}}}`,
			ChatsConfig{Workspace: "~/nusashell/chats", WhatsApp: ChatsWhatsAppConfig{Endpoint: "127.0.0.1:11120", RootKey: rootKey}}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Validate([]byte(tc.raw))
			if err != nil {
				t.Fatalf("%s refused: %v", tc.raw, err)
			}
			if c.Chats != tc.want {
				t.Fatalf("%s = %+v, want %+v", tc.raw, c.Chats, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
		want string
	}{
		{"api base without a scheme", `{"chats":{"telegram":{"api_base":"127.0.0.1:11120"}}}`, "chats.telegram.api_base must be"},
		{"api base with a non-http scheme", `{"chats":{"telegram":{"api_base":"ftp://127.0.0.1:11120"}}}`, "chats.telegram.api_base must be"},
		{"api base without a host", `{"chats":{"telegram":{"api_base":"http:///bot"}}}`, "chats.telegram.api_base must be"},
		{"api base with a query", `{"chats":{"telegram":{"api_base":"http://127.0.0.1:11120/?x=1"}}}`, "chats.telegram.api_base must be"},
		{"api base with a fragment", `{"chats":{"telegram":{"api_base":"http://127.0.0.1:11120/#frag"}}}`, "chats.telegram.api_base must be"},
		{"endpoint without a port", `{"chats":{"whatsapp":{"endpoint":"127.0.0.1","root_key":"` + rootKey + `"}}}`, "chats.whatsapp.endpoint must be"},
		{"endpoint with an empty port", `{"chats":{"whatsapp":{"endpoint":"127.0.0.1:","root_key":"` + rootKey + `"}}}`, "chats.whatsapp.endpoint must be"},
		{"endpoint without a root key", `{"chats":{"whatsapp":{"endpoint":"127.0.0.1:11120"}}}`, "chats.whatsapp.root_key must be"},
		{"root key without an endpoint", `{"chats":{"whatsapp":{"root_key":"` + rootKey + `"}}}`, "chats.whatsapp.root_key requires"},
		{"short root key", `{"chats":{"whatsapp":{"endpoint":"127.0.0.1:11120","root_key":"abcd"}}}`, "chats.whatsapp.root_key must be"},
		{"non-hex root key", `{"chats":{"whatsapp":{"endpoint":"127.0.0.1:11120","root_key":"` + strings.Repeat("zz", 32) + `"}}}`, "chats.whatsapp.root_key must be"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Validate([]byte(tc.raw))
			if err == nil {
				t.Fatalf("%s was accepted", tc.raw)
			}
			if caused := apperror.As(err).Caused(); !strings.Contains(caused, tc.want) {
				t.Fatalf("%s: caused by = %q, want it to name %q", tc.raw, caused, tc.want)
			}
		})
	}
}

// RootKeyBytes decodes the 64 hex characters into the 32-byte key the
// wiring hands the adapter.
func TestChatsWhatsAppRootKeyBytes(t *testing.T) {
	key, err := (ChatsWhatsAppConfig{RootKey: strings.Repeat("0a1B", 16)}).RootKeyBytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", key); got != strings.Repeat("0a1b", 16) {
		t.Fatalf("RootKeyBytes = %s", got)
	}
	if _, err := (ChatsWhatsAppConfig{}).RootKeyBytes(); err == nil {
		t.Fatal("an empty root key decoded")
	}
}
