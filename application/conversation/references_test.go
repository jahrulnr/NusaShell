package appconversation

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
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

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "room-tabs"}, "", nil)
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

	items, _, err = app.ReferenceCandidates(t.Context(), Place{ConversationID: "room-none"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == enum.ReferenceBrowserTab.String() {
			t.Fatalf("sessionless room listed a tab: %+v", it)
		}
	}
}

// A thread not started yet has no conversation id: the browser it opened
// before that thread exists is Place.BrowserID, and a room's own id wins.
func TestReferenceCandidatesListsDraftBrowserTabs(t *testing.T) {
	app, _ := fixture(t, okHandler)
	for _, id := range []string{"c_1", "c_draft"} {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
	}
	app.UseBrowser(&fakeBrowserTabs{tabs: map[string][]dservice.BrowserTab{
		"c_draft": {{ID: "d1", URL: "https://draft.example", Title: "Draft tab", Active: true}},
		"c_1":     {{ID: "r1", URL: "https://room.example", Title: "Room tab"}},
	}})
	tabIDs := func(p Place) []string {
		t.Helper()
		items, _, err := app.ReferenceCandidates(t.Context(), p, "", []string{enum.ReferenceBrowserTab.String()})
		if err != nil {
			t.Fatalf("ReferenceCandidates(%+v): %v", p, err)
		}
		var ids []string
		for _, it := range items {
			if it.Kind == enum.ReferenceBrowserTab.String() {
				ids = append(ids, it.ID)
			}
		}
		return ids
	}
	// The draft's browser id lists the tabs it has open.
	if got := tabIDs(Place{BrowserID: "c_draft"}); !slices.Equal(got, []string{"d1"}) {
		t.Fatalf("draft tabs = %v, want [d1]", got)
	}
	// A room's own id wins over the browser id beside it.
	if got := tabIDs(Place{ConversationID: "c_1", BrowserID: "c_draft"}); !slices.Equal(got, []string{"r1"}) {
		t.Fatalf("room tabs = %v, want [r1]", got)
	}
	// A browser id with no session lists nothing and is not an error.
	if got := tabIDs(Place{BrowserID: "c_no_session"}); len(got) != 0 {
		t.Fatalf("sessionless browser listed %v", got)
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
	app.UseReferenceSources(nil, func(context.Context) []string { return []string{"browser", "docs"} }, nil, nil, nil)

	items, truncated, err := app.ReferenceCandidates(t.Context(), Place{}, "main", nil)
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
	items, _, _ = app.ReferenceCandidates(t.Context(), Place{}, "doc", nil)
	if len(items) != 1 || items[0].Kind != "mcp" || items[0].ID != "docs" {
		t.Fatalf("mcp candidates = %+v", items)
	}
	if _, _, err := app.ReferenceCandidates(t.Context(), Place{Workspace: "relative"}, "", nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("relative workspace err = %v", err)
	}
}

// A workspace the walk cannot finish inside its budget answers what it
// visited and reports truncated — not an error, and not a stall.
func TestReferenceCandidatesWalkBudgetTruncates(t *testing.T) {
	old := referenceWalkBudget
	referenceWalkBudget = time.Nanosecond
	t.Cleanup(func() { referenceWalkBudget = old })

	root := t.TempDir()
	for _, name := range []string{"one.txt", "two.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app, _ := fixture(t, okHandler)
	app.deps.Environments[enum.EnvironmentLocal] = appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: root}

	_, truncated, err := app.ReferenceCandidates(t.Context(), Place{}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true")
	}
}

// spentWorkspace's Entries answers only once its context ends, then reports
// success — the shape a walk that finishes as the budget expires leaves.
type spentWorkspace struct {
	drepo.Workspace
}

func (spentWorkspace) Entries(ctx context.Context, _ string, _ func(rel string, isDir bool) error) error {
	<-ctx.Done()
	return nil
}

// A spent budget on a root whose walk still answered must not drop the
// roots queued behind it silently: they went unwalked, so the answer is
// truncated.
func TestReferenceCandidatesWalkBudgetFlagsUnwalkedRoots(t *testing.T) {
	old := referenceWalkBudget
	referenceWalkBudget = time.Nanosecond
	t.Cleanup(func() { referenceWalkBudget = old })

	app, _ := fixture(t, okHandler)
	app.deps.Environments[enum.EnvironmentLocal] = appjob.EnvironmentBundle{
		WorkspaceStore: spentWorkspace{Workspace: repoworkspace.NewLocal()},
		DefaultRoot:    "/w",
	}
	app.deps.Projects = referenceProjectFolders{referenceProjects: referenceProjects{}, folders: map[string][]string{
		"p_two": {"/w/one", "/w/two"},
	}}

	_, truncated, err := app.ReferenceCandidates(t.Context(), Place{ProjectID: "p_two"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true — the second root went unwalked")
	}
}

// referenceStores opens the application database the memory and
// automation candidates read from.
func referenceStores(t *testing.T) (*repomemory.Repository, *repoautomation.Repository) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return repomemory.New(db), repoautomation.New(db)
}

// referenceProjects answers project memory gates for candidate filtering;
// a missing entry keeps both gates on, matching a project written before
// this state existed.
type referenceProjects map[string][2]bool

var _ drepo.Project = referenceProjects{}

func (r referenceProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	p, err := aggregate.NewProject(id, id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		return nil, err
	}
	if gates, ok := r[id]; ok {
		p.SetMemoryGlobalEnabled(gates[0])
		p.SetMemoryProjectEnabled(gates[1])
	}
	return p, nil
}

// referenceProjectFolders is referenceProjects with real roots for tests
// that exercise file/folder candidates.
type referenceProjectFolders struct {
	referenceProjects
	folders map[string][]string
}

func (r referenceProjectFolders) Get(ctx context.Context, id string) (*aggregate.Project, error) {
	p, err := r.referenceProjects.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if folders, ok := r.folders[id]; ok {
		if err := p.SetFolders(folders); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (r referenceProjects) Create(context.Context, *aggregate.Project) error { return nil }
func (r referenceProjects) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (r referenceProjects) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (r referenceProjects) Delete(context.Context, string) error              { return nil }

func saveReferenceMemory(t *testing.T, repo *repomemory.Repository, scope valueobject.MemoryScope, name, desc string, now time.Time) *aggregate.Memory {
	t.Helper()
	m, err := aggregate.NewMemory("", scope, valueobject.LocalMemoryMachine(), enum.MemoryTypeProject, name, desc, "body of "+name, enum.MemorySourceOwner, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func saveReferenceAutomation(t *testing.T, repo *repoautomation.Repository, name string, now time.Time) *aggregate.Automation {
	t.Helper()
	a, err := aggregate.NewAutomation("", name, "do the thing", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A room in a project sees the memories of its room, project, and global
// scopes — live ones only — and the automations whose name holds the
// query; another project's memory and a non-matching automation stay out.
func TestReferenceCandidatesListsMemoryAndAutomation(t *testing.T) {
	app, _ := fixture(t, okHandler)
	memories, automations := referenceStores(t)

	conv, err := aggregate.NewConversation("mem-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_x"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	projectScope, err := valueobject.ProjectMemoryScope("p_x")
	if err != nil {
		t.Fatal(err)
	}
	otherScope, err := valueobject.ProjectMemoryScope("p_other")
	if err != nil {
		t.Fatal(err)
	}
	roomScope, err := valueobject.RoomMemoryScope("mem-room")
	if err != nil {
		t.Fatal(err)
	}
	inProject := saveReferenceMemory(t, memories, projectScope, "deploy-notes", "the deploy runbook", now)
	saveReferenceMemory(t, memories, otherScope, "deploy-foreign", "another project's deploy notes", now)
	global := saveReferenceMemory(t, memories, valueobject.GlobalMemoryScope(), "deploy-global", "owner-wide deploy note", now)
	room := saveReferenceMemory(t, memories, roomScope, "deploy-room", "this thread's deploy note", now)
	archived := saveReferenceMemory(t, memories, projectScope, "deploy-old", "forgotten deploy note", now)
	if err := archived.Archive("superseded", now); err != nil {
		t.Fatal(err)
	}
	if err := memories.Save(t.Context(), archived); err != nil {
		t.Fatal(err)
	}
	// What is known about an SSH machine is no use to a thread on this one.
	remote, err := valueobject.SSHMemoryMachine("st_a")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := aggregate.NewMemory("", projectScope, remote, enum.MemoryTypeProject, "deploy-remote", "deploys on the build box", "b", enum.MemorySourceOwner, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := memories.Save(t.Context(), elsewhere); err != nil {
		t.Fatal(err)
	}
	deploy := saveReferenceAutomation(t, automations, "Deploy Bot", now)
	saveReferenceAutomation(t, automations, "Morning Sync", now)

	app.deps.Projects = referenceProjects{}
	app.UseReferenceSources(nil, nil, memories, automations, nil)
	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "mem-room"}, "deploy", []string{"memory", "automation"})
	if err != nil {
		t.Fatal(err)
	}
	memByID := map[string]ReferenceCandidate{}
	autoByID := map[string]ReferenceCandidate{}
	for _, it := range items {
		switch it.Kind {
		case enum.ReferenceMemory.String():
			memByID[it.ID] = it
		case enum.ReferenceAutomation.String():
			autoByID[it.ID] = it
		default:
			t.Fatalf("unexpected candidate kind %q: %+v", it.Kind, it)
		}
	}
	if len(items) != 4 {
		t.Fatalf("candidates = %+v", items)
	}
	wantMem := map[string]string{inProject.ID(): "the deploy runbook", global.ID(): "owner-wide deploy note", room.ID(): "this thread's deploy note"}
	if len(memByID) != len(wantMem) {
		t.Fatalf("memory candidates = %+v", memByID)
	}
	for id, desc := range wantMem {
		it, ok := memByID[id]
		if !ok || it.Detail != desc || !strings.HasPrefix(it.Name, "deploy-") {
			t.Fatalf("memory candidate %s = %+v, want detail %q", id, it, desc)
		}
	}
	if len(autoByID) != 1 {
		t.Fatalf("automation candidates = %+v", autoByID)
	}
	if it, ok := autoByID[deploy.ID()]; !ok || it.Name != "Deploy Bot" || it.Detail != "" {
		t.Fatalf("automation candidate = %+v", it)
	}
}

// Memory candidates follow the same project gates as the memory tools:
// a disabled global or project scope stops being selectable in that
// project's composer, while the thread's own scope always remains.
func TestReferenceCandidatesFilterDisabledProjectMemoryScopes(t *testing.T) {
	app, _ := fixture(t, okHandler)
	memories, automations := referenceStores(t)
	gates := referenceProjects{"p_gated": {false, false}}
	app.deps.Projects = gates

	conv, err := aggregate.NewConversation("gated-mem-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_gated"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	projectScope, _ := valueobject.ProjectMemoryScope("p_gated")
	roomScope, _ := valueobject.RoomMemoryScope("gated-mem-room")
	project := saveReferenceMemory(t, memories, projectScope, "gate-project", "project note", now)
	global := saveReferenceMemory(t, memories, valueobject.GlobalMemoryScope(), "gate-global", "global note", now)
	room := saveReferenceMemory(t, memories, roomScope, "gate-room", "room note", now)
	automation := saveReferenceAutomation(t, automations, "gate auto", now)
	app.UseReferenceSources(nil, nil, memories, automations, nil)

	memoryIDs := func() map[string]bool {
		t.Helper()
		items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "gated-mem-room"}, "gate-", []string{"memory"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, it := range items {
			out[it.ID] = true
		}
		return out
	}
	got := memoryIDs()
	if len(got) != 1 || !got[room.ID()] {
		t.Fatalf("both gates off candidates = %+v, want only room memory %s", got, room.ID())
	}
	gates["p_gated"] = [2]bool{true, false}
	got = memoryIDs()
	if len(got) != 2 || !got[room.ID()] || !got[global.ID()] || got[project.ID()] {
		t.Fatalf("global on/project off candidates = %+v", got)
	}
	gates["p_gated"] = [2]bool{false, true}
	got = memoryIDs()
	if len(got) != 2 || !got[room.ID()] || !got[project.ID()] || got[global.ID()] {
		t.Fatalf("global off/project on candidates = %+v", got)
	}

	// A draft in the project has no room scope of its own. With both gates
	// off there is no visible memory scope at all — not an unfiltered read.
	draftIDs := func() map[string]bool {
		t.Helper()
		items, _, err := app.ReferenceCandidates(t.Context(), Place{ProjectID: "p_gated"}, "gate-", []string{"memory"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, it := range items {
			out[it.ID] = true
		}
		return out
	}
	gates["p_gated"] = [2]bool{false, false}
	if got := draftIDs(); len(got) != 0 {
		t.Fatalf("draft with both gates off leaked memory candidates = %+v", got)
	}
	mixed, _, err := app.ReferenceCandidates(t.Context(), Place{ProjectID: "p_gated"}, "gate", []string{"memory", "automation"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mixed) != 1 || mixed[0].ID != automation.ID() || mixed[0].Kind != enum.ReferenceAutomation.String() {
		t.Fatalf("gated memory stopped other draft candidate kinds: %+v, want automation %s", mixed, automation.ID())
	}
	gates["p_gated"] = [2]bool{true, false}
	if got := draftIDs(); len(got) != 1 || !got[global.ID()] {
		t.Fatalf("draft global on/project off candidates = %+v", got)
	}
	gates["p_gated"] = [2]bool{false, true}
	if got := draftIDs(); len(got) != 1 || !got[project.ID()] {
		t.Fatalf("draft global off/project on candidates = %+v", got)
	}
}

// The per-kind cap holds for memories: 30 matches come back as 25 and
// the answer says more were left out.
func TestReferenceCandidatesCapsMemoryKind(t *testing.T) {
	app, _ := fixture(t, okHandler)
	memories, automations := referenceStores(t)

	conv, err := aggregate.NewConversation("bulk-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_bulk"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	scope, err := valueobject.ProjectMemoryScope("p_bulk")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := range 30 {
		saveReferenceMemory(t, memories, scope, fmt.Sprintf("bulk-mem-%02d", i), "bulk note", now)
	}

	app.deps.Projects = referenceProjects{}
	app.UseReferenceSources(nil, nil, memories, automations, nil)
	items, truncated, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "bulk-room"}, "bulk", []string{"memory"})
	if err != nil {
		t.Fatal(err)
	}
	var mems int
	for _, it := range items {
		if it.Kind == enum.ReferenceMemory.String() {
			mems++
		}
	}
	if mems != referencesPerKind {
		t.Fatalf("memory candidates = %d, want %d", mems, referencesPerKind)
	}
	if !truncated {
		t.Fatal("30 matching memories must report truncation")
	}
}

// fakeTicketSource answers Tickets from a fixed page and counts calls —
// limit/total mirror the board read contract.
type fakeTicketSource struct {
	tickets []aggregate.Ticket
	total   int
	calls   int
}

func (f *fakeTicketSource) Tickets(_ context.Context, _, _ string, limit int) ([]aggregate.Ticket, int, error) {
	f.calls++
	total := f.total
	if total == 0 {
		total = len(f.tickets)
	}
	if limit > 0 && len(f.tickets) > limit {
		return f.tickets[:limit], total, nil
	}
	return f.tickets, total, nil
}

// referenceTicket builds a ticket the way the board store hands it back:
// number assigned, live unless archived afterwards.
func referenceTicket(t *testing.T, projectID string, number int, title string) aggregate.Ticket {
	t.Helper()
	tk, err := aggregate.NewTicket("", projectID, title, "", enum.TicketKindTask, enum.TicketPriorityMedium, valueobject.OwnerActor(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tk.SetNumber(number)
	return *tk
}

func referenceTicketRoom(t *testing.T, app *ConversationApp, convID, projectID string) {
	t.Helper()
	if app.deps.Projects == nil {
		app.deps.Projects = referenceProjects{}
	}
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject(projectID); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

// Candidates come out in the owner-confirmed kind order — command, skill,
// mcp, browser tab, memory, automation, folder, file, ticket — with the
// name rule deciding inside each kind. This fixture produces every kind
// but command, skill, and browser_tab.
func TestReferenceCandidatesOrdersByKindRank(t *testing.T) {
	app, _ := fixture(t, okHandler)
	root := t.TempDir()
	for name, data := range map[string]string{
		"zeta.txt":     "z",
		"alpha.txt":    "a",
		"folder/b.txt": "b",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app.deps.Environments[enum.EnvironmentLocal] = appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: root}
	referenceTicketRoom(t, app, "rank-room", "p_rank")
	memories, automations := referenceStores(t)
	scope, err := valueobject.ProjectMemoryScope("p_rank")
	if err != nil {
		t.Fatal(err)
	}
	saveReferenceMemory(t, memories, scope, "rank-mem", "rank memory", time.Now())
	saveReferenceAutomation(t, automations, "Rank Auto", time.Now())
	tickets := &fakeTicketSource{tickets: []aggregate.Ticket{
		referenceTicket(t, "p_rank", 7, "Rank Ticket"),
	}}
	app.deps.Projects = referenceProjectFolders{referenceProjects: referenceProjects{}, folders: map[string][]string{"p_rank": {root}}}
	app.UseReferenceSources(nil, func(context.Context) []string { return []string{"rank-mcp"} }, memories, automations, tickets)

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "rank-room"}, "", []string{
		"skill", "mcp", "browser_tab", "memory", "automation", "folder", "file", "ticket",
	})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, it := range items {
		if len(kinds) == 0 || kinds[len(kinds)-1] != it.Kind {
			kinds = append(kinds, it.Kind)
		}
	}
	want := []string{"mcp", "memory", "automation", "folder", "file", "ticket"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("kind order = %v, want %v", kinds, want)
	}
	// Inside the file kind the name rule still orders: alpha before zeta.
	var files []string
	for _, it := range items {
		if it.Kind == enum.ReferenceFile.String() {
			files = append(files, it.Name)
		}
	}
	if !slices.Equal(files, []string{"alpha.txt", "b.txt", "zeta.txt"}) {
		t.Fatalf("file order = %v", files)
	}
}

func TestReferenceCandidatesProjectStoreUnavailable(t *testing.T) {
	app, _ := fixture(t, okHandler)
	conv, err := aggregate.NewConversation("no-project-store")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_missing_store"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	app.deps.Projects = nil

	_, _, err = app.ReferenceCandidates(t.Context(), Place{ConversationID: conv.ID()}, "", []string{"memory"})
	if err == nil || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("project-store-missing references err = %v, want 503", err)
	}
}

// kinds omitted is the default set — every kind but ticket — so the "/" and
// "@" callers see exactly the candidates they saw before tickets existed,
// and the ticket source is never even queried.
func TestReferenceCandidatesDefaultOmitsTickets(t *testing.T) {
	app, _ := fixture(t, okHandler)
	root := t.TempDir()
	app.deps.Environments[enum.EnvironmentLocal] = appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: root}
	referenceTicketRoom(t, app, "default-room", "p_default")
	app.deps.Projects = referenceProjectFolders{referenceProjects: referenceProjects{}, folders: map[string][]string{"p_default": {root}}}
	tickets := &fakeTicketSource{tickets: []aggregate.Ticket{
		referenceTicket(t, "p_default", 3, "Default Ticket"),
	}}
	app.UseReferenceSources(nil, func(context.Context) []string { return []string{"only-mcp"} }, nil, nil, tickets)

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "default-room"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == enum.ReferenceTicket.String() {
			t.Fatalf("default kinds leaked a ticket candidate: %+v", it)
		}
	}
	if tickets.calls != 0 {
		t.Fatalf("ticket source queried %d times under the default kinds", tickets.calls)
	}
}

// kinds=ticket asks for exactly the board's tickets: the title is the
// name, the "#N" ref the detail, and nothing else is listed.
func TestReferenceCandidatesTicketKind(t *testing.T) {
	app, _ := fixture(t, okHandler)
	referenceTicketRoom(t, app, "tk-room", "p_tk")
	tickets := &fakeTicketSource{tickets: []aggregate.Ticket{
		referenceTicket(t, "p_tk", 12, "Fix the login bug"),
		referenceTicket(t, "p_tk", 5, "Write launch notes"),
	}}
	app.UseReferenceSources(nil, nil, nil, nil, tickets)

	items, truncated, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "tk-room"}, "", []string{"ticket"})
	if err != nil || truncated {
		t.Fatalf("search: %v truncated=%v", err, truncated)
	}
	if len(items) != 2 {
		t.Fatalf("candidates = %+v", items)
	}
	for _, it := range items {
		if it.Kind != enum.ReferenceTicket.String() {
			t.Fatalf("non-ticket candidate under kinds=ticket: %+v", it)
		}
	}
	if items[0].Name != "Fix the login bug" || items[0].Detail != "#12" || items[0].ID == "" {
		t.Fatalf("ticket candidate = %+v", items[0])
	}
	if tickets.calls != 1 {
		t.Fatalf("ticket source calls = %d", tickets.calls)
	}
}

// A query that is exactly a ticket number leads the ticket kind even when
// another ticket's name sorts first — "#120" contains "12", so both
// candidates match and only the rank rule separates them.
func TestReferenceCandidatesTicketNumberLeads(t *testing.T) {
	app, _ := fixture(t, okHandler)
	referenceTicketRoom(t, app, "num-room", "p_num")
	tickets := &fakeTicketSource{tickets: []aggregate.Ticket{
		referenceTicket(t, "p_num", 120, "Alpha task"),
		referenceTicket(t, "p_num", 12, "Zebra task"),
	}}
	app.UseReferenceSources(nil, nil, nil, nil, tickets)

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "num-room"}, "12", []string{"ticket"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("candidates = %+v", items)
	}
	if items[0].Detail != "#12" {
		t.Fatalf("number query did not lead with #12: %+v", items)
	}
}

// Archived tickets never become candidates — the source may hand them
// over (a ref query ignores the live filter), the app drops them.
func TestReferenceCandidatesHidesArchivedTickets(t *testing.T) {
	app, _ := fixture(t, okHandler)
	referenceTicketRoom(t, app, "arch-room", "p_arch")
	archived := referenceTicket(t, "p_arch", 2, "Archived ticket")
	if _, ok := archived.Archive(valueobject.OwnerActor(), time.Now()); !ok {
		t.Fatal("archive failed")
	}
	tickets := &fakeTicketSource{tickets: []aggregate.Ticket{
		referenceTicket(t, "p_arch", 1, "Live ticket"),
		archived,
	}}
	app.UseReferenceSources(nil, nil, nil, nil, tickets)

	items, _, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "arch-room"}, "", []string{"ticket"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Detail != "#1" {
		t.Fatalf("candidates = %+v, want only #1", items)
	}
}

// The per-kind cap and the truncated flag hold for tickets: more matches
// than the cap come back capped, and a source that reports more matches
// than it returned flags truncation too.
func TestReferenceCandidatesCapsTicketKind(t *testing.T) {
	app, _ := fixture(t, okHandler)
	referenceTicketRoom(t, app, "cap-room", "p_cap")
	var page []aggregate.Ticket
	for i := 1; i <= 30; i++ {
		page = append(page, referenceTicket(t, "p_cap", i, fmt.Sprintf("Cap ticket %02d", i)))
	}
	tickets := &fakeTicketSource{tickets: page, total: 40}
	app.UseReferenceSources(nil, nil, nil, nil, tickets)

	items, truncated, err := app.ReferenceCandidates(t.Context(), Place{ConversationID: "cap-room"}, "", []string{"ticket"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != referencesPerKind {
		t.Fatalf("ticket candidates = %d, want %d", len(items), referencesPerKind)
	}
	if !truncated {
		t.Fatal("40 matching tickets must report truncation")
	}
}

// An unknown kinds name is a 400 — including names that are reference
// kinds but not candidate kinds the server emits.
func TestReferenceCandidatesRejectsUnknownKinds(t *testing.T) {
	app, _ := fixture(t, okHandler)
	for _, kinds := range [][]string{{"bogus"}, {"ticket", "nope"}, {"command"}, {"conversation"}} {
		if _, _, err := app.ReferenceCandidates(t.Context(), Place{}, "", kinds); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("kinds=%v err=%v, want 400", kinds, err)
		}
	}
}
