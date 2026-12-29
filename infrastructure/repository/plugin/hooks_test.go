package repoplugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

func writeTreeFile(t *testing.T, dir, rel, text string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func mustDigest(t *testing.T, r *Repository, dir string) string {
	t.Helper()
	digest, err := r.Digest(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 64 {
		t.Fatalf("digest %q is not a hex sha256", digest)
	}
	return digest
}

// TestDigestTracksEveryFileChange pins ADR-0023 §9: the digest answers the
// package's content — an edit, an added file, a rename, a nested script's
// change, and a removal each move it, and an unchanged tree answers the same
// digest again.
func TestDigestTracksEveryFileChange(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	writeTreeFile(t, dir, "a.txt", "one")
	writeTreeFile(t, dir, "hooks/check.sh", "#!/bin/sh\necho hi\n")
	seen := map[string]string{}
	step := func(name string) {
		t.Helper()
		digest := mustDigest(t, r, dir)
		if prev, dup := seen[digest]; dup {
			t.Fatalf("digest after %q equals the digest after %q", name, prev)
		}
		seen[digest] = name
	}
	step("base")
	base := mustDigest(t, r, dir)
	if again := mustDigest(t, r, dir); again != base {
		t.Fatal("the same tree answered two digests")
	}
	writeTreeFile(t, dir, "a.txt", "two")
	bumpMtime(t, filepath.Join(dir, "a.txt"), time.Minute)
	step("edit")
	writeTreeFile(t, dir, "b.txt", "x")
	step("add")
	if err := os.Rename(filepath.Join(dir, "b.txt"), filepath.Join(dir, "c.txt")); err != nil {
		t.Fatal(err)
	}
	step("rename")
	writeTreeFile(t, dir, "hooks/check.sh", "#!/bin/sh\necho hi again\n")
	bumpMtime(t, filepath.Join(dir, "hooks", "check.sh"), 2*time.Minute)
	step("nested script edit")
	if err := os.Remove(filepath.Join(dir, "c.txt")); err != nil {
		t.Fatal(err)
	}
	step("remove")
}

// bumpMtime moves a file's modification time forward: the digest cache keys
// on the walk's paths, sizes, and modification times, and the filesystem
// clock is too coarse for two quick writes of the same size to differ.
func bumpMtime(t *testing.T, path string, after time.Duration) {
	t.Helper()
	later := time.Now().Add(after)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

// TestDigestSkipsGitAndPycacheButCountsNodeModules pins the exclusions
// (ADR-0023 §9): .git and __pycache__ at any depth do not count and neither
// does a file's mode, while node_modules does — it is code the package brings
// in, so an update must not deliver new code through it while the owner's
// answer stays.
func TestDigestSkipsGitAndPycacheButCountsNodeModules(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	writeTreeFile(t, dir, "a.txt", "one")
	base := mustDigest(t, r, dir)
	writeTreeFile(t, dir, ".git/config", "[core]\n")
	writeTreeFile(t, dir, "__pycache__/mod.pyc", "pyc")
	writeTreeFile(t, dir, "sub/__pycache__/x.pyc", "x")
	if got := mustDigest(t, r, dir); got != base {
		t.Fatalf(".git or __pycache__ changed the digest: %s != %s", got, base)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := mustDigest(t, r, dir); got != base {
			t.Fatalf("a mode change moved the digest: %s != %s", got, base)
		}
	}
	prev := base
	next := func(state string) {
		t.Helper()
		digest := mustDigest(t, r, dir)
		if digest == prev {
			t.Fatalf("%s did not move the digest", state)
		}
		prev = digest
	}
	writeTreeFile(t, dir, "node_modules/pkg/index.js", "module.exports = 1\n")
	next("a node_modules file")
	writeTreeFile(t, dir, "node_modules/pkg/index.js", "module.exports = 2\n")
	bumpMtime(t, filepath.Join(dir, "node_modules", "pkg", "index.js"), time.Minute)
	next("a changed node_modules file")
	writeTreeFile(t, dir, "node_modules/pkg/nested/more.js", "nested\n")
	next("a nested node_modules file")
	writeTreeFile(t, dir, "node_modules/pkg/nested/more.js", "nested again\n")
	bumpMtime(t, filepath.Join(dir, "node_modules", "pkg", "nested", "more.js"), 2*time.Minute)
	next("a changed nested node_modules file")
}

// TestDigestCountsSymlinksByTargetText pins the symlink rule: a symlink
// contributes its target text and is never followed, so a file outside the
// tree that it points at never moves the digest; re-pointing it does.
func TestDigestCountsSymlinksByTargetText(t *testing.T) {
	r, _ := openRepository(t)
	outside := t.TempDir()
	target := writeTreeFile(t, outside, "target.txt", "outside")
	dir := t.TempDir()
	writeTreeFile(t, dir, "a.txt", "one")
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	base := mustDigest(t, r, dir)
	if err := os.WriteFile(target, []byte("changed outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := mustDigest(t, r, dir); got != base {
		t.Fatal("a symlink's target content changed the digest")
	}
	if err := os.Remove(filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if got := mustDigest(t, r, dir); got == base {
		t.Fatal("re-pointing a symlink did not move the digest")
	}
}

// TestDigestCacheNoticesSameSizeEditAndConcurrentReads pins the cache: the
// walk's fingerprint (paths, sizes, modification times) is what it keys on,
// so a same-size edit with a later mtime is re-read, and concurrent turns
// reading it do not race.
func TestDigestCacheNoticesSameSizeEditAndConcurrentReads(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	path := writeTreeFile(t, dir, "a.txt", "aaaa")
	base := mustDigest(t, r, dir)
	if again := mustDigest(t, r, dir); again != base {
		t.Fatal("warm cache answered another digest")
	}
	if err := os.WriteFile(path, []byte("bbbb"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	edited := mustDigest(t, r, dir)
	if edited == base {
		t.Fatal("the cached digest missed a same-size edit")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.Digest(context.Background(), dir)
			if err != nil {
				t.Errorf("concurrent digest: %v", err)
				return
			}
			if got != edited {
				t.Errorf("concurrent digest = %s, want %s", got, edited)
			}
		}()
	}
	wg.Wait()
}

// TestReadHooksParsesFilesAndInlineDocuments pins ADR-0023 §9: every declared
// hook file and every inline document is parsed, an inline document without
// a "hooks" key but with an event at the top is the inside of "hooks", and
// every Ignored.Where starts with its document's path — "manifest" for an
// inline one.
func TestReadHooksParsesFilesAndInlineDocuments(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	writeTreeFile(t, dir, "hooks/hooks.json", `{"hooks":{
		"PreToolUse":[{"matcher":"exec","hooks":[
			{"type":"command","command":"check.sh"},
			{"type":"command","command":"args.sh","args":["--read-only"]}
		]}],
		"SessionStart":[{"hooks":[{"type":"command","command":"ignored.sh"}]}]
	}}`)
	writeTreeFile(t, dir, "hooks/extra.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"stop.sh"}]}]}}`)
	components := valueobject.PluginComponents{
		Hooks: []string{"hooks/hooks.json", "hooks/extra.json"},
		HooksInline: []json.RawMessage{
			json.RawMessage(`{"PostToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"inline.sh"}]}]}`),
			json.RawMessage(`{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"wrapped.sh"}]}]}}`),
			json.RawMessage(`{"PreToolUse":[{"hooks":[{"type":"command","command":"if.sh","if":"Write"}]}]}`),
		},
	}
	got, err := r.ReadHooks(context.Background(), dir, components)
	if err != nil {
		t.Fatal(err)
	}
	if got.Problem != nil {
		t.Fatalf("problem: %+v", got.Problem)
	}
	commands := func(event enum.HookEvent, tool string) []string {
		var out []string
		for _, m := range got.Set.Match(event, tool) {
			out = append(out, m.Command)
		}
		return out
	}
	if got := commands(enum.HookEventPreToolUse, "exec"); !slices.Equal(got, []string{"check.sh"}) {
		t.Fatalf("PreToolUse exec = %v", got)
	}
	if got := commands(enum.HookEventStop, ""); !slices.Equal(got, []string{"stop.sh"}) {
		t.Fatalf("Stop = %v", got)
	}
	if got := commands(enum.HookEventPostToolUse, "read_file"); !slices.Equal(got, []string{"inline.sh"}) {
		t.Fatalf("PostToolUse = %v", got)
	}
	if got := commands(enum.HookEventUserPromptSubmit, ""); !slices.Equal(got, []string{"wrapped.sh"}) {
		t.Fatalf("UserPromptSubmit = %v", got)
	}
	var wheres []string
	for _, ig := range got.Ignored {
		wheres = append(wheres, ig.Where)
	}
	want := []string{
		"hooks/hooks.json: hooks.PreToolUse[0].hooks[1].args",
		"hooks/hooks.json: hooks.SessionStart",
		"manifest: hooks.PreToolUse[0].hooks[0].if",
	}
	slices.Sort(wheres)
	slices.Sort(want)
	if !slices.Equal(wheres, want) {
		t.Fatalf("ignored = %v, want %v", wheres, want)
	}
}

func TestReadHooksInlineDisableAllHooksStopsItsDocument(t *testing.T) {
	r, _ := openRepository(t)
	components := valueobject.PluginComponents{
		HooksInline: []json.RawMessage{json.RawMessage(`{"disableAllHooks":true,"Stop":[{"hooks":[{"type":"command","command":"stop.sh"}]}]}`)},
	}
	got, err := r.ReadHooks(context.Background(), t.TempDir(), components)
	if err != nil || got.Problem != nil {
		t.Fatalf("read: %v %+v", err, got.Problem)
	}
	if len(got.Set.Match(enum.HookEventStop, "")) != 0 {
		t.Fatalf("a disabled inline document still ran: %+v", got.Set.Match(enum.HookEventStop, ""))
	}
}

// TestReadHooksProblemEmptiesThePlugin pins the all-or-nothing rule: a
// problem in any one document leaves the plugin with no hooks at all and
// names the document.
func TestReadHooksProblemEmptiesThePlugin(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	writeTreeFile(t, dir, "hooks/a.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"good.sh"}]}]}}`)
	writeTreeFile(t, dir, "hooks/b.json", `{"hooks":{"Stop":[`)
	components := valueobject.PluginComponents{Hooks: []string{"hooks/a.json", "hooks/b.json"}}
	got, err := r.ReadHooks(context.Background(), dir, components)
	if err != nil {
		t.Fatal(err)
	}
	if got.Problem == nil || !strings.HasPrefix(got.Problem.Message, "hooks/b.json: ") {
		t.Fatalf("problem = %+v, want it to name hooks/b.json", got.Problem)
	}
	for _, event := range enum.HookEvents() {
		if matches := got.Set.Match(event, "exec"); len(matches) != 0 {
			t.Fatalf("a plugin with a problem still ran %v", matches)
		}
	}
	// A document over the 1 MiB cap is a problem naming the file, not a read.
	big := t.TempDir()
	writeTreeFile(t, big, "hooks/big.json", strings.Repeat(" ", maxHookDocumentBytes+8))
	got, err = r.ReadHooks(context.Background(), big, valueobject.PluginComponents{Hooks: []string{"hooks/big.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Problem == nil || !strings.Contains(got.Problem.Message, "hooks/big.json") || !strings.Contains(got.Problem.Message, "1 MiB") {
		t.Fatalf("oversize problem = %+v", got.Problem)
	}
}

// TestStoreKeepsTheExecutableBit pins ADR-0023 §9: installing a package keeps
// a file the source marked executable executable, so a hook script can start.
func TestStoreKeepsTheExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not POSIX on Windows")
	}
	r, _ := openRepository(t)
	src := writePackage(t, map[string]string{"hooks/check.sh": "#!/bin/sh\necho hi\n", "notes.txt": "plain\n"})
	if err := os.Chmod(filepath.Join(src, "hooks", "check.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := testPlugin(t, "1")
	dir, err := r.Store(context.Background(), src, p.ID(), "1")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.Stat(filepath.Join(dir, "hooks", "check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if script.Mode().Perm()&0o100 == 0 || script.Mode().Perm() != 0o700 {
		t.Fatalf("script mode = %v, want 0700", script.Mode().Perm())
	}
	plain, err := os.Stat(filepath.Join(dir, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Mode().Perm() != 0o600 {
		t.Fatalf("plain file mode = %v, want 0600", plain.Mode().Perm())
	}
}

// TestPluginHooksApprovalRoundTripsThroughTheRow pins the plugin row's
// hooks_approved column: the answer survives Save/Get and stopping clears it.
func TestPluginHooksApprovalRoundTripsThroughTheRow(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	p := testPlugin(t, "1")
	p.AllowHooks("digest-1")
	if err := r.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.HooksApproved() != "digest-1" || !got.HooksAllowed("digest-1") || got.HooksAllowed("digest-2") {
		t.Fatalf("approval did not round-trip: %q", got.HooksApproved())
	}
	got.StopHooks()
	if err := r.Save(ctx, got); err != nil {
		t.Fatal(err)
	}
	cleared, err := r.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if cleared.HooksApproved() != "" {
		t.Fatalf("StopHooks did not persist: %q", cleared.HooksApproved())
	}
}

// TestReadHooksReadsAnUnwrappedHookFile pins ADR-0023 §9: a hook file written
// in the plain shape — no top-level "hooks" key, a known event at the top — is
// read as the inside of "hooks", exactly like an inline manifest document.
func TestReadHooksReadsAnUnwrappedHookFile(t *testing.T) {
	r, _ := openRepository(t)
	dir := t.TempDir()
	writeTreeFile(t, dir, "hooks/hooks.json", `{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"check.sh"}]}]}`)
	got, err := r.ReadHooks(context.Background(), dir, valueobject.PluginComponents{Hooks: []string{"hooks/hooks.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Problem != nil {
		t.Fatalf("problem: %+v", got.Problem)
	}
	matches := got.Set.Match(enum.HookEventPreToolUse, "exec")
	if len(matches) != 1 || matches[0].Command != "check.sh" || matches[0].Matcher != "exec" {
		t.Fatalf("match = %+v", matches)
	}
	if len(got.Ignored) != 0 {
		t.Fatalf("ignored = %+v", got.Ignored)
	}
}

// TestReadHooksBrokenFileKeepsItsLineAndColumn pins the parser's error
// position for a broken hook file: the plain reading never reflows a document
// that does not parse, so the line and column stay the file's own.
func TestReadHooksBrokenFileKeepsItsLineAndColumn(t *testing.T) {
	r, _ := openRepository(t)
	for _, c := range []struct{ name, text string }{
		{"unwrapped", "{\n  \"PreToolUse\": [ }\n}"},
		{"wrapped", "{\n  \"hooks\": {\n    \"Stop\": [ }\n  }\n}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTreeFile(t, dir, "hooks/hooks.json", c.text)
			_, _, direct := repohook.ParseHooks(c.text)
			if direct == nil || direct.Line == 0 {
				t.Fatalf("the fixture is not a JSON syntax error: %+v", direct)
			}
			got, err := r.ReadHooks(context.Background(), dir, valueobject.PluginComponents{Hooks: []string{"hooks/hooks.json"}})
			if err != nil {
				t.Fatal(err)
			}
			if got.Problem == nil {
				t.Fatal("no problem reported")
			}
			if got.Problem.Line != direct.Line || got.Problem.Column != direct.Column {
				t.Fatalf("position %d:%d, want the file's %d:%d (%s)", got.Problem.Line, got.Problem.Column, direct.Line, direct.Column, got.Problem.Message)
			}
			if !strings.HasPrefix(got.Problem.Message, "hooks/hooks.json: ") || !strings.Contains(got.Problem.Message, direct.Message) {
				t.Fatalf("problem message = %q, want it to name the file and keep %q", got.Problem.Message, direct.Message)
			}
			if len(got.Set.Match(enum.HookEventPreToolUse, "exec")) != 0 || len(got.Set.Match(enum.HookEventStop, "")) != 0 {
				t.Fatalf("a broken file loaded hooks: %+v", got.Set)
			}
		})
	}
}

// TestStoreSkipsPycacheFolders pins ADR-0023 §9: installing a package leaves
// out directories named __pycache__ at any depth, the way it leaves out .git,
// so an update cannot deliver one and Python writes it again when a hook runs.
func TestStoreSkipsPycacheFolders(t *testing.T) {
	r, _ := openRepository(t)
	src := writePackage(t, map[string]string{
		"hooks/check.sh":        "#!/bin/sh\necho hi\n",
		"__pycache__/x.pyc":     "pyc",
		"lib/__pycache__/y.pyc": "pyc",
		"lib/mod.py":            "print(1)\n",
		".git/config":           "[core]\n",
		"lib/.git/HEAD":         "ref\n",
	})
	p := testPlugin(t, "1")
	dir, err := r.Store(context.Background(), src, p.ID(), "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"__pycache__", "lib/__pycache__", ".git", "lib/.git"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("%s landed in the installed package: %v", rel, err)
		}
	}
	for _, rel := range []string{"hooks/check.sh", "lib/mod.py"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s missing from the installed package: %v", rel, err)
		}
	}
}
