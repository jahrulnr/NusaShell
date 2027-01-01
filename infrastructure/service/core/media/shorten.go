package coremedia

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// TooLong reports a local server that refused a text because the model
// reads fewer tokens at once. llama.cpp answers so for an embedding or a
// rerank; hosted services cut the text themselves.
func TooLong(err error) bool {
	for err != nil {
		text := err.Error()
		if app, ok := errors.AsType[apperror.IAppError](err); ok {
			text += " " + app.Caused()
		}
		if strings.Contains(text, "too large to process") || strings.Contains(text, "exceed_context_size_error") ||
			strings.Contains(text, "exceeds the available context size") {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

// shortest is where cutting stops: a text this short that is still refused
// has another problem.
const shortest = 64

// Shorten calls send, and again with the longest texts cut each time the
// model refuses them as too long. What is left out is the end of those
// texts, as a hosted service would do, and no more than the refusal asks
// for: the limit is on each text, or each question with its text.
func Shorten[T any](ctx context.Context, texts []string, send func([]string) (T, error)) (T, error) {
	for {
		out, err := send(texts)
		if err == nil || !TooLong(err) || ctx.Err() != nil {
			return out, err
		}
		longest := 0
		for _, t := range texts {
			longest = max(longest, len(t))
		}
		limit := int(float64(longest) * keep(err))
		if limit < shortest {
			return out, err
		}
		cut := make([]string, len(texts))
		for i, t := range texts {
			cut[i] = clip(t, limit)
		}
		texts = cut
	}
}

// counts reads "(700 tokens) … 512": what the text came to, and the limit.
var counts = regexp.MustCompile(`\((\d+) tokens\)\D*(\d+)`)

// keep is the share of a refused text that fits. Half, when the refusal
// does not say how far over it was.
func keep(err error) float64 {
	for ; err != nil; err = errors.Unwrap(err) {
		text := err.Error()
		if app, ok := errors.AsType[apperror.IAppError](err); ok {
			text += " " + app.Caused()
		}
		if m := counts.FindStringSubmatch(text); m != nil {
			got, _ := strconv.ParseFloat(m[1], 64)
			limit, _ := strconv.ParseFloat(m[2], 64)
			if got > 0 && limit > 0 {
				// Tokens are not spread evenly over a text, so leave some room.
				return min(max(limit/got*0.9, 0.1), 0.9)
			}
		}
	}
	return 0.5
}

// clip cuts a text to at most limit bytes without splitting a character.
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
