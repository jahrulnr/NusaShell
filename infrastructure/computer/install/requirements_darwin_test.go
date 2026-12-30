//go:build darwin

package install

import (
	"context"
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func withMacOSVersion(t *testing.T, fn func(ctx context.Context) (string, error)) {
	t.Helper()
	old := macOSVersion
	macOSVersion = fn
	t.Cleanup(func() { macOSVersion = old })
}

func TestHostRequirementsMacOS(t *testing.T) {
	cases := []struct {
		name      string
		out       string
		err       error
		wantReady bool
	}{
		{"older major", "10.15.7\n", nil, false},
		{"macOS 11", "11.7.10\n", nil, false},
		{"equal floor", "12.0\n", nil, true},
		{"newer minor", "12.6.1\n", nil, true},
		{"newer major", "14.2.1\n", nil, true},
		{"unrecognized", "not a version\n", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withMacOSVersion(t, func(context.Context) (string, error) { return tc.out, tc.err })
			err := hostRequirements(context.Background())
			if tc.wantReady {
				if err != nil {
					t.Fatalf("ready case returned %v", err)
				}
				return
			}
			req, ok := errors.AsType[*dservice.ComputerInstallRequirement](err)
			if !ok {
				t.Fatalf("err = %v (%T), want *ComputerInstallRequirement", err, err)
			}
			if req.Name != "macOS 12 or later" {
				t.Fatalf("requirement name = %q", req.Name)
			}
			wantGuidance := "On the Mac running NusaShell, open System Settings → General → Software Update and upgrade macOS. If this Mac is managed, ask your administrator."
			if req.Guidance != wantGuidance {
				t.Fatalf("requirement guidance = %q", req.Guidance)
			}
			if req.URL != "https://support.apple.com/en-us/108382" {
				t.Fatalf("requirement url = %q", req.URL)
			}
		})
	}
}

// A probe that cannot run at all is an internal check failure, not a
// manual step the owner could act on.
func TestHostRequirementsProbeFailureIsInternal(t *testing.T) {
	withMacOSVersion(t, func(context.Context) (string, error) {
		return "", errors.New("sw_vers: no such file")
	})
	err := hostRequirements(context.Background())
	if err == nil {
		t.Fatal("hostRequirements succeeded with a failing probe")
	}
	if _, ok := errors.AsType[*dservice.ComputerInstallRequirement](err); ok {
		t.Fatalf("probe failure must not be a requirement blocker: %v", err)
	}
}
