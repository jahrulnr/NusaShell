package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const keptHistory = `[
 {"sessionId":"old","cwd":"/work/old","title":"An old one","updatedAt":"2026-11-01T08:00:00Z"},
 {"sessionId":"empty","cwd":"/work/none"},
 {"sessionId":"new","cwd":"/work/new","title":" Fix the build ","updatedAt":"2026-12-30T10:00:00.5+07:00","replay":[
  {"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":"why does it "}},
  {"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":"fail?"}},
  {"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"image","mimeType":"image/png","data":"iVBORw0KGgo="}},
  {"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"resource_link","uri":"file:///gone/log.txt","name":"log.txt"}},
  {"sessionUpdate":"available_commands_update","availableCommands":[]},
  {"sessionUpdate":"agent_thought_chunk","messageId":"a1","content":{"type":"text","text":"look first"}},
  {"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"Looking."}},
  {"sessionUpdate":"tool_call","toolCallId":"t1","title":"make","kind":"execute","status":"pending","rawInput":{"command":"make"}},
  {"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"exit 2"}}]},
  {"sessionUpdate":"agent_message_chunk","messageId":"a2","content":{"type":"text","text":"A tab is missing."}},
  {"sessionUpdate":"user_message_chunk","messageId":"u2","content":{"type":"text","text":"fix it"}},
  {"sessionUpdate":"user_message_chunk","messageId":"u3","content":{"type":"text","text":"and push"}},
  {"sessionUpdate":"tool_call","toolCallId":"t2","title":"edit","kind":"edit","status":"in_progress","rawInput":{}}
 ]}
]`

func historyAgent(t *testing.T, env map[string]string) (*Runtime, *aggregate.Agent, string) {
	t.Helper()
	dir := t.TempDir()
	file, trace := filepath.Join(dir, "history.json"), filepath.Join(dir, "trace")
	if err := os.WriteFile(file, []byte(keptHistory), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, in := setupWith(t, "unused", Options{ClientName: "nusashell-test", ClientVersion: "0", Uploads: uploadsStub{}})
	all := map[string]string{"FAKE_ACP_HISTORY": file, "FAKE_ACP_TRACE": trace, "FAKE_ACP_TRACE_SESSION_PROMPT": "1"}
	for k, v := range env {
		all[k] = v
	}
	if err := in.Agent.SetEnv(all); err != nil {
		t.Fatal(err)
	}
	return rt, in.Agent, trace
}

type uploadsStub struct{ drepo.Uploads }

func (uploadsStub) Save(_ context.Context, name, mediaType string, _ []byte) (string, valueobject.Attachment, error) {
	a, err := valueobject.NewAttachment("file:///uploads/u_1/"+name, mediaType)
	a.SetName(name)
	return "u_1", a, err
}

func TestSessionsListsWhatTheAgentKept(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rt, a, _ := historyAgent(t, nil)
	list, err := rt.Sessions(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !list.Supported || list.More || len(list.Sessions) != 3 {
		t.Fatalf("list = %+v", list)
	}
	first := list.Sessions[0]
	if first.ID != "new" || first.Title != "Fix the build" || first.Folder != "/work/new" || first.UpdatedAt.UTC().Hour() != 3 {
		t.Fatalf("the newest session is %+v", first)
	}
	if last := list.Sessions[2]; last.ID != "empty" || !last.UpdatedAt.IsZero() {
		t.Fatalf("the session without a time is %+v, not last", last)
	}
	if rt.Status(a.ID()).State != "stopped" {
		t.Fatal("listing started the agent's own process")
	}

	rt, a, _ = historyAgent(t, map[string]string{"FAKE_ACP_NO_RESTORE": "1"})
	if list, err := rt.Sessions(ctx, a); err != nil || list.Supported {
		t.Fatalf("an agent that cannot hand a session over answered %+v, %v", list, err)
	}
}

// The same history comes out whichever way the agent replays it: through the
// read extension, before the load response, or after it.
func TestSessionHistoryBecomesMessages(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"read":      {"FAKE_ACP_SESSION_READ": "1"},
		"load":      nil,
		"load late": {"FAKE_ACP_LOAD_REPLAY": "late"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			rt, a, trace := historyAgent(t, env)
			session, got, err := rt.SessionHistory(ctx, a, "new", "")
			if err != nil {
				t.Fatal(err)
			}
			if session.ID != "new" || session.Folder != "/work/new" {
				t.Fatalf("session = %+v", session)
			}
			roles := make([]string, 0, len(got))
			for _, m := range got {
				roles = append(roles, m.Role().String()+": "+m.Content())
			}
			want := []string{
				"user: why does it fail?\n[log.txt]",
				"assistant: Looking.A tab is missing.",
				"user: fix it", "user: and push",
				"assistant: ",
			}
			if strings.Join(roles, "\n") != strings.Join(want, "\n") {
				t.Fatalf("messages:\n%s\nwant:\n%s", strings.Join(roles, "\n"), strings.Join(want, "\n"))
			}
			if files := got[0].Attachments(); len(files) != 1 || files[0].MediaType() != "image/png" {
				t.Fatalf("the question's files = %+v", files)
			}
			kinds := []string{}
			for _, p := range got[1].Parts() {
				kinds = append(kinds, p.Kind)
			}
			if strings.Join(kinds, " ") != strings.Join([]string{entity.MessagePartReasoning, entity.MessagePartText, entity.MessagePartToolCall, entity.MessagePartText}, " ") {
				t.Fatalf("the answer's parts = %v", kinds)
			}
			if c := got[1].ToolCalls()[0]; c.ID() != "t1" || c.Failed() || c.Output() != "exit 2" {
				t.Fatalf("the finished call = %+v", c)
			}
			if c := got[4].ToolCalls()[0]; !c.Failed() || c.Output() != dservice.MissingToolResult {
				t.Fatalf("the open call = %+v", c)
			}
			for _, m := range got {
				if m.Role() == enum.RoleAssistant && m.FinishReason() == enum.FinishReasonInterrupted {
					t.Fatal("an imported answer reads as interrupted, which would continue it")
				}
			}
			raw, _ := os.ReadFile(trace)
			for _, never := range []string{"session_new", "delete", "prompt"} {
				if strings.Contains(strings.ReplaceAll(string(raw), "systemPrompt", ""), never) {
					t.Fatalf("reading sent %q:\n%s", never, raw)
				}
			}
			if read := strings.Contains(string(raw), "session_read"); read != (name == "read") {
				t.Fatalf("used the read extension: %v\n%s", read, raw)
			}
		})
	}
}

func TestSessionHistoryOfAnUnlistedSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rt, a, _ := historyAgent(t, nil)
	if _, _, err := rt.SessionHistory(ctx, a, "another", ""); err == nil || !strings.Contains(err.Error(), "no longer lists") {
		t.Fatalf("err = %v", err)
	}
}
