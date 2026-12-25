// Package benchmark implements the BenchmarkFetcher port for the
// leaderboard source: LMArena's dataset through the Hugging Face
// Datasets Server. It owns the wire shapes and nothing else — matching,
// dedupe, and tiering live in the domain.
package benchmark

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// requestTimeout bounds one HTTP attempt; a fetch may take several.
// A var so tests can shorten it — a stalled upstream must not cost a
// test suite half a minute per attempt.
var requestTimeout = 30 * time.Second

// retryBackoff is the wait between getWithRetry attempts: three attempts
// total means two waits, 2s then 5s. A var for the same reason.
var retryBackoff = []time.Duration{2 * time.Second, 5 * time.Second}

// fetchError is one failed attempt's reason. retryable marks the
// transient failures — network errors, HTTP 429, HTTP 5xx — that earn
// another attempt; everything else fails the fetch outright. The reason
// never carries the URL: its query string is noise in the owner's stale
// banner, so *url.Error is always stripped to its inner cause.
type fetchError struct {
	reason    string
	retryable bool
}

func (e *fetchError) Error() string { return e.reason }

// getWithRetry performs a bounded GET, retrying transient failures. The
// error it returns reads "<reason> (after <n> attempts)" — the caller
// adds its source label; the URL is never part of it.
func getWithRetry(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	attempts := 0
	var last error
	for {
		attempts++
		body, err := getOnce(ctx, client, raw, limit)
		if err == nil {
			return body, nil
		}
		last = err
		if fe, ok := err.(*fetchError); !ok || !fe.retryable || attempts > len(retryBackoff) {
			noun := "attempts"
			if attempts == 1 {
				noun = "attempt"
			}
			return nil, fmt.Errorf("%s (after %d %s)", last.Error(), attempts, noun)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retryBackoff[attempts-1]):
		}
	}
}

// getOnce is one bounded GET. The caller owns the size limit — a
// leaderboard file and an API page have different shapes.
func getOnce(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, &fetchError{reason: reasonOf(err)}
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	res, err := client.Do(req)
	if err != nil {
		// A canceled parent context is the caller's decision, not a
		// transient failure worth retrying.
		return nil, &fetchError{reason: reasonOf(err), retryable: !errors.Is(err, context.Canceled)}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &fetchError{
			reason:    fmt.Sprintf("HTTP %d", res.StatusCode),
			retryable: res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500,
		}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, &fetchError{reason: "read body: " + reasonOf(err), retryable: true}
	}
	if int64(len(body)) > limit {
		return nil, &fetchError{reason: fmt.Sprintf("response exceeds %d bytes", limit)}
	}
	return body, nil
}

// reasonOf strips a *url.Error to its inner cause — the wrapper's text
// embeds the full URL, which must never reach the owner's screen.
func reasonOf(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err.Error()
	}
	return err.Error()
}
