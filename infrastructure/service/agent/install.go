package agent

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// installArgv renders one catalog install command for the host's shell.
// Windows gets PowerShell with errors stopped and progress silenced —
// $ProgressPreference would otherwise repaint the percentage stream
// NusaShell reads. Everywhere else gets bash; -o pipefail makes a failed
// download fail the line, not feed bash an empty script.
func installArgv(goos, command string) (name string, args []string) {
	if goos == "windows" {
		return "powershell.exe", []string{
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text",
			"-Command",
			"$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'\n" + command,
		}
	}
	return "bash", []string{"-o", "pipefail", "-c", command}
}

// installTailBytes bounds the output an install keeps for display: the end
// of a chatty installer is what explains a failure.
const installTailBytes = 16 * 1024

// RunInstall runs one install command from the harness catalog in the
// host's own shell and returns once it has exited. output is the end of
// what it printed, cleaned for display. onOutput is called whenever it
// prints, with the percentage it reported (0-100), or -1 when that output
// names none; calls may be concurrent.
func (d Detector) RunInstall(ctx context.Context, command string, onOutput func(percent int)) (string, error) {
	if d.RunOutput == nil {
		return "", errors.New("agent install: no process runner")
	}
	name, args := installArgv(runtime.GOOS, command)
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = ""
	}
	// env stays nil: the installer must see the environment as it is, so it
	// can add its folder to the shell's PATH when it is missing there — a
	// PATH overlay would hide the gap it exists to close.
	var mu sync.Mutex
	var tail []byte
	reader := &outputPercent{}
	tap := func(b []byte) {
		onOutput(reader.read(b))
		mu.Lock()
		tail = append(tail, b...)
		if len(tail) > installTailBytes {
			tail = append([]byte(nil), tail[len(tail)-installTailBytes:]...)
		}
		mu.Unlock()
	}
	_, _, runErr := d.RunOutput(ctx, nil, dir, tap, name, args...)
	mu.Lock()
	out := installOutput(tail)
	mu.Unlock()
	return out, runErr
}

// installOutput renders the end of an installer's output for display:
// ANSI escapes removed, each line cut to what its last carriage-return
// repaint left, trailing blanks trimmed, blank lines dropped, the last 20
// lines kept, secrets redacted, and the whole capped at 4000 runes.
func installOutput(b []byte) string {
	clean := ansiEscape.ReplaceAllString(string(b), "")
	var lines []string
	for _, line := range strings.Split(clean, "\n") {
		// A progress bar repaints with \r; the owner saw only the last
		// paint. Trailing \r and blanks paint nothing, so they go first —
		// then the text after the last \r is the last paint.
		line = strings.TrimRight(line, " \t\r")
		if i := strings.LastIndexByte(line, '\r'); i >= 0 {
			line = line[i+1:]
		}
		line = strings.TrimRight(line, " \t")
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	out := redact.String(strings.Join(lines, "\n"))
	if r := []rune(out); len(r) > 4000 {
		out = string(r[len(r)-4000:])
	}
	return out
}
