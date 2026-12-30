//go:build linux

package install

import (
	"context"
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func withLibcVersion(t *testing.T, fn func(ctx context.Context) (string, error)) {
	t.Helper()
	old := libcVersion
	libcVersion = fn
	t.Cleanup(func() { libcVersion = old })
}

func TestHostRequirementsGlibc(t *testing.T) {
	cases := []struct {
		name      string
		out       string
		err       error
		wantReady bool
	}{
		{"older", "glibc 2.36\n", nil, false},
		{"equal", "glibc 2.39\n", nil, true},
		{"newer", "glibc 2.40\n", nil, true},
		{"future major", "glibc 3.0\n", nil, true},
		{"unrecognized runtime", "musl libc\n", nil, false},
		{"empty answer", "", nil, false},
		{"missing tool", "", errors.New("exec: getconf: executable file not found"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withLibcVersion(t, func(context.Context) (string, error) { return tc.out, tc.err })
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
			if req.Name != "glibc 2.39 or later" {
				t.Fatalf("requirement name = %q", req.Name)
			}
			wantGuidance := "On the Linux computer running NusaShell, upgrade to a distribution release that includes glibc 2.39 or later, or ask your administrator. Optimus cannot run on a musl-only system."
			if req.Guidance != wantGuidance {
				t.Fatalf("requirement guidance = %q", req.Guidance)
			}
			if req.URL != "" {
				t.Fatalf("requirement url = %q, want empty", req.URL)
			}
		})
	}
}
