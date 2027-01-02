package appgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

const folder = "/w/repo"

// fakeGit is the host's git as a test scripts it. Each answer is set by the
// test, and every call is recorded in order. The mutex guards the recorded
// calls and the read counters: joined Message requests still run their own
// repository reads concurrently.
type fakeGit struct {
	mu    sync.Mutex
	calls []string

	located   map[string]dservice.GitRepo
	locateErr map[string]error

	discovered  map[string]dservice.GitDiscovery
	discoverErr map[string]error

	// statuses answers Status in order; the last one repeats.
	statuses   []dservice.GitStatus
	statusErr  error
	statusRead int

	// mutErr answers Stage, Unstage, Restore, and Delete.
	mutErr error

	stagedOut   string
	stagedCut   bool
	stagedErr   error
	stagedLimit int

	statsOut []dservice.GitStat
	statsErr error

	commitsOut []dservice.GitCommitText
	commitsErr error

	contents      map[dservice.GitRevision]dservice.GitFile
	contentErr    error
	contentLimits []int

	commitOut dservice.GitCommit
	commitErr error

	netOut string
	netErr error
}

func (f *fakeGit) record(name string, args ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(append([]string{name}, args...), " "))
}

func (f *fakeGit) Discover(_ context.Context, root string) (dservice.GitDiscovery, error) {
	f.record("Discover", root)
	if err := f.discoverErr[root]; err != nil {
		return dservice.GitDiscovery{}, err
	}
	return f.discovered[root], nil
}

func (f *fakeGit) Locate(_ context.Context, dir string) (dservice.GitRepo, error) {
	f.record("Locate", dir)
	if err := f.locateErr[dir]; err != nil {
		return dservice.GitRepo{}, err
	}
	repo, ok := f.located[dir]
	if !ok {
		return dservice.GitRepo{}, &dservice.GitUnavailable{Reason: dservice.GitNotRepo}
	}
	return repo, nil
}

func (f *fakeGit) Status(_ context.Context, root string) (dservice.GitStatus, error) {
	f.record("Status", root)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return dservice.GitStatus{}, f.statusErr
	}
	if len(f.statuses) == 0 {
		return dservice.GitStatus{Root: root}, nil
	}
	i := min(f.statusRead, len(f.statuses)-1)
	f.statusRead++
	return f.statuses[i], nil
}

func (f *fakeGit) Stage(_ context.Context, root string, paths []string) error {
	f.record("Stage", append([]string{root}, paths...)...)
	return f.mutErr
}

func (f *fakeGit) StageAll(_ context.Context, root string) error {
	f.record("StageAll", root)
	return f.mutErr
}

func (f *fakeGit) Unstage(_ context.Context, root string, paths []string) error {
	f.record("Unstage", append([]string{root}, paths...)...)
	return f.mutErr
}

func (f *fakeGit) UnstageAll(_ context.Context, root string) error {
	f.record("UnstageAll", root)
	return f.mutErr
}

func (f *fakeGit) Restore(_ context.Context, root string, paths []string) error {
	f.record("Restore", append([]string{root}, paths...)...)
	return f.mutErr
}

func (f *fakeGit) Delete(_ context.Context, root string, paths []string) error {
	f.record("Delete", append([]string{root}, paths...)...)
	return f.mutErr
}

func (f *fakeGit) Content(_ context.Context, root, path string, rev dservice.GitRevision, limit int) (dservice.GitFile, error) {
	f.record("Content", root, path, string(rev))
	f.mu.Lock()
	f.contentLimits = append(f.contentLimits, limit)
	f.mu.Unlock()
	if f.contentErr != nil {
		return dservice.GitFile{}, f.contentErr
	}
	return f.contents[rev], nil
}

func (f *fakeGit) Staged(_ context.Context, root string, limit int) (string, bool, error) {
	f.record("Staged", root)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stagedLimit = limit
	return f.stagedOut, f.stagedCut, f.stagedErr
}

func (f *fakeGit) StagedStat(_ context.Context, root string) ([]dservice.GitStat, error) {
	f.record("StagedStat", root)
	return f.statsOut, f.statsErr
}

func (f *fakeGit) RecentCommits(_ context.Context, root string, n int) ([]dservice.GitCommitText, error) {
	f.record("RecentCommits", root)
	return f.commitsOut, f.commitsErr
}

func (f *fakeGit) Commit(_ context.Context, root, message string) (dservice.GitCommit, error) {
	f.record("Commit", root, message)
	return f.commitOut, f.commitErr
}

func (f *fakeGit) Pull(_ context.Context, root string) (string, error) {
	f.record("Pull", root)
	return f.netOut, f.netErr
}

func (f *fakeGit) Push(_ context.Context, root string) (string, error) {
	f.record("Push", root)
	return f.netOut, f.netErr
}

// fakePlaces answers the folders of the place.
type fakePlaces struct {
	roots []string
	err   error
	// container and projectID make the place a container's when set.
	container string
	projectID string
}

func (f *fakePlaces) OwnerPlace(context.Context, appconversation.Place) (appconversation.OwnerPlace, error) {
	return appconversation.OwnerPlace{Container: f.container, ProjectID: f.projectID, Folders: f.roots}, f.err
}

// fakeText is the utility model: one canned answer, and what it was asked.
// The recorded fields are mutex-guarded: joined Message requests still run
// their own pre-model reads, and differently keyed calls run Utility
// concurrently.
type fakeText struct {
	mu                           sync.Mutex
	answer, convID, system, user string
	err                          error
	calls                        int

	window, maxOutput int
	windowErr         error
	windowCalls       int

	// content is what the last Utility call declared: the projects, and
	// whether it declared at all.
	content  []string
	declared bool

	// utility, when set, answers instead of the canned fields. It runs on the
	// model call's own goroutine and may block on the test's channels.
	utility func(ctx context.Context, convID, system, user string) (string, error)
}

func (f *fakeText) RunText(ctx context.Context, call appconversation.TextCall) (appconversation.TextAnswer, error) {
	if call.Task != enum.TextTaskCommitMessage || call.Target != nil {
		return appconversation.TextAnswer{}, fmt.Errorf("git ran the %s task", call.Task)
	}
	convID, system, user := call.ConversationID, prompt.SystemPrompt(call.Task.Prompt(call.Variant)), call.User
	f.mu.Lock()
	f.calls++
	f.content, f.declared = dservice.ContentProjects(ctx), dservice.ContentDeclared(ctx)
	f.convID, f.system, f.user = convID, system, user
	f.mu.Unlock()
	if f.utility != nil {
		text, err := f.utility(ctx, convID, system, user)
		return appconversation.TextAnswer{Text: text}, err
	}
	return appconversation.TextAnswer{Text: f.answer}, f.err
}

func (f *fakeText) UtilityWindow(context.Context) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windowCalls++
	return f.window, f.maxOutput, f.windowErr
}

// fakeProjects is the project list.
type fakeProjects struct {
	list []aggregate.Project
	err  error
}

func (f *fakeProjects) List(context.Context) ([]aggregate.Project, error) {
	return f.list, f.err
}

// rig wires the use case over the fakes. The fakes stay reachable so a test
// can change an answer after New, which is also how settings reach the app.
type rig struct {
	app      *App
	git      *fakeGit
	places   *fakePlaces
	text     *fakeText
	projects *fakeProjects
}

func newRig(roots ...string) *rig {
	if len(roots) == 0 {
		roots = []string{folder}
	}
	g := &fakeGit{
		located:   map[string]dservice.GitRepo{},
		locateErr: map[string]error{},
		contents:  map[dservice.GitRevision]dservice.GitFile{},
	}
	for _, root := range roots {
		g.located[root] = dservice.GitRepo{Root: root}
	}
	places := &fakePlaces{roots: roots}
	txt := &fakeText{}
	projects := &fakeProjects{}
	return &rig{app: New(Options{Git: g, Places: places, Text: txt, Projects: projects}), git: g, places: places, text: txt, projects: projects}
}

var thread = appconversation.Place{ConversationID: "c_thread"}

type messageResult struct {
	got string
	err error
}

// messageAsync runs Message on its own goroutine; the buffered channel keeps
// the goroutine from leaking when a test stops reading early.
func messageAsync(a *App, ctx context.Context, p appconversation.Place, root string) chan messageResult {
	done := make(chan messageResult, 1)
	go func() {
		got, err := a.Message(ctx, p, root)
		done <- messageResult{got, err}
	}()
	return done
}

func status(changes ...dservice.GitChange) dservice.GitStatus {
	return dservice.GitStatus{Root: folder, Branch: "main", Changes: changes}
}

// wantAppError fails unless err is an AppError with the status, and whose
// detail contains the given words.
func wantAppError(t *testing.T, err error, status int, detail string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want status %d, got no error", status)
	}
	ae, ok := errors.AsType[apperror.IAppError](err)
	if !ok {
		t.Fatalf("want an AppError (status %d), got %T: %v", status, err, err)
	}
	if ae.StatusCode() != status {
		t.Fatalf("status = %d, want %d (detail %q)", ae.StatusCode(), status, ae.Error())
	}
	if !strings.Contains(ae.Error(), detail) {
		t.Fatalf("detail %q does not contain %q", ae.Error(), detail)
	}
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n got: %q\nwant: %q", got, want)
	}
}

// called reports whether one recorded call is a call to name. A prefix match
// would take Staged for Stage.
func called(call, name string) bool {
	verb, _, _ := strings.Cut(call, " ")
	return verb == name
}

func TestNestedRepoIsAuthorizedOnlyAsItsOwnRoot(t *testing.T) {
	ctx := context.Background()
	r := newRig("/w/ws")
	r.git.located["/w/ws/repo1"] = dservice.GitRepo{Root: "/w/ws/repo1"}
	r.git.located["/w/ws/plain/sub"] = dservice.GitRepo{Root: "/w/ws/plain"}
	r.git.statuses = []dservice.GitStatus{{Root: "/w/ws/repo1", Branch: "main"}}
	if _, err := r.app.Status(ctx, thread, "/w/ws/repo1"); err != nil {
		t.Fatalf("a nested repository root is refused: %v", err)
	}
	for _, root := range []string{"/w/ws/plain/sub", "/elsewhere/repo"} {
		if _, err := r.app.Status(ctx, thread, root); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("Status(%s) err = %v, want not a place folder", root, err)
		}
	}
}

func TestRepos(t *testing.T) {
	ctx := context.Background()

	t.Run("answers each folder in order with its repository", func(t *testing.T) {
		r := newRig("/w/a", "/w/b", "/w/c")
		r.git.locateErr["/w/b"] = &dservice.GitUnavailable{Reason: dservice.GitNotRepo, Detail: "fatal: not a git repository"}
		r.git.locateErr["/w/c"] = &dservice.GitUnavailable{Reason: dservice.GitMissingBinary, Detail: "executable file not found"}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		want := []RepoView{
			{Path: "/w/a", Available: true, RepoRoot: "/w/a"},
			{Path: "/w/b", Reason: dservice.GitNotRepo, Detail: "fatal: not a git repository"},
			{Path: "/w/c", Reason: dservice.GitMissingBinary, Detail: "executable file not found"},
		}
		if fmt.Sprint(got.Roots) != fmt.Sprint(want) {
			t.Fatalf("repos\n got: %+v\nwant: %+v", got.Roots, want)
		}
	})

	t.Run("nested repositories follow their folder once", func(t *testing.T) {
		r := newRig("/w/a", "/w/b")
		r.git.discovered = map[string]dservice.GitDiscovery{
			"/w/a": {Repos: []string{"/w/a", "/w/a/src/x", "/w/a/src/y"}},
			"/w/b": {Repos: []string{"/w/b/z"}},
		}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		want := []RepoView{
			{Path: "/w/a", Available: true, RepoRoot: "/w/a"},
			{Path: "/w/a/src/x", Available: true, RepoRoot: "/w/a/src/x"},
			{Path: "/w/a/src/y", Available: true, RepoRoot: "/w/a/src/y"},
			{Path: "/w/b", Available: true, RepoRoot: "/w/b"},
			{Path: "/w/b/z", Available: true, RepoRoot: "/w/b/z"},
		}
		if !reflect.DeepEqual(got.Roots, want) {
			t.Fatalf("repos\n got: %+v\nwant: %+v", got.Roots, want)
		}
	})

	t.Run("a folder that is not a repository still scans for nested ones", func(t *testing.T) {
		r := newRig("/w/a")
		r.git.discovered = map[string]dservice.GitDiscovery{"/w/ws": {Repos: []string{"/w/ws/repo1"}}}
		r.places.roots = []string{"/w/ws"}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Roots) != 2 || got.Roots[0].Available || got.Roots[0].Reason != dservice.GitNotRepo || got.Roots[1].Path != "/w/ws/repo1" || !got.Roots[1].Available {
			t.Fatalf("repos = %+v", got.Roots)
		}
	})

	t.Run("a missing folder is reported once, not as a failed scan", func(t *testing.T) {
		r := newRig()
		r.places.roots = []string{"/w/gone"}
		r.git.locateErr = map[string]error{"/w/gone": &dservice.GitUnavailable{Reason: dservice.GitMissingDir}}
		r.git.discoverErr = map[string]error{"/w/gone": &dservice.GitUnavailable{Reason: dservice.GitMissingDir}}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Roots) != 1 || got.Roots[0].Reason != dservice.GitMissingDir {
			t.Fatalf("repos = %+v", got.Roots)
		}
	})

	t.Run("a failed nested scan keeps the folder, omits nested entries, and warns", func(t *testing.T) {
		r := newRig("/w/a")
		r.git.discoverErr = map[string]error{"/w/a": &dservice.GitUnavailable{Reason: dservice.GitFailed, Detail: "too many ignored paths"}}
		var logs bytes.Buffer
		r.app.log = slog.New(slog.NewTextHandler(&logs, nil))
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Roots) != 1 || !got.Roots[0].Available {
			t.Fatalf("repos = %+v", got.Roots)
		}
		if text := logs.String(); !strings.Contains(text, "nested repository scan failed") || !strings.Contains(text, `root=/w/a`) || !strings.Contains(text, "too many ignored paths") {
			t.Fatalf("warning = %q", text)
		}
	})

	t.Run("a locate error that is not git's own becomes reason error", func(t *testing.T) {
		r := newRig("/w/a")
		r.git.locateErr["/w/a"] = errors.New("boom")
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Roots) != 1 || got.Roots[0].Available || got.Roots[0].Reason != "error" || got.Roots[0].Detail != "boom" {
			t.Fatalf("repos = %+v", got.Roots)
		}
	})

	t.Run("a roots error propagates", func(t *testing.T) {
		r := newRig()
		sentinel := errors.New("no environment")
		r.places.err = sentinel
		if _, err := r.app.Repos(ctx, thread); !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want the roots error", err)
		}
	})

	t.Run("no folders answers an empty list", func(t *testing.T) {
		r := newRig()
		r.places.roots = nil
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if got.Roots == nil || len(got.Roots) != 0 {
			t.Fatalf("repos = %#v, want an empty non-nil list", got.Roots)
		}
	})

	t.Run("a scan cut at its budget marks the list truncated", func(t *testing.T) {
		r := newRig("/w/a")
		r.git.discovered = map[string]dservice.GitDiscovery{
			"/w/a": {Repos: []string{"/w/a/inner"}, Truncated: true},
		}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Truncated {
			t.Fatalf("truncated = false, want true: %+v", got)
		}
	})

	// The place's folders share one discovery budget: a scan that ends on
	// it answers the folder it stopped in and leaves the rest unscanned.
	t.Run("a spent place budget answers what it scanned", func(t *testing.T) {
		r := newRig("/w/a", "/w/b")
		r.git.discoverErr = map[string]error{"/w/a": context.DeadlineExceeded}
		got, err := r.app.Repos(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Truncated {
			t.Fatalf("truncated = false, want true: %+v", got)
		}
		if len(got.Roots) != 1 || got.Roots[0].Path != "/w/a" || !got.Roots[0].Available {
			t.Fatalf("roots = %+v, want only the answered /w/a", got.Roots)
		}
		wantCalls(t, r.git.calls, "Locate /w/a", "Discover /w/a")
	})

	// A request that was canceled is not a folder that is not a repository:
	// the list fails, rather than answering every folder with the cancel.
	t.Run("a canceled request fails the list", func(t *testing.T) {
		r := newRig()
		r.git.locateErr[folder] = context.Canceled
		_, err := r.app.Repos(ctx, thread)
		wantAppError(t, err, 408, "the request was canceled")
	})
}

func TestRootGuard(t *testing.T) {
	ctx := context.Background()

	t.Run("a folder outside the place is 400 and nothing is run", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Status(ctx, thread, "/etc")
		wantAppError(t, err, 400, "that folder is not one of this place's folders")
		wantCalls(t, r.git.calls)
	})

	t.Run("a cleaned-but-equal root is accepted under the place's spelling", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status()}
		got, err := r.app.Status(ctx, thread, folder+"/")
		if err != nil {
			t.Fatal(err)
		}
		if got.Root != folder || got.RepoRoot != folder {
			t.Fatalf("root %q repo %q, want %q", got.Root, got.RepoRoot, folder)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder)
	})

	t.Run("an empty root is 400 and nothing is run", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Status(ctx, thread, "")
		wantAppError(t, err, 400, "that folder is not one of this place's folders")
		wantCalls(t, r.git.calls)
	})
}

func TestStatus(t *testing.T) {
	ctx := context.Background()

	t.Run("maps the branch, the upstream position, and every change field", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{{
			Root: folder, Branch: "feature", Upstream: "origin/feature", Ahead: 2, Behind: 1, Truncated: true,
			Changes: []dservice.GitChange{
				{Path: "a.go", Index: "M", Worktree: "M"},
				{Path: "new.txt", Untracked: true},
				{Path: "clash.go", Conflict: true},
				{Path: "gone.go", Index: "D"},
				{Path: "gone.go", Untracked: true},
			},
		}}
		got, err := r.app.Status(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		if got.Branch != "feature" || got.Upstream != "origin/feature" || got.Ahead != 2 || got.Behind != 1 || !got.Truncated || got.Detached {
			t.Fatalf("status = %+v", got)
		}
		want := []ChangeView{
			{Path: "a.go", Index: "M", Worktree: "M"},
			{Path: "new.txt", Untracked: true},
			{Path: "clash.go", Conflict: true},
			{Path: "gone.go", Index: "D"},
			{Path: "gone.go", Untracked: true},
		}
		if fmt.Sprint(got.Changes) != fmt.Sprint(want) {
			t.Fatalf("changes\n got: %+v\nwant: %+v", got.Changes, want)
		}
	})

	t.Run("a detached reading carries no branch", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{{Root: folder, Detached: true}}
		got, err := r.app.Status(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Detached || got.Branch != "" {
			t.Fatalf("detached %v branch %q", got.Detached, got.Branch)
		}
	})

	t.Run("an empty reading answers an empty change list, not nil", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status()}
		got, err := r.app.Status(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		if got.Changes == nil || len(got.Changes) != 0 {
			t.Fatalf("changes = %#v", got.Changes)
		}
	})
}

// The second reading is the answer of every mutation, so the fake changes its
// status between the two reads.
func TestStage(t *testing.T) {
	ctx := context.Background()

	t.Run("refuses a path that is not stageable and names it, without a port call", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"})}
		_, err := r.app.Stage(ctx, thread, folder, []string{"a.go"})
		wantAppError(t, err, 409, "a.go changed since it was listed")
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder)
	})

	t.Run("names the first blocking path and checks the whole batch first", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "ok.go", Untracked: true})}
		_, err := r.app.Stage(ctx, thread, folder, []string{"ok.go", "gone.go", "also-gone.go"})
		wantAppError(t, err, 409, "gone.go changed since it was listed")
		if strings.Contains(err.Error(), "also-gone.go") {
			t.Fatalf("detail names a later path: %v", err)
		}
		for _, call := range r.git.calls {
			if called(call, "Stage") {
				t.Fatalf("port was called with a refused batch: %v", r.git.calls)
			}
		}
	})

	t.Run("a conflicted path is stageable", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "c.go", Conflict: true}), status()}
		if _, err := r.app.Stage(ctx, thread, folder, []string{"c.go"}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("sends exactly the requested paths and answers the second reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "a.go", Worktree: "M"}, dservice.GitChange{Path: "b.go", Untracked: true}),
			status(dservice.GitChange{Path: "a.go", Index: "M"}),
		}
		got, err := r.app.Stage(ctx, thread, folder, []string{"a.go", "b.go"})
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Stage "+folder+" a.go b.go", "Status "+folder)
		if fmt.Sprint(got.Changes) != fmt.Sprint([]ChangeView{{Path: "a.go", Index: "M"}}) {
			t.Fatalf("answer is not the second reading: %+v", got.Changes)
		}
	})
}

func TestUnstage(t *testing.T) {
	ctx := context.Background()

	t.Run("refuses a path with no index change", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Worktree: "M"})}
		_, err := r.app.Unstage(ctx, thread, folder, []string{"a.go"})
		wantAppError(t, err, 409, "a.go changed since it was listed")
		for _, call := range r.git.calls {
			if called(call, "Unstage") {
				t.Fatalf("port was called: %v", r.git.calls)
			}
		}
	})

	t.Run("sends the paths and answers the second reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "a.go", Index: "M"}),
			status(dservice.GitChange{Path: "a.go", Worktree: "M"}),
		}
		got, err := r.app.Unstage(ctx, thread, folder, []string{"a.go"})
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Unstage "+folder+" a.go", "Status "+folder)
		if fmt.Sprint(got.Changes) != fmt.Sprint([]ChangeView{{Path: "a.go", Worktree: "M"}}) {
			t.Fatalf("answer is not the second reading: %+v", got.Changes)
		}
	})
}

func TestStageAllUnstageAll(t *testing.T) {
	ctx := context.Background()

	t.Run("StageAll refuses a live conflict before the port runs", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "c.go", Conflict: true})}
		_, err := r.app.StageAll(ctx, thread, folder)
		wantAppError(t, err, 409, "Resolve the conflicted files first")
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder)
	})

	t.Run("StageAll stages the whole index and answers the second reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "a.go", Worktree: "M"}, dservice.GitChange{Path: "b.go", Untracked: true}),
			status(dservice.GitChange{Path: "a.go", Index: "M"}, dservice.GitChange{Path: "b.go", Index: "A"}),
		}
		got, err := r.app.StageAll(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "StageAll "+folder, "Status "+folder)
		if len(got.Changes) != 2 {
			t.Fatalf("answer is not the second reading: %+v", got.Changes)
		}
	})

	t.Run("UnstageAll drops the index and answers the second reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "a.go", Index: "M"}, dservice.GitChange{Path: "b.go", Index: "A"}),
			status(dservice.GitChange{Path: "a.go", Worktree: "M"}, dservice.GitChange{Path: "b.go", Untracked: true}),
		}
		got, err := r.app.UnstageAll(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "UnstageAll "+folder, "Status "+folder)
		if len(got.Changes) != 2 {
			t.Fatalf("answer is not the second reading: %+v", got.Changes)
		}
	})

	t.Run("a port failure surfaces git's own words", func(t *testing.T) {
		r := newRig()
		r.git.mutErr = &dservice.GitError{Command: "git add", Code: 1, Message: "fatal: Unable to create"}
		r.git.statuses = []dservice.GitStatus{status()}
		_, err := r.app.StageAll(ctx, thread, folder)
		wantAppError(t, err, 409, "fatal: Unable to create")
	})
}

func TestDiscard(t *testing.T) {
	ctx := context.Background()

	t.Run("tracked discard refuses untracked and conflicted paths", func(t *testing.T) {
		for _, change := range []dservice.GitChange{{Path: "b.go", Untracked: true}, {Path: "b.go", Conflict: true}} {
			r := newRig()
			r.git.statuses = []dservice.GitStatus{status(change)}
			_, err := r.app.Discard(ctx, thread, folder, []string{"b.go"}, false)
			wantAppError(t, err, 409, "b.go changed since it was listed")
			for _, call := range r.git.calls {
				if called(call, "Restore") || called(call, "Delete") {
					t.Fatalf("port was called for %+v: %v", change, r.git.calls)
				}
			}
		}
	})

	t.Run("tracked discard restores the working tree and answers the second reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "a.go", Worktree: "M"}),
			status(),
		}
		got, err := r.app.Discard(ctx, thread, folder, []string{"a.go"}, false)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Restore "+folder+" a.go", "Status "+folder)
		if len(got.Changes) != 0 {
			t.Fatalf("answer is not the second reading: %+v", got.Changes)
		}
	})

	t.Run("untracked discard refuses a tracked change", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Worktree: "M"})}
		_, err := r.app.Discard(ctx, thread, folder, []string{"a.go"}, true)
		wantAppError(t, err, 409, "a.go changed since it was listed")
	})

	t.Run("untracked discard deletes the untracked file", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{
			status(dservice.GitChange{Path: "newdir/a.txt", Untracked: true}),
			status(),
		}
		if _, err := r.app.Discard(ctx, thread, folder, []string{"newdir/a.txt"}, true); err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Delete "+folder+" newdir/a.txt", "Status "+folder)
	})
}

func TestDiff(t *testing.T) {
	ctx := context.Background()

	// The baseline table: which revisions the port is asked for, in order.
	t.Run("staged diff compares HEAD with the index", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"})}
		r.git.contents[dservice.GitHead] = dservice.GitFile{Text: "old\n"}
		r.git.contents[dservice.GitIndex] = dservice.GitFile{Text: "new\n"}
		got, err := r.app.Diff(ctx, thread, folder, "a.go", true)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Content "+folder+" a.go head", "Content "+folder+" a.go index")
		assertDiff(t, got, DiffView{Path: "a.go", Staged: true, Before: SideView{Text: "old\n"}, After: SideView{Text: "new\n"}})
	})

	t.Run("conflicted unstaged diff compares HEAD with the work tree", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "c.go", Conflict: true})}
		r.git.contents[dservice.GitHead] = dservice.GitFile{Text: "base\n"}
		r.git.contents[dservice.GitWorktree] = dservice.GitFile{Text: "merged\n"}
		got, err := r.app.Diff(ctx, thread, folder, "c.go", false)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Content "+folder+" c.go head", "Content "+folder+" c.go worktree")
		assertDiff(t, got, DiffView{Path: "c.go", Before: SideView{Text: "base\n"}, After: SideView{Text: "merged\n"}})
	})

	t.Run("worktree change compares the index with the work tree", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M", Worktree: "M"})}
		r.git.contents[dservice.GitIndex] = dservice.GitFile{Text: "staged\n"}
		r.git.contents[dservice.GitWorktree] = dservice.GitFile{Text: "scratch\n"}
		got, err := r.app.Diff(ctx, thread, folder, "a.go", false)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Content "+folder+" a.go index", "Content "+folder+" a.go worktree")
		assertDiff(t, got, DiffView{Path: "a.go", Before: SideView{Text: "staged\n"}, After: SideView{Text: "scratch\n"}})
	})

	t.Run("untracked diff compares a missing index with the work tree", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "new.go", Untracked: true})}
		r.git.contents[dservice.GitIndex] = dservice.GitFile{Missing: true}
		r.git.contents[dservice.GitWorktree] = dservice.GitFile{Text: "package x\n"}
		got, err := r.app.Diff(ctx, thread, folder, "new.go", false)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Content "+folder+" new.go index", "Content "+folder+" new.go worktree")
		assertDiff(t, got, DiffView{Path: "new.go", Before: SideView{Missing: true}, After: SideView{Text: "package x\n"}})
	})

	t.Run("both reads use the diff limit", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"})}
		if _, err := r.app.Diff(ctx, thread, folder, "a.go", true); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(r.git.contentLimits) != fmt.Sprint([]int{diffLimit, diffLimit}) {
			t.Fatalf("limits = %v, want %d twice", r.git.contentLimits, diffLimit)
		}
	})

	t.Run("staged diff refuses a path with no index record", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Worktree: "M"})}
		_, err := r.app.Diff(ctx, thread, folder, "a.go", true)
		wantAppError(t, err, 409, "a.go changed since it was listed")
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder)
	})

	t.Run("unstaged diff refuses a path with only an index record", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"})}
		_, err := r.app.Diff(ctx, thread, folder, "a.go", false)
		wantAppError(t, err, 409, "a.go changed since it was listed")
	})

	t.Run("a blank path is 400", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Diff(ctx, thread, folder, " ", true)
		wantAppError(t, err, 400, "a path is required")
		wantCalls(t, r.git.calls)
	})

	t.Run("folder content refusal is conflict not git failed", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "pkg.go", Untracked: true})}
		r.git.contents[dservice.GitIndex] = dservice.GitFile{Missing: true}
		r.git.contentErr = &dservice.GitError{Command: "git show", Message: `"pkg" is a folder, so there is no file to compare`}
		_, err := r.app.Diff(ctx, thread, folder, "pkg.go", false)
		wantAppError(t, err, 409, "is a folder")
	})

	t.Run("diff refuses a folder path that is not in the live reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(
			dservice.GitChange{Path: "drafts/one.md", Untracked: true},
			dservice.GitChange{Path: "drafts/two.md", Untracked: true},
		)}
		_, err := r.app.Diff(ctx, thread, folder, "drafts/", false)
		wantAppError(t, err, 409, "changed since")
	})
}

func assertDiff(t *testing.T, got, want DiffView) {
	t.Helper()
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("diff\n got: %+v\nwant: %+v", got, want)
	}
}

func TestDiffMedia(t *testing.T) {
	ctx := context.Background()

	t.Run("reads only the selected staged side within the media limit", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "picture.png", Index: "M"})}
		r.git.contents[dservice.GitHead] = dservice.GitFile{Bytes: []byte("old image"), Binary: true, MediaType: "image/png"}
		content, mediaType, err := r.app.DiffMedia(ctx, thread, folder, "picture.png", true, "before")
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != "old image" || mediaType != "image/png" {
			t.Fatalf("media = %q %q, want old image image/png", content, mediaType)
		}
		if fmt.Sprint(r.git.contentLimits) != fmt.Sprint([]int{diffMediaLimit}) {
			t.Fatalf("limits = %v, want %d", r.git.contentLimits, diffMediaLimit)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Content "+folder+" picture.png head")
	})

	t.Run("reads the after side of an unstaged diff", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "picture.png", Worktree: "M"})}
		r.git.contents[dservice.GitWorktree] = dservice.GitFile{Bytes: []byte("new image"), Binary: true, MediaType: "image/png"}
		content, mediaType, err := r.app.DiffMedia(ctx, thread, folder, "picture.png", false, "after")
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != "new image" || mediaType != "image/png" {
			t.Fatalf("media = %q %q, want new image image/png", content, mediaType)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Content "+folder+" picture.png worktree")
	})

	t.Run("missing and oversized sides are explicit", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			file dservice.GitFile
			code int
			text string
		}{{"missing", dservice.GitFile{Missing: true}, 404, "that side of the diff has no file"}, {"oversized", dservice.GitFile{Truncated: true}, 413, "too large to preview"}} {
			t.Run(tc.name, func(t *testing.T) {
				r := newRig()
				r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "picture.png", Worktree: "M"})}
				r.git.contents[dservice.GitWorktree] = tc.file
				_, _, err := r.app.DiffMedia(ctx, thread, folder, "picture.png", false, "after")
				wantAppError(t, err, tc.code, tc.text)
			})
		}
	})

	t.Run("invalid side is rejected before a repository read", func(t *testing.T) {
		r := newRig()
		_, _, err := r.app.DiffMedia(ctx, thread, folder, "picture.png", false, "middle")
		wantAppError(t, err, 400, "side must be before or after")
		wantCalls(t, r.git.calls)
	})
}

func TestCommit(t *testing.T) {
	ctx := context.Background()

	t.Run("a blank message is 400 before any port call", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Commit(ctx, thread, folder, "  \n ")
		wantAppError(t, err, 400, "a commit message is required")
		wantCalls(t, r.git.calls)
	})

	// git receives the message as one argument; a longer one is refused before
	// any port call, so no process starts for it.
	t.Run("a message over 32 KiB is 400 before any port call", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Commit(ctx, thread, folder, strings.Repeat("a", 200<<10))
		wantAppError(t, err, 400, "a commit message is at most 32 KiB")
		wantCalls(t, r.git.calls)
	})

	t.Run("a message of exactly 32 KiB still commits, and one byte more does not", func(t *testing.T) {
		msg := strings.Repeat("a", 32<<10)
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"}), status()}
		if _, err := r.app.Commit(ctx, thread, folder, msg); err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Status "+folder, "Commit "+folder+" "+msg, "Status "+folder)
		over := newRig()
		_, err := over.app.Commit(ctx, thread, folder, msg+"a")
		wantAppError(t, err, 400, "a commit message is at most 32 KiB")
		wantCalls(t, over.git.calls)
	})

	t.Run("nothing staged is 409 and no commit is made", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Worktree: "M"})}
		_, err := r.app.Commit(ctx, thread, folder, "Add the thing")
		wantAppError(t, err, 409, "there is nothing staged to commit")
		for _, call := range r.git.calls {
			if called(call, "Commit") {
				t.Fatalf("commit ran with nothing staged: %v", r.git.calls)
			}
		}
	})

	t.Run("git's refusal is 409 with git's message", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"})}
		r.git.commitErr = &dservice.GitError{Command: "git commit", Code: 1, Message: "Aborting commit due to empty commit message."}
		_, err := r.app.Commit(ctx, thread, folder, "x")
		wantAppError(t, err, 409, "Aborting commit due to empty commit message.")
	})

	t.Run("success answers the hash, the subject, and a fresh reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "a.go", Index: "M"}), status()}
		r.git.commitOut = dservice.GitCommit{Hash: "abc1234", Subject: "Add the thing"}
		got, err := r.app.Commit(ctx, thread, folder, "Add the thing\n\nbody")
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls,
			"Locate "+folder, "Status "+folder, "Commit "+folder+" Add the thing\n\nbody", "Status "+folder)
		if got.Hash != "abc1234" || got.Subject != "Add the thing" || len(got.Status.Changes) != 0 {
			t.Fatalf("commit = %+v", got)
		}
	})
}

func TestMessage(t *testing.T) {
	ctx := context.Background()

	t.Run("nothing staged is 409 and the model is not asked", func(t *testing.T) {
		r := newRig()
		_, err := r.app.Message(ctx, thread, folder)
		wantAppError(t, err, 409, "stage some changes first")
		if r.text.calls != 0 {
			t.Fatalf("utility model was asked %d times", r.text.calls)
		}
	})

	t.Run("writes from the staged diff under the branch and never commits", func(t *testing.T) {
		r := newRig()
		r.text.window, r.text.maxOutput = 64000, 0
		r.git.stagedOut = "diff --git a/x.go b/x.go\n+added\n"
		r.git.statsOut = []dservice.GitStat{{Path: "x.go", Added: 1}}
		r.git.statuses = []dservice.GitStatus{{Root: folder, Branch: "feature", Changes: nil}}
		r.text.answer = "```text\n\"Add the thing\"\n```"
		got, err := r.app.Message(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		if got != "Add the thing" {
			t.Fatalf("message = %q", got)
		}
		wantLimit := min(messageBudget(r.text.window, r.text.maxOutput, len(prompt.SystemPrompt("commit-message")))+(1<<20), maxDiffRead)
		if r.git.stagedLimit != wantLimit {
			t.Fatalf("staged limit = %d, want %d", r.git.stagedLimit, wantLimit)
		}
		if r.text.convID != "c_thread" {
			t.Fatalf("convID = %q", r.text.convID)
		}
		if r.text.system != prompt.SystemPrompt("commit-message") || r.text.system == "" {
			t.Fatal("the commit-message system prompt was not sent")
		}
		if !strings.HasPrefix(r.text.user, "Branch: feature\n\n") || !strings.Contains(r.text.user, "Staged diff:\n") || !strings.Contains(r.text.user, "+added") {
			t.Fatalf("user text = %q", r.text.user)
		}
		for _, call := range r.git.calls {
			if called(call, "Commit") || called(call, "Stage") || called(call, "Unstage") {
				t.Fatalf("message changed the repository: %v", r.git.calls)
			}
		}
	})

	t.Run("a detached HEAD is named in the user text", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{{Root: folder, Detached: true}}
		r.text.answer = "Fix it"
		if _, err := r.app.Message(ctx, thread, folder); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(r.text.user, "Branch: (detached)\n\n") {
			t.Fatalf("user text = %q", r.text.user)
		}
	})

	t.Run("an answer over the bound is cut with the ellipsis inside it", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = strings.Repeat("é", 2500)
		got, err := r.app.Message(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		if n := utf8.RuneCountInString(got); n != messageMaxRunes {
			t.Fatalf("message has %d runes, want %d", n, messageMaxRunes)
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("message %q does not end with the ellipsis", got)
		}
	})

	t.Run("an answer that cleans to nothing is 502", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "```\n```"
		_, err := r.app.Message(ctx, thread, folder)
		wantAppError(t, err, 502, "the model gave no commit message")
	})

	t.Run("the utility model's own 409 passes through unchanged", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.err = apperror.New(409, "no utility model is assigned — Settings → Models", nil)
		_, err := r.app.Message(ctx, thread, folder)
		wantAppError(t, err, 409, "Settings → Models")
	})

	t.Run("a deadline inside the model call is 504", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.err = context.DeadlineExceeded
		_, err := r.app.Message(ctx, thread, folder)
		wantAppError(t, err, 504, "the utility model did not answer in time")
	})

	// A raw diff that hit the read bound tells the model files past that point
	// are not in view; a whole one is not marked.
	t.Run("a diff cut at the read limit says so", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "diff --git a/x.go b/x.go\n+added\n"
		r.git.stagedCut = true
		r.git.statsOut = []dservice.GitStat{{Path: "x.go", Added: 1}}
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "Trim the cut"
		if _, err := r.app.Message(ctx, thread, folder); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.text.user, "[the staged diff is larger than") || !strings.Contains(r.text.user, "files past that point are not shown]") {
			t.Fatalf("user text lacks the cut note: %q", r.text.user[len(r.text.user)-120:])
		}
	})

	t.Run("a whole diff is not marked cut", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "Add x"
		if _, err := r.app.Message(ctx, thread, folder); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(r.text.user, "files past that point are not shown") {
			t.Fatal("a whole diff was marked cut")
		}
	})

	t.Run("a missing utility window fails before git is read", func(t *testing.T) {
		r := newRig()
		r.text.windowErr = apperror.New(409, "no utility model is assigned — Settings → Models", nil)
		_, err := r.app.Message(ctx, thread, folder)
		wantAppError(t, err, 409, "Settings → Models")
		if r.text.calls != 0 {
			t.Fatal("the model was asked anyway")
		}
	})

	t.Run("unreadable recent commits still produce a message", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "diff --git a/x.go b/x.go\n+added\n"
		r.git.statsOut = []dservice.GitStat{{Path: "x.go", Added: 1}}
		r.git.commitsErr = errors.New("git log failed")
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "Add x"
		if _, err := r.app.Message(ctx, thread, folder); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.text.user, "Recent commits: none") {
			t.Fatalf("user text lacks the empty commits section: %q", r.text.user)
		}
	})

	// A browser can drop a silent connection while the model writes; the call
	// itself is shared, so the same question asked again joins it.
	t.Run("a canceled request leaves the shared call running for the next", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newRig()
			r.git.stagedOut = "+x\n"
			r.git.statuses = []dservice.GitStatus{status()}
			entered := make(chan struct{}, 1)
			gate := make(chan struct{})
			modelErr := make(chan error, 1)
			r.text.utility = func(ctx context.Context, convID, system, user string) (string, error) {
				entered <- struct{}{}
				<-gate
				modelErr <- ctx.Err()
				return "shared message", nil
			}
			ctx1, cancel1 := context.WithCancel(context.Background())
			res1 := messageAsync(r.app, ctx1, thread, folder)
			<-entered
			res2 := messageAsync(r.app, context.Background(), thread, folder)
			synctest.Wait() // the second request finished its reads and joined the call
			cancel1()
			got1 := <-res1
			wantAppError(t, got1.err, 408, "the request was canceled")
			if got1.got != "" {
				t.Fatalf("canceled request answered %q", got1.got)
			}
			close(gate)
			got2 := <-res2
			if got2.err != nil || got2.got != "shared message" {
				t.Fatalf("joined request = %q, %v", got2.got, got2.err)
			}
			if r.text.calls != 1 {
				t.Fatalf("utility model was asked %d times, want 1", r.text.calls)
			}
			if err := <-modelErr; err != nil {
				t.Fatalf("the model call's context was canceled: %v", err)
			}
		})
	})

	t.Run("a different prompt is a different call", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "diff --git a/x.go b/x.go\n+x\n"
		r.git.statsOut = []dservice.GitStat{{Path: "x.go", Added: 1}}
		r.git.statuses = []dservice.GitStatus{status()}
		entered := make(chan string, 2)
		gate := make(chan struct{})
		r.text.utility = func(ctx context.Context, convID, system, user string) (string, error) {
			entered <- user
			<-gate
			if strings.Contains(user, "+x") {
				return "first", nil
			}
			return "second", nil
		}
		res1 := messageAsync(r.app, context.Background(), thread, folder)
		<-entered // the first request's reads are done; its model call is running
		r.git.mu.Lock()
		r.git.stagedOut = "diff --git a/x.go b/x.go\n+y\n"
		r.git.mu.Unlock()
		res2 := messageAsync(r.app, context.Background(), thread, folder)
		<-entered
		close(gate)
		got1 := <-res1
		got2 := <-res2
		if got1.err != nil || got1.got != "first" {
			t.Fatalf("first request = %q, %v", got1.got, got1.err)
		}
		if got2.err != nil || got2.got != "second" {
			t.Fatalf("second request = %q, %v", got2.got, got2.err)
		}
		if r.text.calls != 2 {
			t.Fatalf("utility model was asked %d times, want 2", r.text.calls)
		}
	})

	t.Run("a finished call is not cached", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "again"
		for i := range 2 {
			got, err := r.app.Message(ctx, thread, folder)
			if err != nil || got != "again" {
				t.Fatalf("call %d = %q, %v", i, got, err)
			}
		}
		if r.text.calls != 2 {
			t.Fatalf("utility model was asked %d times, want 2", r.text.calls)
		}
	})

	t.Run("a failed call gives its error to every waiter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newRig()
			r.git.stagedOut = "+x\n"
			r.git.statuses = []dservice.GitStatus{status()}
			entered := make(chan struct{}, 1)
			gate := make(chan struct{})
			r.text.utility = func(ctx context.Context, convID, system, user string) (string, error) {
				entered <- struct{}{}
				<-gate
				return "", context.DeadlineExceeded
			}
			res1 := messageAsync(r.app, context.Background(), thread, folder)
			<-entered
			res2 := messageAsync(r.app, context.Background(), thread, folder)
			synctest.Wait() // the second request finished its reads and joined the call
			close(gate)
			for i, res := range []chan messageResult{res1, res2} {
				got := <-res
				wantAppError(t, got.err, 504, "the utility model did not answer in time")
				if got.got != "" {
					t.Fatalf("waiter %d answered %q", i, got.got)
				}
			}
			if r.text.calls != 1 {
				t.Fatalf("utility model was asked %d times, want 1", r.text.calls)
			}
		})
	})

	t.Run("the model call carries no request deadline; the task's limit applies in the runner", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut = "+x\n"
		r.git.statuses = []dservice.GitStatus{status()}
		deadline := make(chan time.Duration, 1)
		r.text.utility = func(ctx context.Context, convID, system, user string) (string, error) {
			dl, ok := ctx.Deadline()
			if !ok {
				deadline <- -1
			} else {
				deadline <- time.Until(dl)
			}
			return "ok", nil
		}
		short, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if _, err := r.app.Message(short, thread, folder); err != nil {
			t.Fatal(err)
		}
		if d := <-deadline; d != -1 {
			t.Fatalf("model call deadline is %s away, want none: the call outlives the request", d)
		}
		if limit := enum.TextTaskCommitMessage.Timeout(); limit <= 4*time.Minute {
			t.Fatalf("commit message task limit = %s, want over 4 minutes", limit)
		}
	})
}

func TestCleanMessage(t *testing.T) {
	cases := map[string]string{
		"Add the thing":                   "Add the thing",
		"  Add the thing \n":              "Add the thing",
		"```\nAdd the thing\n```":         "Add the thing",
		"```text\nAdd the thing\n```":     "Add the thing",
		"```Add the thing```":             "Add the thing",
		"```go\nAdd it\n\nbody line\n```": "Add it\n\nbody line",
		"\"Add the thing\"":               "Add the thing",
		"“Add the thing”":                 "Add the thing",
		"‘Add the thing’":                 "Add the thing",
		"\"quoted\" in the middle":        "\"quoted\" in the middle",
		"\"":                              "\"",
		"":                                "",
		"```\n```":                        "",
	}
	for in, want := range cases {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPullAndPush(t *testing.T) {
	ctx := context.Background()

	t.Run("pull answers its output and a fresh reading", func(t *testing.T) {
		r := newRig()
		r.git.statuses = []dservice.GitStatus{status(dservice.GitChange{Path: "x.go", Untracked: true})}
		r.git.netOut = "Fast-forward\n"
		got, err := r.app.Pull(ctx, thread, folder)
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, r.git.calls, "Locate "+folder, "Pull "+folder, "Status "+folder)
		if got.Output != "Fast-forward\n" || len(got.Status.Changes) != 1 {
			t.Fatalf("op = %+v", got)
		}
	})

	t.Run("a push refusal is 409 with git's message", func(t *testing.T) {
		r := newRig()
		r.git.netErr = &dservice.GitError{Command: "git push", Code: 1, Message: "! [rejected] main"}
		_, err := r.app.Push(ctx, thread, folder)
		wantAppError(t, err, 409, "! [rejected] main")
	})
}

// The adapter's own failures reach the owner through one mapping. These cases
// drive it through Status, the simplest public call that reaches the port.
func TestGitErrorMapping(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		err    error
		status int
		detail string
	}{
		{
			name:   "git missing",
			err:    &dservice.GitUnavailable{Reason: dservice.GitMissingBinary, Detail: "exec: git not found"},
			status: 409,
			detail: "git is not installed on this machine, or not on the server's PATH\nexec: git not found",
		},
		{
			name:   "folder missing with no detail",
			err:    &dservice.GitUnavailable{Reason: dservice.GitMissingDir},
			status: 409,
			detail: "the folder does not exist",
		},
		{
			name:   "not a repository",
			err:    &dservice.GitUnavailable{Reason: dservice.GitNotRepo, Detail: "fatal: not a git repository"},
			status: 409,
			detail: "this folder is not inside a git repository\nfatal: not a git repository",
		},
		{
			name:   "any other unavailable reason",
			err:    &dservice.GitUnavailable{Reason: dservice.GitFailed},
			status: 409,
			detail: "git could not read this repository",
		},
		{
			name:   "git's refusal carries its message",
			err:    &dservice.GitError{Command: "git status", Code: 128, Message: "  fatal: index is locked  "},
			status: 409,
			detail: "fatal: index is locked",
		},
		{
			name:   "a refusal with no message",
			err:    &dservice.GitError{Command: "git status", Code: 1},
			status: 409,
			detail: "git refused the operation",
		},
		{
			name:   "a deadline",
			err:    context.DeadlineExceeded,
			status: 504,
			detail: "git did not finish in time",
		},
		{
			name:   "a cancellation",
			err:    context.Canceled,
			status: 408,
			detail: "the request was canceled",
		},
		{
			name:   "anything else is the server's failure",
			err:    errors.New("exec: resource temporarily unavailable"),
			status: 500,
			detail: "git failed",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig()
			r.git.statusErr = c.err
			_, err := r.app.Status(ctx, thread, folder)
			wantAppError(t, err, c.status, c.detail)
		})
	}
}
