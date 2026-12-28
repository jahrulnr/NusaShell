//go:build windows

package shell

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoterminalhistory "github.com/jahrulnr/nusashell/infrastructure/repository/terminalhistory"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// ansiEscape matches the CSI and OSC sequences a console shell emits —
// PSReadLine colors its input, so a recalled command is not contiguous
// text until they are stripped.
var ansiEscape = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\].*?(?:\x07|\x1b\\\\)")

// winReader drains a shell's console output and waits for markers, like
// the linux pty test's reader.
type winReader struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	pos  int
	wake chan struct{}
}

func startWinReader(r io.Reader) *winReader {
	w := &winReader{wake: make(chan struct{}, 1)}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := r.Read(b)
			if n > 0 {
				w.mu.Lock()
				w.buf.WriteString(ansiEscape.ReplaceAllString(string(b[:n]), ""))
				w.mu.Unlock()
				select {
				case w.wake <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return w
}

func (w *winReader) waitFor(t *testing.T, want string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		w.mu.Lock()
		if i := bytes.Index(w.buf.Bytes()[w.pos:], []byte(want)); i >= 0 {
			end := w.pos + i + len(want)
			out := string(w.buf.Bytes()[w.pos:end])
			w.pos = end
			w.mu.Unlock()
			return out
		}
		w.mu.Unlock()
		if time.Now().After(deadline) {
			w.mu.Lock()
			tail := w.buf.String()
			w.mu.Unlock()
			if len(tail) > 2000 {
				tail = tail[len(tail)-2000:]
			}
			t.Fatalf("timed out waiting for %q; output tail: %q", want, tail)
		}
		select {
		case <-w.wake:
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func powershellPath() string {
	for _, name := range []string{"pwsh", "powershell"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// The owner's shell on Windows keeps one history per project key end to
// end: a command typed in one session lands in the history file before the
// tab closes, and a reopened session recalls it with the up arrow.
func TestLocalOpenShellHistoryWindows(t *testing.T) {
	tests := []struct {
		name   string
		find   func() string
		hist   string
		prompt string
	}{
		{"git bash", system.GitBash, "bash_history", "$ "},
		{"powershell", powershellPath, "powershell_history.txt", "PS "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			program := tc.find()
			if program == "" {
				t.Skip(tc.name + " is not installed")
			}
			root := t.TempDir()
			h, err := repoterminalhistory.New(root).Open("p_win")
			if err != nil {
				t.Fatalf("open history: %v", err)
			}
			hist := &h
			local := Local{loginShell: func() string { return program }}
			open := func() (dservice.Shell, *winReader) {
				t.Helper()
				sh, err := local.Open(context.Background(), dservice.ShellCommand{History: hist}, 120, 30)
				if err != nil {
					t.Fatalf("open shell: %v", err)
				}
				return sh, startWinReader(sh)
			}

			sh, r := open()
			// Wait for the first prompt: input sent earlier can be read
			// by the console host before the shell's line editor is
			// attached, and then it never reaches the history.
			r.waitFor(t, tc.prompt)
			// Type a command and wait for its output, so the shell has run
			// it before the session closes.
			if _, err := sh.Write([]byte("echo nusashell-win-marker\r")); err != nil {
				t.Fatalf("write: %v", err)
			}
			r.waitFor(t, "nusashell-win-marker")
			// The next prompt means the shell's per-command history save
			// already ran; closing earlier can kill it mid-save.
			r.waitFor(t, tc.prompt)
			_ = sh.Close()

			data, err := os.ReadFile(filepath.Join(hist.Dir, tc.hist))
			if err != nil {
				t.Fatalf("read history file: %v", err)
			}
			if !strings.Contains(string(data), "echo nusashell-win-marker") {
				t.Fatalf("history file = %q, want the typed command", data)
			}

			sh, r = open()
			defer sh.Close()
			r.waitFor(t, tc.prompt)
			// Up arrow recalls the last command onto the prompt.
			if _, err := sh.Write([]byte("\x1b[A")); err != nil {
				t.Fatalf("write arrow-up: %v", err)
			}
			r.waitFor(t, "echo nusashell-win-marker")
		})
	}
}
