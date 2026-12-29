package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// rejection is how Claude Code settles any call its client canceled.
const rejection = "The user doesn't want to proceed with this tool use. The tool use was rejected. STOP what you are doing and wait for the user to tell you how to proceed."

func toolUpdate(t *testing.T, kind, status, text string) acp.SessionUpdate {
	t.Helper()
	u := acp.SessionUpdate{SessionUpdate: kind, ToolCallID: "tc1", Title: "make test", Kind: "execute", Status: status}
	if text != "" {
		raw, err := json.Marshal([]map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": text}}})
		if err != nil {
			t.Fatal(err)
		}
		u.Content = raw
	}
	return u
}

// A call cut with its turn says who stopped it, never the agent's guess that
// the owner rejected it, and keeps what it had printed.
func TestCanceledCallNamesWhoStoppedIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		status string // what the agent says about the call after the cancel
		want   string
	}{
		{"restart", dservice.ErrServerRestarted, "failed", "(nusashell restarted after "},
		{"restart, no answer from the agent", dservice.ErrServerRestarted, "", "(nusashell restarted after "},
		{"owner stop", dservice.ErrInterruptedByUser, "failed", "(interrupted by user after "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			sink := newTurnSink(ctx, nil, nil)
			sink.update(toolUpdate(t, "tool_call", "in_progress", "```console\nok pkg/a\n```"))
			cancel(tc.cause)
			if tc.status != "" {
				sink.update(toolUpdate(t, "tool_call_update", tc.status, "```\n"+rejection+"\n```"))
				// A later update of the same call must not bring the text back.
				sink.update(toolUpdate(t, "tool_call_update", tc.status, "```\n"+rejection+"\n```"))
			}
			msg, err := sink.finish(acp.PromptResult{StopReason: "cancelled"}, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			call := msg.ToolCalls()[0]
			if !strings.HasPrefix(call.Output(), "ok pkg/a\n"+tc.want) || strings.Contains(call.Output(), "\n\n") || strings.Count(call.Output(), "\n") != 1 {
				t.Fatalf("output = %q, want the printed line and %q", call.Output(), tc.want)
			}
			if !call.Failed() {
				t.Fatal("a cut call must not read as done")
			}
		})
	}
}

// A call that finished, or failed while the turn was live, keeps its own words.
func TestCallThatEndedByItselfKeepsItsOutput(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	sink := newTurnSink(ctx, nil, nil)
	sink.update(toolUpdate(t, "tool_call", "in_progress", ""))
	sink.update(toolUpdate(t, "tool_call_update", "failed", "```\nexit code 2\n```"))
	cancel(dservice.ErrServerRestarted)
	msg, err := sink.finish(acp.PromptResult{StopReason: "cancelled"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := msg.ToolCalls()[0].Output(); got != "exit code 2" {
		t.Fatalf("output = %q", got)
	}
}

func TestUnfence(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "ok", "ok"},
		{"console", "```console\nline 1\nline 2\n```", "line 1\nline 2"},
		{"empty", "```\n\n```", ""},
		{"longer fence around a fence", "````\n```go\nx\n```\n````", "```go\nx\n```"},
		{"text after the fence", "```\na\n```\nmore", "```\na\n```\nmore"},
		{"two fences", "```\na\n```\nand\n```\nb\n```", "```\na\n```\nand\n```\nb\n```"},
		{"never closed", "```console\nline 1", "```console\nline 1"},
		{"first line indented", "```\n    1\tpackage a\n```", "    1\tpackage a"},
	} {
		if got := unfence(tc.in); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func noteIn(blocks []acp.ContentBlock) string {
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, "Interruption note from NusaShell: ") {
			return b.Text
		}
	}
	return ""
}

// The prompt after a turn NusaShell cut corrects the agent's own record once;
// a slash command leaves the note for the message after it, and an owner's
// stop needs none.
func TestPromptBlocksCorrectACutTheOwnerDidNotMake(t *testing.T) {
	cut := &valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: time.Now()}
	_, in := setup(t, "lanjut")
	in.Interrupted = cut
	s := quietSession()
	if note := noteIn(blocksOf(t, in, s)); !strings.Contains(note, "NusaShell restarted") || !strings.Contains(note, "rejected nothing") {
		t.Fatalf("note = %q", note)
	}
	in.Interrupted = nil
	if note := noteIn(blocksOf(t, in, s)); note != "" {
		t.Fatalf("the note was sent twice: %q", note)
	}

	_, command := setup(t, "/compact")
	command.Interrupted = cut
	if note := noteIn(blocksOf(t, command, s)); note != "" {
		t.Fatalf("a slash command carried the note: %q", note)
	}
	if note := noteIn(blocksOf(t, in, s)); note == "" {
		t.Fatal("the note was lost on the slash command")
	}

	in.Interrupted = &valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: time.Now()}
	if note := noteIn(blocksOf(t, in, s)); note != "" {
		t.Fatalf("an owner's stop was explained away: %q", note)
	}
}
