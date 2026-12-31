//go:build linux

package browser

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// osReleasePath is where the distribution names itself; a test replaces it.
var osReleasePath = "/etc/os-release"

// readOSRelease parses the two fields the offer reads: ID and ID_LIKE.
func readOSRelease() osRelease {
	raw, err := os.ReadFile(osReleasePath)
	if err != nil {
		return osRelease{}
	}
	var rel osRelease
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "ID":
			rel.ID = strings.ToLower(value)
		case "ID_LIKE":
			for word := range strings.FieldsSeq(strings.ToLower(value)) {
				rel.IDLike = append(rel.IDLike, word)
			}
		}
	}
	return rel
}

// dnfRepolistTimeout bounds the repository read: the answer is the
// enabled repositories from the repo files, with no metadata download.
const dnfRepolistTimeout = 5 * time.Second

// epelEnabled reports whether an enabled dnf repository id names EPEL.
// `--cacheonly` keeps it to the configured repositories — no refresh —
// and a failure reads as "not enabled", which costs only the method.
func epelEnabled(dnf string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), dnfRepolistTimeout)
	defer cancel()
	out, _ := exec.CommandContext(ctx, dnf, "-q", "repolist", "--cacheonly").Output()
	return repolistHasEPEL(string(out))
}

// repolistHasEPEL reads the `dnf repolist` table: each line's first field
// is a repository id, the header names the columns.
func repolistHasEPEL(out string) bool {
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "repo" {
			continue
		}
		if strings.Contains(strings.ToLower(fields[0]), "epel") {
			return true
		}
	}
	return false
}
