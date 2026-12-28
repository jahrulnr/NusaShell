package textresponses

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
// output cap and read the same cached prefix: the ChatGPT-plan backend
// takes no output cap at all, and a configured
// responses.max_output_tokens escape hatch would land verbatim beside the
// cap and change the body.
func TestCanPingCache(t *testing.T) {
	svc := New(coretext.Options{})
	prov, err := aggregate.NewProvider("test", "t", "https://api.example.com/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	chatGPT, err := aggregate.NewProvider("chatgpt", "ChatGPT", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		prov      *aggregate.Provider
		configure func(*entity.Model)
		want      bool
	}{
		{"plain model", &prov, nil, true},
		{"chatgpt backend takes no cap", &chatGPT, nil, false},
		{"max_output_tokens escape hatch", &prov, func(m *entity.Model) {
			m.SetOptionalContent("responses.max_output_tokens", "1024")
		}, false},
		{"other adapter's escape hatch is none of ours", &prov, func(m *entity.Model) {
			m.SetOptionalContent("completion.max_tokens", "1024")
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, err := entity.NewModel("gpt-5")
			if err != nil {
				t.Fatal(err)
			}
			if tc.configure != nil {
				tc.configure(&model)
			}
			if got := svc.CanPingCache(tc.prov, model); got != tc.want {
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
	response := map[string]any{
		"id": "resp_1", "status": "incomplete",
		"incomplete_details": map[string]any{"reason": "max_output_tokens"},
		"output": []any{map[string]any{
			"type": "reasoning", "id": "rs_1",
			"summary": []any{map[string]any{"type": "summary_text", "text": "thinking only"}},
		}},
		"usage": map[string]any{"input_tokens": 1000, "output_tokens": 16, "total_tokens": 1016,
			"input_tokens_details": map[string]any{"cached_tokens": 900}},
	}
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
					w.Write([]byte("event: response.incomplete\n"))
					w.Write([]byte("data: " + mustJSON(t, map[string]any{"type": "response.incomplete", "response": response}) + "\n\n"))
				}
			} else {
				handler = func(w http.ResponseWriter, r *http.Request) {
					json.NewEncoder(w).Encode(response)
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
			model, _ := entity.NewModel("gpt-5")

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
