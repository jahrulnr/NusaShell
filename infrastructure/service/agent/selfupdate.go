package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// selfUpdater is one agent CLI whose own updater NusaShell can run: the
// base name of its command, the updater arguments, and the shape the
// command's real path must have.
type selfUpdater struct {
	name    string
	args    []string
	pattern *regexp.Regexp
}

// selfUpdaters are the agent CLIs whose update commands were proven
// against their real installers: cursor-agent keeps versioned folders
// behind a symlink, devin keeps versioned folders behind a `current`
// symlink, opencode replaces one binary in place (also inside an npm
// prefix), and agy replaces one binary in ~/.local/bin.
var selfUpdaters = []selfUpdater{
	{"cursor-agent", []string{"update"}, regexp.MustCompile(`/cursor-agent/versions/[^/]+/cursor-agent$`)},
	{"devin", []string{"update"}, regexp.MustCompile(`/devin/cli/_versions/[^/]+/bin/devin$`)},
	{"opencode", []string{"upgrade"}, regexp.MustCompile(`/\.opencode/bin/opencode$|/node_modules/@opencode/cli/bin/opencode(?:\.exe)?$`)},
	{"agy", []string{"update"}, regexp.MustCompile(`/\.local/bin/agy$`)},
}

// installKeyPatterns collapse the version folder of the two versioned
// layouts to "*", so every version of one installation shares a key. The
// rewrite is idempotent: "*" satisfies [^/]+ and replaces itself.
var installKeyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(/cursor-agent/versions/)[^/]+(/cursor-agent$)`),
	regexp.MustCompile(`(/devin/cli/_versions/)[^/]+(/bin/devin$)`),
}

// installKey is the key holds, launch counts, and proc.executable share
// for one installation: the real path with a versioned layout's version
// folder replaced by "*", every other path unchanged.
func installKey(realPath string) string {
	key := realPath
	for _, re := range installKeyPatterns {
		key = re.ReplaceAllString(key, "${1}*${2}")
	}
	return key
}

// cliBase is the command's file name without the Windows launcher
// suffixes — the same normalization Version applies.
func cliBase(command string) string {
	base := filepath.Base(command)
	for _, suffix := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, suffix)
	}
	return base
}

// SelfUpdate names the installation behind command when it is a known
// agent CLI in a layout its own updater is proven to update. The key
// stays the same across that CLI's versions. ok is false for anything
// else. Nothing is run.
func (Detector) SelfUpdate(command string) (string, bool) {
	if runtime.GOOS == "windows" {
		return "", false
	}
	real, err := filepath.EvalSymlinks(command)
	if err != nil {
		return "", false
	}
	for _, u := range selfUpdaters {
		if u.name == cliBase(command) && u.pattern.MatchString(real) {
			return installKey(real), true
		}
	}
	return "", false
}

// RunSelfUpdate runs the CLI's own updater on such an installation and
// returns once it has exited; the caller reads the version again to
// learn what is installed. onOutput is called whenever the updater
// prints, with the percentage it reported (0-100), or -1 when that
// output names none; calls may be concurrent. It refuses a command
// SelfUpdate refuses.
func (d Detector) RunSelfUpdate(ctx context.Context, command string, onOutput func(percent int)) error {
	if _, ok := d.SelfUpdate(command); !ok {
		return fmt.Errorf("agent self-update: %q is not a self-updating installation", command)
	}
	if d.RunOutput == nil {
		return errors.New("agent self-update: no process runner")
	}
	var args []string
	for _, u := range selfUpdaters {
		if u.name == cliBase(command) {
			args = u.args
			break
		}
	}
	var env []string
	if d.LoginPath != nil {
		if path := d.LoginPath(); path != "" {
			env = []string{"PATH=" + path}
		}
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = ""
	}
	reader := &outputPercent{}
	stdout, stderr, runErr := d.RunOutput(ctx, env, dir, func(b []byte) { onOutput(reader.read(b)) }, command, args...)
	if runErr == nil {
		return nil
	}
	return errors.New(selfUpdateErrorText(ctx, stdout, stderr, runErr))
}

// percentPattern matches one percentage, such as curl's "34.0%". The
// character before it must not belong to the same number.
var percentPattern = regexp.MustCompile(`(?:^|[^\d.])(\d{1,3})(?:\.\d+)?%`)

// outputPercent reads the last percentage out of an updater's output. It
// keeps the end of the previous chunk, because a number can be split
// between two.
type outputPercent struct {
	mu   sync.Mutex
	tail []byte
}

// read returns the last percentage that ends inside chunk, or -1.
func (o *outputPercent) read(chunk []byte) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	seen := len(o.tail)
	buf := append(o.tail, chunk...)
	percent := -1
	for _, m := range percentPattern.FindAllSubmatchIndex(buf, -1) {
		if m[1] <= seen {
			continue
		}
		if n, err := strconv.Atoi(string(buf[m[2]:m[3]])); err == nil && n <= 100 {
			percent = n
		}
	}
	o.tail = append([]byte(nil), buf[max(0, len(buf)-16):]...)
	return percent
}

// ansiEscape matches one CSI sequence; updaters paint progress and
// results with them even when stdout is not a terminal.
var ansiEscape = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")

// selfUpdateLines splits updater output into lines with ANSI escapes and
// carriage returns removed.
func selfUpdateLines(b []byte) []string {
	clean := ansiEscape.ReplaceAllString(string(b), "")
	clean = strings.ReplaceAll(clean, "\r", "")
	return strings.Split(clean, "\n")
}

// selfUpdateErrorText renders what a failed updater said, scrubbed and
// cut to 300 characters like npmErrorText: a deadline first, then the
// first stderr "Error:" line, then the first ✗/■ line (stderr before
// stdout), then the last non-empty stderr line, then a generic sentence.
func selfUpdateErrorText(ctx context.Context, stdout, stderr []byte, runErr error) string {
	if errors.Is(runErr, context.DeadlineExceeded) || context.Cause(ctx) == context.DeadlineExceeded {
		return "the updater did not finish in time"
	}
	se := selfUpdateLines(stderr)
	so := selfUpdateLines(stdout)
	var text string
	for _, line := range se {
		if rest, ok := strings.CutPrefix(line, "Error:"); ok {
			if rest = strings.TrimSpace(rest); rest != "" {
				text = rest
				break
			}
		}
	}
	if text == "" {
		for _, line := range slices.Concat(se, so) {
			line = strings.TrimLeft(line, " \t")
			for _, mark := range []string{"✗", "■"} {
				if rest, ok := strings.CutPrefix(line, mark); ok {
					if rest = strings.TrimSpace(rest); rest != "" {
						text = rest
					}
					break
				}
			}
			if text != "" {
				break
			}
		}
	}
	if text == "" {
		for i := len(se) - 1; i >= 0; i-- {
			if line := strings.TrimSpace(se[i]); line != "" {
				text = line
				break
			}
		}
	}
	if text == "" {
		return "the updater ended with an error"
	}
	text = redact.String(text)
	if utf8.RuneCountInString(text) > 300 {
		text = string([]rune(text)[:300])
	}
	return text
}
