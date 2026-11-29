// Package watch runs NusaBoss's code-declared watcher checks: a direct TCP
// dial or an HTTP GET. A check is bounded by a hard timeout and a cap on what
// it may return because it runs without anyone watching.
package watch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Limits of one check.
const (
	TCPTimeout = 5 * time.Second
	URLTimeout = 20 * time.Second
	maxOutput  = 16 << 10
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

// Probe runs one check. Legacy command records are rejected defensively; this
// adapter has no process-execution path.
func (p *Probe) Probe(ctx context.Context, check enum.WatchCheck, target string) valueobject.WatchResult {
	switch check {
	case enum.WatchTCP:
		return p.dial(ctx, target)
	case enum.WatchURL:
		return p.fetch(ctx, target)
	case enum.WatchCommand:
		return valueobject.WatchResult{Err: "command watchers are unsupported"}
	default:
		return valueobject.WatchResult{Err: fmt.Sprintf("unknown check %q", check)}
	}
}

func (p *Probe) dial(ctx context.Context, target string) valueobject.WatchResult {
	ctx, cancel := context.WithTimeout(ctx, TCPTimeout)
	defer cancel()
	dialer := net.Dialer{Timeout: TCPTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return valueobject.WatchResult{Output: "connection refused"}
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return valueobject.WatchResult{Err: fmt.Sprintf("TCP probe did not finish within %s", TCPTimeout)}
		}
		return valueobject.WatchResult{Err: "TCP probe could not connect: " + err.Error()}
	}
	_ = conn.Close()
	return valueobject.WatchResult{Passed: true, Output: "connected"}
}

func (p *Probe) fetch(ctx context.Context, target string) valueobject.WatchResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return valueobject.WatchResult{Err: "bad URL: " + err.Error()}
	}
	req.Header.Set("User-Agent", "NusaShell-watcher")
	res, err := p.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(req.Context().Err(), context.DeadlineExceeded) {
			return valueobject.WatchResult{Err: fmt.Sprintf("URL probe did not finish within %s", URLTimeout)}
		}
		return valueobject.WatchResult{Err: "URL probe could not complete: " + err.Error()}
	}
	defer res.Body.Close()
	out := &capped{}
	fmt.Fprintf(out, "HTTP %d\n", res.StatusCode)
	if _, err := io.Copy(out, res.Body); err != nil {
		return valueobject.WatchResult{Err: "URL response could not be read: " + err.Error()}
	}
	return valueobject.WatchResult{Passed: res.StatusCode >= 200 && res.StatusCode < 400, Output: out.String()}
}

// capped keeps at most maxOutput bytes, including the cut marker, so a check
// that returns without end cannot fill memory or violate the output contract.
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
	if !c.over {
		return s
	}
	const marker = "\n…(output cut)"
	if limit := maxOutput - len(marker); len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	return s + marker
}
