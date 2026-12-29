//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDesktopInstallCommandLinux checks the Desktop install line the update
// panel offers on Linux: the installer with --desktop on a machine without
// apt-get, apt otherwise.
func TestDesktopInstallCommandLinux(t *testing.T) {
	const installer = "curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash -s -- --desktop"
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got := desktopInstallCommand(); got != installer {
		t.Fatalf("desktopInstallCommand = %q without apt-get, want the installer line", got)
	}
	apt := filepath.Join(dir, "apt-get")
	if err := os.WriteFile(apt, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := desktopInstallCommand(); got != "sudo apt update && sudo apt upgrade" {
		t.Fatalf("desktopInstallCommand = %q with apt-get, want the apt line", got)
	}
}
