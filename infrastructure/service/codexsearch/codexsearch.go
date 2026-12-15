// Package codexsearch calls the ChatGPT-plan Codex backend's standalone
// search endpoint, POST {base}/alpha/search. It is an alpha surface that may
// change without notice: callers treat every failure as a reason to fall back.
package codexsearch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxBodyBytes bounds the response read; the answer and results are small.
const maxBodyBytes = 4 << 20

// maxErrorBytes bounds how much of an error body an error carries.
const maxErrorBytes = 300

// Request is one query-only search.
type Request struct {
	// Endpoint is the provider's base URL, e.g.
	// https://chatgpt.com/backend-api/codex; a trailing /responses is stripped.
	Endpoint  string
	Token     string
	AccountID string
	Model     string
	Query     string
	// SessionID correlates the call (the conversation id when there is one);
	// empty mints a random one.
	SessionID string
}

// Result is one text hit.
type Result struct {
	Title   string
	URL     string
	Snippet string
}

// Response is what the endpoint answered: its model-facing summary and the
// text_result hits that carry a URL, in order.
type Response struct {
	Output  string
	Results []Result
}

// Client sends searches over HTTP.
type Client struct{ HTTP *http.Client }

type searchRequest struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Commands struct {
		SearchQuery []struct {
			Q string `json:"q"`
		} `json:"search_query"`
	} `json:"commands"`
}

// Search runs one query. A non-2xx answer, an unreadable or malformed body,
// or a body without output is an error; the token never appears in one.
func (c *Client) Search(ctx context.Context, r Request) (Response, error) {
	if r.Model == "" {
		return Response{}, errors.New("codexsearch: model is required")
	}
	if r.Query == "" {
		return Response{}, errors.New("codexsearch: query is required")
	}
	sessionID := r.SessionID
	if sessionID == "" {
		var err error
		if sessionID, err = mintSessionID(); err != nil {
			return Response{}, err
		}
	}
	var req searchRequest
	req.ID = sessionID
	req.Model = r.Model
	req.Commands.SearchQuery = append(req.Commands.SearchQuery, struct {
		Q string `json:"q"`
	}{Q: r.Query})
	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}

	url := strings.TrimSuffix(strings.TrimRight(r.Endpoint, "/"), "/responses") + "/alpha/search"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+r.Token)
	httpReq.Header.Set("originator", "codex_cli_rs")
	if r.AccountID != "" {
		httpReq.Header.Set("ChatGPT-Account-ID", r.AccountID)
	}
	httpReq.Header.Set("session-id", sessionID)
	httpReq.Header.Set("thread-id", sessionID)
	httpReq.Header.Set("x-client-request-id", sessionID)

	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return Response{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := string(body)
		if r.Token != "" {
			msg = strings.ReplaceAll(msg, r.Token, "[token]")
		}
		if len(msg) > maxErrorBytes {
			msg = msg[:maxErrorBytes]
		}
		return Response{}, fmt.Errorf("chatgpt search answered %d: %s", resp.StatusCode, msg)
	}

	var wire struct {
		Output  any               `json:"output"`
		Results []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return Response{}, fmt.Errorf("chatgpt search answer is malformed: %w", err)
	}
	output, ok := wire.Output.(string)
	if !ok {
		return Response{}, errors.New("chatgpt search answer has no output")
	}
	out := Response{Output: output}
	for _, raw := range wire.Results {
		var item struct {
			Type    string `json:"type"`
			URL     string `json:"url"`
			Title   string `json:"title"`
			Snippet string `json:"snippet"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if item.Type != "text_result" || item.URL == "" {
			continue
		}
		out.Results = append(out.Results, Result{Title: item.Title, URL: item.URL, Snippet: item.Snippet})
	}
	return out, nil
}

// mintSessionID is "nusashell-search-" plus 16 random hex characters.
func mintSessionID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "nusashell-search-" + hex.EncodeToString(b), nil
}
