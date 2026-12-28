package coretext_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	textgeneratecontent "github.com/jahrulnr/nusashell/infrastructure/service/core/text/generatecontent"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	textresponses "github.com/jahrulnr/nusashell/infrastructure/service/core/text/responses"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// The rows the domain table dropped — messages cache_control parsing, and the
// rows that used to name a wire style — still resolve the lifetime they always
// did once the adapter reports the ttl its request carried on the reply and the
// domain takes that token.
func TestAdapterCacheTTLResolvesTheLifetime(t *testing.T) {
	type wireCase struct {
		style enum.Style
		model string
		build func(coretext.Options) dservice.TextModelService
		ok    string
	}
	wires := map[string]wireCase{
		"completion": {enum.StyleCompletion, "m",
			func(o coretext.Options) dservice.TextModelService { return textcompletion.New(o) },
			`{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`},
		"messages": {enum.StyleMessages, "claude-opus-5-6",
			func(o coretext.Options) dservice.TextModelService { return textmessages.New(o) },
			`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`},
		"responses": {enum.StyleResponses, "gpt-x",
			func(o coretext.Options) dservice.TextModelService { return textresponses.New(o) },
			`{"status":"completed","output":[{"type":"message","role":"assistant",` +
				`"content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`},
		"generatecontent": {enum.StyleGenerateContent, "gemini-3-flash",
			func(o coretext.Options) dservice.TextModelService { return textgeneratecontent.New(o) },
			`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],` +
				`"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`},
	}
	for _, tc := range []struct {
		name         string
		wire         string
		own          string // messages.cache_control optionalContent; "" = none
		declared     []string
		configured   string
		rejected     bool
		wantLifetime time.Duration
	}{
		{"messages cache_control ttl 1h lives an hour", "messages", `{"type":"ephemeral","ttl":"1h"}`, nil, "", false, time.Hour},
		{"messages cache_control without ttl assumes the default", "messages", `{"type":"ephemeral"}`, nil, "", false, 5 * time.Minute},
		{"messages cache_control ttl outside the requestable pair assumes the default", "messages", `{"type":"ephemeral","ttl":"24h"}`, nil, "", false, 5 * time.Minute},
		{"messages cache_control that is not an object assumes the default", "messages", `ephemeral`, nil, "", false, 5 * time.Minute},
		{"messages cache_control wins over the declaration", "messages", `{"type":"ephemeral"}`, []string{"1h"}, "", false, 5 * time.Minute},
		{"messages without cache_control keeps the declared 1h", "messages", "", []string{"1h"}, "", false, time.Hour},
		{"messages sends the configured 1h the model declares beside 5m", "messages", "", []string{"5m", "1h"}, "1h", false, time.Hour},
		{"messages whose cache_control was refused assumes the default", "messages", "", []string{"1h"}, "1h", true, 5 * time.Minute},
		{"declared 30m times a messages call", "messages", "", []string{"30m"}, "30m", false, 30 * time.Minute},
		{"completion sends the declared 1h", "completion", "", []string{"5m", "1h"}, "1h", false, time.Hour},
		{"completion ttl the catalog does not declare sends nothing", "completion", "", []string{"5m"}, "1h", false, 5 * time.Minute},
		{"completion ttl outside the vocabulary sends nothing", "completion", "", []string{"2h"}, "2h", false, 5 * time.Minute},
		{"declared 30m times a completion call", "completion", "", []string{"30m"}, "30m", false, 30 * time.Minute},
		{"declared 30m times a responses call", "responses", "", []string{"30m"}, "", false, 30 * time.Minute},
		{"declared 30m times a generatecontent call", "generatecontent", "", []string{"30m"}, "", false, 30 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := wires[tc.wire]
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(rw, w.ok)
			}))
			defer srv.Close()
			prov, err := aggregate.NewProvider("p1", "p1", srv.URL, w.style)
			if err != nil {
				t.Fatal(err)
			}
			prov.DisableStream()
			svc := w.build(coretext.Options{FileRoot: t.TempDir(), FileStore: repoworkspace.NewLocal(),
				MediaReaders: wire.Readers{Image: "read_media"}})
			model, err := entity.NewModel(w.model)
			if err != nil {
				t.Fatal(err)
			}
			model.SetPromptCacheDeclared(tc.declared)
			model.SetPromptCacheTTL(tc.configured)
			if tc.own != "" {
				model.SetOptionalContent("messages.cache_control", tc.own)
			}
			conv, err := aggregate.NewConversation("c1")
			if err != nil {
				t.Fatal(err)
			}
			user, err := entity.NewMessage(enum.RoleUser, "hi")
			if err != nil {
				t.Fatal(err)
			}
			conv.Append(user)
			if tc.rejected {
				conv.MarkPromptCacheRejected()
			}
			reply, err := svc.Send(valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn),
				conv, &prov, "sk-test", "", model, nil)
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			got := model.PromptCacheLifetime(reply.CacheTTL, "", tc.rejected)
			if got != tc.wantLifetime {
				t.Fatalf("PromptCacheLifetime(%q, rejected=%v) = %v, want %v",
					reply.CacheTTL, tc.rejected, got, tc.wantLifetime)
			}
		})
	}
}
