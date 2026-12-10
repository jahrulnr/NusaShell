package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
