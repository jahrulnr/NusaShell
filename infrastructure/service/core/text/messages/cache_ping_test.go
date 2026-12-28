package textmessages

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
// output cap and read the same cached prefix. A configured
// messages.max_tokens would land verbatim beside the cap. An enabled
// thinking budget must stay under max_tokens — the ping's small cap would
// drop or break it, and a changed thinking config misses the cached
// messages; adaptive thinking carries no budget_tokens, so it survives.
func TestCanPingCache(t *testing.T) {
	svc := New(coretext.Options{})
	prov, err := aggregate.NewProvider("test", "t", "https://api.anthropic.com", enum.StyleMessages)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		modelID   string
		configure func(*entity.Model)
		want      bool
	}{
		{"plain model", "claude-haiku-4-5", nil, true},
		{"max_tokens escape hatch", "claude-haiku-4-5", func(m *entity.Model) {
			m.SetOptionalContent("messages.max_tokens", "1024")
		}, false},
		// claude-sonnet-4-5 is enabled-era: an effort pick builds an
		// enabled thinking body whose budget the ping's cap cannot hold.
		{"enabled-era effort thinks", "claude-sonnet-4-5", func(m *entity.Model) {
			m.SetEffort(enum.EffortHigh)
		}, false},
		{"enabled-era without effort is silent", "claude-sonnet-4-5", nil, true},
		// 5.x ids think adaptively — no budget_tokens, so the cap is safe.
		{"adaptive-era effort survives", "claude-haiku-5-5", func(m *entity.Model) {
			m.SetEffort(enum.EffortHigh)
		}, true},
		{"configured enabled thinking", "claude-haiku-4-5", func(m *entity.Model) {
			m.SetOptionalContent("messages.thinking", `{"type":"enabled","budget_tokens":4096}`)
		}, false},
		{"configured disabled thinking", "claude-haiku-4-5", func(m *entity.Model) {
			m.SetOptionalContent("messages.thinking", `{"type":"disabled"}`)
		}, true},
		{"configured adaptive thinking", "claude-haiku-4-5", func(m *entity.Model) {
			m.SetOptionalContent("messages.thinking", `{"type":"adaptive","display":"summarized"}`)
		}, true},
		{"other adapter's escape hatch is none of ours", "claude-haiku-4-5", func(m *entity.Model) {
			m.SetOptionalContent("completion.max_tokens", "1024")
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, err := entity.NewModel(tc.modelID)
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

// A thinking-only reply carries nothing deliverable, so the empty-answer
// gate rejects it — unless the call is a keep-alive ping, whose reply is
// discarded by design. The ping's usage must still land on the conversation:
// the ping verdict reads the cache counters, not the Send error.
func TestKeepAliveReasoningOnlyReply(t *testing.T) {
	const streamFixture = `event: message_start
` + `data: {"type":"message_start","message":{"id":"msg_1","content":[],"usage":{"input_tokens":100,"output_tokens":1,"cache_read_input_tokens":900}}}` + `

` + `event: content_block_start
` + `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}` + `

` + `event: content_block_delta
` + `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"thinking only"}}` + `

` + `event: content_block_delta
` + `data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}` + `

` + `event: content_block_stop
` + `data: {"type":"content_block_stop","index":0}` + `

` + `event: message_delta
` + `data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"input_tokens":100,"output_tokens":16,"cache_read_input_tokens":900}}` + `

` + `event: message_stop
` + `data: {"type":"message_stop"}` + `

`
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
					w.Write([]byte(streamFixture))
				}
			} else {
				handler = func(w http.ResponseWriter, r *http.Request) {
					json.NewEncoder(w).Encode(map[string]any{
						"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-x",
						"content":     []any{map[string]any{"type": "thinking", "thinking": "thinking only", "signature": "SIG"}},
						"stop_reason": "max_tokens",
						"usage":       map[string]any{"input_tokens": 100, "output_tokens": 16, "cache_read_input_tokens": 900},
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
			model, _ := entity.NewModel("claude-x")

			t.Run("keepalive commits usage", func(t *testing.T) {
				conv := newRoom(t)
				ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeKeepAlive)
				reply, err := svc.Send(ctx, conv, prov, "sk-ant-test", "", model, nil)
				conv.ApplyReply(reply)
				if err != nil {
					t.Fatalf("keep-alive ping must not fail on a thinking-only reply: %v", err)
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
				reply, err := svc.Send(ctx, conv, prov, "sk-ant-test", "", model, nil)
				conv.ApplyReply(reply)
				if got := apperror.As(err).StatusCode(); err == nil || got != 502 {
					t.Fatalf("thinking-only turn → %v, want 502", err)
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
