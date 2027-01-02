package job

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The folder an agent is pointed at holds what the live context no longer
// does — sealed messages and tool outputs — stops before the input the agent
// is about to receive, and grows with the thread.
func TestWriteThreadHistoryReachesSealedHistory(t *testing.T) {
	root := t.TempDir()
	convs := repoconversation.NewConversationRepository(root)
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Convs: convs, ToolOutputs: outputs}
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

	read := func(dir string) string {
		t.Helper()
		var all strings.Builder
		for _, pattern := range []string{"*.md", "*.jsonl"} {
			files, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				raw, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				all.Write(raw)
			}
		}
		return all.String()
	}
	got, err := d.writeThreadHistory(t.Context(), conv, input.ID())
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint := conv.Messages()[0].ID(); got.Seqs[checkpoint] != 2 {
		t.Fatalf("the checkpoint's seq = %d, want 2 (two sealed messages)", got.Seqs[checkpoint])
	}
	text := read(got.Dir)
	for _, want := range []string{"SEALED-ASK", "SEALED-OUTPUT", "CHECKPOINT", "Assistant (prov · m1)", "## seq 2 "} {
		if !strings.Contains(text, want) {
			t.Fatalf("the history lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "THE-NEW-INPUT") {
		t.Fatalf("the new input is in the history:\n%s", text)
	}
	again, err := d.writeThreadHistory(t.Context(), conv, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Dir != got.Dir || !strings.Contains(read(again.Dir), "THE-NEW-INPUT") {
		t.Fatalf("the folder did not grow with the thread:\n%s", read(again.Dir))
	}

	// A line the store has and this copy of the room does not still counts:
	// the seqs come from the store.
	extra, err := entity.NewMessage(enum.RoleUser, "STORED-ONLY")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), conv.ID(), extra); err != nil {
		t.Fatal(err)
	}
	last := appendMessage(enum.RoleUser, "AFTER-IT", nil)
	got, err = d.writeThreadHistory(t.Context(), conv, last.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(got.Dir), "STORED-ONLY") || got.Seqs[extra.ID()] != 4 {
		t.Fatalf("seqs = %v, history:\n%s", got.Seqs, read(got.Dir))
	}

	// Nothing said yet: no folder.
	seedless, err := aggregate.NewConversation("new")
	if err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(t.Context(), seedless); err != nil {
		t.Fatal(err)
	}
	if got, err := d.writeThreadHistory(t.Context(), seedless, "x"); err != nil || got.Dir != "" {
		t.Fatalf("a new thread: %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "new", "history")); !os.IsNotExist(err) {
		t.Fatal("a new thread got a history folder")
	}
}
