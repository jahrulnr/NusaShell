//go:build !windows

package sandbox

// copiedEnv is the server variables copied into the child when set
// (ADR-0019 §4).
var copiedEnv = []string{"PATH", "LANG", "LC_ALL", "TERM", "TZ"}

// fixedEnv is the platform's fixed environment pairs; Unix adds none
// (ADR-0019 §7).
var fixedEnv []string

// homeEnv returns the home and temporary-directory variables for home and
// tmp (both already created), creating any further directory it names.
func homeEnv(home, tmp string) ([]string, error) {
	return []string{"HOME=" + home, "TMPDIR=" + tmp}, nil
}
