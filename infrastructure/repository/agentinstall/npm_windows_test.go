//go:build windows

package agentinstall

import (
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// InspectNPM knows only npm's Unix global layout; on Windows every
// command — recognized name or not — is unknown. This test needs no
// filesystem fixtures, so it runs without symlink privileges.
func TestInspectNPMWindowsUnknown(t *testing.T) {
	for _, command := range []string{
		`C:\Users\nusashell\AppData\Roaming\npm\claude-agent-acp`,
		"/usr/local/bin/codex-acp",
	} {
		got, found, err := NPM{}.Inspect(command)
		if err != nil {
			t.Fatalf("NPM{}.Inspect(%q): %v", command, err)
		}
		if found {
			t.Fatalf("NPM{}.Inspect(%q) reported %+v on windows", command, got)
		}
		if got != (drepo.AgentInstallation{}) {
			t.Fatalf("NPM{}.Inspect(%q) returned nonzero %+v on windows", command, got)
		}
	}
}
