package textgeneratecontent

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// A reply the empty-answer gate refuses was still billed: the provider's
// usage lands on the room and the recorded call keeps its counters, with
// failed=true.
func TestFailedReplyCountsUsage(t *testing.T) {
	usage := map[string]any{"promptTokenCount": 1000, "candidatesTokenCount": 16,
		"cachedContentTokenCount": 900, "totalTokenCount": 1016}
	thoughtOnly := map[string]any{"text": "thinking only", "thought": true}
	for _, stream := range []bool{false, true} {
		name := "unary"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			body := map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{thoughtOnly}},
					"finishReason": "MAX_TOKENS"}},
				"usageMetadata": usage}
			var handler http.HandlerFunc
			if stream {
				handler = func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Write([]byte("data: " + mustJSON(body) + "\n\n"))
				}
			} else {
				handler = func(w http.ResponseWriter, r *http.Request) {
					json.NewEncoder(w).Encode(body)
				}
			}
			calls := &fakeCalls{}
			_, prov, _ := newService(t, stream, handler)
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			msgs := len(conv.Messages())
			model, _ := entity.NewModel("gemini-x")
			ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
			reply, err := svc.Send(ctx, conv, prov, "gkey-test", "", model, nil)
			conv.ApplyReply(reply)
			if got := apperror.As(err).StatusCode(); err == nil || got != 502 {
				t.Fatalf("thought-only turn → %v, want 502", err)
			}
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
	}
}

// A prompt-blocked answer is refused before any candidate is read, but the
// provider still reported what the attempt cost — the usage counts.
func TestPromptBlockedCountsUsage(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"promptFeedback": map[string]any{"blockReason": "SAFETY"},
			"usageMetadata":  map[string]any{"promptTokenCount": 1000, "cachedContentTokenCount": 900, "totalTokenCount": 1000}})
	}
	calls := &fakeCalls{}
	_, prov, _ := newService(t, false, handler)
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	msgs := len(conv.Messages())
	model, _ := entity.NewModel("gemini-x")
	ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
	reply, err := svc.Send(ctx, conv, prov, "gkey-test", "", model, nil)
	conv.ApplyReply(reply)
	if got := apperror.As(err).StatusCode(); err == nil || got != 400 {
		t.Fatalf("blocked prompt → %v, want 400", err)
	}
	if got := apperror.As(err).Error(); !strings.Contains(got, "prompt blocked") {
		t.Fatalf("blocked prompt message = %q, want prompt blocked", got)
	}
	u := conv.Usage()
	if u.InputTokens() != 100 || u.CacheReadTokens() != 900 {
		t.Fatalf("blocked call's reported usage not committed: %+v", u)
	}
	if got := len(conv.Messages()); got != msgs {
		t.Fatalf("blocked call appended a message: %d → %d", msgs, got)
	}
	rec := calls.last(t)
	if !rec.Failed || rec.Input != 100 || rec.CacheRead != 900 {
		t.Fatalf("recorded call: %+v", rec)
	}
}
