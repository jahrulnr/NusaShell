// Package watch runs NusaBoss's watcher checks: a shell command, or a GET of
// a URL. A check is cheap and bounded — a timeout, and a cap on what it may
// print — because it runs every few minutes without anyone watching it.
package watch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Limits of one check.
const (
	CommandTimeout = 60 * time.Second
	URLTimeout     = 20 * time.Second
	maxOutput      = 16 << 10
)

// Probe is the host's WatchProbe.
type Probe struct {
	client *http.Client
}

// New builds a probe. URL checks do not follow redirects: a 3xx answer is
// itself the service answering.
func New() *Probe {
	return &Probe{client: &http.Client{Timeout: URLTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var _ dservice.WatchProbe = (*Probe)(nil)

// Probe runs one check.
func (p *Probe) Probe(ctx context.Context, check enum.WatchCheck, target, dir string) valueobject.WatchResult {
	switch check {
	case enum.WatchCommand:
		return runCommand(ctx, target, dir)
	case enum.WatchURL:
		return p.fetch(ctx, target)
	}
	return valueobject.WatchResult{Err: fmt.Sprintf("unknown check %q", check)}
}

func runCommand(ctx context.Context, line, dir string) valueobject.WatchResult {
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", line)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", line)
	}
	cmd.Dir = dir
	group(cmd)
	// A child that keeps the pipes open after the shell is killed must not
	// hold the run past the timeout.
	cmd.WaitDelay = 2 * time.Second
	out := &capped{}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return valueobject.WatchResult{Err: fmt.Sprintf("the command did not finish within %s", CommandTimeout)}
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return valueobject.WatchResult{Passed: true, Output: out.String()}
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		// The shell's own "not found" is a broken check, not a failing one.
		if exit.ExitCode() == 127 {
			return valueobject.WatchResult{Err: "command not found: " + strings.TrimSpace(out.String())}
		}
		return valueobject.WatchResult{Output: strings.TrimSpace(out.String() + fmt.Sprintf("\n(exit %d)", exit.ExitCode()))}
	default:
		return valueobject.WatchResult{Err: "the command could not run: " + err.Error()}
	}
}

func (p *Probe) fetch(ctx context.Context, target string) valueobject.WatchResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return valueobject.WatchResult{Err: "bad URL: " + err.Error()}
	}
	req.Header.Set("User-Agent", "NusaShell-watcher")
	res, err := p.client.Do(req)
	if err != nil {
		return valueobject.WatchResult{Err: "no answer: " + err.Error()}
	}
	defer res.Body.Close()
	out := &capped{}
	fmt.Fprintf(out, "HTTP %d\n", res.StatusCode)
	_, _ = io.Copy(out, res.Body)
	return valueobject.WatchResult{Passed: res.StatusCode < 400, Output: out.String()}
}

// capped keeps the first maxOutput bytes and drops the rest, so a check that
// prints without end cannot fill memory.
type capped struct {
	buf  bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutput - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	if c.buf.Len() >= maxOutput {
		c.over = true
	}
	return len(p), nil
}

func (c *capped) String() string {
	// The cut may split a character; drop the broken tail, not the text.
	s := strings.ToValidUTF8(c.buf.String(), "")
	if c.over {
		s += "\n…(output cut)"
	}
	return s
}
