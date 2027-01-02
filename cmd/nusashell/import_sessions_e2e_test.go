package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// An owner brings in what they did with an agent in a terminal: the page lists
// the agent's sessions, the picked one opens as a thread, and the agent goes
// on from it in a session of its own, with the old one left as it was.
func TestImportSessionsInTheUI(t *testing.T) {
	browser := uiBrowser(t)
	_, fake := skillE2EBinaries(t)
	f := newServerFixture(t, quietScript)
	folder := filepath.Join(f.base, "shop")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	said := func(kind, id, text string) map[string]any {
		return map[string]any{"sessionUpdate": kind, "messageId": id, "content": map[string]any{"type": "text", "text": text}}
	}
	days := func(n int) string { return time.Now().Add(-time.Duration(n) * 24 * time.Hour).Format(time.RFC3339) }
	kept, err := json.Marshal([]map[string]any{
		{"sessionId": "term-1", "cwd": folder, "title": "Why does checkout round wrong?", "updatedAt": days(3), "replay": []map[string]any{
			said("user_message_chunk", "u1", "Why does the checkout total round wrong for some carts?"),
			said("agent_thought_chunk", "a1", "Prices may be floats."),
			said("agent_message_chunk", "a1", "I'll look at how the total is added up."),
			{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "grep -rn total src/cart.ts", "name": "Bash", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "grep -rn total src/cart.ts"}},
			{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "src/cart.ts:14:  let total = 0.0"}}}},
			said("agent_message_chunk", "a2", "Prices are added as **floating-point numbers**, so 0.1 + 0.2 becomes 0.30000000000000004. Count in cents instead."),
			said("user_message_chunk", "u2", "Do that, and add a test."),
			{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Edit src/cart.ts", "name": "Edit", "kind": "edit", "status": "in_progress", "rawInput": map[string]any{"file": "src/cart.ts"}},
		}},
		{"sessionId": "term-2", "cwd": "/home/ana/api", "title": "Add a health check to the API", "updatedAt": days(9)},
		{"sessionId": "term-3", "cwd": "/home/ana/api", "title": "Explain the retry logic", "updatedAt": days(40)},
		{"sessionId": "term-4", "cwd": "/home/ana/notes", "title": "Sort the meeting notes by project", "updatedAt": time.Now().Add(-2 * time.Minute).Format(time.RFC3339)},
	})
	if err != nil {
		t.Fatal(err)
	}
	history, prompts := filepath.Join(f.base, "history.json"), filepath.Join(f.base, "prompts")
	if err := os.WriteFile(history, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(map[string]any{"name": "Codex", "command": fake, "args": []string{}, "policy": "auto_all",
		"env": map[string]string{"FAKE_ACP_HISTORY": history, "FAKE_ACP_PROMPT_LOG": prompts}})
	if code, raw := f.api(http.MethodPut, "/api/agents/codex", string(doc)); code != http.StatusOK {
		t.Fatalf("PUT agent = %d %s", code, raw)
	}
	if code, raw := f.apiGet("/api/agents/codex/sessions"); code != http.StatusOK {
		log, _ := os.ReadFile(filepath.Join(f.base, fmt.Sprintf("server-%d-%d.log", f.port, f.starts)))
		if strings.Contains(string(log), "workload isolation unavailable") {
			t.Skip("this host cannot start local agents")
		}
		t.Fatalf("GET sessions = %d %s", code, raw)
	}

	p := newUIPage(t, browser, f.url+"/#/settings/agents")
	p.see("Earlier work")
	p.picture("import-settings")
	p.click("Import sessions")
	p.see("Why does checkout round wrong?")
	p.see("Active just now")
	p.picture("import-list")
	p.js(`document.querySelector('[data-agent-session="term-1"] [role="checkbox"]').click()`)
	p.picture("import-picked")
	p.size(390, 844, 2)
	p.picture("import-phone")
	p.size(1280, 860, 1)
	p.click("Import")
	p.see("Imported from Codex")
	p.see("Count in cents instead.")
	p.picture("import-thread")
	p.theme("light")
	p.picture("import-thread-light")

	p.do(chromedp.SendKeys(`textarea[aria-label="Message"]`, "batch-answer-test"))
	p.click("Send")
	p.see("The whole answer arrived")
	p.picture("import-continued")
	p.open("#/settings/agents")
	p.click("Import sessions")
	p.see("Open")
	p.picture("import-again")

	raw, err := os.ReadFile(prompts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "checkout total round wrong") || !strings.Contains(string(raw), "history/") {
		t.Errorf("the new session did not get the old conversation: %s", raw)
	}
	if strings.Contains(string(raw), "term-1\"") {
		t.Errorf("the agent was prompted in the original session: %s", raw)
	}
}
