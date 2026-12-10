package config

import (
	"fmt"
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
}

func (c *ChatsConfig) Normalize() {
	c.Workspace = strings.TrimSpace(c.Workspace)
	ApplyDefaults(c)
}

func (c ChatsConfig) validate() error {
	if w := c.Workspace; w != "~" && !strings.HasPrefix(w, "~/") && !filepath.IsAbs(w) {
		return fmt.Errorf("chats.workspace must be an absolute path or start with ~/, got %q", w)
	}
	return nil
}

// WorkspaceDir resolves the workspace to an absolute path, expanding "~"
// against the owner's home directory.
func (c ChatsConfig) WorkspaceDir() (string, error) {
	return expandWorkspace("chats.workspace", c.Workspace)
}
