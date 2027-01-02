package git

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appgit "github.com/jahrulnr/nusashell/application/git"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const folder = "/w/repo"

// fakeGit is the host's git as a test scripts it, recording every call.
type fakeGit struct {
	calls     []string
	statuses  []dservice.GitStatus
	reads     int
	noRepo    bool
	content   map[dservice.GitRevision]dservice.GitFile
	staged    string
	stats     []dservice.GitStat
	commits   []dservice.GitCommitText
	commitErr error
	netOut    string
}

func (f *fakeGit) record(call string) { f.calls = append(f.calls, call) }

func (f *fakeGit) Locate(_ context.Context, dir string) (dservice.GitRepo, error) {
	f.record("Locate " + dir)
	if f.noRepo {
		return dservice.GitRepo{}, &dservice.GitUnavailable{Reason: dservice.GitNotRepo, Detail: "fatal: not a git repository"}
	}
	return dservice.GitRepo{Root: dir}, nil
}

func (f *fakeGit) Discover(_ context.Context, root string) (dservice.GitDiscovery, error) {
	f.record("Discover " + root)
	return dservice.GitDiscovery{}, nil
}

func (f *fakeGit) Status(_ context.Context, root string) (dservice.GitStatus, error) {
	f.record("Status " + root)
	if len(f.statuses) == 0 {
		return dservice.GitStatus{Root: root, Branch: "main"}, nil
	}
	i := min(f.reads, len(f.statuses)-1)
	f.reads++
	return f.statuses[i], nil
}

func (f *fakeGit) Stage(_ context.Context, root string, paths []string) error {
	f.record("Stage " + root + " " + strings.Join(paths, ","))
	return nil
}

func (f *fakeGit) StageAll(_ context.Context, root string) error {
	f.record("StageAll " + root)
	return nil
}

func (f *fakeGit) Unstage(_ context.Context, root string, paths []string) error {
	f.record("Unstage " + root + " " + strings.Join(paths, ","))
	return nil
}

func (f *fakeGit) UnstageAll(_ context.Context, root string) error {
	f.record("UnstageAll " + root)
	return nil
}

func (f *fakeGit) Restore(_ context.Context, root string, paths []string) error {
	f.record("Restore " + root + " " + strings.Join(paths, ","))
	return nil
}

func (f *fakeGit) Delete(_ context.Context, root string, paths []string) error {
	f.record("Delete " + root + " " + strings.Join(paths, ","))
	return nil
}

func (f *fakeGit) Content(_ context.Context, _, path string, rev dservice.GitRevision, _ int) (dservice.GitFile, error) {
	f.record("Content " + path + " " + string(rev))
	return f.content[rev], nil
}

func (f *fakeGit) Staged(_ context.Context, root string, _ int) (string, bool, error) {
	f.record("Staged " + root)
	return f.staged, false, nil
}

func (f *fakeGit) StagedStat(_ context.Context, root string) ([]dservice.GitStat, error) {
	f.record("StagedStat " + root)
	return f.stats, nil
}

func (f *fakeGit) RecentCommits(_ context.Context, root string, _ int) ([]dservice.GitCommitText, error) {
	f.record("RecentCommits " + root)
	return f.commits, nil
}

func (f *fakeGit) Commit(_ context.Context, root, message string) (dservice.GitCommit, error) {
	f.record("Commit " + root + " " + message)
	if f.commitErr != nil {
		return dservice.GitCommit{}, f.commitErr
	}
	return dservice.GitCommit{Hash: "abc1234", Subject: "Add the thing"}, nil
}

func (f *fakeGit) Pull(_ context.Context, root string) (string, error) {
	f.record("Pull " + root)
	return f.netOut, nil
}

func (f *fakeGit) Push(_ context.Context, root string) (string, error) {
	f.record("Push " + root)
	return f.netOut, nil
}

// fakePlaces answers the folders of the place.
type fakePlaces struct{ roots []string }

func (f fakePlaces) OwnerPlace(context.Context, appconversation.Place) (appconversation.OwnerPlace, error) {
	return appconversation.OwnerPlace{Folders: f.roots}, nil
}

// fakeText is the utility model's one answer.
type fakeText struct{ answer string }

func (f fakeText) RunText(context.Context, appconversation.TextCall) (appconversation.TextAnswer, error) {
	return appconversation.TextAnswer{Text: f.answer}, nil
}

func (f fakeText) UtilityWindow(context.Context) (int, int, error) {
	return 0, 0, nil
}

// noProjects is an app without projects.
type noProjects struct{}

func (noProjects) List(context.Context) ([]aggregate.Project, error) { return nil, nil }

// router mounts the source-control routes over the real use case and the fakes.
func router(g *fakeGit, roots []string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	app := appgit.New(appgit.Options{Git: g, Places: fakePlaces{roots: roots}, Text: fakeText{answer: "Add the thing"}, Projects: noProjects{}})
	r := gin.New()
	Register(r.Group("/api"), Deps{App: app})
	return r
}

// do sends one request. A POST carries a JSON body, as the WebUI sends.
func do(r http.Handler, method, target, body string) *httptest.ResponseRecorder {
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

type problem struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// wantOK fails unless the response is a 200 JSON object with every key.
func wantOK(t *testing.T, rec *httptest.ResponseRecorder, keys ...string) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	for _, key := range keys {
		if _, ok := out[key]; !ok {
			t.Fatalf("answer lacks %q: %s", key, rec.Body.String())
		}
	}
	return out
}

// wantProblem fails unless the response is the RFC 9457 problem with the status,
// code, and a detail that contains the words.
func wantProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("content type %q, want problem+json", ct)
	}
	var p problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Code != code || p.Status != status || !strings.Contains(p.Detail, detail) {
		t.Fatalf("problem = %+v, want code %q detail containing %q", p, code, detail)
	}
}

const place = "conversationId=c_1"

func TestRoutesAnswerTheirShapes(t *testing.T) {
	t.Run("GET /git lists each folder with its repository", func(t *testing.T) {
		g := &fakeGit{}
		rec := do(router(g, []string{folder}), http.MethodGet, "/api/git?"+place, "")
		out := wantOK(t, rec, "roots")
		roots, _ := out["roots"].([]any)
		if len(roots) != 1 {
			t.Fatalf("roots = %v", out["roots"])
		}
		repo, _ := roots[0].(map[string]any)
		if repo["path"] != folder || repo["available"] != true || repo["repoRoot"] != folder {
			t.Fatalf("repo = %v", repo)
		}
	})

	t.Run("GET /git/status answers the reading", func(t *testing.T) {
		g := &fakeGit{statuses: []dservice.GitStatus{{Root: folder, Branch: "main", Changes: []dservice.GitChange{{Path: "a.go", Worktree: "M"}}}}}
		rec := do(router(g, []string{folder}), http.MethodGet, "/api/git/status?"+place+"&root="+folder, "")
		wantOK(t, rec, "root", "repoRoot", "branch", "ahead", "behind", "changes")
	})

	t.Run("GET /git/diff answers both sides", func(t *testing.T) {
		g := &fakeGit{
			statuses: []dservice.GitStatus{{Root: folder, Changes: []dservice.GitChange{{Path: "a.go", Index: "M"}}}},
			content: map[dservice.GitRevision]dservice.GitFile{
				dservice.GitHead:  {Text: "old\n"},
				dservice.GitIndex: {Text: "new\n"},
			},
		}
		rec := do(router(g, []string{folder}), http.MethodGet, "/api/git/diff?"+place+"&root="+folder+"&path=a.go&staged=1", "")
		out := wantOK(t, rec, "path", "staged", "before", "after")
		if out["staged"] != true {
			t.Fatalf("staged = %v", out["staged"])
		}
	})

	t.Run("GET /git/diff/media answers the selected revision's bytes", func(t *testing.T) {
		png := []byte("\x89PNG\r\n\x1a\nmedia")
		g := &fakeGit{
			statuses: []dservice.GitStatus{{Root: folder, Changes: []dservice.GitChange{{Path: "a.png", Index: "M"}}}},
			content: map[dservice.GitRevision]dservice.GitFile{
				dservice.GitHead: {Bytes: png, Binary: true, MediaType: "image/png"},
			},
		}
		rec := do(router(g, []string{folder}), http.MethodGet,
			"/api/git/diff/media?"+place+"&root="+folder+"&path=a.png&staged=1&side=before", "")
		if rec.Code != http.StatusOK || rec.Body.String() != string(png) {
			t.Fatalf("status=%d body=%q, want 200 raw PNG bytes", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("Content-Type = %q, want image/png", got)
		}
		if got := rec.Header().Get("Content-Disposition"); got != `inline; filename=a.png` {
			t.Fatalf("Content-Disposition = %q", got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got == "" {
			t.Fatal("media response has no sandbox policy")
		}
	})

	t.Run("GET /git/diff/media serves an SVG as an image", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"/>`
		g := &fakeGit{
			statuses: []dservice.GitStatus{{Root: folder, Changes: []dservice.GitChange{{Path: "icon.svg", Worktree: "M"}}}},
			content: map[dservice.GitRevision]dservice.GitFile{
				dservice.GitWorktree: {Text: svg, MediaType: "image/svg+xml"},
			},
		}
		rec := do(router(g, []string{folder}), http.MethodGet,
			"/api/git/diff/media?"+place+"&root="+folder+"&path=icon.svg&side=after", "")
		if rec.Code != http.StatusOK || rec.Body.String() != svg {
			t.Fatalf("status=%d body=%q, want 200 with the SVG source", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
			t.Fatalf("Content-Type = %q, want image/svg+xml", got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got == "" {
			t.Fatal("an SVG response has no sandbox policy")
		}
	})

	post := func(name, route, body string, statuses []dservice.GitStatus, extra func(*fakeGit)) {
		t.Run(name, func(t *testing.T) {
			g := &fakeGit{statuses: statuses}
			if extra != nil {
				extra(g)
			}
			rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/"+route+"?"+place, body)
			wantOK(t, rec, "root")
		})
	}
	worktree := []dservice.GitStatus{
		{Root: folder, Changes: []dservice.GitChange{{Path: "a.go", Worktree: "M"}}},
		{Root: folder},
	}
	index := []dservice.GitStatus{
		{Root: folder, Changes: []dservice.GitChange{{Path: "a.go", Index: "M"}}},
		{Root: folder},
	}
	post("POST /git/stage answers the fresh status", "stage", `{"root":"/w/repo","paths":["a.go"]}`, worktree, nil)
	post("POST /git/unstage answers the fresh status", "unstage", `{"root":"/w/repo","paths":["a.go"]}`, index, nil)
	post("POST /git/discard answers the fresh status", "discard", `{"root":"/w/repo","paths":["a.go"],"untracked":false}`, worktree, nil)

	t.Run("POST /git/stage and /git/unstage with all answer the fresh status", func(t *testing.T) {
		for _, route := range []string{"stage", "unstage"} {
			g := &fakeGit{statuses: worktree}
			rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/"+route+"?"+place, `{"root":"/w/repo","all":true}`)
			wantOK(t, rec, "root")
			verb := "StageAll"
			if route == "unstage" {
				verb = "UnstageAll"
			}
			if !contains(g.calls, verb+" "+folder) {
				t.Fatalf("%s did not reach the whole-index verb: %v", route, g.calls)
			}
		}
	})

	t.Run("a path list reaches its own route's verb alone", func(t *testing.T) {
		for route, tc := range map[string]struct {
			statuses  []dservice.GitStatus
			want, not string
		}{
			"stage":   {worktree, "Stage", "Unstage"},
			"unstage": {index, "Unstage", "Stage"},
		} {
			g := &fakeGit{statuses: tc.statuses}
			rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/"+route+"?"+place, `{"root":"/w/repo","paths":["a.go"]}`)
			wantOK(t, rec, "root")
			if !contains(g.calls, tc.want+" "+folder+" a.go") || contains(g.calls, tc.not+" "+folder+" a.go") {
				t.Fatalf("%s calls = %v", route, g.calls)
			}
		}
	})

	t.Run("all together with paths is 400", func(t *testing.T) {
		for _, route := range []string{"stage", "unstage"} {
			g := &fakeGit{}
			rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/"+route+"?"+place, `{"root":"/w/repo","all":true,"paths":["a.go"]}`)
			wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "all and paths are alternatives")
			if len(g.calls) != 0 {
				t.Fatalf("a refused body reached git: %v", g.calls)
			}
		}
	})

	t.Run("POST /git/commit answers the commit and a fresh status", func(t *testing.T) {
		g := &fakeGit{statuses: index}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/commit?"+place, `{"root":"/w/repo","message":"Add the thing"}`)
		out := wantOK(t, rec, "hash", "subject", "status")
		if out["hash"] != "abc1234" || out["subject"] != "Add the thing" {
			t.Fatalf("commit = %v", out)
		}
	})

	t.Run("POST /git/pull and /git/push answer the output and a fresh status", func(t *testing.T) {
		for _, route := range []string{"pull", "push"} {
			g := &fakeGit{netOut: "Fast-forward\n", statuses: []dservice.GitStatus{{Root: folder}}}
			rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/"+route+"?"+place, `{"root":"/w/repo"}`)
			wantOK(t, rec, "output", "status")
		}
	})

	t.Run("POST /git/message answers the generated message", func(t *testing.T) {
		g := &fakeGit{staged: "+x\n", statuses: []dservice.GitStatus{{Root: folder, Branch: "main"}}}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/message?"+place, `{"root":"/w/repo"}`)
		out := wantOK(t, rec, "message")
		if out["message"] != "Add the thing" {
			t.Fatalf("message = %v", out["message"])
		}
	})
}

func TestGitListNeverNull(t *testing.T) {
	rec := do(router(&fakeGit{}, nil), http.MethodGet, "/api/git?"+place, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"roots":[]`) {
		t.Fatalf("status %d body %s, want roots as an empty array", rec.Code, rec.Body.String())
	}
}

func TestPlaceAndBodyAreParsedStrictly(t *testing.T) {
	t.Run("a malformed place id is 400", func(t *testing.T) {
		rec := do(router(&fakeGit{}, []string{folder}), http.MethodGet, "/api/git?conversationId=a/b", "")
		wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "invalid id")
	})

	t.Run("an unknown body field is 400", func(t *testing.T) {
		g := &fakeGit{}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/stage?"+place, `{"root":"/w/repo","paths":["a.go"],"extra":1}`)
		wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "single JSON document")
		if len(g.calls) != 0 {
			t.Fatalf("a refused body reached git: %v", g.calls)
		}
	})

	t.Run("a body without application/json is 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/git/stage?"+place, strings.NewReader(`{"root":"/w/repo"}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		router(&fakeGit{}, []string{folder}).ServeHTTP(rec, req)
		wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "Content-Type must be application/json")
	})

	t.Run("a staged flag that is neither 1 nor 0 is 400", func(t *testing.T) {
		rec := do(router(&fakeGit{}, []string{folder}), http.MethodGet, "/api/git/diff?"+place+"&root="+folder+"&path=a.go&staged=yes", "")
		wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "staged must be 1 or 0")
	})
}

// The discard route passes untracked through: false restores a tracked change,
// true deletes an untracked path.
func TestDiscardPassesUntrackedThrough(t *testing.T) {
	t.Run("untracked false restores", func(t *testing.T) {
		g := &fakeGit{statuses: []dservice.GitStatus{
			{Root: folder, Changes: []dservice.GitChange{{Path: "a.go", Worktree: "M"}}}, {Root: folder},
		}}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/discard?"+place, `{"root":"/w/repo","paths":["a.go"],"untracked":false}`)
		wantOK(t, rec, "changes")
		if !contains(g.calls, "Restore "+folder+" a.go") || contains(g.calls, "Delete "+folder+" a.go") {
			t.Fatalf("calls = %v", g.calls)
		}
	})

	t.Run("untracked true deletes", func(t *testing.T) {
		g := &fakeGit{statuses: []dservice.GitStatus{
			{Root: folder, Changes: []dservice.GitChange{{Path: "scratch/one.txt", Untracked: true}}}, {Root: folder},
		}}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/discard?"+place, `{"root":"/w/repo","paths":["scratch/one.txt"],"untracked":true}`)
		wantOK(t, rec, "changes")
		if !contains(g.calls, "Delete "+folder+" scratch/one.txt") || contains(g.calls, "Restore "+folder+" scratch/one.txt") {
			t.Fatalf("calls = %v", g.calls)
		}
	})
}

// One error per category, rendered as problem+json with its stable code.
func TestErrorsRenderAsProblems(t *testing.T) {
	t.Run("a folder outside the place is a 400 invalid_argument", func(t *testing.T) {
		rec := do(router(&fakeGit{}, []string{folder}), http.MethodGet, "/api/git/status?"+place+"&root=/etc", "")
		wantProblem(t, rec, http.StatusBadRequest, "invalid_argument", "that folder is not one of this place's folders")
	})

	t.Run("a folder git does not serve is a 409 conflict with git's reason", func(t *testing.T) {
		g := &fakeGit{noRepo: true}
		rec := do(router(g, []string{folder}), http.MethodGet, "/api/git/status?"+place+"&root="+folder, "")
		wantProblem(t, rec, http.StatusConflict, "conflict", "this folder is not inside a git repository")
	})

	t.Run("git's refusal is a 409 conflict with git's words", func(t *testing.T) {
		g := &fakeGit{
			statuses:  []dservice.GitStatus{{Root: folder, Changes: []dservice.GitChange{{Path: "a.go", Index: "M"}}}},
			commitErr: &dservice.GitError{Command: "git commit", Code: 1, Message: "Aborting commit due to empty commit message."},
		}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/commit?"+place, `{"root":"/w/repo","message":"x"}`)
		wantProblem(t, rec, http.StatusConflict, "conflict", "Aborting commit due to empty commit message.")
	})

	t.Run("a commit with nothing staged is a 409 conflict", func(t *testing.T) {
		g := &fakeGit{statuses: []dservice.GitStatus{{Root: folder}}}
		rec := do(router(g, []string{folder}), http.MethodPost, "/api/git/commit?"+place, `{"root":"/w/repo","message":"x"}`)
		wantProblem(t, rec, http.StatusConflict, "conflict", "there is nothing staged to commit")
	})
}

func TestNilAppRegistersNothing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{})
	if rec := do(r, http.MethodGet, "/api/git?"+place, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 with no App", rec.Code)
	}
}

func contains(calls []string, want string) bool {
	return slices.Contains(calls, want)
}
