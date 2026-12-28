package textcompletion

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// okAnswer is the smallest accepted completion body; the tests here care about
// what was posted, not about decoding.
func okAnswer() []byte {
	return []byte(`{"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
}

// capturedBody is one request body the fake upstream received, as the raw
// bytes: the wire is what this contract is about.
func capturedBody(t *testing.T, r *http.Request) map[string]json.RawMessage {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("posted body is not JSON: %v (%s)", err, raw)
	}
	return body
}

func cacheModel(t *testing.T, declared []string, ttl string) entity.Model {
	t.Helper()
	m, err := entity.NewModel("m")
	if err != nil {
		t.Fatal(err)
	}
	m.SetPromptCacheDeclared(declared)
	m.SetPromptCacheTTL(ttl)
	return m
}

// The prompt-cache matrix: one row per sentence of the contract, each posting
// through the real Send so the evidence is the bytes the provider received.
// The option is sent only when the catalog declares the token the owner
// configured; every other combination leaves it absent.
func TestPromptCacheOptionMatrix(t *testing.T) {
	cases := []struct {
		name       string
		declared   []string
		configured string
		wantTTL    string // "" = the object must be absent
	}{
		{"no declaration", nil, "1h", ""},
		{"declared 5m, owner 1h", []string{"5m"}, "1h", ""},
		{"declared 30m only, owner off", []string{"30m"}, "", ""},
		{"declared 30m only, owner 5m", []string{"30m"}, "5m", ""},
		{"declared 30m only, owner 1h", []string{"30m"}, "1h", ""},
		{"owner off, declared both", []string{"5m", "1h"}, "", ""},
		{"both match 5m", []string{"5m"}, "5m", "5m"},
		{"both match 1h beside 5m", []string{"5m", "1h"}, "1h", "1h"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var posted map[string]json.RawMessage
			svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				posted = capturedBody(t, r)
				w.Header().Set("x-request-id", "req-cache")
				_, _ = w.Write(okAnswer())
			})
			conv := newConv(t)
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, tc.declared, tc.configured), nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
			if string(posted["prompt_cache_key"]) != `"`+conv.ID()+`"` {
				t.Fatalf("prompt_cache_key = %s, want the conversation id", posted["prompt_cache_key"])
			}
			option, sent := posted["prompt_cache_options"]
			if tc.wantTTL == "" {
				if sent {
					t.Fatalf("prompt_cache_options was sent (%s) for declared=%v configured=%q", option, tc.declared, tc.configured)
				}
				return
			}
			var got struct {
				TTL string `json:"ttl"`
			}
			if err := json.Unmarshal(option, &got); err != nil {
				t.Fatalf("prompt_cache_options = %s: %v", option, err)
			}
			if !sent || got.TTL != tc.wantTTL {
				t.Fatalf("prompt_cache_options = %s, want {ttl:%q}", option, tc.wantTTL)
			}
			full, _ := json.Marshal(posted)
			t.Logf("posted body: %s", full)
		})
	}
}

// The B-102 rejection: a 422 that names the TTL never ends the turn. The same
// post goes once more without the object, the turn gets its answer, and later
// calls in that turn leave the object out. A new turn may send it again.
func TestPromptCacheTTLRejectionRetriesOnceAndStaysOffForTheTurn(t *testing.T) {
	var bodies []map[string]json.RawMessage
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		body := capturedBody(t, r)
		bodies = append(bodies, body)
		if _, sent := body["prompt_cache_options"]; sent {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"message":"Input should be '5m' or '1h'","type":"invalid_request_error"}}`))
			return
		}
		_, _ = w.Write(okAnswer())
	})
	conv := newConv(t)
	model := cacheModel(t, []string{"5m", "1h"}, "1h")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatalf("the turn ended on a 422 that only refused our TTL: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("posted %d times, want two: the first with the object, one retry without it", len(bodies))
	}
	if _, sent := bodies[0]["prompt_cache_options"]; !sent {
		t.Fatalf("first post had no prompt_cache_options: %v", bodies[0])
	}
	if option, sent := bodies[1]["prompt_cache_options"]; sent {
		t.Fatalf("the retry still carried %s", option)
	}
	if len(conv.Messages()) == 0 || conv.Last().Content() != "ok" {
		t.Fatalf("the retried answer did not land: %+v", conv.Messages())
	}

	// A later call in the same turn stays off: the turn already learned.
	reply, err = svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 3 {
		t.Fatalf("posted %d times, want three", len(bodies))
	}
	if option, sent := bodies[2]["prompt_cache_options"]; sent {
		t.Fatalf("a later call in the same turn carried %s", option)
	}

	// The next turn is a fresh conversation state, so it may send it again.
	next := newConv(t)
	reply, err = svc.Send(t.Context(), next, prov, "sk-test", "", model, nil)
	next.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 5 {
		t.Fatalf("next turn posted %d times in total, want 5 (422 then retry)", len(bodies))
	}
	if _, sent := bodies[3]["prompt_cache_options"]; !sent {
		t.Fatal("the next turn must be allowed to send the option again")
	}
}

// A 422 that does not name the TTL is the request's own failure: no retry, the
// turn ends as an upstream invalid request.
func TestPromptCache422WithoutTheTTLNamesEndsTheCall(t *testing.T) {
	calls := 0
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		calls++
		capturedBody(t, r)
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"message":"messages: field required","type":"invalid_request_error"}}`))
	})
	conv := newConv(t)
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, []string{"5m", "1h"}, "1h"), nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("a 422 that names something else must end the call")
	}
	if calls != 1 {
		t.Fatalf("posted %d times, want exactly one — the TTL fallback must not run", calls)
	}
}

// The fallback is one retry, never two: a retry that is also refused ends the
// turn, and the option is not dropped again.
func TestPromptCacheRetryFailuresAreNotRetriedAgain(t *testing.T) {
	calls := 0
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		calls++
		capturedBody(t, r)
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"message":"Input should be '5m' or '1h'","type":"invalid_request_error"}}`))
	})
	conv := newConv(t)
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, []string{"5m", "1h"}, "5m"), nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("a refused retry must fail the call")
	}
	if calls != 2 {
		t.Fatalf("posted %d times, want exactly two (first, one retry)", calls)
	}
	if !strings.Contains(err.Error(), "Input should be '5m' or '1h'") {
		t.Fatalf("error does not carry the upstream refusal: %v", err)
	}
}

// The vocabulary is closed on the wire too: a token the config would never
// produce is not forwarded just because a caller set it on the model.
func TestPromptCacheSendsOnlyTheAdmittedTokens(t *testing.T) {
	var posted map[string]json.RawMessage
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		posted = capturedBody(t, r)
		_, _ = w.Write(okAnswer())
	})
	conv := newConv(t)
	model := cacheModel(t, []string{"5m", "1h", "30m"}, "30m")
	model.SetStyle(enum.StyleCompletion)
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if option, sent := posted["prompt_cache_options"]; sent {
		t.Fatalf("a 30m token reached the wire as %s", option)
	}
}
