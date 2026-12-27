package config

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAutomationWorkspaceDefaultAndExpansion(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	c := NewConfig()
	if c.Automation.Workspace != "~/nusashell/automation" {
		t.Fatalf("default automation.workspace = %q", c.Automation.Workspace)
	}
	dir, err := c.Automation.WorkspaceDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "nusashell", "automation"); dir != want {
		t.Fatalf("WorkspaceDir = %q, want %q", dir, want)
	}

	explicit := filepath.Join(t.TempDir(), "automation-root")
	c, err = Validate([]byte(`{"automation":{"workspace":"` + strings.ReplaceAll(explicit, `\`, `\\`) + `"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Automation.Workspace != explicit {
		t.Fatalf("explicit workspace = %q, want %q", c.Automation.Workspace, explicit)
	}
	dir, err = c.Automation.WorkspaceDir()
	if err != nil || dir != explicit {
		t.Fatalf("explicit WorkspaceDir = %q, %v; want %q", dir, err, explicit)
	}
}

func TestAutomationWorkspaceValidation(t *testing.T) {
	for _, w := range []string{"automation", "nusashell/automation", "./automation", "~owner/automation"} {
		raw := []byte(`{"automation":{"workspace":"` + w + `"}}`)
		if _, err := Validate(raw); err == nil {
			t.Errorf("relative automation.workspace %q accepted", w)
		}
		if err := (AutomationConfig{Workspace: w}).validate(); err == nil || !strings.Contains(err.Error(), "automation.workspace must be") {
			t.Errorf("relative automation.workspace %q: error %v does not name the setting", w, err)
		}
	}
	for _, raw := range []string{`{}`, `{"automation":{}}`, `{"automation":{"workspace":""}}`} {
		c, err := Validate([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if c.Automation.Workspace != "~/nusashell/automation" {
			t.Errorf("%s: automation.workspace = %q, want the default", raw, c.Automation.Workspace)
		}
	}
	c, err := Validate([]byte(`{"automation":{"workspace":"  /srv/automation  "}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Automation.Workspace != "/srv/automation" {
		t.Fatalf("trimmed automation.workspace = %q", c.Automation.Workspace)
	}
}
