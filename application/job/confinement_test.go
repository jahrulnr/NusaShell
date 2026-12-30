package job

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
	"github.com/jahrulnr/nusashell/migration"
)

// stubProjectRepo is a drepo.Project that answers one project or a
// scripted error — the folder-resolution paths need both.
type stubProjectRepo struct {
	p   *aggregate.Project
	err error
}

func (f stubProjectRepo) Create(context.Context, *aggregate.Project) error { return nil }
func (f stubProjectRepo) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (f stubProjectRepo) Get(context.Context, string) (*aggregate.Project, error) {
	return f.p, f.err
}
func (f stubProjectRepo) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (f stubProjectRepo) Delete(context.Context, string) error              { return nil }

func mustSandboxProject(t *testing.T, folders []string) *aggregate.Project {
	t.Helper()
	p, err := aggregate.NewProject("p_x", "X", folders, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func markedConv(t *testing.T, projectID, workspace string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if projectID != "" {
		if err := conv.SetProject(projectID); err != nil {
			t.Fatal(err)
		}
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(workspace)
	return conv
}

// testConfinement builds a Confinement from facts for one project with
// the given folders: a host that can confine, network included, no
// password needed, no scanned runtimes.
func testConfinement(t *testing.T, projectID string, folders []string) *Confinement {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	projects := repoproject.New(db)
	p, err := aggregate.NewProject(projectID, "P", folders, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	return &Confinement{
		Projects:    projects,
		StorageDir:  t.TempDir(),
		Home:        t.TempDir(),
		Probe:       func() sandbox.Capabilities { return sandbox.Capabilities{Available: true, NetworkConfined: true} },
		PasswordSet: func() bool { return true },
	}
}

// refusedSandboxFolder is the save/run gate's path rule (#395): a
// filesystem root confines nothing, the home folder or a parent of it
// would hand the run the owner's whole home, and the storage folder —
// either direction of overlap — would hand it NusaShell's own data.
func TestRefusedSandboxFolder(t *testing.T) {
	home := t.TempDir()
	storage := filepath.Join(t.TempDir(), "storage")
	project := filepath.Join(t.TempDir(), "project")

	cases := []struct {
		name   string
		folder string
		want   string // "" means allowed
	}{
		{"project folder", project, ""},
		{"nested project folder", filepath.Join(project, "sub", "dir"), ""},
		{"filesystem root", string(filepath.Separator), "filesystem root"},
		{"home itself", home, "home folder"},
		{"parent of home", filepath.Dir(home), "home folder"},
		{"storage itself", storage, "storage folder"},
		{"parent of storage", filepath.Dir(storage), "storage folder"},
		{"child of storage", filepath.Join(storage, "rooms"), "storage folder"},
		{"sibling of storage", filepath.Join(filepath.Dir(storage), "elsewhere"), ""},
	}
	for _, tc := range cases {
		got := refusedSandboxFolder(tc.folder, home, storage)
		if tc.want == "" {
			if got != "" {
				t.Errorf("%s: refused = %q, want allowed", tc.name, got)
			}
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: refusal = %q, want it to name %q", tc.name, got, tc.want)
		}
	}
}

// confinement.folders is the one folder answer the save gate, the run
// gate, and every confined room's turn share: the project's folders read
// live, and every shape that cannot be confined answers
// sandbox_unavailable.
func TestConfinementFolders(t *testing.T) {
	storage := t.TempDir()
	projectDir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := aggregate.NewProject("p_box", "Box", []string{projectDir}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// No project id, a missing project, and a refused folder each answer
	// the same 409 code with their own reason.
	for name, tc := range map[string]struct {
		repo drepo.Project
		id   string
		want string
	}{
		"no project":     {stubProjectRepo{}, "", "needs a project"},
		"project gone":   {stubProjectRepo{err: apperror.NewNotFoundError("project", nil)}, "p_gone", "no longer exists"},
		"refused folder": {stubProjectRepo{p: mustSandboxProject(t, []string{storage})}, "p_box", "storage folder"},
	} {
		c := &Confinement{Projects: tc.repo, StorageDir: storage}
		_, err := c.folders(t.Context(), tc.id)
		if err == nil {
			t.Fatalf("%s: no refusal", name)
		}
		if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "sandbox_unavailable" {
			t.Fatalf("%s: err = %v, want 409 sandbox_unavailable", name, err)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %q, want it to contain %q", name, err, tc.want)
		}
	}

	// The live answer is the project's folder list.
	c := &Confinement{Projects: stubProjectRepo{p: p}, StorageDir: storage}
	folders, err := c.folders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(folders, []string{projectDir}) {
		t.Fatalf("folders = %v", folders)
	}
}

// TestConfinementFoldersResolvesOutermost is the #395 nested-folder
// rule: a project folder inside another adds nothing, a folder swapped
// for a link to outside the project must not widen the grant to the
// link's target, and every answer is the resolved real path — the same
// list the file tools and exec see.
func TestConfinementFoldersResolvesOutermost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	base := t.TempDir()
	outer := filepath.Join(base, "outer")
	sub := filepath.Join(outer, "sub")
	secret := filepath.Join(base, "secret")
	for _, dir := range []string{outer, secret} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := &Confinement{StorageDir: t.TempDir()}
	real := func(path string) string {
		r, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Clean(r)
	}

	// A real nested folder keeps only the parent.
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	c.Projects = stubProjectRepo{p: mustSandboxProject(t, []string{outer, sub})}
	folders, err := c.folders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{real(outer)}; !slices.Equal(folders, want) {
		t.Fatalf("nested folders = %v, want %v", folders, want)
	}

	// The swap: /outer/sub becomes a link to a folder outside the
	// project. Its parent chain still passes through /outer, so the next
	// turn's grant never reaches the link's target.
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, sub); err != nil {
		t.Fatal(err)
	}
	folders, err = c.folders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{real(outer)}; !slices.Equal(folders, want) {
		t.Fatalf("swapped folders = %v, want %v", folders, want)
	}

	// A lone folder that is itself a link resolves to its target — the
	// refusal rules judge that path.
	c.Projects = stubProjectRepo{p: mustSandboxProject(t, []string{sub})}
	folders, err = c.folders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{real(secret)}; !slices.Equal(folders, want) {
		t.Fatalf("lone link folders = %v, want %v", folders, want)
	}
}

// scope resolves a confined room's turn scope: the project's folders
// read live into the rules and the sandbox's ReadWrite — behind a
// private per-room folder that comes first so HOME and TMPDIR never land
// inside the owner's project — with the scanned runtimes read-only and
// ahead of PATH. A host that cannot confine, or a project that cannot be
// confined, refuses: there is no unconfined fallback.
func TestConfinementScope(t *testing.T) {
	storage := t.TempDir()
	projectDir := filepath.Join(t.TempDir(), "proj")
	p, err := aggregate.NewProject("p_box", "Box", []string{projectDir}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := &Confinement{
		Projects:   stubProjectRepo{p: p},
		StorageDir: storage,
		Home:       t.TempDir(),
		Probe: func() sandbox.Capabilities {
			return sandbox.Capabilities{Available: true, NetworkConfined: true}
		},
		PasswordSet: func() bool { return true },
		Runtimes: func() []toolchain.Runtime {
			return []toolchain.Runtime{{
				Name: "python", Command: "python3",
				Exe: "/r/bin/python3", Bin: "/r/bin", Root: "/r",
			}}
		},
	}

	conv := markedConv(t, "p_box", projectDir)
	scope, err := c.scope(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(storage, "automation-sandbox", conv.ID())
	wantRW := []string{private, projectDir}
	if !slices.Equal(scope.Sandbox.ReadWrite, wantRW) {
		t.Fatalf("ReadWrite = %v, want private-first %v", scope.Sandbox.ReadWrite, wantRW)
	}
	if !slices.Equal(scope.Rules.Folders, []string{projectDir}) {
		t.Fatalf("rules folders = %v", scope.Rules.Folders)
	}
	for _, tool := range []valueobject.AccessCategory{
		valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessNetwork,
	} {
		if !slices.Contains(scope.Rules.Tools, tool) {
			t.Fatalf("rules tools = %v, missing %v", scope.Rules.Tools, tool)
		}
	}
	wantRO := []string{"/r", "/r/bin/python3"}
	if !slices.Equal(scope.Sandbox.ReadOnly, wantRO) {
		t.Fatalf("ReadOnly = %v, want %v", scope.Sandbox.ReadOnly, wantRO)
	}
	if !slices.Equal(scope.Sandbox.Path, []string{"/r/bin"}) {
		t.Fatalf("Path = %v", scope.Sandbox.Path)
	}

	// A host that cannot confine refuses the turn outright.
	c.Probe = func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: false, Reason: "no landlock"}
	}
	if _, err := c.scope(t.Context(), conv); err == nil {
		t.Fatal("unavailable host produced a scope")
	} else if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "sandbox_unavailable" {
		t.Fatalf("unavailable host err = %v", err)
	}
	c.Probe = func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: true, NetworkConfined: true}
	}

	// A project that cannot be confined refuses the same way — and the
	// folders are read live, so a project edited into a refused folder
	// between runs refuses the next turn exactly like a bad save.
	c.Projects = stubProjectRepo{p: mustSandboxProject(t, []string{string(filepath.Separator)})}
	if _, err := c.scope(t.Context(), conv); err == nil {
		t.Fatal("refused folder produced a scope")
	}
	c.Projects = stubProjectRepo{p: mustSandboxProject(t, []string{filepath.Join(storage, "data")})}
	if _, err := c.scope(t.Context(), conv); err == nil {
		t.Fatal("storage-overlapping folder produced a scope")
	}
	c.Projects = stubProjectRepo{p: p}

	// And an ordinary room's turn runs unbound, with or without a
	// confinement wired.
	plain, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	for _, deps := range []Deps{{Confinement: c}, {}} {
		ctx, err := deps.bindRoomPolicy(t.Context(), plain)
		if err != nil {
			t.Fatal(err)
		}
		if _, scoped := dservice.ContactAccessFrom(ctx); scoped {
			t.Fatal("an ordinary room was bound to access rules")
		}
		if _, sandboxed := dservice.SandboxFrom(ctx); sandboxed {
			t.Fatal("an ordinary room was bound to a sandbox")
		}
		if _, listed := dservice.ToolAllowlistFrom(ctx); listed {
			t.Fatal("an ordinary room was bound to a tool allowlist")
		}
	}
}

// The marks-to-tools decision: a confined room gets exactly the
// sandboxed surface — independent of the host's exec capability, because
// exec is admitted by the bound sandbox scope — and every other room
// stays unbound.
func TestRoomToolAllowlistMarks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		marks valueobject.RoomMarks
		want  []string
		bound bool
	}{
		{"sandboxed", valueobject.RoomMarks{Sandboxed: true}, dservice.SandboxedRoomTools, true},
		{"owner", valueobject.RoomMarks{}, nil, false},
		{"resident", valueobject.RoomMarks{Resident: true}, nil, false},
		{"watch", valueobject.RoomMarks{WatchOf: "res"}, nil, false},
		{"sidekick", valueobject.RoomMarks{SidekickOf: "lead"}, nil, false},
	} {
		got, bound := dservice.RoomToolAllowlist(tc.marks)
		if bound != tc.bound || !slices.Equal(got, tc.want) {
			t.Errorf("%s: RoomToolAllowlist = %v, %v; want %v, %v", tc.name, got, bound, tc.want, tc.bound)
		}
	}
}

// confinement.execVerdict is the sandbox capability probe with the probe
// and the owner-password check injected as facts: unavailable rides its
// reason through, an unconfined network is offered only with an owner
// password set — without one the local API would answer the confined
// command unauthenticated — and a confined network is offered either
// way.
func TestConfinementExecVerdict(t *testing.T) {
	unavailable := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: false, Reason: "no landlock"}
	}
	noNet := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: true, NetworkConfined: false}
	}
	net := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: true, NetworkConfined: true}
	}

	// Not available: the probe's reason rides through.
	c := &Confinement{Probe: unavailable, PasswordSet: func() bool { return true }}
	if ok, reason := c.Available(); ok || reason != "no landlock" {
		t.Fatalf("unavailable = %v, %q", ok, reason)
	}
	// Available, network not confined, no owner password: refused with
	// the API-reach reason.
	c = &Confinement{Probe: noNet, PasswordSet: func() bool { return false }}
	if ok, reason := c.Available(); ok || !strings.Contains(reason, "owner password") {
		t.Fatalf("unconfined-network = %v, %q", ok, reason)
	}
	// Same host with an owner password: offered, network open.
	c.PasswordSet = func() bool { return true }
	if ok, _ := c.Available(); !ok {
		t.Fatal("passworded host refused exec")
	}
	// Network confined: offered with or without a password.
	for _, required := range []bool{false, true} {
		c = &Confinement{Probe: net, PasswordSet: func() bool { return required }}
		if ok, _ := c.Available(); !ok {
			t.Fatalf("confined-network (required=%v) refused", required)
		}
	}
	// A nil confinement and a missing probe both refuse with the one text.
	var nilC *Confinement
	if ok, reason := nilC.Available(); ok || reason != "sandboxed runs are unavailable" {
		t.Fatalf("nil confinement = %v, %q", ok, reason)
	}
	if ok, reason := (&Confinement{}).Available(); ok || reason != "sandboxed runs are unavailable" {
		t.Fatalf("probe-less confinement = %v, %q", ok, reason)
	}
}

// A nil confinement fails closed on the turn path: a confined room's
// turn is refused with sandbox_unavailable before any provider call.
func TestNilConfinementRefusesTurn(t *testing.T) {
	workspace := t.TempDir()
	d := hydrationDeps(t, &selectionSpy{})
	conv := seedRoom(t, d.Convs, "marked", "run")
	if err := conv.SetProject("p_box"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(workspace)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	err := d.runTurn(t.Context(), "marked", conv, EnvironmentBundle{DefaultRoot: workspace}, nil, entity.Model{}, &selectionSpy{}, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("confined turn ran without a confinement")
	}
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "sandbox_unavailable" {
		t.Fatalf("err = %v, want 409 sandbox_unavailable", err)
	}
}

// The same nil confinement refuses a compaction of a confined room.
func TestNilConfinementRefusesCompaction(t *testing.T) {
	svc := &captureSvc{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	conv := seedExchangedRoom(t, d.Convs, "marked", "hi")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := conv.SetProject("p_box"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	j := &Compact{Deps: d, Ctx: t.Context()}
	j.Result = make(chan error, 1)
	j.Bind("marked", nil)
	err := j.Execute(t.Context())
	if err == nil {
		t.Fatal("confined compaction ran without a confinement")
	}
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "sandbox_unavailable" {
		t.Fatalf("err = %v, want 409 sandbox_unavailable", err)
	}
}

// The turn's ctx reaches the folder read: a canceled ctx fails the scope
// resolution with the cancellation itself, which the turn classifiers
// read as an interruption, not a failure.
func TestConfinementScopeHonorsCanceledCtx(t *testing.T) {
	c := &Confinement{
		Projects:   stubProjectRepo{err: context.Canceled},
		StorageDir: t.TempDir(),
		Probe:      func() sandbox.Capabilities { return sandbox.Capabilities{Available: true, NetworkConfined: true} },
	}
	conv := markedConv(t, "p_box", t.TempDir())
	_, err := c.scope(t.Context(), conv)
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("err = %v, want the ctx cancellation", err)
	}
}

var _ drepo.Project = stubProjectRepo{}
