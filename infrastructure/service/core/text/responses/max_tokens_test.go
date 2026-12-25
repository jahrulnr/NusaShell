package textresponses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	textwire "github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// max_output_tokens shares the context window with the prompt. An
// explicit value equal to the raw window must be reduced to the room the
// prompt leaves, or the request asks the provider for an impossible
// prompt+completion total.
func TestExplicitMaxOutputRespectsPromptWindow(t *testing.T) {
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
	if body.MaxOutputTokens == nil {
		t.Fatal("explicit maxOutputTokens disappeared")
	}
	if *body.MaxOutputTokens+conv.EstimatedTokens() > 4096 {
		t.Fatalf("max_output_tokens=%d + prompt≈%d exceeds contextWindow 4096",
			*body.MaxOutputTokens, conv.EstimatedTokens())
	}
}

// The upstream pin is the service tier on OpenAI only.
func TestOpenAIUpstreamPinIsServiceTier(t *testing.T) {
	conv, _ := aggregate.NewConversation("c")
	model, _ := entity.NewModel("m")
	model.SetUpstream("ultrafast")
	for endpoint, want := range map[string]string{
		"https://api.openai.com/v1":             `"ultrafast"`,
		"https://chatgpt.com/backend-api/codex": "",
	} {
		body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(body.Extra["service_tier"]); got != want {
			t.Fatalf("%s: service_tier = %s, want %q", endpoint, got, want)
		}
	}
}

// The model's reply settings reach the wire, with or without an effort.
func TestReasoningSummaryAndVerbosityAreSent(t *testing.T) {
	conv, _ := aggregate.NewConversation("c")
	model, _ := entity.NewModel("m")
	model.SetReasoningSummary(enum.ReasoningSummaryDetailed)
	model.SetVerbosity(enum.VerbosityHigh)
	body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	if body.Reasoning == nil || body.Reasoning.Summary != "detailed" || body.Reasoning.Effort != "" {
		t.Fatalf("reasoning = %+v, want summary detailed and no effort", body.Reasoning)
	}
	if got := string(body.Extra["text"]); got != `{"verbosity":"high"}` {
		t.Fatalf("text = %s", got)
	}
}

// Summary parts are separate titled sections and must not run together.
func TestSummaryPartsDecodeAsParagraphs(t *testing.T) {
	var body ResponseBody
	if err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"**One**"},{"type":"summary_text","text":"**Two**"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`), &body); err != nil {
		t.Fatal(err)
	}
	_, meta, err := decodeResponse(&body)
	if err != nil {
		t.Fatal(err)
	}
	if meta.reasoning != "**One**\n\n**Two**" {
		t.Fatalf("reasoning = %q", meta.reasoning)
	}
}
