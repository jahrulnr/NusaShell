package textmessages

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The reply reports the prompt-cache ttl the request carried, read off the
// body this wire sent: the owner's own cache_control when it rides the body
// (a requestable ttl names it, anything else is the wire's own 5m), our own
// breakpoint's ttl as is, and "" when the body asks for no cache at all.
func TestMessagesCacheTTLReported(t *testing.T) {
	for _, tc := range []struct {
		name       string
		own        string // messages.cache_control optionalContent; "" = none
		declared   []string
		configured string
		purpose    enum.CallPurpose
		want       enum.PromptCacheTTL
	}{
		{"own cache_control ttl 1h is reported", `{"type":"ephemeral","ttl":"1h"}`, nil, "", enum.CallPurposeTurn, enum.PromptCacheTTL1h},
		{"own cache_control without ttl is the wire's 5m", `{"type":"ephemeral"}`, nil, "", enum.CallPurposeTurn, enum.PromptCacheTTL5m},
		{"own cache_control ttl outside the requestable pair is the wire's 5m", `{"type":"ephemeral","ttl":"24h"}`, nil, "", enum.CallPurposeTurn, enum.PromptCacheTTL5m},
		{"own cache_control that is not an object is the wire's 5m", `"ephemeral"`, nil, "", enum.CallPurposeTurn, enum.PromptCacheTTL5m},
		{"the breakpoint asks for the declared 1h", "", []string{"1h"}, "", enum.CallPurposeTurn, enum.PromptCacheTTL1h},
		{"the breakpoint asks for the configured 1h beside 5m", "", []string{"5m", "1h"}, "1h", enum.CallPurposeTurn, enum.PromptCacheTTL1h},
		{"a declared 30m is not requestable and names no ttl", "", []string{"30m"}, "", enum.CallPurposeTurn, ""},
		{"nothing declared names no ttl", "", nil, "", enum.CallPurposeTurn, ""},
		{"a call purpose with no cache_control names no ttl", "", nil, "", enum.CallPurposeTitle, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				_, _ = io.WriteString(w, cacheOKBody)
			})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			model, _ := entity.NewModel("claude-opus-5-6")
			model.SetPromptCacheDeclared(tc.declared)
			model.SetPromptCacheTTL(tc.configured)
			if tc.own != "" {
				model.SetOptionalContent("messages.cache_control", tc.own)
			}
			reply, err := svc.Send(valueobject.WithCallPurpose(t.Context(), tc.purpose), conv, prov, "k", "", model, nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
			if reply.CacheTTL != tc.want {
				t.Fatalf("reply.CacheTTL = %q, want %q", reply.CacheTTL, tc.want)
			}
			if _, sent := body["cache_control"]; !sent && tc.purpose == enum.CallPurposeTurn && tc.own == "" && tc.want != "" {
				t.Fatal("the request named a ttl but carried no cache_control")
			}
		})
	}
}

// Once the provider refuses our own cache_control the retry leaves it out, so
// the reply reports "" on every path from there on — whether the retry answers
// or fails — and carries the refusal.
func TestMessagesCacheTTLAfterRefusal(t *testing.T) {
	refusal := `{"type":"error","error":{"type":"invalid_request_error","message":"cache_control: Extra inputs are not permitted"}}`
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
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				_, sent := body["cache_control"]
				if sent || tc.retryFails {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, refusal)
					return
				}
				if tc.stream {
					_, _ = io.WriteString(w, streamFixture)
					return
				}
				_, _ = io.WriteString(w, cacheOKBody)
			})
			model, _ := entity.NewModel("claude-opus-5-6")
			model.SetPromptCacheDeclared([]string{"1h"})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn), conv, prov, "k", "", model, nil)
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
func TestMessagesCacheTTLReportedOnUpstreamError(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "unary"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			svc, prov, _ := newService(t, stream, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"boom"}}`)
			})
			model, _ := entity.NewModel("claude-opus-5-6")
			model.SetPromptCacheDeclared([]string{"1h"})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn), conv, prov, "k", "", model, nil)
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
