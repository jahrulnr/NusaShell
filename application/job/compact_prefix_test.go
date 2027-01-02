package job

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// prefixBody is one captured request body split into the regions the
// provider's prefix cache walks: the messages array element by element,
// and the tools array — raw bytes and elements.
type prefixBody struct {
	raw      []byte
	messages []json.RawMessage
	toolsRaw []byte
	tools    []json.RawMessage
}

func parsePrefixBody(raw []byte) prefixBody {
	var v struct {
		Messages []json.RawMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	_ = json.Unmarshal(raw, &v)
	var tools []json.RawMessage
	_ = json.Unmarshal(v.Tools, &tools)
	return prefixBody{raw: raw, messages: v.Messages, toolsRaw: v.Tools, tools: tools}
}

// completionCapture is an httptest provider that records every request
// body and answers each with a plain assistant message — the compaction
// handoff accepts text, so one responder serves turns and folds alike.
type completionCapture struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (c *completionCapture) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, raw)
		c.mu.Unlock()
		probe := struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}{}
		_ = json.Unmarshal(raw, &probe)
		content := "turn reply: done"
		if n := len(probe.Messages); n > 0 && strings.Contains(probe.Messages[n-1].Content, "[CONTEXT THRESHOLD REACHED]") {
			content = "CHECKPOINT: the folded history"
		}
		w.Header().Set("Content-Type", "application/json")
		resp, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-x", "object": "chat.completion", "created": 0, "model": "m1",
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
		_, _ = w.Write(resp)
	}))
}

func (c *completionCapture) requests() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.bodies...)
}

// The first compaction attempt must send the conversation prefix exactly
// as the turn sent it — same system prompt, same messages byte for byte,
// the compaction instruction appended — so the provider can reuse the
// prompt-cache entry the turn already paid for. Before this, the handoff
// request was refitted up front (tool outputs clipped, oldest messages
// dropped) and the cached prefix was lost on every fold (#74).
func TestCompactionRequestKeepsTheTurnPrefix(t *testing.T) {
	capture := &completionCapture{}
	srv := capture.server(t)
	defer srv.Close()

	convs := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       convs,
		Config:      config.ConversationConfig{MaxTurnStep: 64, CompactBudgetPct: 100, CompactKeepTail: 2},
	}
	conv := seedRoom(t, convs, "room", "go")

	// Enough tool schemas to make the turn's tools block realistic; the
	// handoff's single summary tool is a known, separate divergence.
	tools := map[string]dservice.Tool{}
	for i := range 24 {
		params := fmt.Sprintf(`{"type":"object","properties":{"arg%d":{"type":"string","description":"%s"}},"required":["arg%d"]}`,
			i, strings.Repeat("p", 2200), i)
		schema, err := valueobject.NewToolSchema(fmt.Sprintf("tool_%02d", i), fmt.Sprintf("prefix test tool %d", i), json.RawMessage(params), true, enum.ToolPermissionAgent)
		if err != nil {
			t.Fatal(err)
		}
		tools[schema.Name()] = fatTool{schema: schema}
	}
	driver := EnvironmentBundle{Tools: tools}

	// A history whose estimate sits between the refit budget (85% of the
	// input allowance) and the real allowance: under the old code the
	// first attempt was clipped and dropped messages; now it must go
	// whole. ~180K estimated tokens.
	appendBoth := func(m entity.Message) {
		t.Helper()
		conv.Append(m)
		if _, err := convs.AppendMessage(context.Background(), conv.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 80 {
		u, err := entity.NewMessage(enum.RoleUser, fmt.Sprintf("user step %d: %s", i, strings.Repeat("u", 200)))
		if err != nil {
			t.Fatal(err)
		}
		appendBoth(u)
		a, err := entity.NewMessage(enum.RoleAssistant, fmt.Sprintf("assistant step %d: %s", i, strings.Repeat("a", 6000)))
		if err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			tc, err := entity.NewToolCall(fmt.Sprintf("call_%d", i), fmt.Sprintf("tool_%02d", i%24), `{}`, enum.TooltypeOrigin)
			if err != nil {
				t.Fatal(err)
			}
			tc.SetOutput(strings.Repeat("y", 6000))
			if err := a.AddToolCall(tc); err != nil {
				t.Fatal(err)
			}
		}
		appendBoth(a)
	}

	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("prefix-test-key"))
	prov.DisableStream()
	svc := textcompletion.New(coretext.Options{Client: srv.Client()})
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}

	if err := d.runTurn(context.Background(), "room", conv, driver, &prov, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("turn: %v", err)
	}
	if err := d.compact(context.Background(), conv.ID(), conv, driver, &prov, model, svc, 4, nil); err != nil {
		t.Fatalf("compact: %v", err)
	}

	raw := capture.requests()
	var turn, compact *prefixBody
	for i := range raw {
		b := parsePrefixBody(raw[i])
		isCompact := len(b.messages) > 0 && strings.Contains(string(b.messages[len(b.messages)-1]), "[CONTEXT THRESHOLD REACHED]")
		if isCompact {
			if compact != nil {
				t.Fatalf("request %d is a second handoff — the first attempt was refit", i)
			}
			cp := b
			compact = &cp
		} else if turn == nil {
			tp := b
			turn = &tp
		}
	}
	if turn == nil || compact == nil {
		t.Fatalf("captured %d bodies, want one turn and one handoff", len(raw))
	}

	// Every message the turn request carried is the handoff request's
	// prefix, byte for byte; the handoff adds the turn's reply and the
	// compaction instruction after it.
	if len(compact.messages) != len(turn.messages)+2 {
		t.Fatalf("handoff messages = %d, want turn's %d + reply + instruction", len(compact.messages), len(turn.messages))
	}
	for i := range turn.messages {
		if !bytes.Equal(turn.messages[i], compact.messages[i]) {
			t.Fatalf("message %d differs between the turn and the handoff request", i)
		}
	}
	if got := string(compact.messages[len(turn.messages)]); !strings.Contains(got, "turn reply: done") {
		t.Fatalf("handoff message after the turn prefix = %.120s, want the turn's reply", got)
	}
	if got := string(compact.messages[len(compact.messages)-1]); !strings.Contains(got, "[CONTEXT THRESHOLD REACHED]") {
		t.Fatalf("last handoff message = %.120s, want the compaction instruction", got)
	}

	// The tools block is the region this change unifies: the handoff
	// carries the room's whole call surface — the same array the turn
	// sent, summary schema included — byte for byte, so the fold's first
	// chunk shares the turn's cached prefix instead of paying it cold.
	if !bytes.Equal(turn.toolsRaw, compact.toolsRaw) {
		t.Fatalf("handoff tools array differs from the turn's (%d vs %d bytes)", len(compact.toolsRaw), len(turn.toolsRaw))
	}
	t.Logf("turn and handoff tools arrays are byte-identical: %d schemas, %d bytes, sha256 %x",
		len(turn.tools), len(turn.toolsRaw), sha256.Sum256(turn.toolsRaw))
}
