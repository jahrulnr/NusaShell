package appconversation

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// A selection rides the user message into history, and the model reads
// what it means after the text.
func TestSendKeepsReferences(t *testing.T) {
	var mu sync.Mutex
	var body string
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(raw)
		mu.Unlock()
		okHandler(w, r)
	})
	text := "look at /main.go now"
	ref, err := valueobject.NewReference("file", "/work/main.go", "/main.go", "", 8, 16)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "ref-room", "gw1", "m1", text, nil, appjob.SendOptions{References: []valueobject.Reference{ref}}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "ref-room")
	if err != nil {
		t.Fatal(err)
	}
	got := conv.Messages()[0].References()
	if len(got) != 1 || got[0].ID() != "/work/main.go" || got[0].Kind() != enum.ReferenceFile {
		t.Fatalf("stored references = %+v", got)
	}
	if conv.Messages()[0].Content() != text {
		t.Fatalf("stored text = %q", conv.Messages()[0].Content())
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(body, "Selected references:") || !strings.Contains(body, "/work/main.go") {
		t.Fatalf("model request does not explain the selection: %s", body)
	}
}

func TestSendRejectsMisplacedReferences(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ref, _ := valueobject.NewReference("file", "/work/main.go", "/main.go", "", 0, 8)
	_, err := app.Send(t.Context(), "", "gw1", "m1", "look at /main.go", nil, appjob.SendOptions{References: []valueobject.Reference{ref}}, nil)
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("err = %v, want 400", err)
	}
}

// fakeBrowserTabs answers Tabs from a per-room list and counts SelectTab
// calls — resolution must never move the active tab.
type fakeBrowserTabs struct {
	dservice.Browser
	tabs    map[string][]dservice.BrowserTab
	selects int
}

func (f *fakeBrowserTabs) Tabs(convID string) []dservice.BrowserTab { return f.tabs[convID] }

func (f *fakeBrowserTabs) SelectTab(string, string) (dservice.BrowserSession, error) {
	f.selects++
	return nil, nil
}

var twoTabs = []dservice.BrowserTab{
	{ID: "t1", URL: "https://one.example", Title: "One", Active: true},
	{ID: "t2", URL: "https://server.example", Title: "Two"},
}

// At send a browser_tab reference resolves against the room's tabs: a
// live tab stores the server's URL and marks live even when the client
// sent another; a missing tab keeps the client's URL, closed; no browser
// at all behaves the same. The send is never refused and SelectTab is
// never called.
func TestSendResolvesBrowserTabReferences(t *testing.T) {
	app, _ := fixture(t, okHandler)
	fake := &fakeBrowserTabs{tabs: map[string][]dservice.BrowserTab{
		"tab-live": twoTabs,
		"tab-gone": twoTabs,
	}}
	app.UseBrowser(fake)

	text := "summarize this tab"
	cases := []struct {
		conv   string
		tabID  string
		client string
		want   string
		live   bool
	}{
		{"tab-live", "t2", "https://client.example", "https://server.example", true},
		{"tab-gone", "t9", "https://client.example", "https://client.example", false},
		{"tab-none", "t2", "", "", false},
	}
	for _, tc := range cases {
		ref, err := valueobject.NewReference("browser_tab", tc.tabID, "this tab", tc.client, 10, 18)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.Send(t.Context(), tc.conv, "gw1", "m1", text, nil, appjob.SendOptions{References: []valueobject.Reference{ref}}, nil); err != nil {
			t.Fatalf("%s: send refused: %v", tc.conv, err)
		}
		conv, err := app.deps.Convs.Load(t.Context(), tc.conv)
		if err != nil {
			t.Fatal(err)
		}
		got := conv.Messages()[0].References()
		if len(got) != 1 {
			t.Fatalf("%s: stored references = %+v", tc.conv, got)
		}
		if got[0].ID() != tc.tabID || got[0].URL() != tc.want || got[0].Live() != tc.live {
			t.Fatalf("%s: resolved reference id=%q url=%q live=%v, want id=%q url=%q live=%v",
				tc.conv, got[0].ID(), got[0].URL(), got[0].Live(), tc.tabID, tc.want, tc.live)
		}
	}
	if fake.selects != 0 {
		t.Fatalf("SelectTab called %d times", fake.selects)
	}
}

// A conversation whose browser has open tabs lists them as browser_tab
// candidates; one without a session lists none.
func TestReferenceCandidatesListsBrowserTabs(t *testing.T) {
	app, _ := fixture(t, okHandler)
	for _, id := range []string{"room-tabs", "room-none"} {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
	}
	app.UseBrowser(&fakeBrowserTabs{tabs: map[string][]dservice.BrowserTab{
		"room-tabs": {
			{ID: "t1", URL: "https://one.example", Title: "One", Active: true},
			{ID: "", URL: "https://no-id.example", Title: "NoID"},
			{ID: "t2", URL: "https://two.example", Title: "Two"},
		},
	}})

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "room-tabs"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var tabs []ReferenceCandidate
	for _, it := range items {
		if it.Kind == enum.ReferenceBrowserTab.String() {
			tabs = append(tabs, it)
		}
	}
	if len(tabs) != 2 || tabs[0].ID != "t1" || tabs[0].Name != "One" || tabs[0].Detail != "https://one.example" ||
		tabs[1].ID != "t2" || tabs[1].Name != "Two" || tabs[1].Detail != "https://two.example" {
		t.Fatalf("browser_tab candidates = %+v", tabs)
	}

	items, _, err = app.ReferenceCandidates(t.Context(), Place{ConversationID: "room-none"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == enum.ReferenceBrowserTab.String() {
			t.Fatalf("sessionless room listed a tab: %+v", it)
		}
	}
}

func TestReferenceCandidates(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	for name, data := range map[string]string{
		"main.go":          "package main",
		"internal/main.md": "notes",
		"build/main.bin":   "ignored",
		".gitignore":       "build/\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	app, _ := fixture(t, okHandler)
	app.deps.Environments[enum.EnvironmentLocal] = appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: root}
	app.UseReferenceSources(nil, func(context.Context) []string { return []string{"browser", "docs"} })

	items, truncated, err := app.ReferenceCandidates(t.Context(), Place{}, "main")
	if err != nil || truncated {
		t.Fatalf("search: %v truncated=%v", err, truncated)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Kind+":"+it.Detail)
	}
	want := "file:main.go,file:internal/main.md"
	if strings.Join(got, ",") != want {
		t.Fatalf("candidates = %v, want %s (git-ignored build/ left out)", got, want)
	}
	items, _, _ = app.ReferenceCandidates(t.Context(), Place{}, "doc")
	if len(items) != 1 || items[0].Kind != "mcp" || items[0].ID != "docs" {
		t.Fatalf("mcp candidates = %+v", items)
	}
	if _, _, err := app.ReferenceCandidates(t.Context(), Place{Workspace: "relative"}, ""); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("relative workspace err = %v", err)
	}
}
