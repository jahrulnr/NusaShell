package textresponses

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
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
		reply, err := svc.Send(context.Background(), conv, prov, "sk-test", accountID, model, nil)
		conv.ApplyReply(reply)
		if err != nil {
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

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The ChatGPT backend derives cache affinity from session-id, so every
// request of a room must carry the same one, equal to prompt_cache_key.
// Other Responses endpoints route by prompt_cache_key alone.
func TestSendCodexSessionHeaders(t *testing.T) {
	names := []string{"session-id", "thread-id", "x-client-request-id"}
	for endpoint, want := range map[string]string{
		"https://chatgpt.com/backend-api/codex": "c1",
		"https://api.openai.com/v1":             "",
	} {
		sent := 0
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			sent++
			var body struct {
				Key string `json:"prompt_cache_key"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Key != "c1" {
				t.Errorf("%s: prompt_cache_key = %q, err %v; want c1", endpoint, body.Key, err)
			}
			for _, name := range names {
				if got := r.Header.Get(name); got != want {
					t.Errorf("%s: %s = %q; want %q", endpoint, name, got, want)
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(
				`{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))}, nil
		})}
		prov, err := aggregate.NewProvider("test", "t", endpoint, enum.StyleResponses)
		if err != nil {
			t.Fatal(err)
		}
		prov.DisableStream()
		model, err := entity.NewModel("gpt-x")
		if err != nil {
			t.Fatal(err)
		}
		svc := New(coretext.Options{Client: client})
		conv := newConv(t)
		for range 2 {
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			reply, err := svc.Send(context.Background(), conv, &prov, "sk-test", "", model, nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
		}
		if sent != 2 {
			t.Fatalf("%s: sent %d requests; want 2", endpoint, sent)
		}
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
