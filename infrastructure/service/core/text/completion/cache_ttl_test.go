package textcompletion

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// okStreamAnswer is the smallest accepted completion SSE body: one content
// delta and the terminal chunk carrying the usage.
const okStreamAnswer = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"

// The reply reports the ttl the body it sent carried: prompt_cache_options'
// ttl when the object rides the request, "" when it is omitted.
func TestCompletionReportsCacheTTL(t *testing.T) {
	for _, tc := range []struct {
		name       string
		declared   []string
		configured string
		want       enum.PromptCacheTTL
		wantSent   bool
	}{
		{"configured and declared 1h is sent and reported", []string{"1h"}, "1h", enum.PromptCacheTTL1h, true},
		{"configured but undeclared sends nothing and reports none", []string{"5m"}, "1h", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted map[string]json.RawMessage
			svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				posted = capturedBody(t, r)
				_, _ = w.Write(okAnswer())
			})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, tc.declared, tc.configured), nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
			if reply.CacheTTL != tc.want {
				t.Fatalf("reply.CacheTTL = %q, want %q", reply.CacheTTL, tc.want)
			}
			if option, sent := posted["prompt_cache_options"]; sent != tc.wantSent {
				t.Fatalf("prompt_cache_options sent = %v (%s), want %v", sent, option, tc.wantSent)
			}
		})
	}
}

// Once the provider refuses prompt_cache_options the retry leaves the object
// out, so the reply reports "" on every path from there on — whether the retry
// answers or fails — and carries the refusal.
func TestCompletionCacheTTLAfterRefusal(t *testing.T) {
	refusal := `{"error":{"message":"Input should be '5m' or '1h'","type":"invalid_request_error"}}`
	for _, tc := range []struct {
		name       string
		stream     bool
		retryFails bool
	}{
		{"unary retry succeeds", false, false},
		{"stream retry succeeds", true, false},
		{"unary retry fails", false, true},
		{"stream retry fails", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			svc, prov, _ := newService(t, tc.stream, func(w http.ResponseWriter, r *http.Request) {
				requests++
				body := capturedBody(t, r)
				_, sent := body["prompt_cache_options"]
				if sent || tc.retryFails {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = io.WriteString(w, refusal)
					return
				}
				if tc.stream {
					_, _ = io.WriteString(w, okStreamAnswer)
					return
				}
				_, _ = w.Write(okAnswer())
			})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, []string{"5m", "1h"}, "1h"), nil)
			conv.ApplyReply(reply)
			if tc.retryFails && err == nil {
				t.Fatal("a refused retry must fail the call")
			}
			if !tc.retryFails && err != nil {
				t.Fatal(err)
			}
			if requests != 2 {
				t.Fatalf("posted %d times, want the refused request and its retry", requests)
			}
			if reply.CacheTTL != "" {
				t.Fatalf("reply.CacheTTL = %q, want \"\" once the option was dropped", reply.CacheTTL)
			}
			if !reply.PromptCacheRejected {
				t.Fatal("reply.PromptCacheRejected = false, want true")
			}
		})
	}
}

// An upstream failure after the body went out still reports the ttl that body
// carried — the request asked for it whether or not the answer came.
func TestCompletionCacheTTLReportedOnUpstreamError(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "unary"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			svc, prov, _ := newService(t, stream, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"boom","type":"server_error"}}`)
			})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", cacheModel(t, []string{"5m", "1h"}, "1h"), nil)
			conv.ApplyReply(reply)
			if err == nil {
				t.Fatal("an upstream 500 must fail the call")
			}
			if reply.CacheTTL != enum.PromptCacheTTL1h {
				t.Fatalf("reply.CacheTTL = %q, want 1h", reply.CacheTTL)
			}
			if reply.PromptCacheRejected {
				t.Fatal("an unrelated 500 is not a cache refusal")
			}
		})
	}
}
