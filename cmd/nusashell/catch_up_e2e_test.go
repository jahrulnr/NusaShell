package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// The server dies in the middle of an agent's first turn, and the agent's own
// history says it finished the work. Starting again reads nothing. Opening the
// thread shows the rest, marked, after what was seen before.
func TestCatchUpInTheUI(t *testing.T) {
	browser := uiBrowser(t)
	_, fake := skillE2EBinaries(t)
	f := newServerFixture(t, quietScript)
	folder, history, calls := filepath.Join(f.base, "shop"), filepath.Join(f.base, "history.json"), filepath.Join(f.base, "calls")
	if err := os.WriteFile(history, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(map[string]any{"name": "Codex", "command": fake, "args": []string{}, "policy": "auto_all",
		"env": map[string]string{"FAKE_ACP_HISTORY": history, "FAKE_ACP_TRACE": calls}})
	if code, raw := f.api(http.MethodPut, "/api/agents/codex", string(doc)); code != http.StatusOK {
		t.Fatalf("PUT agent = %d %s", code, raw)
	}
	f.skipWithoutAgents("/api/agents/codex/sessions")

	const room = "c_cut"
	f.seedRoom(room, folder)
	convs := repoconversation.NewConversationRepository(filepath.Join(f.storage, "conversations"))
	conv, err := convs.Load(context.Background(), room)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent("codex"); err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	f.send(room, "in-1", "cut-work-test: fix the rounding in the checkout")
	// The cut call is on disk once its line is.
	waitFor(t, "the agent at work", func() bool {
		open, err := convs.OpenReplyStreams(context.Background(), room)
		if err != nil || len(open) == 0 {
			return false
		}
		for _, p := range open[0].Pieces {
			if p.Call != nil {
				return true
			}
		}
		return false
	})
	f.kill()
	info, err := convs.Info(context.Background(), room)
	if err != nil || info.AgentSession == "" || info.Terminal != "running" {
		t.Fatalf("the dead thread: session %q, %s, %v", info.AgentSession, info.Terminal, err)
	}

	said := func(kind, text string) map[string]any {
		return map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}
	}
	done := func(id, name, title, out string) []map[string]any {
		return []map[string]any{
			{"sessionUpdate": "tool_call", "toolCallId": id, "title": title, "name": name, "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": title}},
			{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": out}}}},
		}
	}
	replay := []map[string]any{said("user_message_chunk", "You work in NusaShell.\ncut-work-test: fix the rounding in the checkout"),
		said("agent_message_chunk", "I'll run the tests first.\n\nThen I'll look at the total.")}
	replay = append(replay, done("cut-1", "Bash", "npm test", "1 failed: total of 0.1 + 0.2")...)
	replay = append(replay, done("cut-2", "Bash", "npm run fix-cents", "src/cart.ts rewritten")...)
	replay = append(replay, said("agent_message_chunk", "Fixed. The total is **counted in cents** now, and all 42 tests pass."))
	kept, _ := json.Marshal([]map[string]any{{"sessionId": info.AgentSession, "cwd": folder, "replay": replay}})
	if err := os.WriteFile(history, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(calls)
	f.start()
	if after, _ := os.ReadFile(calls); len(after) != len(before) {
		t.Errorf("the start asked the agent: %s", after[len(before):])
	}

	p := newUIPage(t, browser, f.url+"/#/c/"+room)
	p.see("Codex went on after that")
	p.see("Done while NusaShell was away")
	p.see("counted in cents")
	p.picture("catch-up")
	p.theme("light")
	p.size(390, 844, 2)
	p.picture("catch-up-phone")
	conv, err = convs.Load(context.Background(), room)
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if n := len(msgs); n < 3 || msgs[n-2].Event().Source != "catch-up" || len(msgs[n-1].ToolCalls()) != 1 {
		t.Fatalf("messages = %+v", msgs)
	}
	cut := msgs[len(msgs)-3]
	if c := cut.ToolCalls()[0]; !strings.Contains(c.Output(), "1 failed") || c.Failed() || cut.InterruptCause() != enum.InterruptCauseDied {
		t.Fatalf("the cut call reads %q after %s", c.Output(), cut.InterruptCause())
	}

	// The next message goes on in the same session, below the missed work.
	f.send(room, "in-2", "batch-answer-test")
	p.see("The whole answer arrived")
	if info, err = convs.Info(context.Background(), room); err != nil || info.AgentSession == "" {
		t.Fatalf("after the next turn: %+v, %v", info, err)
	}
}
