package reposkill

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakePaths is the path language one test machine speaks.
type fakePaths struct{ windows bool }

func (p fakePaths) Expand(context.Context, string) (string, error) { return "", nil }
func (p fakePaths) IsAbs(name string) bool {
	return strings.HasPrefix(name, "/") || (p.windows && len(name) > 1 && name[1] == ':')
}
func (p fakePaths) Clean(name string) string { return path.Clean(name) }
func (p fakePaths) Join(elem ...string) string {
	if p.windows {
		return strings.Join(elem, "\\")
	}
	return path.Join(elem...)
}
func (p fakePaths) Dir(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		return name[:i]
	}
	return name
}
func (p fakePaths) Base(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		return name[i+1:]
	}
	return name
}
func (p fakePaths) ToSlash(name string) string { return strings.ReplaceAll(name, "\\", "/") }
func (p fakePaths) Rel(base, target string) (string, bool) {
	if target == base {
		return ".", true
	}
	if strings.HasPrefix(target, strings.TrimSuffix(base, "/")+"/") {
		return strings.TrimPrefix(target, strings.TrimSuffix(base, "/")+"/"), true
	}
	return "", false
}

// fakeSession serves one fstest.MapFS tree as a workspace session. Its
// Entries is never consulted by the overlay: a folder version control
// would ignore is still found, because the scan opens the tree itself.
type fakeSession struct {
	fsys fstest.MapFS
}

func (s *fakeSession) FS() fs.FS { return s.fsys }
func (s *fakeSession) CreateFile(string) (io.WriteCloser, error) {
	panic("read-only session")
}
func (s *fakeSession) Stat(name string) (fs.FileInfo, error) { return fs.Stat(s.fsys, name) }
func (s *fakeSession) OpenRegular(name string) (io.ReadCloser, fs.FileInfo, error) {
	info, err := fs.Stat(s.fsys, name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("not a regular file")}
	}
	f, err := s.fsys.Open(name)
	if err != nil {
		return nil, nil, err
	}
	return f, info, nil
}
func (s *fakeSession) ReadFile(name string) ([]byte, error) { return fs.ReadFile(s.fsys, name) }
func (s *fakeSession) WriteFile(string, []byte, fs.FileMode) error {
	panic("read-only session")
}
func (s *fakeSession) MkdirAll(string, fs.FileMode) error { panic("read-only session") }
func (s *fakeSession) AttachmentURI(name string) string   { return name }
func (s *fakeSession) Close() error                       { return nil }

// fakeWorkspace is the remote machine's Workspace port over an
// in-memory tree. opens counts Open calls so a test can see how many
// scans ran; fail, when set, answers every Open with it.
type fakeWorkspace struct {
	mu    sync.Mutex
	fsys  fstest.MapFS
	paths drepo.Paths
	opens int
	fail  error
}

func (w *fakeWorkspace) Paths() drepo.Paths { return w.paths }
func (w *fakeWorkspace) CheckRoot(string) (string, error) {
	return "", errors.New("unused")
}
func (w *fakeWorkspace) Open(_ context.Context, _ string) (drepo.WorkspaceSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.opens++
	if w.fail != nil {
		return nil, w.fail
	}
	// The session is the machine's tree; the workspace argument selects
	// the cache slot and the display path, never the file root.
	return &fakeSession{fsys: w.fsys}, nil
}
func (w *fakeWorkspace) OpenAnchor(context.Context, string) (drepo.WorkspaceSession, string, error) {
	return nil, "", errors.New("unused")
}
func (w *fakeWorkspace) OpenHost(context.Context, string) (io.ReadCloser, fs.FileInfo, error) {
	return nil, nil, errors.New("unused")
}
func (w *fakeWorkspace) HostURI(string) string { return "" }
func (w *fakeWorkspace) Entries(context.Context, string, func(string, bool) error) error {
	// The overlay never asks the version-control-aware listing: an
	// ignored .agents folder must still be found.
	return errors.New("Entries must not serve the skill scan")
}
func (w *fakeWorkspace) Scan(context.Context, string, drepo.TextScan, func(string, []byte) error) error {
	return errors.New("unused")
}

func (w *fakeWorkspace) openCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.opens
}

func newFakeWorkspace(files map[string]string) *fakeWorkspace {
	fsys := fstest.MapFS{}
	for name, data := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return &fakeWorkspace{fsys: fsys, paths: fakePaths{}}
}

func skillDoc(name, description string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\nbody\n"
}

// baseCatalog is a fixed base catalog for the overlay tests.
type baseCatalog struct {
	catalog drepo.SkillCatalog
	err     error
}

func (b baseCatalog) List(context.Context, string) (drepo.SkillCatalog, error) {
	return b.catalog, b.err
}
func (b baseCatalog) Read(_ context.Context, _ string, name string) (drepo.Skill, string, error) {
	for _, s := range b.catalog.Skills {
		if s.Name == name {
			return s, "base body of " + name, nil
		}
	}
	return drepo.Skill{}, "", errors.New("unknown skill " + name)
}

func baseWith(skills ...drepo.Skill) baseCatalog {
	return baseCatalog{catalog: drepo.SkillCatalog{Skills: skills}}
}

func names(c drepo.SkillCatalog) []string {
	out := make([]string, 0, len(c.Skills))
	for _, s := range c.Skills {
		out = append(out, s.Name)
	}
	slices.Sort(out)
	return out
}

func TestRemoteListsWorkspaceSkills(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md":         skillDoc("demo", "a demo skill"),
		".agents/skills/nested/deep/SKILL.md":  "not direct — ignored",
		".agents/skills/not-a-skill/README.md": "no SKILL.md — ignored",
		".agents/skills/broken/SKILL.md":       "no frontmatter at all",
	})
	r := NewRemote(baseWith(drepo.Skill{Name: "base-one", Source: string(enum.SkillRootBuiltin)}), ws)
	catalog, err := r.List(t.Context(), "/remote/ws")
	if err != nil {
		t.Fatal(err)
	}
	got := names(catalog)
	if !slices.Equal(got, []string{"base-one", "demo"}) {
		t.Fatalf("skills = %v", got)
	}
	var demo drepo.Skill
	for _, s := range catalog.Skills {
		if s.Name == "demo" {
			demo = s
		}
	}
	if demo.Source != string(enum.SkillRootWorkspace) {
		t.Fatalf("source = %q, want workspace", demo.Source)
	}
	if demo.Path != "/remote/ws/.agents/skills/demo/SKILL.md" {
		t.Fatalf("path = %q", demo.Path)
	}
	if demo.Description != "a demo skill" || demo.Digest == "" {
		t.Fatalf("skill = %+v", demo)
	}
	if len(catalog.Diagnostics) != 1 || !strings.Contains(catalog.Diagnostics[0], "broken/SKILL.md") {
		t.Fatalf("diagnostics = %v, want the broken skill named", catalog.Diagnostics)
	}
}

// A workspace skill of the same declared name overrides the base one —
// the same precedence the local scan gives the workspace root.
func TestRemoteWorkspaceSkillOverridesBase(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/shared/SKILL.md": skillDoc("shared", "the workspace version"),
	})
	r := NewRemote(baseWith(drepo.Skill{Name: "shared", Description: "the base version", Source: string(enum.SkillRootBuiltin)}), ws)
	catalog, err := r.List(t.Context(), "/ws")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 1 {
		t.Fatalf("skills = %+v", catalog.Skills)
	}
	s := catalog.Skills[0]
	if s.Description != "the workspace version" || s.Source != string(enum.SkillRootWorkspace) {
		t.Fatalf("skill = %+v, want the workspace entry to win", s)
	}
}

// The reported path speaks the machine's own path language — a Windows
// workspace keeps backslashes.
func TestRemoteWindowsPaths(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "a demo skill"),
	})
	ws.paths = fakePaths{windows: true}
	r := NewRemote(baseCatalog{}, ws)
	catalog, err := r.List(t.Context(), `C:\work\app`)
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 1 {
		t.Fatalf("skills = %+v", catalog.Skills)
	}
	want := `C:\work\app\.agents\skills\demo\SKILL.md`
	if catalog.Skills[0].Path != want {
		t.Fatalf("path = %q, want %q", catalog.Skills[0].Path, want)
	}
}

// Two lists inside the TTL cost one scan; past it, the next list scans
// again.
func TestRemoteScanCache(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "a demo skill"),
	})
	r := NewRemote(baseCatalog{}, ws)
	now := time.Now()
	r.now = func() time.Time { return now }
	for range 2 {
		if _, err := r.List(t.Context(), "/ws"); err != nil {
			t.Fatal(err)
		}
	}
	if got := ws.openCount(); got != 1 {
		t.Fatalf("opens = %d after two lists, want 1", got)
	}
	now = now.Add(remoteCacheTTL + time.Second)
	if _, err := r.List(t.Context(), "/ws"); err != nil {
		t.Fatal(err)
	}
	if got := ws.openCount(); got != 2 {
		t.Fatalf("opens = %d after expiry, want 2", got)
	}
}

// Concurrent callers share the one in-flight scan.
func TestRemoteScanSingleFlight(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "a demo skill"),
	})
	r := NewRemote(baseCatalog{}, ws)
	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = r.List(context.Background(), "/ws")
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := ws.openCount(); got != 1 {
		t.Fatalf("opens = %d for %d callers, want the shared flight's one scan", got, callers)
	}
}

// A machine that cannot be reached after a good scan serves the last
// known remote part plus a diagnostic — skills never appear removed.
func TestRemoteDisconnectServesStale(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "a demo skill"),
	})
	r := NewRemote(baseWith(drepo.Skill{Name: "base-one"}), ws)
	catalog, err := r.List(t.Context(), "/ws")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(catalog); !slices.Equal(got, []string{"base-one", "demo"}) {
		t.Fatalf("first list = %v", got)
	}

	ws.mu.Lock()
	ws.fail = errors.New("connection refused")
	ws.mu.Unlock()
	now := time.Now()
	r.now = func() time.Time { return now }
	now = now.Add(remoteCacheTTL + time.Second) // past the TTL: a fresh attempt fails
	catalog, err = r.List(t.Context(), "/ws")
	if err != nil {
		t.Fatalf("list must not fail for an unreachable machine: %v", err)
	}
	if got := names(catalog); !slices.Equal(got, []string{"base-one", "demo"}) {
		t.Fatalf("stale list = %v, want the last known remote part", got)
	}
	if len(catalog.Diagnostics) == 0 || !strings.Contains(catalog.Diagnostics[0], "connection refused") {
		t.Fatalf("diagnostics = %v, want the reachability failure named", catalog.Diagnostics)
	}
}

// With nothing known about the machine, an unreachable one serves the
// base catalog with the diagnostic.
func TestRemoteDisconnectWithoutHistory(t *testing.T) {
	ws := newFakeWorkspace(nil)
	ws.fail = errors.New("connection refused")
	r := NewRemote(baseWith(drepo.Skill{Name: "base-one"}), ws)
	catalog, err := r.List(t.Context(), "/ws")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(catalog); !slices.Equal(got, []string{"base-one"}) {
		t.Fatalf("skills = %v, want the base catalog alone", got)
	}
	if len(catalog.Diagnostics) == 0 {
		t.Fatal("no diagnostic for the unreachable machine")
	}
}

// A missing .agents/skills folder is simply no skills — no diagnostic.
func TestRemoteMissingFolder(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{"other/file.txt": "x"})
	r := NewRemote(baseWith(drepo.Skill{Name: "base-one"}), ws)
	catalog, err := r.List(t.Context(), "/ws")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(catalog); !slices.Equal(got, []string{"base-one"}) {
		t.Fatalf("skills = %v", got)
	}
	if len(catalog.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none for a missing folder", catalog.Diagnostics)
	}
}

// Read answers a workspace skill's text live from the machine; every
// other name goes to the base catalog.
func TestRemoteRead(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "a demo skill"),
	})
	base := baseWith(drepo.Skill{Name: "base-one"})
	r := NewRemote(base, ws)

	skill, text, err := r.Read(t.Context(), "/ws", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Name != "demo" || skill.Source != string(enum.SkillRootWorkspace) {
		t.Fatalf("skill = %+v", skill)
	}
	if !strings.Contains(text, "body") {
		t.Fatalf("text = %q", text)
	}

	// The file is read live: an edit after the scan is what Read returns.
	ws.fsys[".agents/skills/demo/SKILL.md"] = &fstest.MapFile{Data: []byte(skillDoc("demo", "a demo skill") + "\nedited live\n")}
	_, text, err = r.Read(t.Context(), "/ws", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "edited live") {
		t.Fatalf("read did not see the live file: %q", text)
	}

	skill, text, err = r.Read(t.Context(), "/ws", "base-one")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Name != "base-one" || text != "base body of base-one" {
		t.Fatalf("base read = %+v %q", skill, text)
	}
}

// A workspace skill that vanished since the scan falls through to the
// base catalog under the same name.
func TestRemoteReadVanishedSkillFallsToBase(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/shared/SKILL.md": skillDoc("shared", "workspace version"),
	})
	r := NewRemote(baseWith(drepo.Skill{Name: "shared", Source: string(enum.SkillRootBuiltin)}), ws)
	if _, _, err := r.Read(t.Context(), "/ws", "shared"); err != nil {
		t.Fatal(err)
	}
	delete(ws.fsys, ".agents/skills/shared/SKILL.md")
	// The cached scan still names the skill; the live read misses and the
	// base answers.
	skill, _, err := r.Read(t.Context(), "/ws", "shared")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Source != string(enum.SkillRootBuiltin) {
		t.Fatalf("skill = %+v, want the base entry after the remote file left", skill)
	}
}

// The workspace argument picks the cache slot: two workspaces on one
// overlay scan separately.
func TestRemoteCachesPerWorkspace(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/one/SKILL.md": skillDoc("one", "a skill"),
	})
	r := NewRemote(baseCatalog{}, ws)
	for _, dir := range []string{"/a", "/b"} {
		if _, err := r.List(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := r.List(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
	}
	if got := ws.openCount(); got != 2 {
		t.Fatalf("opens = %d, want one scan per workspace", got)
	}
}

// A skill saved on the machine after the cache filled is readable at
// once: a cached miss earns one fresh scan before the base catalog is
// asked, so "unknown" never outlives the save by the cache's TTL.
func TestRemoteReadSeesSkillAddedAfterList(t *testing.T) {
	ws := newFakeWorkspace(nil)
	r := NewRemote(baseWith(drepo.Skill{Name: "base-one"}), ws)
	if _, err := r.List(t.Context(), "/ws"); err != nil {
		t.Fatal(err)
	}
	ws.fsys[".agents/skills/late/SKILL.md"] = &fstest.MapFile{Data: []byte(skillDoc("late", "saved moments ago"))}

	skill, text, err := r.Read(t.Context(), "/ws", "late")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Name != "late" || skill.Source != string(enum.SkillRootWorkspace) {
		t.Fatalf("skill = %+v", skill)
	}
	if !strings.Contains(text, "body") {
		t.Fatalf("text = %q", text)
	}
	// One scan for the list, one fresh scan for the miss, one live read.
	if got := ws.openCount(); got != 3 {
		t.Fatalf("opens = %d, want 3", got)
	}
}

// The same fresh scan lets a just-saved workspace skill override a base
// skill of the same name instead of the base answering the read.
func TestRemoteReadOverrideAddedAfterList(t *testing.T) {
	ws := newFakeWorkspace(nil)
	r := NewRemote(baseWith(drepo.Skill{Name: "shared", Source: string(enum.SkillRootBuiltin)}), ws)
	if _, err := r.List(t.Context(), "/ws"); err != nil {
		t.Fatal(err)
	}
	ws.fsys[".agents/skills/shared/SKILL.md"] = &fstest.MapFile{Data: []byte(skillDoc("shared", "workspace version"))}

	skill, text, err := r.Read(t.Context(), "/ws", "shared")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Source != string(enum.SkillRootWorkspace) || strings.Contains(text, "base body") {
		t.Fatalf("read = %+v %q, want the workspace skill", skill, text)
	}
}

// An edited file reads back with the new digest and frontmatter, not the
// scan's stale row: readLive rebuilds the metadata from the bytes it
// just fetched.
func TestRemoteReadReturnsFreshDigest(t *testing.T) {
	ws := newFakeWorkspace(map[string]string{
		".agents/skills/demo/SKILL.md": skillDoc("demo", "first description"),
	})
	r := NewRemote(baseCatalog{}, ws)
	skill, _, err := r.Read(t.Context(), "/ws", "demo")
	if err != nil {
		t.Fatal(err)
	}
	first := skill.Digest

	ws.fsys[".agents/skills/demo/SKILL.md"] = &fstest.MapFile{Data: []byte(skillDoc("demo", "second description"))}
	skill, text, err := r.Read(t.Context(), "/ws", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Digest == first {
		t.Fatal("digest did not move with the edited file")
	}
	if skill.Digest != valueobject.SkillDigest(string([]byte(skillDoc("demo", "second description")))) {
		t.Fatalf("digest = %q, want the live file's", skill.Digest)
	}
	if skill.Description != "second description" || !strings.Contains(text, "second description") {
		t.Fatalf("skill = %+v text = %q", skill, text)
	}
}
