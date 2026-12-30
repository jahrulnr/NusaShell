package install

import (
	"context"
	"regexp"
	"strconv"
)

// CheckRequirements verifies the host can run the pinned Optimus build
// before the download starts. nil means ready; a
// *dservice.ComputerInstallRequirement is an actionable manual blocker;
// any other error means the check itself failed. The probe lives in the
// per-OS hostRequirements — platforms without a pinned asset stub it.
func (in *Installer) CheckRequirements(ctx context.Context) error {
	return hostRequirements(ctx)
}

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)`)

// parseMajorMinor extracts the first major.minor pair in text —
// "glibc 2.36", "14.2.1", and "2.39" all yield their leading numeric
// pair; anything without one reports false.
func parseMajorMinor(text string) (major, minor int, ok bool) {
	m := versionPattern.FindStringSubmatch(text)
	if m == nil {
		return 0, 0, false
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, 0, false
	}
	minor, err = strconv.Atoi(m[2])
	if err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// versionAtLeast reports whether major.minor meets the floor — a newer
// major always passes, so future releases stay ready.
func versionAtLeast(major, minor, wantMajor, wantMinor int) bool {
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}
