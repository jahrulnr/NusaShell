package skill

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// buildProjects answers the seeded project or a not-found, like the
// repository does for an unknown id.
type buildProjects struct {
	drepo.Project
	p *aggregate.Project
}

func (f buildProjects) Get(context.Context, string) (*aggregate.Project, error) {
	if f.p == nil {
		return nil, apperror.NewNotFoundError("project", nil)
	}
	return f.p, nil
}

// buildLaunchFake records every launch and can hold the first one open, so
// a test can prove the gate stays claimed while a build runs.
type buildLaunchFake struct {
	mu       sync.Mutex
	launches []BuildLaunch
	block    chan struct{}
	err      error
}

func (l *buildLaunchFake) launch(_ context.Context, in BuildLaunch) error {
	l.mu.Lock()
	l.launches = append(l.launches, in)
	l.mu.Unlock()
	if l.block != nil {
		<-l.block
	}
	return l.err
}

func (l *buildLaunchFake) last() BuildLaunch {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.launches[len(l.launches)-1]
}

func (l *buildLaunchFake) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.launches)
}

// buildDeps wires StartBuild with fakes: the staging folder is a temp
// dir, the model resolves, exec is available and network-confined unless
// the test says otherwise.
type buildDeps struct {
	launch   *buildLaunchFake
	projects drepo.Project
	exec     BuildExec
	staging  func(roomID string) (string, error)
	modelErr error
	library  func(ctx context.Context) (used, budget int, err error)
	ids      int
}

func newBuildDeps(t *testing.T) *buildDeps {
	t.Helper()
	return &buildDeps{
		launch:   &buildLaunchFake{},
		projects: buildProjects{},
		exec: BuildExec{
			Available: true, NetworkConfined: true,
		},
		ids: 0,
	}
}

func (d *buildDeps) deps() BuildDeps {
	return BuildDeps{
		Instructions: "Build a skill.\nTopic: {{topic}}\nBrief: {{brief}}\nStaging: {{staging}}\nReadonly: {{readonly}}\nExec: {{exec}}\n- Language runtimes `exec` can run: {{runtimes}}.",
		Projects:     d.projects,
		Staging:      func(roomID string) (string, error) { return d.staging(roomID) },
		Model: func(context.Context) (string, string, error) {
			if d.modelErr != nil {
				return "", "", d.modelErr
			}
			return "prov", "model", nil
		},
		Exec:   func() BuildExec { return d.exec },
		Launch: d.launch.launch,
		Library: func(ctx context.Context) (int, int, error) {
			if d.library != nil {
				return d.library(ctx)
			}
			return 0, 1 << 20, nil
		},
		NewRoomID: func() string {
			d.ids++
			return fmt.Sprintf("c_build%d", d.ids)
		},
		Gate: &BuildGate{},
	}
}

func waitLaunch(t *testing.T, l *buildLaunchFake, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for l.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("launch %d never arrived", n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStartBuildLaunchesTheRoom(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) {
		return "/store/skill-staging/" + roomID, nil
	}
	p, err := aggregate.NewProject("p_ref", "Reference", []string{"/ref/a", "/ref/b"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d.projects = buildProjects{p: p}

	roomID, err := StartBuild(t.Context(), d.deps(), BuildRequest{
		Topic: "  convert markdown tables to CSV  ", Brief: "owner asked", Project: "p_ref", Source: "owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if roomID != "c_build1" {
		t.Fatalf("room id = %q", roomID)
	}
	waitLaunch(t, d.launch, 1)
	l := d.launch.last()
	if l.Title != "Skill build · convert markdown tables to CSV" {
		t.Fatalf("title = %q", l.Title)
	}
	if l.LabelBase != "skill-builder-reference" {
		t.Fatalf("label base = %q, want the reference project's name", l.LabelBase)
	}
	if l.Workspace != "/store/skill-staging/c_build1" {
		t.Fatalf("workspace = %q", l.Workspace)
	}
	if l.ProviderID != "prov" || l.ModelID != "model" {
		t.Fatalf("model = %q/%q", l.ProviderID, l.ModelID)
	}
	if l.Build.Source != "owner" || l.Build.Project != "p_ref" {
		t.Fatalf("build marker = %+v", l.Build)
	}
	for _, want := range []string{
		"convert markdown tables to CSV", "owner asked",
		"/store/skill-staging/c_build1", "`/ref/a`, `/ref/b`",
		"runs your commands in a sandbox",
	} {
		if !strings.Contains(l.Message, want) {
			t.Fatalf("message missing %q:\n%s", want, l.Message)
		}
	}
	if strings.Contains(l.Message, "{{") {
		t.Fatalf("unreplaced placeholder in message:\n%s", l.Message)
	}
}

// Without a reference project the builder room is named for the topic it was
// asked about.
func TestStartBuildLabelNamesTheTopicWithoutAProject(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	if _, err := StartBuild(t.Context(), d.deps(), BuildRequest{Topic: "Convert Markdown tables", Source: "owner"}); err != nil {
		t.Fatal(err)
	}
	waitLaunch(t, d.launch, 1)
	if l := d.launch.last(); l.LabelBase != "skill-builder-convert-markdown-tables" {
		t.Fatalf("label base = %q, want skill-builder-convert-markdown-tables", l.LabelBase)
	}
}

func TestStartBuildValidation(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	deps := d.deps()
	cases := []struct {
		name string
		req  BuildRequest
	}{
		{"empty topic", BuildRequest{Topic: "", Source: "owner"}},
		{"blank topic", BuildRequest{Topic: "   ", Source: "owner"}},
		{"newline topic", BuildRequest{Topic: "a\nb", Source: "owner"}},
		{"long topic", BuildRequest{Topic: strings.Repeat("x", 201), Source: "owner"}},
		{"long brief", BuildRequest{Topic: "t", Brief: strings.Repeat("x", 8001), Source: "owner"}},
	}
	for _, tc := range cases {
		_, err := StartBuild(t.Context(), deps, tc.req)
		ae := apperror.As(err)
		if ae == nil || ae.StatusCode() != 400 {
			t.Fatalf("%s: err = %v, want 400", tc.name, err)
		}
	}
	// A 200-rune topic and an 8000-rune brief pass validation.
	if _, err := StartBuild(t.Context(), deps, BuildRequest{
		Topic: strings.Repeat("x", 200), Brief: strings.Repeat("x", 8000), Source: "owner",
	}); err != nil {
		t.Fatalf("boundary sizes refused: %v", err)
	}
	waitLaunch(t, d.launch, 1)
}

func TestStartBuildUnknownProject(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	_, err := StartBuild(t.Context(), d.deps(), BuildRequest{
		Topic: "t", Project: "p_missing", Source: "owner",
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 404 {
		t.Fatalf("err = %v, want 404", err)
	}
}

func TestStartBuildModelError(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	d.modelErr = errors.New("no model for the skill builder: set skills.builder.model or models.chat")
	_, err := StartBuild(t.Context(), d.deps(), BuildRequest{Topic: "t", Source: "owner"})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "builder_unavailable" {
		t.Fatalf("err = %v, want 409 builder_unavailable", err)
	}
}

func TestStartBuildGateBusy(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	d.launch.block = make(chan struct{})
	deps := d.deps()

	first, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "first", Source: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	waitLaunch(t, d.launch, 1)

	_, err = StartBuild(t.Context(), deps, BuildRequest{Topic: "second", Source: "owner"})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
		t.Fatalf("second build err = %v, want 409 busy", err)
	}
	if !strings.Contains(ae.Error(), first) {
		t.Fatalf("busy message %q does not name %q", ae.Error(), first)
	}

	close(d.launch.block)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "third", Source: "owner"}); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("gate never released: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	waitLaunch(t, d.launch, 2)
}

func TestStartBuildExecTexts(t *testing.T) {
	texts := []struct {
		exec BuildExec
		want string
	}{
		{BuildExec{Available: true, NetworkConfined: true}, "reaches the network on ports 80 and 443"},
		{BuildExec{Available: true, NetworkConfined: false}, "writes only inside your working folder"},
		{BuildExec{Available: false, Reason: "no landlock"}, "is not available on this host (no landlock)"},
	}
	for _, tc := range texts {
		d := newBuildDeps(t)
		d.exec = tc.exec
		d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
		if _, err := StartBuild(t.Context(), d.deps(), BuildRequest{Topic: "t", Source: "owner"}); err != nil {
			t.Fatal(err)
		}
		waitLaunch(t, d.launch, 1)
		msg := d.launch.last().Message
		if !strings.Contains(msg, tc.want) {
			t.Fatalf("exec %+v: message missing %q", tc.exec, tc.want)
		}
	}
}

func TestStartBuildRuntimesLine(t *testing.T) {
	cases := []struct {
		name string
		exec BuildExec
		want string
	}{
		{"runtimes listed", BuildExec{Available: true, NetworkConfined: true, Runtimes: []BuildRuntime{
			{Name: "python", Command: "python3"}, {Name: "node", Command: "node"},
		}}, "Language runtimes `exec` can run: `python3` (python), `node` (node)."},
		{"none found", BuildExec{Available: true, NetworkConfined: true}, "Language runtimes `exec` can run: none."},
		{"exec unavailable", BuildExec{Available: false, Reason: "no landlock", Runtimes: []BuildRuntime{
			{Name: "python", Command: "python3"},
		}}, "Language runtimes `exec` can run: none."},
	}
	for _, tc := range cases {
		d := newBuildDeps(t)
		d.exec = tc.exec
		d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
		if _, err := StartBuild(t.Context(), d.deps(), BuildRequest{Topic: "t", Source: "owner"}); err != nil {
			t.Fatal(err)
		}
		waitLaunch(t, d.launch, 1)
		if msg := d.launch.last().Message; !strings.Contains(msg, tc.want) {
			t.Fatalf("%s: message missing %q:\n%s", tc.name, tc.want, msg)
		}
	}
}

// A full learned library refuses the build before a room id is minted, the
// gate is claimed, or a staging folder is made — and the gate is still free
// for a start that has room.
func TestStartBuildLibraryFull(t *testing.T) {
	d := newBuildDeps(t)
	staged := 0
	d.staging = func(roomID string) (string, error) {
		staged++
		return "/store/" + roomID, nil
	}
	full := true
	d.library = func(context.Context) (int, int, error) {
		if full {
			return 1 << 20, 1 << 20, nil
		}
		return 0, 1 << 20, nil
	}
	deps := d.deps()
	_, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "t", Source: "owner"})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "library_full" {
		t.Fatalf("err = %v, want 409 library_full", err)
	}
	if !strings.Contains(ae.Error(), "the skill library is full") || !strings.Contains(ae.Error(), "skills.catalog_max_bytes") {
		t.Fatalf("library_full message = %q", ae.Error())
	}
	if d.ids != 0 || staged != 0 || d.launch.count() != 0 {
		t.Fatalf("refusal minted %d rooms, staged %d folders, launched %d", d.ids, staged, d.launch.count())
	}
	full = false
	if _, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "t2", Source: "owner"}); err != nil {
		t.Fatalf("second start after room freed: %v", err)
	}
	waitLaunch(t, d.launch, 1)
}

// A zero or negative budget has its own text: no learned-skill budget is
// set at all, so nothing can be installed.
func TestStartBuildNoLibraryBudget(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	d.library = func(context.Context) (int, int, error) { return 0, 0, nil }
	_, err := StartBuild(t.Context(), d.deps(), BuildRequest{Topic: "t", Source: "owner"})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "library_full" {
		t.Fatalf("err = %v, want 409 library_full", err)
	}
	if ae.Error() != "no learned-skill budget is set, so a new skill cannot be installed; set skills.catalog_max_bytes" {
		t.Fatalf("message = %q", ae.Error())
	}
}

func TestStartBuildStagingErrorReleasesGate(t *testing.T) {
	d := newBuildDeps(t)
	d.staging = func(roomID string) (string, error) { return "", errors.New("mkdir denied") }
	deps := d.deps()
	if _, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "t", Source: "owner"}); err == nil {
		t.Fatal("staging error must surface")
	}
	// The gate was claimed before staging ran; the error path released it.
	d.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	if _, err := StartBuild(t.Context(), deps, BuildRequest{Topic: "t2", Source: "owner"}); err != nil {
		t.Fatalf("gate still held after staging error: %v", err)
	}
	waitLaunch(t, d.launch, 1)
}
