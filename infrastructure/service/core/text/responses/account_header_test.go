package textresponses

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestSendAccountIDHeader(t *testing.T) {
	var seen []string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("ChatGPT-Account-ID"))
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}},
			}},
		})
	})
	model, err := entity.NewModel("gpt-x")
	if err != nil {
		t.Fatal(err)
	}
	send := func(accountID string) {
		t.Helper()
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		if err := svc.Send(context.Background(), conv, prov, "sk-test", accountID, model, nil); err != nil {
			t.Fatal(err)
		}
	}

	send("acct-1")
	if len(seen) != 1 || seen[0] != "acct-1" {
		t.Fatalf("ChatGPT-Account-ID headers = %v; want [acct-1]", seen)
	}
	send("")
	if len(seen) != 2 || seen[1] != "" {
		t.Fatalf("ChatGPT-Account-ID headers = %v; want second request without the header", seen)
	}
}

func TestCodexPlanEndpoint(t *testing.T) {
	if !codexPlanEndpoint("https://chatgpt.com/backend-api/codex") {
		t.Fatal("codexPlanEndpoint rejected the ChatGPT Codex backend")
	}
	if codexPlanEndpoint("https://api.openai.com/v1") {
		t.Fatal("codexPlanEndpoint accepted the api.openai.com endpoint")
	}
}
