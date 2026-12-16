package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

func ownerTool(t *testing.T, learned func(context.Context) (string, string, error)) dservice.Tool {
	t.Helper()
	store := repoprofile.New(t.TempDir())
	if err := store.Write(t.Context(), valueobject.OwnerUserFile, "I am Jahrul."); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), valueobject.OwnerSoulFile, "Be brief."); err != nil {
		t.Fatal(err)
	}
	tool, err := NewTool(store, func() string { return "Asia/Jakarta" }, learned)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func execute(t *testing.T, tool dservice.Tool) string {
	t.Helper()
	res, err := tool.Execute(t.Context(), entity.ToolCall{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text
}

// The learned about block follows the owner record verbatim; the style
// block is not the record's business.
func TestExecuteAppendsLearnedAboutAfterRecord(t *testing.T) {
	tool := ownerTool(t, func(context.Context) (string, string, error) {
		return "## Learned about the owner\n\nTaken from the owner's own messages.\n\n- likes concise answers", "## Learned style\n\n- answer in Indonesian", nil
	})
	text := execute(t, tool)
	record := strings.Index(text, "Be brief.")
	about := strings.Index(text, "## Learned about the owner")
	if record < 0 || about < record {
		t.Fatalf("about block does not follow the record:\n%s", text)
	}
	if strings.Contains(text, "## Learned style") {
		t.Fatalf("the style block leaked into the owner record:\n%s", text)
	}
	if !strings.Contains(text, "- likes concise answers") {
		t.Fatalf("about lines missing:\n%s", text)
	}
}

func TestExecuteWithoutLearnedSendsRecordAlone(t *testing.T) {
	tool := ownerTool(t, nil)
	text := execute(t, tool)
	if strings.Contains(text, "## Learned") || !strings.Contains(text, "Be brief.") {
		t.Fatalf("record = %q; want the profile alone", text)
	}
	tool = ownerTool(t, func(context.Context) (string, string, error) { return "", "", nil })
	if text := execute(t, tool); strings.Contains(text, "## Learned") {
		t.Fatalf("empty blocks still rendered:\n%s", text)
	}
}

func TestExecuteLearnedErrorPropagates(t *testing.T) {
	boom := errors.New("db gone")
	tool := ownerTool(t, func(context.Context) (string, string, error) { return "", "", boom })
	if _, err := tool.Execute(t.Context(), entity.ToolCall{}, nil); !errors.Is(err, boom) {
		t.Fatalf("execute = %v; want the learned read's error", err)
	}
}
