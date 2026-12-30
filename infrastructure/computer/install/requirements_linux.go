//go:build linux

package install

import (
	"context"
	"os/exec"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// libcVersion runs getconf GNU_LIBC_VERSION — a var so tests pin the
// probe's answer without a C library to interrogate.
var libcVersion = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "getconf", "GNU_LIBC_VERSION").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// hostRequirements checks the C runtime the pinned ELF needs: both
// Linux assets link against glibc 2.39. A missing getconf or an
// unparseable answer means musl or an unknown runtime — an actionable
// blocker, never a guessed pass.
func hostRequirements(ctx context.Context) error {
	out, err := libcVersion(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return glibcRequirement()
	}
	fields := strings.Fields(out)
	if len(fields) >= 2 && fields[0] == "glibc" {
		if major, minor, ok := parseMajorMinor(fields[1]); ok && versionAtLeast(major, minor, 2, 39) {
			return nil
		}
	}
	return glibcRequirement()
}

func glibcRequirement() *dservice.ComputerInstallRequirement {
	return &dservice.ComputerInstallRequirement{
		Name:     "glibc 2.39 or later",
		Guidance: "On the Linux computer running NusaShell, upgrade to a distribution release that includes glibc 2.39 or later, or ask your administrator. Optimus cannot run on a musl-only system.",
	}
}
