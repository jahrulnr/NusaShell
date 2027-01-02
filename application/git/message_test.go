package appgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	gitlocal "github.com/jahrulnr/nusashell/infrastructure/service/git"
)

// chunkFor builds a synthetic per-file diff chunk: a five-line header and n
// content lines, each naming its file so tests can tell excerpts apart.
func chunkFor(path string, lines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nindex 0000000..1111111 100644\n--- a/%s\n+++ b/%s\n@@ -0,0 +1,%d @@\n", path, path, path, path, lines)
	for i := range lines {
		fmt.Fprintf(&b, "+line %d of %s\n", i, path)
	}
	return b.String()
}

// statFor is one staged file's line count for the fixtures.
func statFor(path string, added int) dservice.GitStat {
	return dservice.GitStat{Path: path, Added: added}
}

// diffSection returns the text after the "Staged diff:" header.
func diffSection(t *testing.T, user string) string {
	t.Helper()
	_, after, ok := strings.Cut(user, "Staged diff:\n")
	if !ok {
		t.Fatalf("user text has no Staged diff section: %q", user)
	}
	return after
}

// excerptCount counts the per-file excerpts in a diff section: each starts
// with its "diff --git" header.
func excerptCount(section string) int {
	return strings.Count(section, "diff --git a/")
}

func TestMessageBudget(t *testing.T) {
	const sys = 2500
	t.Run("unknown window falls back to 64k tokens", func(t *testing.T) {
		want := (unknownWindow-outputReserve-unknownWindow/20)*bytesPerToken - sys
		if got := messageBudget(0, 0, sys); got != want {
			t.Fatalf("messageBudget(0) = %d, want %d", got, want)
		}
	})
	t.Run("a known window sizes the budget", func(t *testing.T) {
		const w = 1_000_000
		want := (w - outputReserve - w/20) * bytesPerToken
		if got := messageBudget(w, 0, sys); got != want-sys {
			t.Fatalf("messageBudget(1M) = %d, want %d", got, want-sys)
		}
	})
	t.Run("a small max output shrinks the reserve", func(t *testing.T) {
		const w = 100_000
		want := (w - 1000 - w/20) * bytesPerToken
		if got := messageBudget(w, 1000, sys); got != want-sys {
			t.Fatalf("messageBudget(maxOutput 1000) = %d, want %d", got, want-sys)
		}
	})
	t.Run("a tiny window floors at 8 KiB", func(t *testing.T) {
		if got := messageBudget(1000, 0, sys); got != 8<<10 {
			t.Fatalf("messageBudget(tiny) = %d, want %d", got, 8<<10)
		}
	})
}

func TestMessageInputSections(t *testing.T) {
	t.Run("sections appear in order and commits render bodies", func(t *testing.T) {
		commits := []dservice.GitCommitText{
			{Subject: "add widget", Body: "line one\nline two"},
			{Subject: "fix bug"},
		}
		stats := []dservice.GitStat{statFor("a.go", 3), statFor("b.go", 9)}
		diff := chunkFor("a.go", 3) + chunkFor("b.go", 9)
		user := messageInput("feature", commits, stats, diff, false, 1<<20, 1<<20)
		order := []string{"Branch: feature", "Recent commits:", "- add widget\n  line one\n  line two", "- fix bug", "Staged files:", "+9 -0 b.go", "+3 -0 a.go", "Staged diff:"}
		pos := 0
		for _, want := range order {
			i := strings.Index(user[pos:], want)
			if i < 0 {
				t.Fatalf("%q missing or out of order in:\n%s", want, user)
			}
			pos += i + len(want)
		}
	})

	t.Run("no commits and no stats read as none", func(t *testing.T) {
		user := messageInput("main", nil, nil, "", false, 1<<20, 1<<20)
		for _, want := range []string{"Recent commits: none", "Staged files: none", "Staged diff:\n"} {
			if !strings.Contains(user, want) {
				t.Fatalf("missing %q in:\n%s", want, user)
			}
		}
	})

	t.Run("long commit bodies are cut at 600 bytes with an ellipsis", func(t *testing.T) {
		body := strings.Repeat("word ", 400) // ~2000 bytes
		user := messageInput("main", []dservice.GitCommitText{{Subject: "s", Body: body}}, nil, "", false, 1<<20, 1<<20)
		if !strings.Contains(user, "…") {
			t.Fatal("cut body lacks the ellipsis")
		}
		// The rendered body line stays within the bound.
		for line := range strings.SplitSeq(user, "\n") {
			if strings.HasPrefix(line, "  ") && len(line) > messageCommitBody+8 {
				t.Fatalf("body line is %d bytes, over the %d bound", len(line)-2, messageCommitBody)
			}
		}
	})

	t.Run("the commits section is bounded", func(t *testing.T) {
		var commits []dservice.GitCommitText
		for i := range 8 {
			commits = append(commits, dservice.GitCommitText{Subject: fmt.Sprintf("commit %d", i), Body: strings.Repeat("x", 3000)})
		}
		// A tight budget shrinks the section below its 6 KiB cap: 40 KB of
		// budget gives commits budget/20 = 2 KB.
		user := messageInput("main", commits, nil, "", false, 40_000, 1<<20)
		sec := user[strings.Index(user, "Recent commits:"):strings.Index(user, "Staged files:")]
		if len(sec) > min(commitsSectionCap, 40_000/20)+1024 {
			t.Fatalf("commits section is %d bytes, over the bound", len(sec))
		}
	})
}

func TestMessageInputFilesList(t *testing.T) {
	stats := make([]dservice.GitStat, 0, 30)
	var diff strings.Builder
	for i := range 30 {
		p := fmt.Sprintf("f%02d.go", i)
		stats = append(stats, statFor(p, i+1))
		diff.WriteString(chunkFor(p, i+1))
	}
	// Binary and noise files still appear in the list.
	stats = append(stats, dservice.GitStat{Path: "img.png", Binary: true}, statFor("go.sum", 5000))

	t.Run("biggest change first, binary and noise listed", func(t *testing.T) {
		user := messageInput("main", nil, stats, diff.String(), false, 1<<20, 1<<20)
		files := user[strings.Index(user, "Staged files:\n")+len("Staged files:\n") : strings.Index(user, "Staged diff:")]
		if !strings.Contains(files, "binary img.png") || !strings.Contains(files, "+5000 -0 go.sum") {
			t.Fatalf("files list lacks binary/noise entries:\n%s", files)
		}
		// go.sum's 5000 added lines make it the largest: it leads the list.
		if !strings.HasPrefix(strings.TrimSpace(files), "+5000 -0 go.sum") {
			t.Fatalf("largest change does not lead the list:\n%s", files[:200])
		}
	})

	t.Run("a byte cap folds the tail into a counted note", func(t *testing.T) {
		// budget/10 = 400 bytes of file list: a handful of lines, then the note.
		user := messageInput("main", nil, stats, "", false, 4000, 1<<20)
		files := user[strings.Index(user, "Staged files:\n")+len("Staged files:\n") : strings.Index(user, "Staged diff:")]
		m := regexp.MustCompile(`… and (\d+) more files \(\+(\d+) -\d+ lines\)`).FindStringSubmatch(files)
		if m == nil {
			t.Fatalf("files list lacks the counted tail note:\n%s", files)
		}
		n, _ := strconv.Atoi(m[1])
		if n == 0 || n >= len(stats) {
			t.Fatalf("tail note says %d more files out of %d", n, len(stats))
		}
		if len(files) > 400+256 {
			t.Fatalf("files section is %d bytes, over its cap", len(files))
		}
	})
}

// waterFillingFixture builds 3 small chunks and 2 huge ones for the
// allocation tests; sizes are chosen so the smalls fit whole under a tight
// budget while the huges share what remains.
func waterFillingFixture() ([]dservice.GitStat, string) {
	var stats []dservice.GitStat
	var diff strings.Builder
	for _, p := range []string{"huge1.go", "huge2.go", "small1.go", "small2.go", "small3.go"} {
		lines := 4
		if strings.HasPrefix(p, "huge") {
			lines = 400
		}
		stats = append(stats, statFor(p, lines))
		diff.WriteString(chunkFor(p, lines))
	}
	return stats, diff.String()
}

func TestMessageInputExcerpts(t *testing.T) {
	t.Run("everything fits sends every excerpt whole with no cut note", func(t *testing.T) {
		stats, diff := waterFillingFixture()
		user := messageInput("main", nil, stats, diff, false, 1<<20, 1<<20)
		section := diffSection(t, user)
		if excerptCount(section) != 5 {
			t.Fatalf("expected 5 excerpts, got %d", excerptCount(section))
		}
		if strings.Contains(section, "more lines in this file") || strings.Contains(section, "more files is not shown") {
			t.Fatalf("a fully-fitting diff was marked cut:\n%s", section)
		}
		if !strings.Contains(section, "+line 399 of huge1.go") {
			t.Fatal("a huge file's last line is missing — the excerpt was cut")
		}
	})

	t.Run("small files go whole while large ones share the budget evenly", func(t *testing.T) {
		stats, diff := waterFillingFixture()
		// ~5 KB budget: the three ~150-byte smalls fit whole; the two ~8 KB
		// huges split what remains.
		const budget = 5000
		user := messageInput("main", nil, stats, diff, false, budget, 1<<20)
		section := diffSection(t, user)
		if excerptCount(section) != 5 {
			t.Fatalf("expected all 5 excerpts, got %d", excerptCount(section))
		}
		// Each huge file's excerpt is cut with the counted note; the smalls
		// keep their last line.
		cutNotes := regexp.MustCompile(`\[… \d+ more lines in this file\]`).FindAllString(section, -1)
		if len(cutNotes) != 2 {
			t.Fatalf("expected 2 cut notes, got %v", cutNotes)
		}
		for _, p := range []string{"small1.go", "small2.go", "small3.go"} {
			if !strings.Contains(section, "+line 3 of "+p) {
				t.Fatalf("small file %s was cut", p)
			}
		}
		// The two huge excerpts get equal shares: their lengths match within
		// the note's digits.
		h1 := excerptOf(t, section, "huge1.go")
		h2 := excerptOf(t, section, "huge2.go")
		if abs(len(h1)-len(h2)) > 8 {
			t.Fatalf("huge excerpts differ: %d vs %d bytes", len(h1), len(h2))
		}
	})

	t.Run("a share under 512 bytes stops allocation with a counted note", func(t *testing.T) {
		var stats []dservice.GitStat
		var diff strings.Builder
		for i := range 20 {
			p := fmt.Sprintf("f%02d.go", i)
			stats = append(stats, statFor(p, 100))
			diff.WriteString(chunkFor(p, 100))
		}
		// 7000 bytes of budget leaves ~6.3 KB of diff room: 315-byte shares
		// for 20 files, all under the 512-byte floor.
		user := messageInput("main", nil, stats, diff.String(), false, 7000, 1<<20)
		section := diffSection(t, user)
		if excerptCount(section) != 0 {
			t.Fatalf("expected no excerpts, got %d", excerptCount(section))
		}
		if !strings.Contains(section, "[the diff of 20 more files is not shown — see Staged files]") {
			t.Fatalf("missing the skipped-files note:\n%s", section)
		}
	})

	t.Run("presentation order is the file list's, largest change first", func(t *testing.T) {
		stats := []dservice.GitStat{statFor("small.go", 1), statFor("big.go", 100)}
		diff := chunkFor("small.go", 1) + chunkFor("big.go", 100)
		user := messageInput("main", nil, stats, diff, false, 1<<20, 1<<20)
		section := diffSection(t, user)
		if strings.Index(section, "diff --git a/big.go") > strings.Index(section, "diff --git a/small.go") {
			t.Fatal("the largest change's excerpt does not come first")
		}
	})

	t.Run("a raw diff cut at the read limit closes with its note", func(t *testing.T) {
		stats, diff := waterFillingFixture()
		user := messageInput("main", nil, stats, diff, true, 1<<20, 1<<20+1)
		section := diffSection(t, user)
		if !strings.Contains(section, "[the staged diff is larger than") || !strings.Contains(section, "files past that point are not shown]") {
			t.Fatalf("missing the read-limit note:\n%s", section[len(section)-160:])
		}
	})
}

// excerptOf returns one file's excerpt text from a diff section: from its
// "diff --git" header to the next excerpt's or the section's end.
func excerptOf(t *testing.T, section, path string) string {
	t.Helper()
	start := strings.Index(section, "diff --git a/"+path+" ")
	if start < 0 {
		t.Fatalf("no excerpt for %s", path)
	}
	rest := section[start+1:]
	if before, _, ok := strings.Cut(rest, "\ndiff --git a/"); ok {
		return before
	}
	return rest
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// fixture250 builds the 250-file scenario: ~246 small Go files, a 900-line
// CHANGELOG, and two 5000-line lockfiles the noise filter must skip.
func fixture250() ([]dservice.GitStat, string) {
	var stats []dservice.GitStat
	var diff strings.Builder
	for i := range 246 {
		p := fmt.Sprintf("pkg/f%03d.go", i)
		lines := 5 + (i*37)%60
		stats = append(stats, statFor(p, lines))
		diff.WriteString(chunkFor(p, lines))
	}
	stats = append(stats, statFor("CHANGELOG.md", 900))
	diff.WriteString(chunkFor("CHANGELOG.md", 900))
	for _, p := range []string{"go.sum", "package-lock.json"} {
		stats = append(stats, statFor(p, 5000))
		diff.WriteString(chunkFor(p, 5000))
	}
	return stats, diff.String()
}

func TestMessageInputBudgetSharing(t *testing.T) {
	stats, diff := fixture250()

	t.Run("a 64k window shares the budget: payload bounded, many excerpts", func(t *testing.T) {
		const sys = 2500
		budget := messageBudget(64_000, 0, sys)
		user := messageInput("main", nil, stats, diff, false, budget, budget+(1<<20))
		if len(user) > budget {
			t.Fatalf("payload is %d bytes, over the %d budget", len(user), budget)
		}
		section := diffSection(t, user)
		if n := excerptCount(section); n < 40 {
			t.Fatalf("only %d files got an excerpt", n)
		}
		// The lockfiles are noise: listed, never excerpted.
		for _, p := range []string{"go.sum", "package-lock.json"} {
			if strings.Contains(section, "diff --git a/"+p+" ") {
				t.Fatalf("noise file %s got an excerpt", p)
			}
		}
		files := user[strings.Index(user, "Staged files:\n")+len("Staged files:\n") : strings.Index(user, "Staged diff:")]
		if !strings.Contains(files, "+5000 -0 go.sum") {
			t.Fatal("go.sum missing from the staged files list")
		}
		// Any skipped-files note counts exactly the eligible files left out.
		if m := regexp.MustCompile(`\[the diff of (\d+) more files is not shown`).FindStringSubmatch(section); m != nil {
			n, _ := strconv.Atoi(m[1])
			eligible := len(stats) - 2 // the two lockfiles
			if got, want := excerptCount(section)+n, eligible; got != want {
				t.Fatalf("excerpts(%d) + skipped(%d) = %d, want %d", excerptCount(section), n, got, want)
			}
		}
	})

	t.Run("a 1M window sends the whole diff uncut", func(t *testing.T) {
		const sys = 2500
		budget := messageBudget(1_000_000, 0, sys)
		user := messageInput("main", nil, stats, diff, false, budget, budget+(1<<20))
		section := diffSection(t, user)
		if strings.Contains(section, "more lines in this file") || strings.Contains(section, "more files is not shown") {
			t.Fatal("a fitting diff was marked cut")
		}
		// Every non-noise file — 247 — has its excerpt.
		if n := excerptCount(section); n != 247 {
			t.Fatalf("expected 247 excerpts, got %d", n)
		}
	})
}

// The utility model's window sizes what Message sends: the same staged
// fixture produces a larger payload under a 1M window than under 64k.
func TestMessageWindowSizesPayload(t *testing.T) {
	stats, diff := fixture250()
	var sizes []int
	for _, window := range []int{64_000, 1_000_000} {
		r := newRig()
		r.text.window = window
		r.git.stagedOut = diff
		r.git.statsOut = stats
		r.git.statuses = []dservice.GitStatus{status()}
		r.text.answer = "msg"
		if _, err := r.app.Message(context.Background(), thread, folder); err != nil {
			t.Fatalf("window %d: %v", window, err)
		}
		sizes = append(sizes, len(r.text.user))
	}
	if sizes[1] <= sizes[0]*3/2 {
		t.Fatalf("1M payload %d is not meaningfully larger than 64k payload %d", sizes[1], sizes[0])
	}
}

// TestCommitMessagePayloadProof writes the user message a real repository's
// staged changes produce under two utility-model windows, so the payload the
// model would see can be inspected. It runs only when NUSA_MSG_FIXTURE points
// at a repository with staged changes.
func TestCommitMessagePayloadProof(t *testing.T) {
	root := os.Getenv("NUSA_MSG_FIXTURE")
	if root == "" {
		t.Skip("set NUSA_MSG_FIXTURE to a repo with staged changes")
	}
	for _, tc := range []struct {
		window int
		out    string
	}{
		{64_000, "/tmp/commit-msg-payload-64k.txt"},
		{1_000_000, "/tmp/commit-msg-payload-1m.txt"},
	} {
		text := &fakeText{answer: "proof", window: tc.window}
		app := New(Options{Git: gitlocal.Local{}, Places: &fakePlaces{roots: []string{root}}, Text: text, Projects: &fakeProjects{}})
		if _, err := app.Message(context.Background(), thread, root); err != nil {
			t.Fatalf("window %d: %v", tc.window, err)
		}
		if err := os.WriteFile(tc.out, []byte(text.user), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: window=%d payload=%d bytes", tc.out, tc.window, len(text.user))
	}
}

// A staged diff names whose words it carries, so the local-models-only gate
// can refuse a cloud model for them and admit every other repository.
func TestMessageDeclaresWhoseContentTheDiffCarries(t *testing.T) {
	project := func(id, dir string) aggregate.Project {
		t.Helper()
		p, err := aggregate.NewProject(id, id, []string{dir}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return *p
	}
	inside := project("p_inside", filepath.Join(folder, "docs"))
	elsewhere := project("p_elsewhere", folder+"-other")

	for _, tc := range []struct {
		name  string
		place appconversation.Place
		list  []aggregate.Project
		want  []string
	}{
		{"no project holds the repository", appconversation.Place{Workspace: folder}, []aggregate.Project{elsewhere}, nil},
		{"a project folder inside the repository", appconversation.Place{Workspace: folder}, []aggregate.Project{elsewhere, inside}, []string{inside.ID()}},
		{"a thread of no project on that folder", thread, []aggregate.Project{inside}, []string{inside.ID()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig()
			r.git.stagedOut, r.text.answer, r.projects.list = "diff --git a/a b/a\n", "Add a", tc.list
			if _, err := r.app.Message(context.Background(), tc.place, folder); err != nil {
				t.Fatal(err)
			}
			if !r.text.declared || !slices.Equal(r.text.content, tc.want) {
				t.Fatalf("declared %v %q, want %q", r.text.declared, r.text.content, tc.want)
			}
		})
	}

	t.Run("an unreadable project list sends nothing", func(t *testing.T) {
		r := newRig()
		r.git.stagedOut, r.projects.err = "diff --git a/a b/a\n", errors.New("disk")
		if _, err := r.app.Message(context.Background(), thread, folder); err == nil || r.text.calls != 0 {
			t.Fatalf("err = %v, model calls = %d", err, r.text.calls)
		}
	})
}

// gitRun runs git inside dir for the real-repository test.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// stagedRepo makes a repository with one commit and one staged change, so
// Message reads real git output through the host adapter.
func stagedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	gitRun(t, dir, "config", "user.email", "test@example.invalid")
	gitRun(t, dir, "config", "user.name", "NusaShell Test")
	gitRun(t, dir, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "a.txt")
	gitRun(t, dir, "commit", "--quiet", "-m", "base")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "a.txt")
	return dir
}

// The owner's own repository goes through the real git adapter, whose value
// is not comparable: asking for a message must not compare adapters, and the
// staged diff declares the projects whose folders it comes from.
func TestMessageOnTheOwnersRepository(t *testing.T) {
	dir := stagedRepo(t)
	inside, err := aggregate.NewProject("p_inside", "Inside", []string{filepath.Join(dir, "sub")}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	places := &fakePlaces{roots: []string{dir}}
	text := &fakeText{answer: "Describe the widget", window: 1_000_000}
	projects := &fakeProjects{list: []aggregate.Project{*inside}}
	app := New(Options{Git: gitlocal.Local{}, Places: places, Text: text, Projects: projects})
	got, err := app.Message(context.Background(), thread, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "Describe the widget" {
		t.Fatalf("message = %q", got)
	}
	if !text.declared || !slices.Equal(text.content, []string{inside.ID()}) {
		t.Fatalf("declared %v %q, want %q", text.declared, text.content, []string{inside.ID()})
	}
}

// A container's repository is not a folder here: its diff declares the
// container's own project — and no project at all when it has none — never
// the host projects a same-named path would match.
func TestMessageInAContainerDeclaresItsOwnProject(t *testing.T) {
	project := func(id, dir string) aggregate.Project {
		t.Helper()
		p, err := aggregate.NewProject(id, id, []string{dir}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return *p
	}
	// A host project on the same path the container reports: it must not be
	// declared for the container's diff.
	overlap := project("p_host", "/workspace")

	for _, tc := range []struct {
		name      string
		projectID string
		want      []string
	}{
		{"with a project", "p_container", []string{"p_container"}},
		{"without a project", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakeGit{located: map[string]dservice.GitRepo{}, locateErr: map[string]error{}, contents: map[dservice.GitRevision]dservice.GitFile{}}
			container := &fakeGit{
				located:   map[string]dservice.GitRepo{"/workspace": {Root: "/workspace"}},
				locateErr: map[string]error{},
				contents:  map[dservice.GitRevision]dservice.GitFile{},
			}
			container.stagedOut = "diff --git a/a b/a\n"
			container.statuses = []dservice.GitStatus{status()}
			places := &fakePlaces{roots: []string{"/workspace"}, container: "dkr_1", projectID: tc.projectID}
			text := &fakeText{answer: "Add a", window: 1_000_000}
			projects := &fakeProjects{list: []aggregate.Project{overlap}}
			app := New(Options{
				Git:       host,
				Container: func(context.Context, string) (dservice.Git, error) { return container, nil },
				Places:    places, Text: text, Projects: projects,
			})
			got, err := app.Message(context.Background(), thread, "/workspace")
			if err != nil {
				t.Fatal(err)
			}
			if got != "Add a" {
				t.Fatalf("message = %q", got)
			}
			if !text.declared || !slices.Equal(text.content, tc.want) {
				t.Fatalf("declared %v %q, want %q", text.declared, text.content, tc.want)
			}
		})
	}
}
