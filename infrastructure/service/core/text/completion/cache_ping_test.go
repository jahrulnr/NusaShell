package textcompletion

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// CanPingCache answers whether the request may be repeated with a small
// output cap and read the same cached prefix: a configured
// completion.max_tokens or completion.max_completion_tokens escape hatch
// would land verbatim beside the cap and change the body.
func TestCanPingCache(t *testing.T) {
	svc := New(coretext.Options{})
	prov, err := aggregate.NewProvider("test", "t", "https://api.example.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		configure func(*entity.Model)
		want      bool
	}{
		{"plain model", nil, true},
		{"max_tokens escape hatch", func(m *entity.Model) {
			m.SetOptionalContent("completion.max_tokens", "1024")
		}, false},
		{"max_completion_tokens escape hatch", func(m *entity.Model) {
			m.SetOptionalContent("completion.max_completion_tokens", "1024")
		}, false},
		{"other adapter's escape hatch is none of ours", func(m *entity.Model) {
			m.SetOptionalContent("messages.max_tokens", "1024")
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, err := entity.NewModel("m")
			if err != nil {
				t.Fatal(err)
			}
			if tc.configure != nil {
				tc.configure(&model)
			}
			if got := svc.CanPingCache(&prov, model); got != tc.want {
				t.Fatalf("CanPingCache = %v, want %v", got, tc.want)
			}
		})
	}
}

// A reasoning-only reply carries nothing deliverable, so the empty-answer
// gate rejects it — unless the call is a keep-alive ping, whose reply is
// discarded by design. The ping's usage must still land on the conversation:
// the ping verdict reads the cache counters, not the Send error.
func TestKeepAliveReasoningOnlyReply(t *testing.T) {
	usage := map[string]any{"prompt_tokens": 1000, "completion_tokens": 16,
		"total_tokens": 1016, "prompt_tokens_details": map[string]any{"cached_tokens": 900}}
	for _, stream := range []bool{false, true} {
		name := "unary"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			var handler http.HandlerFunc
			if stream {
				handler = func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking only\"}}]}\n\n"))
					w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":" + mustJSON(t, usage) + "}\n\n"))
					w.Write([]byte("data: [DONE]\n\n"))
				}
			} else {
				handler = func(w http.ResponseWriter, r *http.Request) {
					json.NewEncoder(w).Encode(map[string]any{
						"model": "m",
						"choices": []any{map[string]any{
							"index":         0,
							"message":       map[string]any{"role": "assistant", "content": "", "reasoning_content": "thinking only"},
							"finish_reason": "length"}},
						"usage": usage,
					})
				}
			}
			calls := &fakeCalls{}
			_, prov, _ := newService(t, stream, handler)
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

			newRoom := func(t *testing.T) *aggregate.Conversation {
				conv := newConv(t)
				m, _ := entity.NewMessage(enum.RoleUser, "hi")
				conv.Append(m)
				return conv
			}
			model, _ := entity.NewModel("m")

			t.Run("keepalive commits usage", func(t *testing.T) {
				conv := newRoom(t)
				ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeKeepAlive)
				reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
				conv.ApplyReply(reply)
				if err != nil {
					t.Fatalf("keep-alive ping must not fail on a reasoning-only reply: %v", err)
				}
				u := conv.Usage()
				if u.CacheReadTokens() != 900 || u.InputTokens() != 100 || u.OutputTokens() != 16 {
					t.Fatalf("ping usage not committed: %+v", u)
				}
				rec := calls.last(t)
				if rec.Failed || rec.Purpose != enum.CallPurposeKeepAlive {
					t.Fatalf("recorded call: %+v", rec)
				}
				if rec.Input != 100 || rec.CacheRead != 900 || rec.Output != 16 {
					t.Fatalf("recorded counters: %+v", rec)
				}
			})

			t.Run("turn still fails empty", func(t *testing.T) {
				conv := newRoom(t)
				msgs := len(conv.Messages())
				ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
				reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
				conv.ApplyReply(reply)
				if got := apperror.As(err).StatusCode(); err == nil || got != 502 {
					t.Fatalf("reasoning-only turn → %v, want 502", err)
				}
				// The provider billed the reply it sent, verdict or not:
				// the room's usage and the recorded call carry the
				// reported counters exactly once.
				u := conv.Usage()
				if u.InputTokens() != 100 || u.CacheReadTokens() != 900 || u.OutputTokens() != 16 {
					t.Fatalf("failed turn's reported usage not committed once: %+v", u)
				}
				if got := len(conv.Messages()); got != msgs {
					t.Fatalf("failed turn appended a message: %d → %d", msgs, got)
				}
				rec := calls.last(t)
				if !rec.Failed || rec.Purpose != enum.CallPurposeTurn {
					t.Fatalf("recorded call: %+v", rec)
				}
				if rec.Input != 100 || rec.CacheRead != 900 || rec.Output != 16 {
					t.Fatalf("recorded counters: %+v", rec)
				}
			})
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
