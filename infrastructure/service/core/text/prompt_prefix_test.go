package coretext_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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

// A provider's prompt cache is a prefix match, so a request must start with
// exactly what the previous one sent: same tools, same system prompt, same
// parameters, same history, and only new entries after it. This test grows
// one conversation through each wire with everything that has broken that
// before (reasoning, tool calls, tool images, a message steered in after a
// tool result) and ends with the compaction request, which rides the same
// cache. A failure here is paid for by every owner on every step.
func TestEveryWireKeepsTheSentPrefix(t *testing.T) {
	type turnWire struct {
		name  string
		style enum.Style
		model string
		// history is the body key that holds the conversation, content the key
		// of one entry's blocks ("" when an entry is not made of blocks).
		history, content string
		build            func(coretext.Options) dservice.TextModelService
		// reply is a reasoning step that calls the tool.
		reply func(n int) string
	}
	wires := []turnWire{
		{"completion", enum.StyleCompletion, "m", "messages", "",
			func(o coretext.Options) dservice.TextModelService { return textcompletion.New(o) },
			func(n int) string {
				return fmt.Sprintf(`{"model":"m","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"step %[1]d",
					"reasoning_details":[{"type":"reasoning.text","text":"think %[1]d","signature":"SIG%[1]d"}],
					"tool_calls":[{"id":"call_%[1]d","type":"function","function":{"name":"look","arguments":"{\"b\":%[1]d,\"a\":1}"}}]}}]}`, n)
			}},
		{"responses", enum.StyleResponses, "gpt-x", "input", "",
			func(o coretext.Options) dservice.TextModelService { return textresponses.New(o) },
			func(n int) string {
				return fmt.Sprintf(`{"id":"r%[1]d","status":"completed","output":[
					{"type":"reasoning","id":"rs_%[1]d","summary":[{"type":"summary_text","text":"think %[1]d"}],"encrypted_content":"ENC%[1]d"},
					{"type":"message","id":"m_%[1]d","role":"assistant","content":[{"type":"output_text","text":"step %[1]d"}]},
					{"type":"function_call","id":"fc_%[1]d","call_id":"call_%[1]d","name":"look","arguments":"{\"b\":%[1]d,\"a\":1}"}]}`, n)
			}},
		{"messages", enum.StyleMessages, "claude-opus-5-6", "messages", "content",
			func(o coretext.Options) dservice.TextModelService { return textmessages.New(o) },
			func(n int) string {
				return fmt.Sprintf(`{"id":"m%[1]d","type":"message","role":"assistant","model":"m","stop_reason":"tool_use","content":[
					{"type":"thinking","thinking":"think %[1]d","signature":"SIG%[1]d"},
					{"type":"text","text":"step %[1]d"},
					{"type":"tool_use","id":"call_%[1]d","name":"look","input":{"b":%[1]d,"a":1}}]}`, n)
			}},
		{"generatecontent", enum.StyleGenerateContent, "gemini-3-flash", "contents", "parts",
			func(o coretext.Options) dservice.TextModelService { return textgeneratecontent.New(o) },
			func(n int) string {
				return fmt.Sprintf(`{"candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[
					{"text":"think %[1]d","thought":true},
					{"text":"step %[1]d"},
					{"functionCall":{"id":"call_%[1]d","name":"look","args":{"b":%[1]d,"a":1}},"thoughtSignature":"SIG%[1]d"}]}}]}`, n)
			}},
	}
	image, err := os.ReadFile("../../../../test/media/image.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wires {
		t.Run(w.name, func(t *testing.T) {
			var bodies []map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var body map[string]json.RawMessage
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Errorf("body: %v", err)
				}
				bodies = append(bodies, body)
				_, _ = io.WriteString(rw, w.reply(len(bodies)))
			}))
			defer srv.Close()
			prov, err := aggregate.NewProvider("p", "p", srv.URL, w.style)
			if err != nil {
				t.Fatal(err)
			}
			prov.DisableStream()
			root := t.TempDir()
			svc := w.build(coretext.Options{FileRoot: root, FileStore: repoworkspace.NewLocal(),
				MediaReaders: wire.Readers{Image: "read_media"}})
			model, _ := entity.NewModel(w.model)
			model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
			// The provider proved it refuses audio in this room: every
			// request below carries the refused placeholder for it, on the
			// user message and on each tool result alike — byte-stable like
			// everything else in the prefix.
			model = model.RefusingInput([]enum.Modality{enum.ModalityAudio})
			model.SetEffort(enum.EffortHigh)

			conv, _ := aggregate.NewConversation("c1")
			conv.SetSystemPrompt("system")
			var tools []valueobject.ToolSchema
			for _, name := range []string{"look", "summary"} {
				tool, err := valueobject.NewToolSchema(name, name, json.RawMessage(`{"type":"object","properties":{"b":{"type":"integer"},"a":{"type":"integer"}}}`), true, enum.ToolPermissionAgent)
				if err != nil {
					t.Fatal(err)
				}
				tools = append(tools, tool)
			}
			conv.SetTools(tools)
			say := func(text string) {
				m, err := entity.NewMessage(enum.RoleUser, text)
				if err != nil {
					t.Fatal(err)
				}
				conv.Append(m)
			}
			// remind appends one harness reminder the way a lifecycle hook's
			// context lands (ADR-0023 §7): a user-role harness line whose text
			// is a <system-reminder> record.
			remind := func(name, body string) {
				m, err := entity.NewUserMessage(valueobject.UserInput{Text: entity.ReminderText(entity.RecordReminder(name, body))})
				if err != nil {
					t.Fatal(err)
				}
				m.SetUserType(enum.LLMUserTypeHarness)
				conv.Append(m)
			}
			say("start")
			tone, err := valueobject.NewAttachment("file://"+filepath.Join(root, "tone.wav"), "audio/wav")
			if err != nil {
				t.Fatal(err)
			}
			tone.SetName("tone.wav")
			hey, err := entity.NewMessage(enum.RoleUser, "and this recording")
			if err != nil {
				t.Fatal(err)
			}
			hey.AddAttachment(tone)
			conv.Append(hey)
			// More images than any fixed cap this project has tried: only a model's
			// own limit, through a fold, may take one out.
			const steps = 14
			for n := 1; n <= steps; n++ {
				purpose := enum.CallPurposeTurn
				if n == steps {
					purpose = enum.CallPurposeCompact
					say("write the checkpoint")
				}
				reply, err := svc.Send(valueobject.WithCallPurpose(t.Context(), purpose), conv, &prov, "k", "", model, nil)
				conv.ApplyReply(reply)
				if err != nil {
					t.Fatalf("step %d: %v", n, err)
				}
				calls := conv.Last().ToolCalls()
				if len(calls) != 1 {
					t.Fatalf("step %d: %d tool calls, want 1", n, len(calls))
				}
				path := filepath.Join(root, fmt.Sprintf("shot%d.png", n))
				if err := os.WriteFile(path, image, 0o600); err != nil {
					t.Fatal(err)
				}
				att, _ := valueobject.NewAttachment("file://"+path, "image/png")
				att.SetName(filepath.Base(path))
				last := conv.Last()
				if n == 2 {
					// A PreToolUse block is the call's own failed result, and
					// the context a tool hook added is one reminder after the
					// step's results: both are appended history, never a
					// rewrite of what was sent.
					_ = last.SetToolOutput(calls[0].ID(), "error: a PreToolUse hook blocked this call: exec is off")
					_ = last.SetToolFailed(calls[0].ID(), true)
					remind("hook:PostToolUse", "The owner's hook added this about the tool results above:\n\nexec: tests fail")
				} else {
					_ = last.SetToolOutput(calls[0].ID(), fmt.Sprintf("saw %d", n))
					last.SetToolOutputAttachments(calls[0].ID(), []valueobject.Attachment{att, tone})
				}
				if n == 1 {
					// The context a UserPromptSubmit hook added for the
					// message sits right after it.
					remind("hook:UserPromptSubmit", "The owner's hook added this for the message above:\n\nbranch: main")
				}
				if n == 4 {
					// A Stop hook sends the turn on: the finished reply and
					// the reminder that follows it are ordinary appends.
					done, err := entity.NewMessage(enum.RoleAssistant, "I am done")
					if err != nil {
						t.Fatal(err)
					}
					done.SetFinishReason(enum.FinishReasonStop)
					conv.Append(done)
					remind("hook:Stop", "The owner's Stop hook asks you to keep going before you finish:\n\ntests still fail")
				}
				if n%3 == 0 {
					say(fmt.Sprintf("also check %d", n))
				}
			}

			// entries flattens the history to its blocks: a wire that must
			// alternate roles folds a later message into the last entry, which
			// extends the prefix and does not change it.
			entries := func(body map[string]json.RawMessage) []string {
				var list []map[string]json.RawMessage
				if err := json.Unmarshal(body[w.history], &list); err != nil {
					t.Fatalf("%s: %v", w.history, err)
				}
				var out []string
				for _, entry := range list {
					var blocks []json.RawMessage
					if w.content == "" || json.Unmarshal(entry[w.content], &blocks) != nil {
						if w.content != "" { // a bare string is one text block
							blocks = []json.RawMessage{json.RawMessage(`{"type":"text","text":` + string(entry[w.content]) + `}`)}
						} else {
							raw, _ := json.Marshal(entry)
							blocks = []json.RawMessage{raw}
						}
					}
					for _, b := range blocks {
						var v any
						_ = json.Unmarshal(b, &v)
						canon, _ := json.Marshal(v)
						out = append(out, string(entry["role"])+string(canon))
					}
				}
				return out
			}
			if len(bodies) != steps {
				t.Fatalf("requests = %d, want %d", len(bodies), steps)
			}
			for i := 1; i < len(bodies); i++ {
				for key := range bodies[i] {
					if key != w.history && string(bodies[i][key]) != string(bodies[i-1][key]) {
						t.Errorf("request %d changed %q:\n was %s\n now %s", i+1, key, bodies[i-1][key], bodies[i][key])
					}
				}
				before, after := entries(bodies[i-1]), entries(bodies[i])
				if len(after) <= len(before) {
					t.Fatalf("request %d has %d entries after %d", i+1, len(after), len(before))
				}
				for j := range before {
					if before[j] != after[j] {
						t.Fatalf("request %d rewrote entry %d:\n was %.300s\n now %.300s", i+1, j, before[j], after[j])
					}
				}
			}
		})
	}
}
