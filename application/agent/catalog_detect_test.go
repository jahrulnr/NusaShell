//go:build !windows

package appagent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// A catalog entry that names a knownCLI id promises the argv the detector
// will launch. Stub every catalog binary on an isolated PATH and let the
// real Detector answer — the comparison is against what detection actually
// produces, not a second copy of the table.
func TestCatalogArgvMatchesWhatTheDetectorLaunches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	bin := t.TempDir()
	for _, e := range List() {
		for _, name := range e.Binaries {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("PATH", bin)

	detected := map[string][]string{}
	for _, c := range (serviceagent.Detector{}).Detect() {
		detected[c.ID] = c.Args
	}
	checked := 0
	for _, e := range List() {
		args, ok := detected[e.ID]
		if !ok {
			continue // a catalog id with no knownCLI launches nothing to compare
		}
		checked++
		if !slices.Equal(args, e.ACPArgs) {
			t.Errorf("%s: detector launches %v but the catalog says %v", e.ID, args, e.ACPArgs)
		}
	}
	if checked == 0 {
		t.Fatal("no catalog entry was detected — the parity check proved nothing")
	}
	// Both shipped entries must actually be detectable, or parity is vacuous.
	for _, id := range []string{"agy", "opencode"} {
		if _, ok := detected[id]; !ok {
			t.Errorf("%s was not detected with its stub on PATH", id)
		}
	}
}
