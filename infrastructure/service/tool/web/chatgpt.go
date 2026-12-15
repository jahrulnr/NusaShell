package toolweb

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/codexsearch"
)

// A signed-in ChatGPT plan serves web_search through the Codex backend's
// standalone alpha search endpoint — no search-API key involved. The
// endpoint is alpha: every failure, including zero results, falls back to
// the metasearch with the reason in backendFallback.
const (
	chatGPTBackend      = "chatgpt"
	chatGPTAnswerMaxLen = 2048
)

// chatGPTSearch runs one query-only search on the bound ChatGPT-plan
// provider and normalizes the answer into the document the other
// provider-native paths emit.
func (t *Tool) chatGPTSearch(ctx context.Context, p service.WebProvider, argsJSON json.RawMessage, st service.WebSearchSettings) (json.RawMessage, error) {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return nil, fmt.Errorf("decode search arguments: %w", err)
	}
	limit := args.Limit
	if limit <= 0 {
		limit = st.Limit
	}
	if limit <= 0 {
		limit = LibraryDefaults.Limit
	}
	res, err := (&codexsearch.Client{HTTP: t.httpClient}).Search(ctx, codexsearch.Request{
		Endpoint:  p.Endpoint,
		Token:     p.APIKey,
		AccountID: p.AccountID,
		Model:     p.Model,
		Query:     args.Query,
		SessionID: service.ConversationID(ctx),
	})
	if err != nil {
		return nil, err
	}
	if len(res.Results) == 0 {
		return nil, fmt.Errorf("the plan search returned no results")
	}
	answer, truncated := cutAnswer(res.Output)
	results := make([]searchwire.Result, 0, min(len(res.Results), limit))
	for _, r := range res.Results {
		if len(results) >= limit {
			break
		}
		results = append(results, searchwire.Result{
			Title:   r.Title,
			URL:     r.URL,
			Snippet: r.Snippet,
			Sources: []string{chatGPTBackend},
		})
	}
	doc := map[string]any{
		"query":   args.Query,
		"answer":  answer,
		"results": results,
	}
	if truncated {
		doc["answerTruncated"] = true
	}
	return json.MarshalIndent(doc, "", "  ")
}

// cutAnswer trims the endpoint's summary and bounds it to
// chatGPTAnswerMaxLen bytes on a UTF-8 boundary, reporting whether it was
// cut.
func cutAnswer(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) <= chatGPTAnswerMaxLen {
		return s, false
	}
	cut := chatGPTAnswerMaxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
