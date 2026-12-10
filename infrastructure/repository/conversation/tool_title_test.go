package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A delegated call's title and kind are additive: both round-trip through the
// stored line, and a line written before the fields existed still decodes with
// the name alone.
func TestToolCallTitleRoundTripAndOlderLine(t *testing.T) {
	repo := newRepo(t)
	r := repo.(*ConversationRepository)
	if err := repo.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, err := entity.NewToolCall("call-1", "read", `{"file_path":"/x/y.go"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	tc.SetTitle("Read file")
	m.AddToolCall(tc)
	if _, err := repo.AppendMessage(t.Context(), "c1", m); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Messages()[0].ToolCalls()[0]
	if stored.Name() != "read" || stored.Title() != "Read file" {
		t.Fatalf("stored call = name %q title %q", stored.Name(), stored.Title())
	}
	if stored.Activity() != "Read /x/y.go" {
		t.Fatalf("activity after hydration = %q", stored.Activity())
	}

	// The same line as an older writer left it: no title or kind fields.
	path := filepath.Join(r.convDir("c1"), activeFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	without := strings.ReplaceAll(string(raw), `"title":"Read file",`, "")
	if without == string(raw) {
		t.Fatalf("the stored line carries no title to strip:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(without), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Load(t.Context(), "c1")
	if err != nil {
		t.Fatalf("a line without a title must still decode: %v", err)
	}
	stored = got.Messages()[0].ToolCalls()[0]
	if stored.Name() != "read" || stored.Title() != "" {
		t.Fatalf("older line decoded as name %q title %q", stored.Name(), stored.Title())
	}
	// With no title the name "read" is a generic label, so the call's salient
	// argument carries the description — with the verb the name stands for.
	if stored.Activity() != "Read /x/y.go" {
		t.Fatalf("activity from an older line = %q", stored.Activity())
	}
}

// The ACP kind rides the record the same way the title does, and is what lets
// a delegated read_file project like the API tool of that name.
func TestToolCallKindRoundTrip(t *testing.T) {
	repo := newRepo(t)
	if err := repo.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, err := entity.NewToolCall("call-1", "read_file", `{"path":"/x/y.go"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	tc.SetTitle("Read file")
	tc.SetKind("read")
	m.AddToolCall(tc)
	if _, err := repo.AppendMessage(t.Context(), "c1", m); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Messages()[0].ToolCalls()[0]
	if stored.Name() != "read_file" || stored.Title() != "Read file" || stored.Kind() != "read" {
		t.Fatalf("stored call = name %q title %q kind %q", stored.Name(), stored.Title(), stored.Kind())
	}
	if stored.Activity() != "Read /x/y.go" {
		t.Fatalf("activity after hydration = %q", stored.Activity())
	}
}
