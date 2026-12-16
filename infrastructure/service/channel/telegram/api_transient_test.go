package telegram

import (
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Transient marks only the refusals Telegram answered without acting on:
// a rate limit or an overload is worth one retry; a 400 is a real refusal,
// and a transport error never reached the API — the message may already be
// gone — so neither is retried.
func TestAPIErrorTransient(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&apiError{code: 429, desc: "too many requests"}, true},
		{&apiError{code: 500, desc: "internal"}, true},
		{&apiError{code: 503, desc: "overloaded"}, true},
		{&apiError{code: 400, desc: "bad request"}, false},
		{&apiError{desc: "no status"}, false},
	} {
		var te dservice.TransientError
		if !errors.As(tc.err, &te) {
			t.Fatalf("%v does not implement TransientError", tc.err)
		}
		if te.Transient() != tc.want {
			t.Fatalf("Transient(%v) = %v, want %v", tc.err, te.Transient(), tc.want)
		}
	}
	if _, ok := errors.AsType[dservice.TransientError](errors.New("dial tcp: connection refused")); ok {
		t.Fatal("a transport error must not read as a transient refusal")
	}
}
