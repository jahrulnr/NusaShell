//go:build linux

package shell

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoterminalhistory "github.com/jahrulnr/nusashell/infrastructure/repository/terminalhistory"
)

// ptyReader drains a shell's output into a buffer; waitFor consumes
// through the next occurrence of a marker, so tests synchronize on what
// the shell printed instead of sleeping.
type ptyReader struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	pos  int
	wake chan struct{}
}

func startPtyReader(sh dservice.Shell) *ptyReader {
	r := &ptyReader{wake: make(chan struct{}, 1)}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := sh.Read(b)
			if n > 0 {
				r.mu.Lock()
				r.buf.Write(b[:n])
				r.mu.Unlock()
				select {
				case r.wake <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return r
}

// waitFor returns everything read up to and including the next want.
func (r *ptyReader) waitFor(t *testing.T, want string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		r.mu.Lock()
		if i := bytes.Index(r.buf.Bytes()[r.pos:], []byte(want)); i >= 0 {
			end := r.pos + i + len(want)
			out := string(r.buf.Bytes()[r.pos:end])
			r.pos = end
			r.mu.Unlock()
			return out
		}
		r.mu.Unlock()
		if time.Now().After(deadline) {
			r.mu.Lock()
			tail := r.buf.String()
			r.mu.Unlock()
			if len(tail) > 2000 {
				tail = tail[len(tail)-2000:]
			}
			t.Fatalf("timed out waiting for %q; output tail: %q", want, tail)
		}
		select {
		case <-r.wake:
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// run types cmd and waits for the next prompt, returning all output.
func (r *ptyReader) run(t *testing.T, sh dservice.Shell, cmd string) string {
	t.Helper()
	if _, err := sh.Write([]byte(cmd + "\n")); err != nil {
		t.Fatalf("write %q: %v", cmd, err)
	}
	return r.waitFor(t, testPrompt)
}

const testPrompt = "NSTEST> "

// bashEnv is the process environment minus the history knobs a developer's
// own shell might export, plus the test HOME.
func bashEnv(home string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "HOME" || strings.HasPrefix(k, "HIST") || k == "PROMPT_COMMAND" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home)
}

func openHistory(t *testing.T, root, key string) *valueobject.TerminalHistory {
	t.Helper()
	h, err := repoterminalhistory.New(root).Open(key)
	if err != nil {
		t.Fatalf("open history %s: %v", key, err)
	}
	return &h
}

func writeOwnerFiles(t *testing.T, home string, bashProfile string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("PS1='"+testPrompt+"'\n"+bashProfile), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openBash(t *testing.T, home, work string, h *valueobject.TerminalHistory) (dservice.Shell, *ptyReader) {
	t.Helper()
	sh, err := Local{Env: bashEnv(home)}.Open(context.Background(), dservice.ShellCommand{
		Dir:     work,
		History: h,
	}, 200, 50)
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	t.Cleanup(func() { _ = sh.Close() })
	r := startPtyReader(sh)
	r.waitFor(t, testPrompt)
	return sh, r
}

// The owner's bash keeps one history per project key: a command typed in
// one session is on disk before the tab closes, the same key reads it
// back, another key does not, the shell's own history stays untouched,
// and an owner who disabled history keeps it disabled.
func TestLocalOpenBashHistoryPerKey(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	t.Setenv("SHELL", bash)
	root := t.TempDir()

	// a+b: history A saves the command per prompt, survives the SIGKILL
	// close, and reads back without the global file's commands.
	home := t.TempDir()
	writeOwnerFiles(t, home, "")
	if err := os.WriteFile(filepath.Join(home, ".bash_history"), []byte("echo global-one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	hA := openHistory(t, root, "p_a")
	sh, r := openBash(t, home, work, hA)
	if out := r.run(t, sh, "echo project-a-marker"); !strings.Contains(out, "project-a-marker") {
		t.Fatalf("marker command output = %q", out)
	}
	sh.Close()

	data, err := os.ReadFile(filepath.Join(hA.Dir, "bash_history"))
	if err != nil {
		t.Fatalf("read history A: %v", err)
	}
	if !strings.Contains(string(data), "echo project-a-marker") {
		t.Fatalf("history A = %q, want the typed command", data)
	}
	global, err := os.ReadFile(filepath.Join(home, ".bash_history"))
	if err != nil {
		t.Fatal(err)
	}
	if string(global) != "echo global-one\n" {
		t.Fatalf("global history changed: %q", global)
	}

	sh, r = openBash(t, home, work, hA)
	out := r.run(t, sh, "history")
	if !strings.Contains(out, "project-a-marker") {
		t.Fatalf("reopened history lacks the command: %q", out)
	}
	if strings.Contains(out, "global-one") {
		t.Fatalf("reopened history shows the global file: %q", out)
	}
	sh.Close()

	// c: another key starts empty.
	hB := openHistory(t, root, "p_b")
	sh, r = openBash(t, home, work, hB)
	r.run(t, sh, "echo project-b-marker")
	out = r.run(t, sh, "history")
	if strings.Contains(out, "project-a-marker") {
		t.Fatalf("history B shows project A's command: %q", out)
	}
	if !strings.Contains(out, "project-b-marker") {
		t.Fatalf("history B lacks its own command: %q", out)
	}
	sh.Close()

	// d: HISTFILE=/dev/null in the owner's profile keeps no history.
	homeOff := t.TempDir()
	writeOwnerFiles(t, homeOff, "HISTFILE=/dev/null\n")
	hC := openHistory(t, root, "p_c")
	sh, r = openBash(t, homeOff, work, hC)
	r.run(t, sh, "echo nothing-saved")
	sh.Close()
	entries, err := os.ReadDir(hC.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("history folder holds %v with history off", entries)
	}

	// e: a PROMPT_COMMAND with a trailing semicolon neither breaks the
	// prompt nor stops the per-command save.
	homePC := t.TempDir()
	writeOwnerFiles(t, homePC, "PROMPT_COMMAND='MARK=set;'\n")
	hD := openHistory(t, root, "p_d")
	sh, r = openBash(t, homePC, work, hD)
	out = r.run(t, sh, "echo prompt-command-ok")
	if strings.Contains(strings.ToLower(out), "syntax error") {
		t.Fatalf("prompt command broke: %q", out)
	}
	sh.Close()
	data, err = os.ReadFile(filepath.Join(hD.Dir, "bash_history"))
	if err != nil {
		t.Fatalf("read history D: %v", err)
	}
	if !strings.Contains(string(data), "echo prompt-command-ok") {
		t.Fatalf("history D = %q, want the typed command", data)
	}
}
