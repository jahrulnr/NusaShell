package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
)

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

// sandboxProjectRepo is a drepo.Project that answers one project or a
// scripted error — the folder-resolution paths need both.
type sandboxProjectRepo struct {
	p   *aggregate.Project
	err error
}

func (f sandboxProjectRepo) Create(context.Context, *aggregate.Project) error { return nil }
func (f sandboxProjectRepo) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (f sandboxProjectRepo) Get(context.Context, string) (*aggregate.Project, error) {
	return f.p, f.err
}
func (f sandboxProjectRepo) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (f sandboxProjectRepo) Delete(context.Context, string) error              { return nil }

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

// sandboxFolders is the one folder answer the save gate, the run gate,
// and every marked room's turn share: the project's folders read live,
// and every shape that cannot be confined answers sandbox_unavailable.
func TestSandboxFolders(t *testing.T) {
	eng := &engine{storageDir: t.TempDir()}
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
		"no project":     {sandboxProjectRepo{}, "", "needs a project"},
		"project gone":   {sandboxProjectRepo{err: apperror.NewNotFoundError("project", nil)}, "p_gone", "no longer exists"},
		"refused folder": {sandboxProjectRepo{p: mustSandboxProject(t, []string{eng.storageDir})}, "p_box", "storage folder"},
	} {
		eng.projectRepo = tc.repo
		_, err := eng.sandboxFolders(t.Context(), tc.id)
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
	eng.projectRepo = sandboxProjectRepo{p: p}
	folders, err := eng.sandboxFolders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(folders, []string{projectDir}) {
		t.Fatalf("folders = %v", folders)
	}
}

// TestSandboxFoldersResolvesOutermost is the #395 nested-folder rule: a
// project folder inside another adds nothing, a folder swapped for a
// link to outside the project must not widen the grant to the link's
// target, and every answer is the resolved real path — the same list
// the file tools and exec see.
func TestSandboxFoldersResolvesOutermost(t *testing.T) {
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
	eng := &engine{storageDir: t.TempDir()}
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
	eng.projectRepo = sandboxProjectRepo{p: mustSandboxProject(t, []string{outer, sub})}
	folders, err := eng.sandboxFolders(t.Context(), "p_box")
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
	folders, err = eng.sandboxFolders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{real(outer)}; !slices.Equal(folders, want) {
		t.Fatalf("swapped folders = %v, want %v", folders, want)
	}

	// A lone folder that is itself a link resolves to its target — the
	// refusal rules judge that path.
	eng.projectRepo = sandboxProjectRepo{p: mustSandboxProject(t, []string{sub})}
	folders, err = eng.sandboxFolders(t.Context(), "p_box")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{real(secret)}; !slices.Equal(folders, want) {
		t.Fatalf("lone link folders = %v, want %v", folders, want)
	}
}

// markedScope resolves a marked room's confinement: the project's
// folders read live into the rules and the sandbox's ReadWrite — behind
// a private per-room folder that comes first so HOME and TMPDIR never
// land inside the owner's project — with the scanned runtimes read-only
// and ahead of PATH. A host that cannot confine, or a project that
// cannot be confined, refuses: there is no unconfined fallback.
func TestMarkedScope(t *testing.T) {
	storage := t.TempDir()
	projectDir := filepath.Join(t.TempDir(), "proj")
	p, err := aggregate.NewProject("p_box", "Box", []string{projectDir}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	eng := &engine{
		projectRepo: sandboxProjectRepo{p: p},
		storageDir:  storage,
	}
	old := scanRuntimes
	t.Cleanup(func() { scanRuntimes = old })
	scanRuntimes = func(string) []toolchain.Runtime {
		return []toolchain.Runtime{{
			Name: "python", Command: "python3",
			Exe: "/r/bin/python3", Bin: "/r/bin", Root: "/r",
		}}
	}

	conv := markedConv(t, "p_box", projectDir)
	execOK := appskill.BuildExec{Available: true, NetworkConfined: true}

	scope, ok, err := eng.markedScope(conv, execOK)
	if err != nil || !ok {
		t.Fatalf("markedScope = %+v, %v, %v", scope, ok, err)
	}
	if scope.Sandbox == nil {
		t.Fatal("marked scope carries no sandbox")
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
	if _, _, err := eng.markedScope(conv, appskill.BuildExec{Reason: "no landlock"}); err == nil {
		t.Fatal("unavailable exec produced a scope")
	} else if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "sandbox_unavailable" {
		t.Fatalf("unavailable exec err = %v", err)
	}

	// A project that cannot be confined refuses the same way — and the
	// folders are read live, so a project edited into a refused folder
	// between runs refuses the next turn exactly like a bad save.
	eng.projectRepo = sandboxProjectRepo{p: mustSandboxProject(t, []string{string(filepath.Separator)})}
	if _, _, err := eng.markedScope(conv, execOK); err == nil {
		t.Fatal("refused folder produced a scope")
	}
	eng.projectRepo = sandboxProjectRepo{p: mustSandboxProject(t, []string{filepath.Join(storage, "data")})}
	if _, _, err := eng.markedScope(conv, execOK); err == nil {
		t.Fatal("storage-overlapping folder produced a scope")
	}
	eng.projectRepo = sandboxProjectRepo{p: p}

	// And an ordinary room resolves nothing.
	plain, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := eng.roomScope(plain); err != nil || ok {
		t.Fatalf("plain room scope = %v, %v", ok, err)
	}
}

// The allowlister gives a marked room exactly the sandboxed surface —
// independent of the host's exec capability, because exec is admitted by
// the bound sandbox scope, not by the allowlist's builder carve-out.
func TestRoomToolAllowlisterMarked(t *testing.T) {
	conv := markedConv(t, "p_box", "/proj")
	for _, exec := range []bool{true, false} {
		tools, ok := roomToolAllowlister(func() bool { return exec })(conv)
		if !ok || !slices.Equal(tools, dservice.SandboxedRoomTools) {
			t.Fatalf("marked tools (exec host=%v) = %v, %v", exec, tools, ok)
		}
	}
}
