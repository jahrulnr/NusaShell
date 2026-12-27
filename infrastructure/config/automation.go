package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// AutomationConfig tunes where project-less automation rooms keep their own
// files. The setting reaches rooms a run binds after the change; a room
// already bound to a workspace keeps it.
type AutomationConfig struct {
	// Workspace is the root each project-less automation's folder sits under.
	// A leading "~" is the owner's home directory.
	Workspace string `json:"workspace" default:"~/nusashell/automation"`
}

func (c *AutomationConfig) Normalize() {
	c.Workspace = strings.TrimSpace(c.Workspace)
	ApplyDefaults(c)
}

func (c AutomationConfig) validate() error {
	if w := c.Workspace; w != "~" && !strings.HasPrefix(w, "~/") && !filepath.IsAbs(w) {
		return fmt.Errorf("automation.workspace must be an absolute path or start with ~/, got %q", w)
	}
	return nil
}

// WorkspaceDir resolves the workspace to an absolute path, expanding "~"
// against the owner's home directory.
func (c AutomationConfig) WorkspaceDir() (string, error) {
	return expandWorkspace("automation.workspace", c.Workspace)
}
