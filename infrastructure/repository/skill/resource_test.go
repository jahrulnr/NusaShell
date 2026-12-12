package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestReadResourceReadsTextInsideSkillDirectory(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills")
	writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo\n---\nbody")
	note := filepath.Join(root, "demo", "refs", "note.txt")
	if err := os.MkdirAll(filepath.Dir(note), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("halo — catatan\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := NewLocal("", "", "", nil).ReadResource(t.Context(), workspace, "demo", "refs/note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != "halo — catatan\n" {
		t.Fatalf("resource = %q", got)
	}
}

func TestReadResourceRejectsTraversalAbsoluteAndSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills")
	writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo\n---\nbody")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	store := NewLocal("", "", "", nil)
	for _, path := range []string{"../outside.txt", `..\outside.txt`, "/etc/passwd", filepath.Join(string(filepath.Separator), "etc", "passwd")} {
		if _, err := store.ReadResource(t.Context(), workspace, "demo", path); err == nil {
			t.Fatalf("path %q accepted", path)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "demo", "linked.txt")); err != nil {
		t.Logf("symlink unsupported: %v", err)
		return
	}
	if _, err := store.ReadResource(t.Context(), workspace, "demo", "linked.txt"); err == nil {
		t.Fatal("symlink escape accepted")
	}
}

func TestReadResourceRejectsBinaryAndOversize(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills")
	writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo\n---\nbody")
	if err := os.WriteFile(filepath.Join(root, "demo", "bin.txt"), []byte{'a', 0, 'b'}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "demo", "bad-utf8.txt"), []byte{0xff, 0xfe}, 0644); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(root, "demo", "big.txt")
	f, err := os.OpenFile(big, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(skillResourceCap + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	store := NewLocal("", "", "", nil)
	for _, path := range []string{"bin.txt", "bad-utf8.txt", "big.txt"} {
		if _, err := store.ReadResource(t.Context(), workspace, "demo", path); err == nil {
			t.Fatalf("path %q accepted", path)
		}
	}
}

func TestListResourcesListsTheResolvedTreeAsMetadata(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills")
	writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo\n---\nbody")
	dir := filepath.Join(root, "demo")
	for rel, content := range map[string]string{
		"references/guide.md":       "# Guide\n",
		"references/deep/notes.txt": "notes\n",
		"scripts/run.sh":            "#!/bin/sh\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{'a', 0}, 0644); err != nil {
		t.Fatal(err)
	}
	// A sparse truncate would read as NUL bytes — binary, not oversize —
	// so the oversize fixture is real text past the bound.
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("a", skillResourceCap+1)), 0644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape.txt")); err != nil {
		t.Logf("symlink unsupported: %v", err)
	}

	list, err := NewLocal("", "", "", nil).ListResources(t.Context(), workspace, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if list.Truncated {
		t.Error("a small tree must not report truncated")
	}
	nodes := map[string]drepo.SkillResource{}
	for _, n := range list.Resources {
		nodes[n.Path] = n
	}
	for _, p := range []string{"SKILL.md", "references", "references/guide.md", "references/deep", "references/deep/notes.txt", "scripts", "scripts/run.sh", "blob.bin", "big.txt"} {
		if _, ok := nodes[p]; !ok {
			t.Errorf("the tree lacks %q: %v", p, list.Resources)
		}
	}
	if _, ok := nodes["escape.txt"]; ok {
		t.Error("a symlink escaping the skill directory was listed")
	}
	if nodes["SKILL.md"].Kind != drepo.SkillResourceFile || nodes["SKILL.md"].Preview != drepo.SkillPreviewMarkdown {
		t.Errorf("SKILL.md node = %+v", nodes["SKILL.md"])
	}
	if nodes["references"].Kind != drepo.SkillResourceDir || nodes["references"].Preview != "" {
		t.Errorf("a directory node = %+v", nodes["references"])
	}
	if nodes["blob.bin"].Preview != drepo.SkillPreviewBinary {
		t.Errorf("blob.bin preview = %q", nodes["blob.bin"].Preview)
	}
	if nodes["big.txt"].Preview != drepo.SkillPreviewOversize {
		t.Errorf("big.txt preview = %q", nodes["big.txt"].Preview)
	}
	if nodes["references/deep/notes.txt"].Preview != drepo.SkillPreviewText {
		t.Errorf("notes.txt preview = %q", nodes["references/deep/notes.txt"].Preview)
	}
	if _, err := NewLocal("", "", "", nil).ListResources(t.Context(), workspace, "ghost"); err == nil {
		t.Error("an unknown skill listed a tree")
	}
}

func TestListResourcesOfPluginCommandIsOneFile(t *testing.T) {
	pluginRoot := t.TempDir()
	commandPath := filepath.Join(pluginRoot, "review.md")
	if err := os.WriteFile(commandPath, []byte("review the diff"), 0644); err != nil {
		t.Fatal(err)
	}
	store := NewLocal("", "", "", func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "plug", Dir: pluginRoot, Single: true, Commands: []string{commandPath}, Vars: valueobject.PluginVars{}}}, nil
	})
	list, err := store.ListResources(t.Context(), "", "plug:review")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Resources) != 1 || list.Resources[0].Path != "review.md" || list.Resources[0].Kind != drepo.SkillResourceFile {
		t.Fatalf("command tree = %+v", list.Resources)
	}
}

func TestReadResourceRejectsPluginCommandEntries(t *testing.T) {
	pluginRoot := t.TempDir()
	commandPath := filepath.Join(pluginRoot, "review.md")
	if err := os.WriteFile(commandPath, []byte("review the diff"), 0644); err != nil {
		t.Fatal(err)
	}
	store := NewLocal("", "", "", func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "plug", Dir: pluginRoot, Single: true, Commands: []string{commandPath}, Vars: valueobject.PluginVars{}}}, nil
	})
	if _, _, err := store.Read(t.Context(), "", "plug:review"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadResource(t.Context(), "", "plug:review", "anything.txt"); err == nil || !strings.Contains(err.Error(), "no skill directory") {
		t.Fatalf("plugin command resource = %v", err)
	}
}
