// Package benchmark implements the BenchmarkFetcher port for the
// leaderboard sources: SWE-bench's official JSON and LMArena's dataset
// through the Hugging Face Datasets Server. It owns the wire shapes and
// nothing else — matching, dedupe, and tiering live in the domain.
package benchmark

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// requestTimeout bounds one HTTP request; a fetch may take several.
const requestTimeout = 30 * time.Second

// get performs one bounded GET and returns the body. The caller owns the
// size limit — a leaderboard file and an API page have different shapes.
func get(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	if client == nil {
		client = http.DefaultClient
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nusashell")
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("benchmark: fetch %s: %w", raw, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("benchmark: %s answered %s", raw, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("benchmark: read %s: %w", raw, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("benchmark: %s exceeds %d bytes", raw, limit)
	}
	return body, nil
}
