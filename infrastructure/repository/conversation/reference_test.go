package repoconversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A browser_tab reference's send-time resolution — url and live — is part
// of the stored record; every other kind keeps the old shape with neither
// key on disk.
func TestBrowserTabReferenceRoundTrip(t *testing.T) {
	repo := newRepo(t)
	if err := repo.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}

	tabText := "summarize this tab"
	tab, err := valueobject.NewReference("browser_tab", "t2", "this tab", "https://client.example", 10, 18)
	if err != nil {
		t.Fatal(err)
	}
	tab = tab.WithBrowserTab("https://server.example", true)
	msg, err := entity.NewUserMessage(valueobject.UserInput{Text: tabText, References: []valueobject.Reference{tab}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "c1", msg); err != nil {
		t.Fatal(err)
	}

	fileText := "open /a.go now"
	file, err := valueobject.NewReference("file", "/w/a.go", "/a.go", "", 5, 10)
	if err != nil {
		t.Fatal(err)
	}
	fmsg, err := entity.NewUserMessage(valueobject.UserInput{Text: fileText, References: []valueobject.Reference{file}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "c1", fmsg); err != nil {
		t.Fatal(err)
	}

	// The stored lines carry url/live only where the resolution wrote them.
	seg, err := os.ReadFile(filepath.Join(repo.(*ConversationRepository).convDir("c1"), activeFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(seg)), "\n")
	if len(lines) != 2 {
		t.Fatalf("segment lines = %d, want 2", len(lines))
	}
	var tabRec, fileRec struct {
		Data struct {
			References []map[string]any `json:"references"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &tabRec); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &fileRec); err != nil {
		t.Fatal(err)
	}
	if got := tabRec.Data.References[0]; got["url"] != "https://server.example" || got["live"] != true {
		t.Fatalf("stored tab reference = %v", got)
	}
	if got := fileRec.Data.References[0]; got["kind"] != "file" {
		t.Fatalf("stored file reference = %v", got)
	}
	if _, ok := fileRec.Data.References[0]["url"]; ok {
		t.Fatal("file reference carries a url key")
	}
	if _, ok := fileRec.Data.References[0]["live"]; ok {
		t.Fatal("file reference carries a live key")
	}

	conv, err := repo.Load(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 {
		t.Fatalf("messages = %d", len(msgs))
	}
	gotTab := msgs[0].References()[0]
	if gotTab.Kind() != enum.ReferenceBrowserTab || gotTab.ID() != "t2" || gotTab.URL() != "https://server.example" || !gotTab.Live() {
		t.Fatalf("loaded tab reference = %+v", gotTab)
	}
	gotFile := msgs[1].References()[0]
	if gotFile.Kind() != enum.ReferenceFile || gotFile.URL() != "" || gotFile.Live() {
		t.Fatalf("loaded file reference = %+v", gotFile)
	}
}
