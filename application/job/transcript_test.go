package job

import (
	"os"
	"strings"
	"testing"

	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The file a fresh agent session is pointed at holds what the live context
// no longer does — sealed messages and tool outputs — and stops before the
// input the agent is about to receive.
func TestWriteThreadTranscriptReachesSealedHistory(t *testing.T) {
	root := t.TempDir()
	convs := repoconversation.NewConversationRepository(root)
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Credentials: testCredentials{}, Convs: convs, ToolOutputs: outputs}
	conv := seedRoom(t, convs, "room", "SEALED-ASK")
	appendMessage := func(role enum.Role, text string, edit func(*entity.Message)) entity.Message {
		t.Helper()
		m, err := entity.NewMessage(role, text)
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(&m)
		}
		conv.Append(m)
		if _, err := convs.AppendMessage(t.Context(), conv.ID(), m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	appendMessage(enum.RoleAssistant, "looked", func(m *entity.Message) {
		call, err := entity.NewToolCall("t1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		call.SetOutput("SEALED-OUTPUT")
		if err := m.AddToolCall(call); err != nil {
			t.Fatal(err)
		}
		m.SetAuthor(valueobject.Author{ProviderID: "prov", ModelID: "m1"})
	})
	summary, err := entity.NewMessage(enum.RoleUser, "CHECKPOINT")
	if err != nil {
		t.Fatal(err)
	}
	summary.SetUserType(enum.LLMUserTypeCompaction)
	if err := convs.Compact(t.Context(), conv.ID(), summary, 2, nil); err != nil {
		t.Fatal(err)
	}
	conv.Compact(summary, 2, nil)
	input := appendMessage(enum.RoleUser, "THE-NEW-INPUT", nil)

	got, err := d.writeThreadTranscript(t.Context(), conv, input.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.LiveSeq != 2 {
		t.Fatalf("liveSeq = %d, want 2 (two sealed messages)", got.LiveSeq)
	}
	raw, err := os.ReadFile(got.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SEALED-ASK", "SEALED-OUTPUT", "CHECKPOINT", `"by":{"provider":"prov","model":"m1"}`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("transcript lacks %q:\n%s", want, raw)
		}
	}
	if strings.Contains(string(raw), "THE-NEW-INPUT") {
		t.Fatalf("the new input is in the transcript:\n%s", raw)
	}
	// A later fresh session gets the same file, rewritten — the folder
	// never collects one snapshot per session.
	again, err := d.writeThreadTranscript(t.Context(), conv, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Path != got.Path {
		t.Fatalf("second snapshot at %s, first at %s", again.Path, got.Path)
	}
	if raw, _ := os.ReadFile(again.Path); !strings.Contains(string(raw), "THE-NEW-INPUT") {
		t.Fatalf("the rewritten snapshot is stale:\n%s", raw)
	}
}
