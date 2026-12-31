package service

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ExecStatusLine is the line that closes an exec result: how the run ended
// and how long it took.
func ExecStatusLine(status string, elapsed time.Duration) string {
	return fmt.Sprintf("(%s, %.1fs)", status, elapsed.Seconds())
}

// execPassedLine is the one closing line a passing exec run writes: the
// status names a clean exit 0 and the duration follows it.
var execPassedLine = regexp.MustCompile(`^\((?:no output, )?exit 0, \d+\.\d+s\)$`)

// ExecPassed reports whether an exec result closes with a run that ended
// exit 0. It reads the last non-empty line only.
func ExecPassed(output string) bool {
	lines := strings.Split(output, "\n")
	for _, line := range slices.Backward(lines) {
		if line := strings.TrimSpace(line); line != "" {
			return execPassedLine.MatchString(line)
		}
	}
	return false
}
