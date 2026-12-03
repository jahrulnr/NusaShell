//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectFindsAgentInstalledInNewNvmVersionWithoutRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", "/process-bin-that-does-not-exist")

	// A first detection in this same long-lived process represents the
	// already-running service. The nvm version below is installed only after it.
	var beforeClaude string
	for _, candidate := range (Detector{}).Detect() {
		if candidate.ID == "claude" {
			beforeClaude = candidate.Command
			break
		}
	}

	binDir := filepath.Join(home, ".nvm", "versions", "node", "v22.5.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node", "claude-code-acp"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, ".nvm", "alias"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".nvm", "alias", "default"), []byte("v22.5.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var claudePath string
	for _, candidate := range (Detector{}).Detect() {
		if candidate.ID == "claude" {
			claudePath = candidate.Command
			break
		}
	}
	want := filepath.Join(binDir, "claude-code-acp")
	if beforeClaude == want {
		t.Fatalf("claude was already detected at the new nvm path before install: %q", beforeClaude)
	}
	if claudePath != want {
		t.Fatalf("claude detection = %q, want nvm path %q", claudePath, want)
	}
}
