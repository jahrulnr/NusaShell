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

const cacheOKBody = `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`

// This wire caches nothing unless the request asks, so every call that shares
// a room's prefix carries cache_control without any setting.
func TestCacheControlIsSentByDefault(t *testing.T) {
	for _, tc := range []struct {
		name       string
		purpose    enum.CallPurpose
		declared   []string
		configured string
		own        string
		want       string // "" = absent
	}{
		{"a turn", enum.CallPurposeTurn, nil, "", "", `{"type":"ephemeral"}`},
		{"a compaction", enum.CallPurposeCompact, nil, "", "", `{"type":"ephemeral"}`},
		{"a keep-alive", enum.CallPurposeKeepAlive, nil, "", "", `{"type":"ephemeral"}`},
		{"a critic leg repeats the last one's prefix", enum.CallPurposeCritic, nil, "", "", `{"type":"ephemeral"}`},
		{"a one-shot title has no later reader", enum.CallPurposeTitle, nil, "", "", ""},
		{"a declared 1h is requested", enum.CallPurposeTurn, []string{"1h"}, "", "", `{"type":"ephemeral","ttl":"1h"}`},
		{"the configured ttl picks among the declared", enum.CallPurposeTurn, []string{"5m", "1h"}, "1h", "", `{"type":"ephemeral","ttl":"1h"}`},
		{"a ttl the wire does not know is left out", enum.CallPurposeTurn, []string{"30m"}, "", "", `{"type":"ephemeral"}`},
		{"the owner's option wins", enum.CallPurposeTurn, nil, "", `{"type":"ephemeral","ttl":"1h"}`, `{"type":"ephemeral","ttl":"1h"}`},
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
			if got := string(body["cache_control"]); got != tc.want {
				t.Fatalf("cache_control = %s, want %s", got, tc.want)
			}
		})
	}
}

// A compatible host that refuses the field still answers the turn: one repeat
// without it, and the rest of the turn leaves it out. Any other 400 is not
// repeated.
func TestCacheControlRefusalRepeatsOnceWithoutIt(t *testing.T) {
	var sent []bool
	refusal := `{"type":"error","error":{"type":"invalid_request_error","message":"cache_control: Extra inputs are not permitted"}}`
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, has := body["cache_control"]
		sent = append(sent, has)
		if has {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, refusal)
			return
		}
		_, _ = io.WriteString(w, cacheOKBody)
	})
	ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
	model, _ := entity.NewModel("claude-opus-5-6")
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	for range 2 {
		reply, err := svc.Send(ctx, conv, prov, "k", "", model, nil)
		conv.ApplyReply(reply)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 3 || !sent[0] || sent[1] || sent[2] {
		t.Fatalf("cache_control per request = %v, want [true false false]", sent)
	}

	refusal, sent = `{"type":"error","error":{"type":"invalid_request_error","message":"bad image"}}`, nil
	fresh := newConv(t)
	fresh.Append(m)
	reply, err := svc.Send(ctx, fresh, prov, "k", "", model, nil)
	fresh.ApplyReply(reply)
	if err == nil || len(sent) != 1 {
		t.Fatalf("another 400: err = %v after %d requests, want one failed request", err, len(sent))
	}
}
