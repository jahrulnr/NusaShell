package textcompletion

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	textwire "github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// The optional max-completion field is still bounded by the window the
// prompt already occupies. A stored explicit cap equal to the raw window
// (write-path validation allows it) would otherwise send prompt+reply
// past the model's context.
func TestExplicitMaxCompletionRespectsPromptWindow(t *testing.T) {
	conv, _ := aggregate.NewConversation("c")
	msg, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 4000))
	conv.Append(msg)
	model, _ := entity.NewModel("m")
	model.SetContextWindow(4096)
	max := 4096
	model.SetMaxOutputTokens(&max)

	body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	if body.MaxTokens == nil {
		t.Fatal("explicit maxOutputTokens disappeared")
	}
	if *body.MaxTokens+conv.EstimatedTokens() > 4096 {
		t.Fatalf("max_completion_tokens=%d + prompt≈%d exceeds contextWindow 4096",
			*body.MaxTokens, conv.EstimatedTokens())
	}
}

// OpenRouter takes the reasoning summary beside reasoning_effort on the
// chat-completions wire; OpenAI's own chat completions has no such field,
// so no other host is sent it. Effort "none" asks for no reasoning at all,
// so the summary stays home with it.
func TestReasoningSummaryIsSentToOpenRouterOnly(t *testing.T) {
	const openRouter = "https://openrouter.ai/api/v1"
	for _, tc := range []struct {
		name     string
		endpoint string
		summary  enum.ReasoningSummary
		effort   enum.Effort
		reason   string // expected raw JSON of "reasoning"; "" means the key is absent
		effortOn string // expected raw JSON of "reasoning_effort"; "" means absent
	}{
		{"summary without effort", openRouter, enum.ReasoningSummaryDetailed, "", `{"summary":"detailed"}`, ""},
		{"summary with effort", openRouter, enum.ReasoningSummaryDetailed, enum.EffortLow, `{"summary":"detailed"}`, `"low"`},
		{"summary with effort none", openRouter, enum.ReasoningSummaryDetailed, enum.EffortNone, "", `"none"`},
		{"effort without summary", openRouter, "", enum.EffortLow, "", `"low"`},
		{"other host", "https://api.openai.com/v1", enum.ReasoningSummaryDetailed, enum.EffortLow, "", `"low"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv, _ := aggregate.NewConversation("c")
			model, _ := entity.NewModel("m")
			if tc.summary != "" {
				model.SetReasoningSummary(tc.summary)
			}
			if tc.effort != "" {
				model.SetEffort(tc.effort)
			}
			body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, tc.endpoint)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			got, present := doc["reasoning"]
			if tc.reason == "" {
				if present {
					t.Fatalf("reasoning = %s, want the key absent", got)
				}
			} else if string(got) != tc.reason {
				t.Fatalf("reasoning = %s, want %s", got, tc.reason)
			}
			gotEffort, present := doc["reasoning_effort"]
			if tc.effortOn == "" {
				if present {
					t.Fatalf("reasoning_effort = %s, want the key absent", gotEffort)
				}
			} else if string(gotEffort) != tc.effortOn {
				t.Fatalf("reasoning_effort = %s, want %s", gotEffort, tc.effortOn)
			}
		})
	}
}
