//go:build !windows

package appagent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// A catalog entry launches the binary its knownCLI id names, with the argv
// the detector will actually use. Stub every catalog binary on an isolated
// PATH and let the real Detector answer — the comparison is against what
// detection actually produces, not a second copy of the table.
func TestCatalogArgvMatchesWhatTheDetectorLaunches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	bin := t.TempDir()
	for _, name := range []string{"agy", "opencode", "kiro-cli"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)

	detected := map[string][]string{}
	for _, c := range (serviceagent.Detector{}).Detect() {
		detected[c.ID] = c.Args
	}
	for _, e := range List() {
		args, ok := detected[e.ID]
		if !ok {
			t.Errorf("%s was not detected with its stub on PATH", e.ID)
			continue
		}
		if !slices.Equal(args, e.ACPArgs) {
			t.Errorf("%s: detector launches %v but the catalog says %v", e.ID, args, e.ACPArgs)
		}
	}
}
