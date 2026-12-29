package serviceplugin

import (
	"bytes"
	"context"
	"os/exec"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// checkTimeout bounds one settings check; a program that hangs is killed
// with its whole process tree, not just the direct child.
const checkTimeout = 30 * time.Second

// checkOutputLimit caps what a check may print back — enough for a mail
// listing's error, never a memory sink.
const checkOutputLimit = 64 << 10

// Checker runs a plugin manifest's settings check through the
// PluginChecker port.
type Checker struct{}

// NewChecker builds the check runner.
func NewChecker() *Checker { return &Checker{} }

// Check runs command with args and env, returning combined output. The
// process gets its own process group so the 30-second limit kills the
// whole tree on Unix; on Windows taskkill /T does the same.
func (Checker) Check(ctx context.Context, command string, args []string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	resolved, err := system.LookPathInEnv(command, env)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(resolved, args...)
	acp.StartInOwnGroup(cmd)
	cmd.Env = env
	// A child that keeps the pipe open after the tree is killed must not hold
	// the save.
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	// One writer for both streams: exec then copies them through one pipe.
	capped := &limitedWriter{w: &out, n: checkOutputLimit}
	cmd.Stdout, cmd.Stderr = capped, capped
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return out.String(), err
	case <-ctx.Done():
		acp.KillGroup(cmd)
		err := <-done
		if err == nil {
			err = ctx.Err()
		}
		return out.String(), err
	}
}

// limitedWriter caps total bytes written; the tail past the cap is dropped.
type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	l.w.Write(p[:max(0, min(len(p), l.n-l.w.Len()))])
	return len(p), nil
}
